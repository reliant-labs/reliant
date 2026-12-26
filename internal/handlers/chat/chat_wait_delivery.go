// Copyright (c) 2025 Reliant Labs
package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/workflow/threadwake"

	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// A wait (wait_for) parks a chat until a condition holds; the chat's run has
// usually ended long before it does. Its result comes back into the SAME chat
// the way an async answer does (internal/handlers/question/async_answer.go):
// a mailbox row on the thread that waited, then whatever makes a turn read it
// — the live run's doorbell, a resume of its interrupted run, or a run started
// at its last position. Never a user message: the result is the server's,
// so it is neither the person's words nor a person's turn, and the run it
// resumes keeps the identity of the run that registered the wait
// (waitResumeIdentity).
//
// Exactly once, layer by layer: the scanner's resolve is a compare-and-set
// (open → resolved), the mailbox row is named by the wait (waitResultMessageID),
// the run-control lock and the liveness reads let one deliverer start a run
// (a second finds it live and rings a doorbell that carries no body), the
// drain's claim is atomic, and resolved → delivered is a compare-and-set.

// waitResultNamespace names the mailbox rows of wait results.
var waitResultNamespace = uuid.MustParse("2b0f8e57-61c4-4f0e-9d0a-7c3e5a91d4b6")

// waitResultMessageID is the id of a wait's result in its chat's mailbox:
// one per wait, so a retried delivery names the row the first one queued.
func waitResultMessageID(waitID string) string {
	return uuid.NewSHA1(waitResultNamespace, []byte(waitID)).String()
}

// WaitDelivery is what DeliverWaitResult did with a wait's result.
type WaitDelivery int

const (
	// WaitNothingOwed: the wait is not resolved (still open, already
	// delivered, cancelled, or gone), so nothing was done.
	WaitNothingOwed WaitDelivery = iota
	// WaitCancelledArchived: the chat was archived; its waits were cancelled.
	WaitCancelledArchived
	// WaitAlreadyRead: an earlier delivery's row was already drained.
	WaitAlreadyRead
	// WaitQueued: the result is in the thread's mailbox and nothing was woken:
	// the thread is parked on a blocking question, or the user paused the run.
	// Its next turn reads it.
	WaitQueued
	// WaitWokeRun: the run is live; its doorbell was rung.
	WaitWokeRun
	// WaitResumedRun: the interrupted run was resumed where it stopped.
	WaitResumedRun
	// WaitStartedRun: the closed run was followed by a new one.
	WaitStartedRun
)

// errNoWaits is DeliverWaitResult on a service built without a waits store.
var errNoWaits = errors.New("chat: this service has no waits store")

