// Copyright (c) 2026 Reliant Labs
package usercmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
)

// `reliant wait` shows and cancels waits: chats an agent parked with its
// wait_for tool until a condition holds (a pull request merged, a tag
// pushed, checks completed, a time reached). Agents create waits; there is
// no `wait create`.

// waitJSON is the --json form of every wait command: the rpc's response as
// protobuf JSON, snake_case field names, every field present. It is a
// stable shape: fields are added, never renamed or removed (v1).
var waitJSON = protojson.MarshalOptions{UseProtoNames: true, EmitDefaultValues: true}

// errAgentCannotCancelWait is what `wait cancel` says when an agent's shell
// runs it. An agent cancels its own chat's waits with its cancel_wait tool;
// a wait of another chat is that chat's, and its user's to cancel.
var errAgentCannotCancelWait = errors.New("an agent cannot cancel waits from its shell: " +
	"cancel a wait of your own chat with the cancel_wait tool (list_waits lists them); " +
	"a wait of another chat is cancelled by its user, in the app or with `reliant wait cancel` in their own terminal")

// refuseWaitCancelFromAgentShell is `wait cancel`'s PreRunE: the agent-shell
// guardrail of refuseFromAgentShell, with the wait's own message.
func refuseWaitCancelFromAgentShell(cmd *cobra.Command, args []string) error {
	if refuseFromAgentShell(cmd, args) != nil {
		return errAgentCannotCancelWait
	}
	return nil
}

// waitClient dials the WaitService as the CLI login.
var waitClient = func(cmd *cobra.Command) (reliantv1connect.WaitServiceClient, *cliconn.Connection, error) {
	conn, err := cliconn.ResolveConnection(cmd)
	if err != nil {
		return nil, nil, err
	}
	return reliantv1connect.NewWaitServiceClient(conn.HTTPClient(), conn.ServerURL), conn, nil
}

// newWaitCmd builds the `reliant wait` command tree.
func newWaitCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "wait",
		Short: "List, show and cancel the waits your chats' agents are parked on",
		Long: `List, show and cancel waits.

An agent's wait_for tool parks its chat until a condition holds (a pull request
merged, a tag pushed, checks completed, a time reached) or its deadline passes;
the chat then resumes with the result. Conditions are only ever read, as the
chat's owner. Agents create waits; these commands read and cancel them.

--json writes the rpc's response as protobuf JSON, with snake_case field names
and every field present: list writes reliant.v1.ListWaitsResponse
({"waits": [...], "next_page_token": ""}), show reliant.v1.GetWaitResponse
({"wait": {...}}), cancel reliant.v1.CancelWaitResponse ({"wait": {...}}). The
shape is stable: fields are added, never renamed or removed.`,
	}
	cmd.AddCommand(newWaitListCmd(), newWaitShowCmd(), newWaitCancelCmd())
	return cmd
}

