// Copyright (c) 2026 Reliant Labs
package usercmd

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

func newTaskGoalCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "goal",
		Aliases: []string{"goals"},
		Short:   "Read and write goals: outcomes that take several tasks",
		Long: `A goal is an outcome that takes several tasks. Goals nest, and a goal's progress
counts its sub-goals' tasks. A goal is closed by a person, in the app.
'reliant task list --goal <goal>' lists a goal's tasks.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newTaskGoalListCmd(), newTaskGoalShowCmd(), newTaskGoalCreateCmd(), newTaskGoalEditCmd())
	return cmd
}

func progress(g *reliantv1.WorkGoal) string {
	return fmt.Sprintf("%d of %d done", g.GetTasksDone(), g.GetTasksTotal())
}

func newTaskGoalListCmd() *cobra.Command {
	var (
		tag                string
		closed, jsonOutput bool
	)
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List open goals, oldest first",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := openTaskSession(cmd)
			if err != nil {
				return err
			}
			// Every goal, so a parent is named by title even when it is closed.
			all, err := s.allGoals()
			if err != nil {
				return err
			}
			goals := all
			if tag != "" {
				id, err := s.tag(tag)
				if err != nil {
					return err
				}
				goals = nil
				for token := ""; ; {
					resp, err := s.work.ListWorkGoals(s.ctx, connect.NewRequest(&reliantv1.ListWorkGoalsRequest{
						OrgId: s.org, IncludeClosed: true, TagId: &id, PageSize: taskPageSize, PageToken: token,
					}))
					if err != nil {
						return s.fail("listing goals", "/goals", err)
					}
					goals = append(goals, resp.Msg.GetGoals()...)
					if token = resp.Msg.GetNextPageToken(); token == "" {
						break
					}
				}
			}
			if !closed {
				goals = slices.DeleteFunc(slices.Clone(goals), func(g *reliantv1.WorkGoal) bool { return g.GetClosedAt() != nil })
			}
			if jsonOutput {
				items, err := protoList(goals)
				if err != nil {
					return err
				}
				return writeTaskJSON(cmd.OutOrStdout(), map[string]any{"org_id": s.org, "goals": items})
			}
			fmt.Fprintf(cmd.ErrOrStderr(), "Organization %s\n", s.org)
			return s.printGoals(cmd.OutOrStdout(), goals)
		},
	}
	cmd.Flags().StringVar(&tag, "tag", "", "Only goals with this tag or one under it")
	cmd.Flags().BoolVar(&closed, "closed", false, "Include closed goals")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print JSON")
	return cmd
}

func (s *taskSession) printGoals(w io.Writer, goals []*reliantv1.WorkGoal) error {
	if len(goals) == 0 {
		_, err := fmt.Fprintln(w, "No goals.")
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tPROGRESS\tDUE\tPARENT\tTITLE")
	for _, g := range goals {
		title := shortLine(g.GetTitle(), 80)
		if g.GetClosedAt() != nil {
			title += " (closed)"
		}
		parent := ""
		if id := g.GetParentGoalId(); id != "" {
			parent = shortLine(s.goalTitle(id), 30)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", oneLine(g.GetId()), progress(g), orDash(oneLine(g.GetDueOn())), orDash(parent), title)
	}
	return tw.Flush()
}

func newTaskGoalShowCmd() *cobra.Command {
	var allComments, jsonOutput bool
	cmd := &cobra.Command{
		Use:   "show <goal>",
		Short: "Show one goal: its text, progress, links and comments",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := openTaskSession(cmd)
			if err != nil {
				return err
			}
			id, err := s.goal(args[0])
			if err != nil {
				return err
			}
			resp, err := s.work.GetWorkGoal(s.ctx, connect.NewRequest(&reliantv1.GetWorkGoalRequest{OrgId: s.org, GoalId: id}))
			if err != nil {
				return s.fail("reading the goal", goalPage(id), err)
			}
			detail := resp.Msg
			goal, comments := detail.GetGoal(), detail.GetComments()
			if allComments && int(detail.GetCommentCount()) > len(comments) {
				if comments, err = s.allComments(&reliantv1.ListWorkCommentsRequest{OrgId: s.org, GoalId: &id}, goalPage(id)); err != nil {
					return err
				}
			}
			if jsonOutput {
				detail.Comments = comments
				b, err := protoJSON(detail)
				if err != nil {
					return err
				}
				return writeItemDocument(cmd.OutOrStdout(), s.org, s.appLink(goalPage(id)), b)
			}
			w := cmd.OutOrStdout()
			if len(goal.GetTagIds()) > 0 {
				if _, err := s.allTags(); err != nil {
					return err
				}
			}
			fmt.Fprintf(w, "%s\n\n", oneLine(goal.GetTitle()))
			tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
			field := func(name, value string) {
				if value != "" {
					fmt.Fprintf(tw, "%s:\t%s\n", name, value)
				}
			}
			field("Organization", s.org)
			field("URL", s.appLink(goalPage(id)))
			field("ID", oneLine(id))
			field("Progress", progress(goal))
			field("Owner", s.who(goal.GetOwnerUserId()))
			field("Due", oneLine(goal.GetDueOn()))
			if parent := goal.GetParentGoalId(); parent != "" {
				field("Parent", s.goalTitle(parent))
			}
			field("Tags", strings.Join(s.tagPaths(goal.GetTagIds()), ", "))
			if goal.GetClosedAt() != nil {
				field("Closed", when(goal.GetClosedAt()))
			}
			field("Created", when(goal.GetCreatedAt())+" by "+s.author(goal.GetCreatedBy()))
			field("Version", fmt.Sprint(goal.GetVersion()))
			if err := tw.Flush(); err != nil {
				return err
			}
			printBlock(w, "Description", goal.GetDescription())
			printBlock(w, "Done when", goal.GetDoneWhen())
			s.printLinks(w, detail.GetLinks())
			s.printComments(w, comments, detail.GetCommentCount())
			return nil
		},
	}
	cmd.Flags().BoolVar(&allComments, "all-comments", false, "Print every comment, not only the newest")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print JSON")
	return cmd
}

type goalFlags struct {
	title, description, descriptionFile, doneWhen, doneWhenFile string
	owner, due, parent                                          string
	tags                                                        []string
	json                                                        bool
}

func (f *goalFlags) bind(cmd *cobra.Command, clearing bool) {
	clears := func(s string) string {
		if !clearing {
			return ""
		}
		return s
	}
	flags := cmd.Flags()
	flags.StringVar(&f.title, "title", "", "The outcome")
	flags.StringVar(&f.description, "description", "", "What it is about")
	flags.StringVar(&f.descriptionFile, "description-file", "", "Read the description from a file (- for stdin)")
	flags.StringVar(&f.doneWhen, "done-when", "", "How someone can tell it is reached")
	flags.StringVar(&f.doneWhenFile, "done-when-file", "", "Read the definition of done from a file (- for stdin)")
	flags.StringVar(&f.owner, "owner", "", "Who owns it: me or a user id"+clears(" (none clears)"))
	flags.StringVar(&f.due, "due", "", "Its date, YYYY-MM-DD"+clears(" (none clears)"))
	flags.StringVar(&f.parent, "parent", "", "The goal it is part of, by title or id"+clears(" (none makes it top-level)"))
	flags.StringArrayVar(&f.tags, "tag", nil, "A tag, by name, path or id (repeat for several)"+clears("; replaces them all, none clears"))
	flags.BoolVar(&f.json, "json", false, "Print JSON")
}

// values checks and reads what needs no server.
func (f *goalFlags) values(cmd *cobra.Command) (description string, hasDescription bool, doneWhen string, hasDoneWhen bool, err error) {
	if f.due != "" && f.due != noneValue {
		if _, err := time.Parse(time.DateOnly, f.due); err != nil {
			return "", false, "", false, fmt.Errorf("--due %q is not a date as YYYY-MM-DD", oneLine(f.due))
		}
	}
	texts := taskTextFlags{description: f.description, descriptionFile: f.descriptionFile, doneWhen: f.doneWhen, doneWhenFile: f.doneWhenFile}
	return texts.texts(cmd)
}

// goalResult prints a goal a command wrote.
func (s *taskSession) goalResult(w io.Writer, jsonOutput bool, goal *reliantv1.WorkGoal, line string) error {
	if !jsonOutput {
		_, err := fmt.Fprintln(w, line)
		return err
	}
	b, err := protoJSON(goal)
	if err != nil {
		return err
	}
	return writeTaskJSON(w, map[string]any{"org_id": s.org, "url": s.appLink(goalPage(goal.GetId())), "goal": b})
}

func newTaskGoalCreateCmd() *cobra.Command {
	var f goalFlags
	cmd := &cobra.Command{
		Use:     "create",
		Short:   "Create a goal",
		Example: `  reliant task goal create --title "Customers can pay by invoice" --due 2027-03-31 --owner me`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if strings.TrimSpace(f.title) == "" {
				return errors.New("pass --title")
			}
			description, _, doneWhen, _, err := f.values(cmd)
			if err != nil {
				return err
			}
			s, err := openTaskSession(cmd)
			if err != nil {
				return err
			}
			req := &reliantv1.CreateWorkGoalRequest{OrgId: s.org, Title: f.title, Description: description, DoneWhen: doneWhen}
			if f.owner != "" && f.owner != noneValue {
				if req.OwnerUserId, err = s.person(f.owner); err != nil {
					return err
				}
			}
			if f.due != noneValue {
				req.DueOn = f.due
			}
			if f.parent != "" && f.parent != noneValue {
				if req.ParentGoalId, err = s.goal(f.parent); err != nil {
					return err
				}
			}
			if req.TagIds, err = s.tagIDs(f.tags); err != nil {
				return err
			}
			resp, err := s.work.CreateWorkGoal(s.ctx, connect.NewRequest(req))
			if err != nil {
				return s.fail("creating the goal", "/goals", err)
			}
			goal := resp.Msg.GetGoal()
			return s.goalResult(cmd.OutOrStdout(), f.json, goal, fmt.Sprintf("Created the goal %s in organization %s: %s",
				oneLine(goal.GetId()), s.org, s.appPage(goalPage(goal.GetId()))))
		},
	}
	f.bind(cmd, false)
	return cmd
}

func newTaskGoalEditCmd() *cobra.Command {
	var (
		f       goalFlags
		version int32
	)
	cmd := &cobra.Command{
		Use:   "edit <goal>",
		Short: "Change a goal",
		Long: `Changes the fields you pass and leaves the rest. If someone else changes the goal
