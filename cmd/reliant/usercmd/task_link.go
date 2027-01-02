// Copyright (c) 2026 Reliant Labs
package usercmd

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// Links and waits: what a task points at and what it waits on.

var (
	pullRequestRef = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+#[0-9]+$`)
	pullRequestURL = regexp.MustCompile(`^https://github\.com/([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/pull/([0-9]+)(?:[/?#].*)?$`)
	linkTaskRef    = regexp.MustCompile(`^[tT]-?[0-9]+$`)
	webURL         = regexp.MustCompile(`^https?://`)
)

const linkKindNames = "url, pull_request, task, chat, run, release, error_issue, github_issue or linear_issue"

// linkTarget reads what a link points at: its kind, its ref and where to open
// it. kind, when given, says which it is.
func linkTarget(target, kind string) (reliantv1.WorkLinkKind, string, string, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return 0, "", "", errors.New("name what to link: a URL, owner/name#12 or T-9")
	}
	found, ref, address := guessLink(target)
	if kind != "" {
		k, ok := reliantv1.WorkLinkKind_value["WORK_LINK_KIND_"+strings.ToUpper(strings.TrimSpace(kind))]
		if !ok || k == 0 {
			return 0, "", "", fmt.Errorf("kind %q is not %s", oneLine(kind), linkKindNames)
		}
		if reliantv1.WorkLinkKind(k) != found {
			ref = target
		}
		return reliantv1.WorkLinkKind(k), ref, address, nil
	}
	if found == reliantv1.WorkLinkKind_WORK_LINK_KIND_UNSPECIFIED {
		return 0, "", "", fmt.Errorf("%q is not a URL, owner/name#12 or T-9: say what it is with --kind (%s)", oneLine(target), linkKindNames)
	}
	return found, ref, address, nil
}

// guessLink is what a target's own shape says it is.
func guessLink(target string) (kind reliantv1.WorkLinkKind, ref, address string) {
	if webURL.MatchString(target) {
		address = target
	}
	if m := pullRequestURL.FindStringSubmatch(target); m != nil {
		return reliantv1.WorkLinkKind_WORK_LINK_KIND_PULL_REQUEST, m[1] + "#" + m[2], address
	}
	switch {
	case pullRequestRef.MatchString(target):
		kind = reliantv1.WorkLinkKind_WORK_LINK_KIND_PULL_REQUEST
	case address != "":
		kind = reliantv1.WorkLinkKind_WORK_LINK_KIND_URL
	case linkTaskRef.MatchString(target):
		kind = reliantv1.WorkLinkKind_WORK_LINK_KIND_TASK
	}
	return kind, target, address
}