func newWaitListCmd() *cobra.Command {
	var (
		chatID string
		all    bool
		asJSON bool
	)
	cmd := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List open waits, newest first: yours, or one chat's",
		Long: `List waits newest first. Without --chat, the waits of your own chats; with
--chat, that chat's (any chat you can read). Open waits only, unless --all also
lists resolved, delivered and cancelled ones.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, conn, err := waitClient(cmd)
			if err != nil {
				return err
			}
			req := &reliantv1.ListWaitsRequest{}
			if chatID = strings.TrimSpace(chatID); chatID != "" {
				req.ChatId = proto.String(chatID)
			}
			if !all {
				req.States = []reliantv1.WaitState{reliantv1.WaitState_WAIT_STATE_OPEN}
			}
			var list []*reliantv1.Wait
			for {
				resp, err := client.ListWaits(cmd.Context(), connect.NewRequest(req))
				if err != nil {
					return conn.Annotate(fmt.Errorf("listing waits: %w", err))
				}
				list = append(list, resp.Msg.GetWaits()...)
				if resp.Msg.GetNextPageToken() == "" {
					break
				}
				req.PageToken = resp.Msg.GetNextPageToken()
			}
			if asJSON {
				return writeWaitJSON(cmd.OutOrStdout(), &reliantv1.ListWaitsResponse{Waits: list})
			}
			return printWaits(cmd.OutOrStdout(), list)
		},
	}
	cmd.Flags().StringVar(&chatID, "chat", "", "List one chat's waits (a chat id)")
	cmd.Flags().BoolVar(&all, "all", false, "Also list waits that are no longer open")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write reliant.v1.ListWaitsResponse as protobuf JSON (snake_case fields)")
	return cmd
}

func newWaitShowCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "show <wait-id>",
		Short: "Show one wait: its conditions, deadline and outcome",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, conn, err := waitClient(cmd)
			if err != nil {
				return err
			}
			resp, err := client.GetWait(cmd.Context(), connect.NewRequest(&reliantv1.GetWaitRequest{WaitId: strings.TrimSpace(args[0])}))
			if err != nil {
				return conn.Annotate(fmt.Errorf("reading wait: %w", err))
			}
			if asJSON {
				return writeWaitJSON(cmd.OutOrStdout(), resp.Msg)
			}
			return printWait(cmd.OutOrStdout(), resp.Msg.GetWait())
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write reliant.v1.GetWaitResponse as protobuf JSON (snake_case fields)")
	return cmd
}

func newWaitCancelCmd() *cobra.Command {
	var (
		reason string
		asJSON bool
	)
	cmd := &cobra.Command{
		Use:   "cancel <wait-id>",
		Short: "Cancel an open wait; its chat does not resume for it",
		Long: `Cancel an open wait of a chat you own or can reply in. Nothing is delivered
into the chat: write to its agent yourself if it should carry on.

An agent's shell cannot run this: an agent cancels its own chat's waits with
its cancel_wait tool.`,
		Args:    cobra.ExactArgs(1),
		PreRunE: refuseWaitCancelFromAgentShell,
		RunE: func(cmd *cobra.Command, args []string) error {
			client, conn, err := waitClient(cmd)
			if err != nil {
				return err
			}
			resp, err := client.CancelWait(cmd.Context(), connect.NewRequest(&reliantv1.CancelWaitRequest{
				WaitId: strings.TrimSpace(args[0]),
				Reason: strings.TrimSpace(reason),
			}))
			if err != nil {
				return conn.Annotate(fmt.Errorf("cancelling wait: %w", err))
			}
			if asJSON {
				return writeWaitJSON(cmd.OutOrStdout(), resp.Msg)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Cancelled wait %s (%s). Chat %s does not resume for it.\n",
				resp.Msg.GetWait().GetId(), resp.Msg.GetWait().GetTitle(), resp.Msg.GetWait().GetChatId())
			return err
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "Why, kept on the wait")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write reliant.v1.CancelWaitResponse as protobuf JSON (snake_case fields)")
	return cmd
}

func writeWaitJSON(out io.Writer, m proto.Message) error {
	data, err := waitJSON.Marshal(m)
	if err != nil {
		return fmt.Errorf("encoding waits: %w", err)
	}
	// protojson deliberately varies insignificant whitespace between builds.
	// Compact it so the CLI's JSON output and its goldens stay reproducible.
	var compact bytes.Buffer
	if err := json.Compact(&compact, data); err != nil {
		return fmt.Errorf("compacting waits: %w", err)
	}
	_, err = fmt.Fprintln(out, compact.String())
	return err
}

func printWaits(out io.Writer, list []*reliantv1.Wait) error {
	if len(list) == 0 {
		_, err := fmt.Fprintln(out, "No waits.")
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATE\tTITLE\tDEADLINE\tCHAT")
	for _, w := range list {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", w.GetId(), waitStateLabel(w), w.GetTitle(), waitTime(w.GetDeadline()), w.GetChatId())
	}
	return tw.Flush()
}

func printWait(out io.Writer, w *reliantv1.Wait) error {
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	row := func(label, value string) {
		if value != "" {
			fmt.Fprintf(tw, "%s:\t%s\n", label, value)
		}
	}
	row("ID", w.GetId())
	row("Title", w.GetTitle())
	row("State", waitStateLabel(w))
	row("Chat", w.GetChatId())
	row("Mode", strings.ToLower(strings.TrimPrefix(w.GetMode().String(), "WAIT_MODE_")))
	row("Created", waitTime(w.GetCreatedAt()))
	row("Deadline", waitTime(w.GetDeadline()))
	if w.GetState() == reliantv1.WaitState_WAIT_STATE_OPEN {
		row("Next check", waitTime(w.GetNextCheckAt()))
	}
	row("Checks", fmt.Sprint(w.GetCheckCount()))
	row("Resolved", waitTime(w.GetResolvedAt()))
	row("Delivered", waitTime(w.GetDeliveredAt()))
	row("Cancelled by", w.GetCancelledBy())
	row("Reason", w.GetOutcomeReason())
	row("Degraded", w.GetDegraded())
	row("Last error", w.GetLastError())
	row("Resume note", w.GetResumeNote())
	if err := tw.Flush(); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(out, "Conditions:"); err != nil {
		return err
	}
	met := map[int32]bool{}
	for _, st := range w.GetLeafStatus() {
		met[st.GetIndex()] = st.GetMet()
	}
	for i, c := range w.GetConditions() {
		mark := "[ ]"
		if met[int32(i)] { //nolint:gosec // a wait has at most a handful of conditions
			mark = "[x]"
		}
		if _, err := fmt.Fprintf(out, "  %s %s\n", mark, describeWaitCondition(c)); err != nil {
			return err
		}
	}
	return nil
}

// waitStateLabel is a wait's state, with its outcome once decided:
// "open", "delivered (met)", "cancelled".
func waitStateLabel(w *reliantv1.Wait) string {
	state := strings.ToLower(strings.TrimPrefix(w.GetState().String(), "WAIT_STATE_"))
	if o := w.GetOutcome(); o != reliantv1.WaitOutcome_WAIT_OUTCOME_UNSPECIFIED && o != reliantv1.WaitOutcome_WAIT_OUTCOME_CANCELLED {
		state += " (" + strings.ToLower(strings.TrimPrefix(o.String(), "WAIT_OUTCOME_")) + ")"
	}
	return state
}

// waitTime is a time as the wait commands print it, in UTC; "" for unset.
func waitTime(ts *timestamppb.Timestamp) string {
	if ts == nil {
		return ""
	}
	return ts.AsTime().UTC().Format(time.RFC3339)
}

// describeWaitCondition is one condition as a line: its kind, then what it
// waits for.
func describeWaitCondition(c *reliantv1.WaitCondition) string {
	lower := func(s, prefix string) string { return strings.ToLower(strings.TrimPrefix(s, prefix)) }
	switch k := c.GetKind().(type) {
	case *reliantv1.WaitCondition_GithubPullRequest:
		pr := k.GithubPullRequest
		s := fmt.Sprintf("github.pr %s#%d %s", pr.GetRepository(), pr.GetNumber(), lower(pr.GetUntil().String(), "UNTIL_"))
		switch pr.GetUntil() {
		case reliantv1.GitHubPullRequestCondition_UNTIL_LABELED:
			s += " " + pr.GetLabel()
		case reliantv1.GitHubPullRequestCondition_UNTIL_REVIEW:
			s += " " + lower(pr.GetReviewState().String(), "REVIEW_STATE_")
		}
		return s
	case *reliantv1.WaitCondition_GithubPush:
		return fmt.Sprintf("github.push %s %s", k.GithubPush.GetRepository(), k.GithubPush.GetRef())
	case *reliantv1.WaitCondition_GithubChecks:
		ch := k.GithubChecks
		return fmt.Sprintf("github.checks %s %s %s", ch.GetRepository(), waitTarget(ch.GetSha(), ch.GetPullNumber()), lower(ch.GetConclusion().String(), "CONCLUSION_"))
	case *reliantv1.WaitCondition_GithubTagContains:
		tc := k.GithubTagContains
		return fmt.Sprintf("github.tag_contains %s %s in a tag %s", tc.GetRepository(), waitTarget(tc.GetCommit(), tc.GetPullNumber()), tc.GetTag())
	case *reliantv1.WaitCondition_ReleaseContains:
		rc := k.ReleaseContains
		return fmt.Sprintf("release.contains %s/%s %s", rc.GetApp(), rc.GetEnv(), waitTarget(rc.GetCommit(), rc.GetPullNumber()))
	case *reliantv1.WaitCondition_TimeAt:
		return "time.at " + waitTime(k.TimeAt.GetAt())
	}
	return "a condition this CLI does not know (upgrade reliant)"
}

func waitTarget(sha string, pr int32) string {
	if pr != 0 {
		return fmt.Sprintf("#%d", pr)
	}
	return sha
}