// DeliverWaitResult brings a resolved wait's result into the chat that
// waited, and records it delivered. It is the scanner's delivery step, and it
// is idempotent: a call for a wait already delivered, or racing another
// deliverer, does nothing more than the first.
//
// It is ContinueQueued's shape: under the chat's run-control lock it queues the
// result (once) on the waiting thread, then routes on the chat's root run:
//
//   - parked on a blocking question, or paused by the user: queued only. The
//     question's answer, or the user's resume, gives the thread the turn that
//     reads it. A wait's result never answers a question.
//   - live: the thread's doorbell. A run that turns out to have closed falls
//     through to the next case.
//   - closed: the interrupted run is resumed in place when its history still
//     replays, otherwise a run is started — at the closed run's last
//     checkpoint when it stopped mid-run, at graph entry when it completed or
//     was stopped — as the run that registered the wait (restartForWait).
//
// An archived chat is owed nothing: its waits are cancelled. An error leaves
// the wait resolved, for the scanner to retry.
func (s *Service) DeliverWaitResult(ctx context.Context, waitID string) (WaitDelivery, error) {
	if s.deps.Waits == nil {
		return WaitNothingOwed, errNoWaits
	}
	wait, err := s.resolvedWait(ctx, waitID)
	if err != nil || wait == nil {
		return WaitNothingOwed, err
	}

	release := s.runs.LockRunControl(ctx, wait.ChatID)
	defer release()
	// Again under the lock: a deliverer that held it may have finished.
	wait, err = s.resolvedWait(ctx, waitID)
	if err != nil || wait == nil {
		return WaitNothingOwed, err
	}

	chat, err := s.chatViews().GetChat(ctx, wait.ChatID)
	if err != nil {
		return WaitNothingOwed, fmt.Errorf("load chat %s: %w", wait.ChatID, err)
	}
	if chat == nil {
		// Deleted: its waits went with it.
		return WaitNothingOwed, nil
	}
	if chat.State == db.ChatStateArchived {
		if _, err := s.deps.Waits.CancelChatWaits(ctx, chat.ID, core.WaitCancelledByChatArchived, "the chat was archived before the wait's result was delivered"); err != nil {
			return WaitNothingOwed, fmt.Errorf("cancel the archived chat's waits: %w", err)
		}
		logging.InfoContext(ctx, "[DeliverWaitResult] The chat is archived; cancelled its waits instead of delivering",
			"chatID", chat.ID, "waitID", wait.ID)
		return WaitCancelledArchived, nil
	}
	if chat.MainThreadID() == "" {
		return WaitNothingOwed, fmt.Errorf("chat %s has no run to deliver wait %s into", chat.ID, wait.ID)
	}
	thread := wait.ThreadID
	if thread == "" {
		thread = chat.MainThreadID()
	}

	messageID := waitResultMessageID(wait.ID)
	queued, err := s.queueWaitResult(ctx, chat, wait, thread, messageID)
	if err != nil {
		return WaitNothingOwed, err
	}
	delivery := WaitAlreadyRead
	if queued {
		if delivery, err = s.routeWaitResult(ctx, chat, wait, thread); err != nil {
			return WaitNothingOwed, err
		}
		// The orphaned-mailbox sweep marks rows under the lock held here, so
		// this row can be undelivered only when LockRunControl went on without
		// it. Then no turn reads it: the wait stays resolved, and the retry
		// queues the result again.
		row, err := s.deps.AgentMessages.GetAgentMessage(ctx, messageID)
		if err != nil {
			return WaitNothingOwed, fmt.Errorf("read wait %s's routed result: %w", wait.ID, err)
		}
		if row != nil && row.Status == core.AgentMessageStatusUndelivered {
			return WaitNothingOwed, fmt.Errorf("wait %s's result was marked undelivered while it was being routed", wait.ID)
		}
	}

	if _, err := s.deps.Waits.MarkWaitDelivered(ctx, wait.ID, messageID); err != nil {
		// The result is queued and its turn under way; a retry finds the row
		// and only records this.
		return delivery, fmt.Errorf("record wait %s delivered: %w", wait.ID, err)
	}
	logging.InfoContext(ctx, "[DeliverWaitResult] Delivered a wait's result into its chat",
		"chatID", chat.ID, "waitID", wait.ID, "threadID", thread, "outcome", string(wait.Outcome), "delivery", int(delivery))
	return delivery, nil
}

// resolvedWait reads a wait that is resolved and not yet delivered, or nil.
func (s *Service) resolvedWait(ctx context.Context, waitID string) (*core.Wait, error) {
	if s.deps.Waits == nil {
		return nil, errNoWaits
	}
	wait, err := s.deps.Waits.GetWait(ctx, waitID)
	if err != nil {
		return nil, fmt.Errorf("load wait %s: %w", waitID, err)
	}
	if wait == nil || wait.State != core.WaitResolved {
		return nil, nil
	}
	return wait, nil
}