func newTaskLinkCmd() *cobra.Command {
	var (
		kind, title string
		jsonOutput  bool
	)
	cmd := &cobra.Command{
		Use:   "link <task> <target>",
		Short: "Link a task to a pull request, a page or another task",
		Long: `Links a task to what belongs to it: a pull request (owner/name#12 or its GitHub
URL), a web page, or another task (T-9). --kind links a chat, run, release or
issue by its id. Linking the same thing twice keeps one link, and a link gives
nobody access to what it points at.`,
		Example: `  reliant task link T-12 reliant-labs/reliant#5800
  reliant task link T-12 https://example.com/design --title "Design"
  reliant task link T-12 T-9`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			linkKind, ref, address, err := linkTarget(args[1], kind)
			if err != nil {
				return err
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
			shown := ref
			// A task link's ref is the other task's id.
			if linkKind == reliantv1.WorkLinkKind_WORK_LINK_KIND_TASK {
				if _, err := parseTaskNumber(ref); err == nil {
					other, err := s.task(ref)
					if err != nil {
						return err
					}
					ref, shown = other.GetTask().GetId(), taskName(other.GetTask().GetNumber())
				}
			}
			resp, err := s.work.AddWorkLink(s.ctx, connect.NewRequest(&reliantv1.AddWorkLinkRequest{
				OrgId: s.org, TaskId: task.GetId(), Kind: linkKind, Ref: ref, Url: address, Title: title,
			}))
			if err != nil {
				return s.fail("linking "+name, page, err)
			}
			if jsonOutput {
				b, err := protoJSON(resp.Msg.GetLink())
				if err != nil {
					return err
				}
				return writeTaskJSON(cmd.OutOrStdout(), map[string]any{"org_id": s.org, "url": s.appLink(page), "link": b})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Linked %s to %s (link %s)\n", oneLine(shown), name, oneLine(resp.Msg.GetLink().GetId()))
			return nil
		},
	}
	cmd.Flags().StringVar(&kind, "kind", "", "What the target is: "+linkKindNames)
	cmd.Flags().StringVar(&title, "title", "", "A title for the link")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print JSON")
	return cmd
}

func newTaskUnlinkCmd() *cobra.Command {
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "unlink <task> <link>",
		Short: "Remove a link from a task",
		Long: `Removes one of a task's links, named by its link id ('reliant task show'), or by
what it points at.`,
		Example: `  reliant task unlink T-12 reliant-labs/reliant#5800`,
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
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
			links := detail.GetLinks()
			target := strings.TrimSpace(args[1])
			if target == "" {
				// A private link's ref reads as empty: never match one by it.
				return errors.New("name the link to remove, by its id or what it points at")
			}
			refs := []string{target}
			if _, ref, _, err := linkTarget(target, ""); err == nil {
				refs = append(refs, ref)
				if linkTaskRef.MatchString(ref) {
					other, err := s.task(ref)
					if err != nil {
						return err
					}
					refs = append(refs, other.GetTask().GetId())
				}
			}
			var matches []string
			for _, l := range links {
				if l.GetId() == target {
					matches = []string{l.GetId()}
					break
				}
				if slices.Contains(refs, l.GetRef()) || (l.GetUrl() != "" && slices.Contains(refs, l.GetUrl())) {
					matches = append(matches, l.GetId())
				}
			}
			switch {
			case len(matches) == 0:
				return fmt.Errorf("%s has no link %q: 'reliant task show %s' lists them. Nothing was removed", name, oneLine(target), name)
			case len(matches) > 1:
				return fmt.Errorf("%s has %d links to %q: name one by its id (%s)", name, len(matches), oneLine(target), oneLine(strings.Join(matches, ", ")))
			}
			if _, err := s.work.RemoveWorkLink(s.ctx, connect.NewRequest(&reliantv1.RemoveWorkLinkRequest{OrgId: s.org, LinkId: matches[0]})); err != nil {
				return s.fail("unlinking from "+name, page, err)
			}
			if jsonOutput {
				return writeTaskJSON(cmd.OutOrStdout(), map[string]any{"org_id": s.org, "url": s.appLink(page), "removed_link_id": matches[0]})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Removed the link from %s\n", name)
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print JSON")
	return cmd
}

// --- waits -----------------------------------------------------------------

func newTaskWaitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "wait",
		Short: "Say what a task waits on, or clear it",
		Long: `A task waits while any of its waits is open, and nobody new starts on it.
'reliant task show' lists them.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newTaskWaitAddCmd(), newTaskWaitClearCmd())
	return cmd
}

// anyMemberValue asks any member, for --person.
const anyMemberValue = "any"

func newTaskWaitAddCmd() *cobra.Command {
	var (
		onTask, person, condition, note string
		jsonOutput                      bool
	)
	cmd := &cobra.Command{
		Use:   "add <task>",
		Short: "Set a task waiting on another task, a person or a condition",
		Long: `Sets a task waiting on one thing: another task (--on), which clears itself when
that task is done or dropped; a person (--person), whose wait only a person
clears; or a condition in words (--condition).`,
		Example: `  reliant task wait add T-12 --on T-9
  reliant task wait add T-12 --person any --note "Which currency should the export use?"
  reliant task wait add T-12 --condition "v1.31.0 is released"`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			changed := cmd.Flags().Changed
			kinds := 0
			for _, flag := range []string{"on", "person", "condition"} {
				if changed(flag) {
					kinds++
				}
			}
			if kinds != 1 {
				return errors.New("say what it waits on: one of --on, --person or --condition")
			}
			if changed("condition") && changed("note") {
				return errors.New("--condition is the wait's text: leave --note out")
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
			req := &reliantv1.AddWorkWaitRequest{OrgId: s.org, TaskId: task.GetId(), Note: note}
			switch {
			case changed("on"):
				other, err := s.task(onTask)
				if err != nil {
					return err
				}
				req.Kind, req.OnTaskId = reliantv1.WorkWaitKind_WORK_WAIT_KIND_TASK, other.GetTask().GetId()
			case changed("person"):
				req.Kind = reliantv1.WorkWaitKind_WORK_WAIT_KIND_PERSON
				if person != anyMemberValue {
					if req.OnUserId, err = s.person(person); err != nil {
						return err
					}
				}
			default:
				req.Kind, req.Note = reliantv1.WorkWaitKind_WORK_WAIT_KIND_CONDITION, condition
			}
			resp, err := s.work.AddWorkWait(s.ctx, connect.NewRequest(req))
			if err != nil {
				return s.fail("setting "+name+" waiting", page, err)
			}
			wait := resp.Msg.GetWait()
			if jsonOutput {
				b, err := protoJSON(wait)
				if err != nil {
					return err
				}
				return writeTaskJSON(cmd.OutOrStdout(), map[string]any{"org_id": s.org, "url": s.appLink(page), "wait": b})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s now waits (wait %s): %s\n", name, oneLine(wait.GetId()), s.appPage(page))
			return nil
		},
	}
	cmd.Flags().StringVar(&onTask, "on", "", "Wait on this task")
	cmd.Flags().StringVar(&person, "person", "", "Wait on a person: me, a user id, or any (any member)")
	cmd.Flags().StringVar(&condition, "condition", "", "Wait on a condition, in words")
	cmd.Flags().StringVar(&note, "note", "", "What is asked or needed")
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print JSON")
	return cmd
}

func newTaskWaitClearCmd() *cobra.Command {
	var jsonOutput bool
	cmd := &cobra.Command{
		Use:   "clear <task> [wait]",
		Short: "Clear a task's wait",
		Long: `Clears one of a task's open waits, named by its wait id ('reliant task show') or,
for a wait on a task, by that task. The wait may be left out when there is only
one. A wait on a person or on failed attempts is cleared in the app.`,
		Example: `  reliant task wait clear T-12
  reliant task wait clear T-12 T-9`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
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
			waits := task.GetOpenWaits()
			if len(waits) == 0 {
				return fmt.Errorf("%s is not waiting on anything", name)
			}
			wait := waits[0]
			listed := make([]string, len(waits))
			for i, w := range waits {
				listed[i] = fmt.Sprintf("%s (%s)", oneLine(w.GetId()), s.waitShort(w))
			}
			switch {
			case len(args) == 2:
				number, _ := parseTaskNumber(args[1])
				i := slices.IndexFunc(waits, func(w *reliantv1.WorkWait) bool {
					return w.GetId() == strings.TrimSpace(args[1]) || (number > 0 && w.GetOnTask().GetNumber() == number)
				})
				if i < 0 {
					return fmt.Errorf("%s has no open wait %q. It waits on: %s", name, oneLine(args[1]), strings.Join(listed, ", "))
				}
				wait = waits[i]
			case len(waits) > 1:
				return fmt.Errorf("%s has %d open waits: name one of %s", name, len(waits), strings.Join(listed, ", "))
			}
			resp, err := s.work.ClearWorkWait(s.ctx, connect.NewRequest(&reliantv1.ClearWorkWaitRequest{OrgId: s.org, WaitId: wait.GetId()}))
			if err != nil {
				return s.fail("clearing "+name+"'s wait", page, err)
			}
			if jsonOutput {
				b, err := protoJSON(resp.Msg.GetWait())
				if err != nil {
					return err
				}
				return writeTaskJSON(cmd.OutOrStdout(), map[string]any{"org_id": s.org, "url": s.appLink(page), "wait": b})
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Cleared %s's wait on %s\n", name, s.waitShort(wait))
			return nil
		},
	}
	cmd.Flags().BoolVar(&jsonOutput, "json", false, "Print JSON")
	return cmd
}