in between, nothing is changed and the command says so. A goal is closed and
reopened by a person, in the app.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			changed := cmd.Flags().Changed
			if !slices.ContainsFunc([]string{"title", "description", "description-file", "done-when", "done-when-file", "owner", "due", "parent", "tag"}, changed) {
				return errors.New("nothing to change: pass --title, --description, --done-when, --owner, --due, --parent or --tag")
			}
			description, hasDescription, doneWhen, hasDoneWhen, err := f.values(cmd)
			if err != nil {
				return err
			}
			s, err := openTaskSession(cmd)
			if err != nil {
				return err
			}
			id, err := s.goal(args[0])
			if err != nil {
				return err
			}
			resp, err := s.work.GetWorkGoal(s.ctx, connect.NewRequest(&reliantv1.GetWorkGoalRequest{OrgId: s.org, GoalId: id}))
			if err != nil {
				return s.fail("reading the goal", goalPage(id), err)
			}
			req := &reliantv1.UpdateWorkGoalRequest{OrgId: s.org, GoalId: id, ExpectedVersion: resp.Msg.GetGoal().GetVersion()}
			if changed("version") {
				req.ExpectedVersion = version
			}
			unlessNone := func(v string) string {
				if v == noneValue {
					return ""
				}
				return v
			}
			if changed("title") {
				req.Title = &f.title
			}
			if hasDescription {
				req.Description = &description
			}
			if hasDoneWhen {
				req.DoneWhen = &doneWhen
			}
			if changed("owner") {
				owner, err := s.person(unlessNone(f.owner))
				if err != nil {
					return err
				}
				req.OwnerUserId = &owner
			}
			if changed("due") {
				due := unlessNone(f.due)
				req.DueOn = &due
			}
			if changed("parent") {
				parent := ""
				if f.parent != noneValue {
					if parent, err = s.goal(f.parent); err != nil {
						return err
					}
				}
				req.ParentGoalId = &parent
			}
			if changed("tag") {
				if req.TagIds, err = idList(f.tags, "tag", s.tagIDs); err != nil {
					return err
				}
			}
			updated, err := s.work.UpdateWorkGoal(s.ctx, connect.NewRequest(req))
			if err != nil {
				return s.failChange("editing the goal", "the goal", "reliant task goal show "+id, goalPage(id), err)
			}
			goal := updated.Msg.GetGoal()
			return s.goalResult(cmd.OutOrStdout(), f.json, goal, fmt.Sprintf("Updated the goal %s (now version %d)", oneLine(id), goal.GetVersion()))
		},
	}
	f.bind(cmd, true)
	cmd.Flags().Int32Var(&version, "version", 0, taskVersionHelp)
	return cmd
}