// queueWaitResult puts the wait's result in the thread's mailbox, once, and
// reports whether it is still there to be read: false when an earlier
// delivery's row has already been drained. A row marked undelivered was read
// by no turn (its thread had ended), so it is queued again. Called under the
// run-control lock.
func (s *Service) queueWaitResult(ctx context.Context, chat *db.Chat, wait *core.Wait, thread, messageID string) (bool, error) {
	toolCallID := wait.ToolCallID
	requeued, err := s.deps.AgentMessages.DeleteUndeliveredAgentMessage(ctx, messageID, chat.ID)
	if err != nil {
		return false, fmt.Errorf("take back wait %s's undelivered result: %w", wait.ID, err)
	}
	if requeued {
		logging.InfoContext(ctx, "[DeliverWaitResult] The wait's result was marked undelivered before a turn read it; queueing it again",
			"chatID", chat.ID, "waitID", wait.ID, "messageID", messageID)
	}
	inserted, err := s.deps.Mailbox.EnqueueAgentMessageOnce(ctx, &db.AgentMessage{
		ID: messageID,
		// The server writes it on the waiting thread's behalf; Kind is what
		// tells the drain and the transcript it is neither the user nor a peer.
		FromThreadID: thread,
		ChatID:       chat.ID,
		ToThreadID:   thread,
		Kind:         core.AgentMessageKindWaitResult,
		Subject:      waitResultSubject(wait),
		Body:         waitResultBody(wait, time.Now()),
		// The wait_for call that registered it: how the drain and a restart
		// find the wait again (GetWaitByToolCall).
		ToolCallID: &toolCallID,
		Status:     core.AgentMessageStatusQueued,
		CreatedAt:  time.Now(),
	})
	if err != nil {
		return false, fmt.Errorf("queue wait %s's result: %w", wait.ID, err)
	}
	if inserted {
		return true, nil
	}
	prior, err := s.deps.AgentMessages.GetAgentMessage(ctx, messageID)
	if err != nil {
		return false, fmt.Errorf("read wait %s's queued result: %w", wait.ID, err)
	}
	// Anything but delivered is still owed. One marked undelivered since the
	// delete above is caught after the routing (DeliverWaitResult).
	return prior == nil || prior.Status != core.AgentMessageStatusDelivered, nil
}

// routeWaitResult gives the thread holding a queued wait result the turn
// that reads it (DeliverWaitResult). Called under the run-control lock.
func (s *Service) routeWaitResult(ctx context.Context, chat *db.Chat, wait *core.Wait, thread string) (WaitDelivery, error) {
	// The result answers no question: a thread parked on a blocking one keeps
	// waiting on it (the async-answer rule).
	ctx = threadwake.WithoutQuestionYield(ctx)
	// A run woken in its end-of-run window continues as the run it was, as
	// one started for the result does (restartForWait).
	if s.waitResumeIdentity(ctx, wait).ActingIdentity != "" {
		ctx = threadwake.WithRunIdentity(ctx)
	}
	byThread, err := s.deps.Questions.PendingQuestionsByThread(ctx, chat.ID)
	if err != nil {
		return WaitNothingOwed, fmt.Errorf("check chat %s's open questions: %w", chat.ID, err)
	}
	if byThread[thread] != nil {
		return WaitQueued, nil
	}

	workflowID := chat.MainThreadID()
	root, err := s.deps.Workflows.LoadWorkflow(ctx, workflowID)
	if err != nil || root == nil {
		return WaitNothingOwed, fmt.Errorf("load root run %s: %w", workflowID, err)
	}

	atCheckpoint := root.Status.Resumable()
	switch {
	case root.Status == db.Paused():
		// The user paused it; their resume drains the row, and the UI shows
		// it pending meanwhile.
		return WaitQueued, nil
	case root.Status.Live():
		if !s.wakeLiveRun(ctx, chat, thread, threadwake.ReasonMailbox) {
			return WaitWokeRun, nil
		}
		// The row says running but Temporal has closed it: a run that died
		// mid-turn, whose position is its checkpoint.
		atCheckpoint = true
	case root.Status.StopReason == core.StopReasonCompleted:
		// A completed run still open in Temporal is inside its end-of-run
		// check, which takes a wake and continues for it (late_wake.go).
		state, err := s.runs.State(ctx, workflowID)
		if err != nil {
			return WaitNothingOwed, fmt.Errorf("check whether run %s is still open: %w", workflowID, err)
		}
		if state.Exists && state.IsRunning {
			if !s.wakeLiveRun(ctx, chat, thread, threadwake.ReasonMailbox) {
				return WaitWokeRun, nil
			}
		}
	}

	if atCheckpoint {
		inspection, err := s.runs.Inspect(ctx, chat.ID)
		if err != nil {
			return WaitNothingOwed, err
		}
		if inspection.Stuck {
			// Failed in the database, running in Temporal: starting a run would
			// terminate a live one. The reconciler converges it; the retry delivers.
			return WaitNothingOwed, fmt.Errorf("run %s is still running in Temporal", workflowID)
		}
		if inspection.Recoverable {
			// The run itself, where it stopped, with its own inputs — the
			// identity it had included.
			outcome, err := s.runs.ResumeInterrupted(ctx, chat.ID, nil)
			if err != nil {
				return WaitNothingOwed, err
			}
			if outcome.Kind == runs.OutcomeResumed {
				return WaitResumedRun, nil
			}
			if outcome.HistoryLimitExceeded {
				s.notifyHistoryLimitRestart(ctx, chat.ID, workflowID, root.Thread)
			}
		}
	}

	runID, err := s.restartForWait(ctx, chat, root, wait, atCheckpoint)
	if err != nil {
		return WaitNothingOwed, err
	}
	logging.InfoContext(ctx, "[DeliverWaitResult] Started a run to read a wait's result",
		"chatID", chat.ID, "waitID", wait.ID, "workflowID", workflowID, "runID", runID, "atCheckpoint", atCheckpoint)
	return WaitStartedRun, nil
}

