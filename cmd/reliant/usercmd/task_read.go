// Copyright (c) 2026 Reliant Labs
package usercmd

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// openCategories are the categories of unfinished work.
var openCategories = []reliantv1.WorkLaneCategory{
	reliantv1.WorkLaneCategory_WORK_LANE_CATEGORY_TRIAGE,
	reliantv1.WorkLaneCategory_WORK_LANE_CATEGORY_READY,
	reliantv1.WorkLaneCategory_WORK_LANE_CATEGORY_IN_PROGRESS,
	reliantv1.WorkLaneCategory_WORK_LANE_CATEGORY_REVIEW,
	reliantv1.WorkLaneCategory_WORK_LANE_CATEGORY_SHIPPING,
}

type taskListFlags struct {
	lane, category, goal, tag, assignee, search, pageToken string
	projects                                               []string
	waiting, closed, json                                  bool
	limit                                                  int32
}

func newTaskListCmd() *cobra.Command {
	var f taskListFlags
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List tasks, most urgent first",
		Long: `Lists tasks in the order they are picked up: priority, then their place in the
lane, then number. Done and dropped tasks are left out unless --closed, --lane
or --category asks for them.

Lanes, goals and tags are named by name or id. --goal and --tag include what is
under them.`,
		Example: `  reliant task list
  reliant task list --assignee me
  reliant task list --category triage --json
  reliant task list --goal "Launch billing" --tag area/billing --waiting=false`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if f.limit < 1 || f.limit > taskPageSize {
				return fmt.Errorf("--limit is 1 to %d", taskPageSize)
			}
			s, err := openTaskSession(cmd)
			if err != nil {
				return err
			}
			req, err := s.listRequest(cmd, f)
			if err != nil {
				return err
			}
			resp, err := s.work.ListWorkTasks(s.ctx, connect.NewRequest(req))
			if err != nil {
				return s.fail("listing tasks", "", err)
			}
			if f.json {
				tasks, err := protoList(resp.Msg.GetTasks())
				if err != nil {
					return err
				}
				return writeTaskJSON(cmd.OutOrStdout(), taskListDocument{
					OrgID: s.org, Tasks: tasks, TotalCount: resp.Msg.GetTotalCount(), NextPageToken: resp.Msg.GetNextPageToken(),
				})
			}
			if _, err := s.allLanes(); err != nil {
				return err
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Organization %s: %d of %d matching tasks\n", s.org, len(resp.Msg.GetTasks()), resp.Msg.GetTotalCount())
			if err := s.printTasks(cmd.OutOrStdout(), resp.Msg.GetTasks()); err != nil {
				return err
			}
			if next := resp.Msg.GetNextPageToken(); next != "" {
				fmt.Fprintf(cmd.ErrOrStderr(), "More: add --page-token %s\n", oneLine(next))
			}
			return nil
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&f.lane, "lane", "", "Only this lane")
	flags.StringVar(&f.category, "category", "", "Only lanes that mean this: "+categoryNames)
	flags.StringVar(&f.goal, "goal", "", "Only this goal's tasks, sub-goals included")
	flags.StringVar(&f.tag, "tag", "", "Only tasks with this tag or one under it")
	flags.StringVar(&f.assignee, "assignee", "", "Only tasks assigned to: "+assigneeForms)
	flags.StringArrayVar(&f.projects, "project", nil, "Only tasks naming this project, by name or id (repeat for any of several)")
	flags.BoolVar(&f.waiting, "waiting", false, "Only tasks waiting on something (--waiting=false: only those that are not)")
	flags.StringVar(&f.search, "search", "", "Only tasks whose title contains this")
	flags.BoolVar(&f.closed, "closed", false, "Include done and dropped tasks")
	flags.Int32Var(&f.limit, "limit", 50, "Most tasks to list (1 to 200)")
	flags.StringVar(&f.pageToken, "page-token", "", "Continue a list from where it stopped")
	flags.BoolVar(&f.json, "json", false, "Print JSON")
	return cmd
}

type taskListDocument struct {
	OrgID         string            `json:"org_id"`
	Tasks         []json.RawMessage `json:"tasks"`
	TotalCount    int32             `json:"total_count"`
	NextPageToken string            `json:"next_page_token,omitempty"`
}

