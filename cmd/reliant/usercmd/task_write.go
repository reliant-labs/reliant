// Copyright (c) 2026 Reliant Labs
package usercmd

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// taskTextFlags are the fields create and edit share.
type taskTextFlags struct {
	title, description, descriptionFile, doneWhen, doneWhenFile string
	priority, goal, assignee                                    string
	tags, projects                                              []string
	json                                                        bool
}

// bind adds the flags; clearing says how to empty a field, for edit.
func (f *taskTextFlags) bind(cmd *cobra.Command, clearing bool) {
	clears := func(s string) string {
		if !clearing {
			return ""
		}
		return s
	}
	flags := cmd.Flags()
	flags.StringVar(&f.title, "title", "", "One result someone can check")
	flags.StringVar(&f.description, "description", "", "What it is about")
	flags.StringVar(&f.descriptionFile, "description-file", "", "Read the description from a file (- for stdin)")
	flags.StringVar(&f.doneWhen, "done-when", "", "How someone can tell it is done")
	flags.StringVar(&f.doneWhenFile, "done-when-file", "", "Read the definition of done from a file (- for stdin)")
	flags.StringVar(&f.priority, "priority", "", priorityNames)
	flags.StringVar(&f.goal, "goal", "", "The goal it belongs to, by title or id"+clears(" (none takes it out)"))
	flags.StringVar(&f.assignee, "assignee", "", "Who is accountable: "+assigneeForms)
	flags.StringArrayVar(&f.tags, "tag", nil, "A tag, by name, path or id (repeat for several)"+clears("; replaces them all, none clears"))
	flags.StringArrayVar(&f.projects, "project", nil, "A project it concerns, by name or id (repeat for several)"+clears("; replaces the ones you can see, none clears"))
	flags.BoolVar(&f.json, "json", false, "Print JSON")
}

// texts is the description and the definition of done, each with whether it
// was given.
func (f *taskTextFlags) texts(cmd *cobra.Command) (description string, hasDescription bool, doneWhen string, hasDoneWhen bool, err error) {
	changed := cmd.Flags().Changed
	if f.descriptionFile == "-" && f.doneWhenFile == "-" {
		return "", false, "", false, errors.New("stdin can feed only one of --description-file and --done-when-file")
	}
	description, hasDescription, err = readText(cmd.InOrStdin(), f.description, f.descriptionFile,
		changed("description"), changed("description-file"), "description")
	if err != nil {
		return "", false, "", false, err
	}
	doneWhen, hasDoneWhen, err = readText(cmd.InOrStdin(), f.doneWhen, f.doneWhenFile,
		changed("done-when"), changed("done-when-file"), "done-when")
	return description, hasDescription, doneWhen, hasDoneWhen, err
}

func (s *taskSession) tagIDs(values []string) ([]string, error) {
	ids := make([]string, 0, len(values))
	for _, v := range values {
		id, err := s.tag(v)
		if err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// idList is a --tag or --project edit: the ids that replace the set, empty
// for "none".
func idList(values []string, flag string, resolve func([]string) ([]string, error)) (*reliantv1.WorkIdList, error) {
	if slices.Contains(values, noneValue) {
		if len(values) > 1 {
			return nil, fmt.Errorf("--%s none clears them all: pass it alone", flag)
		}
		return &reliantv1.WorkIdList{}, nil
	}
	ids, err := resolve(values)
	if err != nil {
		return nil, err
	}
	return &reliantv1.WorkIdList{Ids: ids}, nil
}

// taskResult prints a task a command wrote: the line, or with --json the task.
func (s *taskSession) taskResult(w io.Writer, jsonOutput bool, task *reliantv1.WorkTask, line string) error {
	if !jsonOutput {
		_, err := fmt.Fprintln(w, line)
		return err
	}
	b, err := protoJSON(task)
	if err != nil {
		return err
	}
	return writeTaskJSON(w, map[string]any{"org_id": s.org, "url": s.appLink(taskPage(task.GetNumber())), "task": b})
}

func newTaskCreateCmd() *cobra.Command {
	var f taskTextFlags
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a task; it lands in Triage",
		Long: `Creates a task. From the CLI it lands in Triage, as a proposal: someone accepts
it in the app before it is worked on.`,
		Example: `  reliant task create --title "Export invoices as CSV" --done-when "The export matches the invoice page"
  git log -1 --format=%B | reliant task create --title "Follow up" --description-file -`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(f.title) == "" {
				return errors.New("pass --title")
			}
			description, _, doneWhen, _, err := f.texts(cmd)
			if err != nil {
				return err
			}
			req := &reliantv1.CreateWorkTaskRequest{Title: f.title, Description: description, DoneWhen: doneWhen}
			if f.priority != "" {
				if req.Priority, err = parsePriority(f.priority); err != nil {
					return err
				}
			}
			s, err := openTaskSession(cmd)
			if err != nil {
				return err
			}
			req.OrgId = s.org
			if f.goal != "" {
				if req.GoalId, err = s.goal(f.goal); err != nil {
					return err
				}
			}
			if f.assignee != "" && f.assignee != noneValue {
				if req.Assignee, err = s.assignee(f.assignee); err != nil {
					return err
				}
			}
			if req.TagIds, err = s.tagIDs(f.tags); err != nil {
				return err
			}
			if req.ProjectIds, err = s.projectIDs(f.projects); err != nil {
				return err
			}
			resp, err := s.work.CreateWorkTask(s.ctx, connect.NewRequest(req))
			if err != nil {
				return s.fail("creating the task", "", err)
			}
			task := resp.Msg.GetTask()
			// A new task that names no lane goes to the first triage lane.
			return s.taskResult(cmd.OutOrStdout(), f.json, task, fmt.Sprintf("Created %s in organization %s. It is in Triage: someone accepts it in the app: %s",
				taskName(task.GetNumber()), s.org, s.appPage(taskPage(task.GetNumber()))))
		},
	}
	f.bind(cmd, false)
	return cmd
}