// restartForWait starts the run that reads a wait's result in a chat whose
// root run has closed: restartAtCheckpoint (or the graph-entry run after a
// completed one), as the run that registered the wait (waitResumeIdentity)
// rather than as a person's reply.
func (s *Service) restartForWait(ctx context.Context, chat *db.Chat, root *db.Workflow, wait *core.Wait, atCheckpoint bool) (string, error) {
	return s.startAfterClosedRun(ctx, chat, root, s.waitResumeIdentity(ctx, wait), atCheckpoint)
}

// waitResumeKeepsRunIdentity is the one switch for what a wait's resumed run
// acts as.
//
// true (the design's recommendation, docs: wait_for §5.3): the run that
// registered the wait is continued as it was — its acting identity (the
// GitHub App's bot), its automation and its unattended flag, read from the
// wait row, which the server wrote from that run's own context and never from
// model or client input. A resume can only restore what that run held.
//
// false: every resumed run acts as the chat's owner, as a person's reply does.
//
// PENDING the owner's decision (wait_for owner question Q1): flipping this
// constant is the whole change.
const waitResumeKeepsRunIdentity = true

// runIdentity is who a run started for a chat acts as: the zero value is the
// owner, attended — every run a person's message starts.
type runIdentity struct {
	ActingIdentity string
	Automation     string
	Unattended     bool
}

// apply makes inputs a run of this identity. It always removes the launch
// marker and the identity the chat's stored inputs may carry (only a launch
// sets them), then restores what this identity holds.
func (id runIdentity) apply(inputs map[string]interface{}) {
	delete(inputs, v2.InputKeyLaunchRun)
	v2.DropActingIdentity(inputs)
	if id.Unattended {
		inputs[v2.InputKeyUnattended] = true
	}
	if id.ActingIdentity != "" {
		inputs[v2.InputKeyActingIdentity] = id.ActingIdentity
		if id.Automation != "" {
			inputs[v2.InputKeyAutomation] = id.Automation
		}
	}
}

// waitResumeIdentity is who the run that reads a wait's result acts as: the
// run that registered it (waitIdentity), unless waitResumeKeepsRunIdentity is
// off or a person has taken a turn in the chat since — a person present acts
// as themselves, and their turn already left the identity behind. A person
// turn that cannot be read resumes as the owner.
func (s *Service) waitResumeIdentity(ctx context.Context, wait *core.Wait) runIdentity {
	carried := waitIdentity(wait)
	if !waitResumeKeepsRunIdentity || carried == (runIdentity{}) {
		return runIdentity{}
	}
	if s.deps.PersonTurns == nil {
		return runIdentity{}
	}
	at, err := s.deps.PersonTurns.ChatPersonTurnAt(ctx, wait.ChatID)
	if err != nil {
		logging.WarnContext(ctx, "[DeliverWaitResult] Could not read whether a person spoke in the chat; resuming as the owner",
			"chatID", wait.ChatID, "waitID", wait.ID, "error", err)
		return runIdentity{}
	}
	if at != nil && !at.Before(wait.CreatedAt) {
		return runIdentity{}
	}
	return carried
}