// listRequest is the filters as the server takes them.
func (s *taskSession) listRequest(cmd *cobra.Command, f taskListFlags) (*reliantv1.ListWorkTasksRequest, error) {
	req := &reliantv1.ListWorkTasksRequest{OrgId: s.org, PageSize: f.limit, PageToken: f.pageToken}
	if f.lane != "" {
		lane, err := s.lane(f.lane)
		if err != nil {
			return nil, err
		}
		req.LaneIds = []string{lane.GetId()}
	}
	if f.category != "" {
		category, err := parseCategory(f.category)
		if err != nil {
			return nil, err
		}
		req.Categories = []reliantv1.WorkLaneCategory{category}
	}
	if f.lane == "" && f.category == "" && !f.closed {
		req.Categories = openCategories
	}
	if f.goal != "" {
		id, err := s.goal(f.goal)
		if err != nil {
			return nil, err
		}
		req.GoalId = &id
	}
	if f.tag != "" {
		id, err := s.tag(f.tag)
		if err != nil {
			return nil, err
		}
		req.TagId = &id
	}
	switch f.assignee {
	case "":
	case noneValue:
		req.Unassigned = proto.Bool(true)
	default:
		a, err := s.assignee(f.assignee)
		if err != nil {
			return nil, err
		}
		req.Assignee = a
	}
	ids, err := s.projectIDs(f.projects)
	if err != nil {
		return nil, err
	}
	req.ProjectIds = ids
	if cmd.Flags().Changed("waiting") {
		req.Waiting = &f.waiting
	}
	if f.search != "" {
		req.Search = &f.search
	}
	return req, nil
}