// taskVersionHelp is --version on the commands that change a task or goal.
const taskVersionHelp = "Change it only if it is still at this version (the one you read); default: the current one"

func newTaskEditCmd() *cobra.Command {
	var (
		f       taskTextFlags
		version int32
	)
	cmd := &cobra.Command{
		Use:   "edit <task>",
		Short: "Change a task's text, priority, goal, assignee, tags or projects",
		Long: `Changes the fields you pass and leaves the rest. If someone else changes the
task in between, nothing is changed and the command says so; --version refuses
a task that moved on since you last read it. Its lane is changed with
'reliant task move'.`,
		Example: `  reliant task edit T-12 --priority high --assignee me
  reliant task edit 12 --description-file notes.md --version 3
  reliant task edit T-12 --tag none --goal none`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			changed := cmd.Flags().Changed
			if !slices.ContainsFunc([]string{"title", "description", "description-file", "done-when", "done-when-file", "priority", "goal", "assignee", "tag", "project"}, changed) {
				return errors.New("nothing to change: pass --title, --description, --done-when, --priority, --goal, --assignee, --tag or --project")
			}
			description, hasDescription, doneWhen, hasDoneWhen, err := f.texts(cmd)
			if err != nil {
				return err
			}
			req := &reliantv1.UpdateWorkTaskRequest{}
			if changed("title") {
				req.Title = &f.title
			}
			if hasDescription {
				req.Description = &description
			}
			if hasDoneWhen {
				req.DoneWhen = &doneWhen
			}
			if changed("priority") {
				p, err := parsePriority(f.priority)
				if err != nil {
					return err
				}
				req.Priority = &p
			}
			s, err := openTaskSession(cmd)
			if err != nil {
				return err
			}
			if changed("goal") {
				id := ""
				if f.goal != noneValue {
					if id, err = s.goal(f.goal); err != nil {
						return err
					}
				}
				req.GoalId = &id
			}
			if changed("assignee") {
				// An assignee of no kind unassigns.
				req.Assignee = &reliantv1.WorkAssignee{}
				if f.assignee != noneValue {
					if req.Assignee, err = s.assignee(f.assignee); err != nil {
						return err
					}
				}
			}
			if changed("tag") {
				if req.TagIds, err = idList(f.tags, "tag", s.tagIDs); err != nil {
					return err
				}
			}
			if changed("project") {
				if req.ProjectIds, err = idList(f.projects, "project", s.projectIDs); err != nil {
					return err
				}
			}
			detail, err := s.task(args[0])
			if err != nil {
				return err
			}
			task := detail.GetTask()
			name, page := taskName(task.GetNumber()), taskPage(task.GetNumber())
			req.OrgId, req.TaskId, req.ExpectedVersion = s.org, task.GetId(), task.GetVersion()
			if changed("version") {
				req.ExpectedVersion = version
			}
			resp, err := s.work.UpdateWorkTask(s.ctx, connect.NewRequest(req))
			if err != nil {
				return s.failChange("editing "+name, name, "reliant task show "+name, page, err)
			}
			return s.taskResult(cmd.OutOrStdout(), f.json, resp.Msg.GetTask(),
				fmt.Sprintf("Updated %s (now version %d)", name, resp.Msg.GetTask().GetVersion()))
		},
	}
	f.bind(cmd, true)
	cmd.Flags().Int32Var(&version, "version", 0, taskVersionHelp)
	return cmd
}