// waitIdentity is the identity a wait recorded from the run that registered
// it, held to the launcher's rules (launch.Launcher): the bot is only ever an
// unattended run's, and only a value the launcher writes.
func waitIdentity(wait *core.Wait) runIdentity {
	id := runIdentity{Unattended: wait.Unattended}
	if wait.Unattended && core.ActingIdentity(wait.ActingIdentity) == core.ActingIdentityApp {
		id.ActingIdentity = wait.ActingIdentity
		id.Automation = wait.Automation
	}
	return id
}

// queuedWaitIdentity is who ContinueQueued's run acts as for thread: the run
// that registered the waits whose results are all the thread holds unread
// (waitResumeIdentity, which must agree across them). Anything else owed — a
// person's message, queued or last in the thread — is answered as the owner.
func (s *Service) queuedWaitIdentity(ctx context.Context, chatID, thread string) runIdentity {
	if s.deps.Waits == nil {
		return runIdentity{}
	}
	rows, err := s.deps.AgentMessages.ListQueuedAgentMessagesForThread(ctx, thread)
	if err != nil || len(rows) == 0 {
		return runIdentity{}
	}
	var carried *runIdentity
	for _, m := range rows {
		if m.Kind != core.AgentMessageKindWaitResult || m.ToolCallID == nil {
			return runIdentity{}
		}
		wait, err := s.deps.Waits.GetWaitByToolCall(ctx, chatID, *m.ToolCallID)
		if err != nil || wait == nil {
			return runIdentity{}
		}
		id := s.waitResumeIdentity(ctx, wait)
		if carried != nil && *carried != id {
			return runIdentity{}
		}
		carried = &id
	}
	if awaits, err := s.deps.Repo.ThreadAwaitsReply(ctx, thread); err != nil || awaits {
		return runIdentity{}
	}
	return *carried
}

// waitResultSubject is the one-line summary the transcript shows a wait's
// result collapsed to.
func waitResultSubject(wait *core.Wait) string {
	switch wait.Outcome {
	case core.WaitOutcomeTimedOut:
		return "Wait timed out: " + wait.Title
	case core.WaitOutcomeFailed:
		return "Wait failed: " + wait.Title
	default:
		return "Wait resolved: " + wait.Title
	}
}

// waitOutcomeDetail is the part of a resolved wait's outcome_detail its
// result shows: the conditions that held with their evidence, and a failure's
// reason. Everything in it is server-formatted (never PR titles or bodies).
type waitOutcomeDetail struct {
	Reason string `json:"reason"`
	Met    []struct {
		Index    int            `json:"index"`
		Evidence map[string]any `json:"evidence"`
	} `json:"met"`
}

// waitResultBody is the visible message a wait's result is: what happened,
// how long it took, the conditions, and the agent's own note back to itself.
func waitResultBody(wait *core.Wait, now time.Time) string {
	var detail waitOutcomeDetail
	if len(wait.OutcomeDetail) > 0 {
		_ = json.Unmarshal(wait.OutcomeDetail, &detail)
	}
	waited := core.FormatWaited(wait.WaitedFor(now))
	conditions := waitConditionSummaries(wait.Conditions)

	var b strings.Builder
	switch wait.Outcome {
	case core.WaitOutcomeTimedOut:
		fmt.Fprintf(&b, "Wait timed out after %s: %s did not happen by the deadline.", waited, wait.Title)
		if wait.LastCheckedAt != nil {
			fmt.Fprintf(&b, "\nLast checked %s ago.", core.FormatWaited(now.Sub(*wait.LastCheckedAt)))
		}
		if wait.Degraded != "" {
			fmt.Fprintf(&b, "\nChecking was impaired: %s.", wait.Degraded)
		}
	case core.WaitOutcomeFailed:
		reason := detail.Reason
		if reason == "" {
			reason = wait.LastError
		}
		if reason == "" {
			reason = "its conditions could not be checked"
		}
		fmt.Fprintf(&b, "Wait failed after %s: %s — %s.", waited, wait.Title, strings.TrimSuffix(reason, "."))
	default:
		fmt.Fprintf(&b, "Wait resolved: %s — waited %s.", wait.Title, waited)
		for _, met := range detail.Met {
			line := "Met"
			if met.Index >= 0 && met.Index < len(conditions) {
				line += ": " + conditions[met.Index]
			}
			if evidence := formatEvidence(met.Evidence); evidence != "" {
				line += " (" + evidence + ")"
			}
			b.WriteString("\n" + line)
		}
	}
	if len(conditions) > 0 {
		mode := wait.Mode
		if mode == "" {
			mode = core.WaitModeAny
		}
		fmt.Fprintf(&b, "\nCondition (%s): %s", mode, strings.Join(conditions, " · "))
	}
	if note := strings.TrimSpace(wait.ResumeNote); note != "" {
		b.WriteString("\nYour note: " + note)
	}
	if wait.Outcome == core.WaitOutcomeTimedOut || wait.Outcome == core.WaitOutcomeFailed {
		b.WriteString("\nDecide whether to wait again (wait_for) or carry on without it.")
	}
	return b.String()
}