func (s *taskSession) printTasks(w io.Writer, tasks []*reliantv1.WorkTask) error {
	if len(tasks) == 0 {
		_, err := fmt.Fprintln(w, "No tasks match.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "TASK\tPRIORITY\tLANE\tASSIGNEE\tWAITING ON\tTITLE")
	for _, t := range tasks {
		waits := make([]string, len(t.GetOpenWaits()))
		for i, wait := range t.GetOpenWaits() {
			waits[i] = s.waitShort(wait)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n",
			taskName(t.GetNumber()), priorityWord(t.GetPriority()), s.laneName(t.GetLaneId()),
			orDash(s.assigneeWord(t.GetAssignee())), orDash(strings.Join(waits, ", ")), shortLine(t.GetTitle(), 80))
	}
	return tw.Flush()
}

// who is a user id as the reader knows it.
func (s *taskSession) who(userID string) string {
	if userID != "" && userID == s.userID {
		return "me"
	}
	return oneLine(userID)
}

func (s *taskSession) assigneeWord(a *reliantv1.WorkAssignee) string {
	switch a.GetKind() {
	case reliantv1.WorkAssigneeKind_WORK_ASSIGNEE_KIND_PERSON:
		if a.GetId() == s.userID {
			return "me"
		}
		return "person:" + oneLine(a.GetId())
	case reliantv1.WorkAssigneeKind_WORK_ASSIGNEE_KIND_AGENT:
		return "agent:" + oneLine(a.GetId())
	}
	return ""
}

func (s *taskSession) author(a *reliantv1.WorkAuthor) string {
	switch a.GetKind() {
	case reliantv1.WorkActorKind_WORK_ACTOR_KIND_PERSON:
		return s.who(a.GetUserId())
	case reliantv1.WorkActorKind_WORK_ACTOR_KIND_AGENT:
		name := "an agent"
		if wf := a.GetWorkflowName(); wf != "" {
			name = "agent " + oneLine(wf)
		}
		return name + " for " + s.who(a.GetUserId())
	}
	return "Reliant"
}

// asked is who a wait asks.
func (s *taskSession) asked(userID string) string {
	if userID == "" {
		return "any member"
	}
	return s.who(userID)
}

func (s *taskSession) waitShort(w *reliantv1.WorkWait) string {
	switch w.GetKind() {
	case reliantv1.WorkWaitKind_WORK_WAIT_KIND_TASK:
		return taskName(w.GetOnTask().GetNumber())
	case reliantv1.WorkWaitKind_WORK_WAIT_KIND_PERSON:
		return s.asked(w.GetOnUserId())
	case reliantv1.WorkWaitKind_WORK_WAIT_KIND_ATTEMPTS:
		return "failed " + oneLine(w.GetRole())
	}
	return "a condition"
}

func (s *taskSession) waitLine(w *reliantv1.WorkWait) string {
	var what string
	switch w.GetKind() {
	case reliantv1.WorkWaitKind_WORK_WAIT_KIND_TASK:
		what = fmt.Sprintf("%s %s", taskName(w.GetOnTask().GetNumber()), oneLine(w.GetOnTask().GetTitle()))
	case reliantv1.WorkWaitKind_WORK_WAIT_KIND_PERSON:
		what = "a person: " + s.asked(w.GetOnUserId())
	case reliantv1.WorkWaitKind_WORK_WAIT_KIND_CONDITION:
		what = "a condition"
	case reliantv1.WorkWaitKind_WORK_WAIT_KIND_ATTEMPTS:
		what = fmt.Sprintf("%s: the %s role failed %d times", s.asked(w.GetOnUserId()), oneLine(w.GetRole()), w.GetFailureCount())
	}
	if note := oneLine(w.GetNote()); note != "" {
		what += ": " + note
	}
	return what
}

// --- show ------------------------------------------------------------------

func newTaskShowCmd() *cobra.Command {
	var allComments, jsonOutput bool
	cmd := &cobra.Command{
		Use:   "show <task>",
		Short: "Show one task: its text, what it waits on, who works on it, links and comments",
		Long: `Shows one task in full: description and definition of done, what it waits on,
who is or was working on it, its links and its newest comments.
--all-comments reads the older comments too.`,
		Example: `  reliant task show T-12
  reliant task show 12 --all-comments --json`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := openTaskSession(cmd)
			if err != nil {
				return err
			}
			detail, err := s.task(args[0])
			if err != nil {
				return err
			}
			task, comments := detail.GetTask(), detail.GetComments()
			if allComments && int(detail.GetCommentCount()) > len(comments) {
				if comments, err = s.allComments(&reliantv1.ListWorkCommentsRequest{OrgId: s.org, TaskId: &task.Id}, taskPage(task.GetNumber())); err != nil {
					return err
				}
			}
			if jsonOutput {
				detail.Comments = comments
				b, err := protoJSON(detail)
				if err != nil {
					return err
				}
				return writeItemDocument(cmd.OutOrStdout(), s.org, s.appLink(taskPage(task.GetNumber())), b)
			}
			return s.printTask(cmd.OutOrStdout(), detail, comments)
		},
	}
	cmd.Flags().BoolVar(&allComments, "all-comments", false, "Print every comment, not only the newest")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print JSON")
	return cmd
}

// writeItemDocument is a server answer (an object) with the organization and
// the item's app URL beside its fields.
func writeItemDocument(w io.Writer, org, url string, item json.RawMessage) error {
	doc := map[string]json.RawMessage{}
	if err := json.Unmarshal(item, &doc); err != nil {
		return err
	}
	for key, v := range map[string]string{"org_id": org, "url": url} {
		if v == "" {
			continue
		}
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		doc[key] = b
	}
	return writeTaskJSON(w, doc)
}

// allComments reads every comment of the subject req names, oldest first.
func (s *taskSession) allComments(req *reliantv1.ListWorkCommentsRequest, page string) ([]*reliantv1.WorkComment, error) {
	req.PageSize = taskPageSize
	var out []*reliantv1.WorkComment
	for {
		resp, err := s.work.ListWorkComments(s.ctx, connect.NewRequest(req))
		if err != nil {
			return nil, s.fail("reading comments", page, err)
		}
		out = append(out, resp.Msg.GetComments()...)
		if req.PageToken = resp.Msg.GetNextPageToken(); req.PageToken == "" {
			return out, nil
		}
	}
}

func (s *taskSession) printTask(w io.Writer, detail *reliantv1.GetWorkTaskResponse, comments []*reliantv1.WorkComment) error {
	t := detail.GetTask()
	if _, err := s.allLanes(); err != nil {
		return err
	}
	if len(t.GetTagIds()) > 0 {
		if _, err := s.allTags(); err != nil {
			return err
		}
	}

	fmt.Fprintf(w, "%s  %s\n\n", taskName(t.GetNumber()), oneLine(t.GetTitle()))
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	field := func(name, value string) {
		if value != "" {
			fmt.Fprintf(tw, "%s:\t%s\n", name, value)
		}
	}
	field("Organization", s.org)
	field("URL", s.appLink(taskPage(t.GetNumber())))
	field("Lane", fmt.Sprintf("%s (%s)", s.laneName(t.GetLaneId()), categoryWord(t.GetCategory())))
	field("Priority", priorityWord(t.GetPriority()))
	field("Assignee", orDash(s.assigneeWord(t.GetAssignee())))
	if id := t.GetGoalId(); id != "" {
		// The goal's title is a courtesy: its id still names it without one.
		title := id
		if resp, err := s.work.GetWorkGoal(s.ctx, connect.NewRequest(&reliantv1.GetWorkGoalRequest{OrgId: s.org, GoalId: id})); err == nil {
			title = fmt.Sprintf("%s (id %s)", oneLine(resp.Msg.GetGoal().GetTitle()), id)
		}
		field("Goal", title)
	}
	field("Tags", strings.Join(s.tagPaths(t.GetTagIds()), ", "))
	field("Projects", strings.Join(s.projectNames(t.GetProjects()), ", "))
	field("Source", oneLine(t.GetSourceUrl()))
	field("Created", when(t.GetCreatedAt())+" by "+s.author(t.GetCreatedBy()))
	field("Updated", when(t.GetUpdatedAt()))
	field("Version", fmt.Sprint(t.GetVersion()))
	if err := tw.Flush(); err != nil {
		return err
	}

	printBlock(w, "Description", t.GetDescription())
	printBlock(w, "Done when", t.GetDoneWhen())
	if waits := t.GetOpenWaits(); len(waits) > 0 {
		fmt.Fprintf(w, "\nWaiting on:\n")
		for _, wait := range waits {
			fmt.Fprintf(w, "  %s  (wait %s)\n", s.waitLine(wait), oneLine(wait.GetId()))
		}
	}
	s.printClaims(w, detail.GetClaims())
	s.printLinks(w, detail.GetLinks())
	s.printComments(w, comments, detail.GetCommentCount())
	return nil
}

// projectNames names a task's projects: by name where the caller's own list has
// it, else by id.
func (s *taskSession) projectNames(refs []*reliantv1.WorkProjectRef) []string {
	if len(refs) == 0 {
		return nil
	}
	// A courtesy: without the list, the ids still name them.
	projects, _ := s.orgProjects()
	out := make([]string, len(refs))
	for i, ref := range refs {
		out[i] = oneLine(ref.GetProjectId())
		if ref.GetPrivate() {
			out[i] = "(private project)"
		}
		for _, p := range projects {
			if p.GetId() == ref.GetProjectId() {
				out[i] = fmt.Sprintf("%s (id %s)", oneLine(p.GetName()), oneLine(p.GetId()))
			}
		}
	}
	return out
}

func (s *taskSession) printClaims(w io.Writer, claims []*reliantv1.WorkClaim) {
	if len(claims) == 0 {
		return
	}
	fmt.Fprintf(w, "\nWork:\n")
	for _, c := range claims {
		holder := s.who(c.GetUserId())
		if c.GetHolderKind() == reliantv1.WorkClaimHolderKind_WORK_CLAIM_HOLDER_KIND_RUN {
			name := "a run"
			if wf := c.GetWorkflowName(); wf != "" {
				name = "a run of " + oneLine(wf)
			}
			holder = name + " for " + holder
		}
		state := enumWord(c.GetState().String(), "WORK_CLAIM_STATE_")
		if run := enumWord(c.GetRunState().String(), "WORK_CLAIM_RUN_STATE_"); run != "" {
			state += ", " + strings.ReplaceAll(run, "_", " ")
		}
		if reason := oneLine(c.GetReason()); reason != "" {
			state += ": " + reason
		}
		fmt.Fprintf(w, "  %s  %s, %s  (since %s)\n", oneLine(c.GetRole()), holder, state, when(c.GetCreatedAt()))
	}
}

func (s *taskSession) printLinks(w io.Writer, links []*reliantv1.WorkLink) {
	if len(links) == 0 {
		return
	}
	fmt.Fprintf(w, "\nLinks:\n")
	for _, l := range links {
		line := enumWord(l.GetKind().String(), "WORK_LINK_KIND_")
		if l.GetPrivate() {
			fmt.Fprintf(w, "  %s  (private)  (link %s)\n", line, oneLine(l.GetId()))
			continue
		}
		ref := oneLine(l.GetRef())
		if l.GetKind() == reliantv1.WorkLinkKind_WORK_LINK_KIND_TASK {
			ref = s.linkedTask(ref)
		}
		line += " " + ref
		if status := enumWord(l.GetStatus().String(), "WORK_LINK_STATUS_"); status != "" {
			line += " (" + status + ")"
		}
		if title := oneLine(l.GetTitle()); title != "" {
			line += "  " + title
		}
		if u := oneLine(l.GetUrl()); u != "" && u != ref {
			line += "  " + u
		}
		fmt.Fprintf(w, "  %s  (link %s)\n", line, oneLine(l.GetId()))
	}
}

// linkedTask is a linked task's number, or the id when it cannot be read.
func (s *taskSession) linkedTask(id string) string {
	resp, err := s.work.GetWorkTask(s.ctx, connect.NewRequest(&reliantv1.GetWorkTaskRequest{OrgId: s.org, Ref: &reliantv1.GetWorkTaskRequest_TaskId{TaskId: id}}))
	if err != nil {
		return id
	}
	return taskName(resp.Msg.GetTask().GetNumber())
}

func (s *taskSession) printComments(w io.Writer, comments []*reliantv1.WorkComment, total int32) {
	if len(comments) == 0 {
		return
	}
	fmt.Fprintf(w, "\nComments (%d of %d):\n", len(comments), total)
	if int(total) > len(comments) {
		fmt.Fprintln(w, "  (older ones: --all-comments)")
	}
	for _, c := range comments {
		fmt.Fprintf(w, "  %s, %s:\n%s\n", s.author(c.GetAuthor()), when(c.GetCreatedAt()), indent(strings.Trim(multiLine(c.GetBody()), "\n"), "    "))
	}
}

// --- lanes and tags --------------------------------------------------------

func newTaskLanesCmd() *cobra.Command {
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "lanes",
		Short: "List the organization's lanes, in board order",
		Long: `Lists the organization's lanes: the columns of its board, each with the category
that says what it means. Lanes are changed in the app.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := openTaskSession(cmd)
			if err != nil {
				return err
			}
			lanes, err := s.allLanes()
			if err != nil {
				return err
			}
			if jsonOutput {
				items, err := protoList(lanes)
				if err != nil {
					return err
				}
				return writeTaskJSON(cmd.OutOrStdout(), map[string]any{"org_id": s.org, "lanes": items})
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Organization %s\n", s.org)
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tCATEGORY\tID")
			for _, l := range lanes {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", oneLine(l.GetName()), categoryWord(l.GetCategory()), oneLine(l.GetId()))
			}
			return tw.Flush()
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print JSON")
	return cmd
}

func newTaskTagsCmd() *cobra.Command {
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "tags",
		Short: "List the organization's tags",
		Long:  `Lists the organization's tags, each with its parents. Tags are changed in the app.`,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := openTaskSession(cmd)
			if err != nil {
				return err
			}
			tags, err := s.allTags()
			if err != nil {
				return err
			}
			if jsonOutput {
				items, err := protoList(tags)
				if err != nil {
					return err
				}
				return writeTaskJSON(cmd.OutOrStdout(), map[string]any{"org_id": s.org, "tags": items})
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Organization %s\n", s.org)
			if len(tags) == 0 {
				fmt.Fprintln(cmd.OutOrStdout(), "No tags.")
				return nil
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "TAG\tID")
			for _, t := range tags {
				fmt.Fprintf(tw, "%s\t%s\n", oneLine(tagPath(tags, t.GetId())), oneLine(t.GetId()))
			}
			return tw.Flush()
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print JSON")
	return cmd
}