func newTaskMoveCmd() *cobra.Command {
	var (
		before, after string
		version       int32
		jsonOutput    bool
	)
	cmd := &cobra.Command{
		Use:   "move <task> <lane>",
		Short: "Move a task to another lane",
		Long: `Moves a task to a lane, named by name or id ('reliant task lanes'). --before and
--after place it next to another task of the same priority there; without them
it goes last among them.

Moving a task out of Triage accepts it, which only a person can do, in the app.`,
		Example: `  reliant task move T-12 Review
  reliant task move 12 "Building" --before T-9`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if before != "" && after != "" {
				return errors.New("pass --before or --after, not both")
			}
			s, err := openTaskSession(cmd)
			if err != nil {
				return err
			}
			lane, err := s.lane(args[1])
			if err != nil {
				return err
			}
			detail, err := s.task(args[0])
			if err != nil {
				return err
			}
			task := detail.GetTask()
			name, page := taskName(task.GetNumber()), taskPage(task.GetNumber())
			req := &reliantv1.MoveWorkTaskRequest{OrgId: s.org, TaskId: task.GetId(), ExpectedVersion: task.GetVersion(), LaneId: lane.GetId()}
			if cmd.Flags().Changed("version") {
				req.ExpectedVersion = version
			}
			// At most one of the two is set.
			if next := before + after; next != "" {
				other, err := s.task(next)
				if err != nil {
					return err
				}
				id := other.GetTask().GetId()
				if before != "" {
					req.BeforeTaskId = &id
				} else {
					req.AfterTaskId = &id
				}
			}
			doing := fmt.Sprintf("moving %s to %s", name, oneLine(lane.GetName()))
			resp, err := s.work.MoveWorkTask(s.ctx, connect.NewRequest(req))
			if err != nil {
				// The server's refusal to accept a proposal from an agent.
				if connect.CodeOf(err) == connect.CodePermissionDenied &&
					task.GetCategory() == reliantv1.WorkLaneCategory_WORK_LANE_CATEGORY_TRIAGE &&
					lane.GetCategory() != reliantv1.WorkLaneCategory_WORK_LANE_CATEGORY_TRIAGE {
					return s.inApp(doing, page)
				}
				return s.failChange(doing, name, "reliant task show "+name, page, err)
			}
			return s.taskResult(cmd.OutOrStdout(), jsonOutput, resp.Msg.GetTask(),
				fmt.Sprintf("Moved %s to %s", name, oneLine(lane.GetName())))
		},
	}
	cmd.Flags().StringVar(&before, "before", "", "Place it before this task")
	cmd.Flags().StringVar(&after, "after", "", "Place it after this task")
	cmd.Flags().Int32Var(&version, "version", 0, taskVersionHelp)
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print JSON")
	return cmd
}

func newTaskCommentCmd() *cobra.Command {
	var (
		file       string
		jsonOutput bool
	)
	cmd := &cobra.Command{
		Use:   "comment <task> [body]",
		Short: "Comment on a task",
		Long: `Adds a comment to a task. The body is the second argument, or is read from
stdin when there is none (or it is -), or from --file.`,
		Example: `  reliant task comment T-12 "Reproduced on v1.30.0"
  go test ./... 2>&1 | tail -20 | reliant task comment T-12`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var body string
			switch {
			case len(args) == 2 && file != "":
				return errors.New("pass the body or --file, not both")
			case len(args) == 2 && args[1] != "-":
				body = args[1]
			default:
				from := file
				if from == "" {
					from = "-"
				}
				text, err := readFileOrStdin(cmd.InOrStdin(), from)
				if err != nil {
					return fmt.Errorf("reading the comment (pass it as an argument, pipe it in, or use --file): %w", err)
				}
				body = text
			}
			if strings.TrimSpace(body) == "" {
				return errors.New("the comment is empty")
			}
			s, err := openTaskSession(cmd)
			if err != nil {
				return err
			}
			detail, err := s.task(args[0])
			if err != nil {
				return err
			}
			task := detail.GetTask()
			name, page := taskName(task.GetNumber()), taskPage(task.GetNumber())
			resp, err := s.work.AddWorkComment(s.ctx, connect.NewRequest(&reliantv1.AddWorkCommentRequest{OrgId: s.org, TaskId: task.GetId(), Body: body}))
			if err != nil {
				return s.fail("commenting on "+name, page, err)
			}
			if jsonOutput {
				b, err := protoJSON(resp.Msg.GetComment())
				if err != nil {
					return err
				}
				return writeTaskJSON(cmd.OutOrStdout(), map[string]any{"org_id": s.org, "url": s.appLink(page), "comment": b})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Commented on %s: %s\n", name, s.appPage(page))
			return nil
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "Read the body from a file (- for stdin)")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print JSON")
	return cmd
}