// formatEvidence renders evidence as "key value" pairs in key order.
func formatEvidence(evidence map[string]any) string {
	keys := make([]string, 0, len(evidence))
	for k := range evidence {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s %v", k, evidence[k]))
	}
	return strings.Join(parts, ", ")
}

// waitConditionSummaries renders a wait's stored conditions (the protojson of
// each reliant.v1.WaitCondition, in a JSON array) one short phrase each. A
// condition it cannot read is left out.
func waitConditionSummaries(raw json.RawMessage) []string {
	var items []json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &items) != nil {
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		var c reliantv1.WaitCondition
		if protojson.Unmarshal(item, &c) != nil {
			continue
		}
		if s := describeWaitCondition(&c); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// describeWaitCondition is one condition as its result names it.
func describeWaitCondition(c *reliantv1.WaitCondition) string {
	lower := func(name, prefix string) string { return strings.ToLower(strings.TrimPrefix(name, prefix)) }
	switch {
	case c.GetGithubPullRequest() != nil:
		pr := c.GetGithubPullRequest()
		s := fmt.Sprintf("github.pr %s#%d %s", pr.GetRepository(), pr.GetNumber(), lower(pr.GetUntil().String(), "UNTIL_"))
		switch pr.GetUntil() {
		case reliantv1.GitHubPullRequestCondition_UNTIL_LABELED:
			s += " " + pr.GetLabel()
		case reliantv1.GitHubPullRequestCondition_UNTIL_REVIEW:
			s += " " + lower(pr.GetReviewState().String(), "REVIEW_STATE_")
		}
		return s
	case c.GetGithubPush() != nil:
		return fmt.Sprintf("github.push %s %s", c.GetGithubPush().GetRepository(), c.GetGithubPush().GetRef())
	case c.GetGithubChecks() != nil:
		ch := c.GetGithubChecks()
		return fmt.Sprintf("github.checks %s %s %s", ch.GetRepository(), commitOrPull(ch.GetSha(), ch.GetPullNumber()), lower(ch.GetConclusion().String(), "CONCLUSION_"))
	case c.GetGithubTagContains() != nil:
		tc := c.GetGithubTagContains()
		return fmt.Sprintf("github.tag_contains %s %s in %s", tc.GetRepository(), commitOrPull(tc.GetCommit(), tc.GetPullNumber()), tc.GetTag())
	case c.GetReleaseContains() != nil:
		rc := c.GetReleaseContains()
		return fmt.Sprintf("release.contains %s/%s %s", rc.GetApp(), rc.GetEnv(), commitOrPull(rc.GetCommit(), rc.GetPullNumber()))
	case c.GetTimeAt() != nil:
		return "time.at " + c.GetTimeAt().GetAt().AsTime().UTC().Format("2006-01-02 15:04Z")
	default:
		return ""
	}
}

func commitOrPull(commit string, pull int32) string {
	if commit != "" {
		return commit
	}
	return fmt.Sprintf("#%d", pull)
}
