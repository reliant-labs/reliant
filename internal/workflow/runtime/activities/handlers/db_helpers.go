// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authortag"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/messageconv"
	"go.temporal.io/sdk/temporal"
)

// ============================================================================
// SHARED HELPER FUNCTIONS
// ============================================================================

// InterruptedToolResultContent is the stub tool_result content synthesized for
// dangling tool calls (assistant tool_use with no persisted result), e.g. when
// a run was killed mid-execution and a later run resumes on the same thread.
// The wording matters: the tool may or may not have taken effect, so the model
// must verify before re-running side-effectful calls.
const InterruptedToolResultContent = "Tool execution was interrupted — outcome unknown. The previous run was interrupted before the result was recorded; verify the effects of this call before re-running it."

// interruptedStatusNoticeNote follows InterruptedToolResultContent for
// manage_status_notice: what it does is public, so the model reads the notice
// rather than repeating the call.
const interruptedStatusNoticeNote = "Run manage_status_notice action=list and tell the person what the notice shows before calling anything that changes it."

// NotRunInterruptedToolResultContent answers a call of a turn the user
// interrupted ("Interrupt & send now") before the call started: it was never
// run, so, unlike InterruptedToolResultContent, its effects are known — none.
const NotRunInterruptedToolResultContent = "Tool not run: the user interrupted the agent before this tool started, so it did nothing. Read the user's new message before deciding whether to call it again."

// CancelledByInterruptToolResultContent answers a call of an interrupted turn
// that had started but recorded no outcome: the result the API's
// InterruptThread records for a call it cancels.
const CancelledByInterruptToolResultContent = threads.CancelledToolResultContent

// LoadMessagesForLLM loads messages for LLM context, guaranteeing the result
// satisfies the tool-pairing invariant. This is the primary function for loading
// messages to send to the LLM.
//
// # HOW THE TOOL-PAIRING INVARIANT IS ENFORCED
//
// The hard requirement is that we never hand a provider an assistant turn whose
// tool_use blocks lack matching tool_result blocks — that wedges the conversation
// permanently (see tool_pairing.go). Enforcement is two mechanisms, not a stack
// of overlapping repairs:
//
//	AT REST — the schema makes the bad state unrepresentable.
//	  tool_call_results.tool_call_id is PRIMARY KEY + FOREIGN KEY into
//	  tool_calls(id), so a duplicate result or a result for a nonexistent call
//	  cannot be stored (20260801010000_add_tool_calls.sql). CleanupActivity
//	  additionally records a terminal result when a workflow ends with a call
//	  still open, so the common interrupted-run case is fixed in the database
//	  rather than re-derived on every read.
//
//	AT THE BOUNDARY — ConvertAndRepairMessages closes gaps we cannot fix at rest.
//	  Some orphans are genuinely not ours to repair; see the "legitimate orphan
//	  sources" note there. That pass repairs them in memory and then ASSERTS the
//	  result is valid, so a violation is impossible to ship silently.
//
// A previous third layer persisted synthetic "interrupted" results here, on read,
// for the last assistant message. It was removed: writing a terminal result at
// read time destroys the real outcome of calls that can still legitimately land
// (a backgrounded tool, an in-flight call on a run that is resuming), and the
// boundary repair already produces the same LLM-visible history without mutating
// the conversation. A read path should not have side effects on the record.
//
// It handles:
//   - Automatic context window discovery (uses latest context window)
//   - Fork chain traversal (inherits messages from parent threads)
//   - Compaction boundary detection (stops at CompactionSummaryMessageID, NOT Sequence > 0)
//   - Tool-pairing repair and assertion (see ConvertAndRepairMessages)
//
// Parameters:
//   - chatID: The chat to load messages from
//   - thread: The thread ID to load messages for
//   - explicitContextSeq: Optional explicit context sequence (nil = auto-detect)
//
// Returns:
//   - messages: Converted messages in chronological order, ready for LLM
//   - error: Any error that occurred
func LoadMessagesForLLM(ctx context.Context, repo LLMHistoryStore, results ToolResultRecoveryStore, chatID string, thread string, explicitContextSeq *int) ([]message.Message, error) {
	return loadMessagesForLLM(ctx, repo, results, chatID, thread, nil)
}

// loadMessagesForLLM is LoadMessagesForLLM without the replies earlier attempts
// of the calling activity saved under ownKeys (see dropOwnReplies).
func loadMessagesForLLM(ctx context.Context, repo LLMHistoryStore, results ToolResultRecoveryStore, chatID, thread string, ownKeys []string) ([]message.Message, error) {
	if thread == "" {
		return nil, fmt.Errorf("thread ID cannot be empty")
	}

	// Use threads.Service.LoadCurrentMessages for proper fork chain and compaction handling.
	// This fixes the bug where forked threads inherit sequence numbers but don't have
	// compaction summaries, causing incorrect parent traversal skipping.
	svc := threads.New(threads.Deps{Repo: repo})
	dbMessages, err := svc.LoadCurrentMessages(ctx, thread)
	if svcerr.IsPermissionDenied(err) {
		// No attempt reads it.
		return nil, temporal.NewNonRetryableApplicationError("failed to load current messages: "+err.Error(), "TerminalError", err)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load current messages: %w", err)
	}

	return convertAndRepairMessages(ctx, dbMessages, repo, results, chatID, thread, ownKeys)
}

// ConvertAndRepairMessages converts DB messages to message.Message and
// guarantees the tool-pairing invariant holds on the result.
//
// Use this function when you already have DB messages loaded.
func ConvertAndRepairMessages(ctx context.Context, dbMessages []*db.Message, repo MessageRepairStore, results ToolResultRecoveryStore) ([]message.Message, error) {
	return convertAndRepairMessages(ctx, dbMessages, repo, results, "", "", nil)
}

// convertAndRepairMessages is the prompt-assembly boundary: the last point where
// we can still see a broken history before it becomes a provider request.
//
// It repairs, then ASSERTS. The two halves have different failure policies, and
// the split is deliberate:
//
// REPAIR-AND-WARN for violations found in the loaded history. There are orphan
// sources that are legitimately not ours to fix at rest:
//
//   - Fork / branch. A branched chat inherits its parent's messages through the
//     context-window chain, and the fork ordinal can fall between an assistant
//     message and the tool message answering it. The inherited rows belong to
//     the PARENT conversation; writing repair rows into them would corrupt a
//     conversation the user did not touch, and the child cannot rewrite history
//     it only borrows.
//   - A crash between persisting the assistant message and persisting its
//     results, on a chat that is then read before CleanupActivity runs (or where
//     cleanup never ran because the process died).
//
// Failing the call here would turn a recoverable history into exactly the
// permanent deadlock this invariant exists to prevent — the user could never
// send another message in that chat. So we synthesize the missing results, log
// loudly with the ids, and let the conversation continue.
//
// ASSERT on anything still broken afterwards. Post-repair violations are not
// inherited data, they are a bug in this package. Returning an error surfaces it
// at the activity boundary (retried and reported) instead of shipping a request
// the provider will reject with a far less actionable message.
func convertAndRepairMessages(ctx context.Context, dbMessages []*db.Message, repo MessageRepairStore, results ToolResultRecoveryStore, chatID, thread string, ownKeys []string) ([]message.Message, error) {
	// A TRANSCRIPT row (a voice call's spoken turns) is for people only and
	// never reaches a model. It is dropped before anything else reads the
	// history: it is written while the thread's run may be mid-turn, so it
	// can sit between a tool call and its result, and pairing is checked on
	// what is left.
	dbMessages = dropTranscriptOnly(dbMessages)

	msgs, err := messageconv.DbMessagesToMessages(ctx, dbMessages, repo)
	if err != nil {
		return nil, fmt.Errorf("failed to convert messages: %w", err)
	}

	// Name each human turn's author once the chat has more than one
	// (internal/authortag). Here, while msgs is still one-to-one with the
	// rows that carry the author, and before repair adds or drops anything.
	// A history with no recorded author comes back untouched, byte for byte.
	//
	// The owner's rows carry their display name (author_name, with
	// author_user_id NULL) once collaboration is on; ownerNameFor picks the
	// one the owner's turns render under, from rows that can no longer
	// change (chat-collaboration.md §6.2).
	turns := authorTurns(dbMessages)
	msgs = authortag.Render(msgs, turns, ownerNameFor(dbMessages, turns))

	if violations := ValidateToolPairing(msgs); len(violations) > 0 {
		logging.WarnContext(ctx, "[ToolPairing] Loaded history violates the tool-call/tool-result invariant; repairing in memory",
			"chatID", chatID,
			"thread", thread,
			"violationCount", len(violations),
			"violations", summarizeViolations(violations),
			"messageCount", len(msgs))
	}

	// Recover REAL tool results before repair invents placeholder ones.
	//
	// A tool result lives in two places: the durable `tool_call_results` row
	// (written by ExecuteTools) and a tool_result content block on a TOOL-role
	// message (written by SaveMessage). History is assembled ONLY from content
	// blocks, so when the row commits and the message does not, the result is
	// durably recorded and completely invisible to the model.
	//
	// repairMessageHistory would then synthesize InterruptedToolResultContent —
	// telling the model the tool's outcome is unknown while the real 262-char
	// answer sits in the database. Observed exactly that on chat 128cf4f5: a
	// completed spawn_status call (tool_calls.status=3) whose result row was
	// written at 20:30:32.786 but whose TOOL message never was.
	//
	// Consulting the durable row first turns a fabricated error into the actual
	// result. Anything still missing afterwards falls through to the synthetic
	// placeholder, which remains the correct answer for a call that genuinely
	// never produced one.
	msgs = recoverPersistedToolResults(ctx, results, msgs)

	// Before repair answers its tool calls with placeholders.
	msgs = dropOwnReplies(msgs, dbMessages, ownKeys)

	msgs = repairMessageHistory(msgs)

	// Drop assistant messages that carry nothing at all.
	//
	// A blockless assistant row is durable poison: it becomes the tail of the
	// conversation, CallLLM's end-of-history guard sees an assistant message
	// last and refuses to build a request, and the retry ladder re-runs against
	// the same row forever. The chat cannot advance again without hand-editing
	// the database. Measured: 22 such rows on the live database, and the two
	// newest wedged their chats at 24 logged failures each.
	//
	// SaveMessage now refuses to create these (see internal/threads:
	// validateSaveMessageOpts), so this is the recovery half — it exists for
	// rows written BEFORE that guard, and it is what lets an already-wedged
	// chat heal on its next turn instead of staying stuck forever.
	//
	// Safe to drop rather than repair: the row has no text, no tool calls and
	// no thinking, so removing it discards nothing the model could read. It is
	// deliberately NOT deleted from the database — this load is a read path,
	// the transcript keeps whatever the user saw, and a read path that quietly
	// rewrites history is far harder to reason about than one that filters.
	if kept, dropped := dropBlocklessAssistantMessages(msgs); dropped > 0 {
		logging.WarnContext(ctx, "[LoadHistory] Dropped blockless assistant message(s) from loaded history",
			"chatID", chatID,
			"thread", thread,
			"dropped", dropped,
			"messageCountBefore", len(msgs),
			"messageCountAfter", len(kept))
		msgs = kept
	}

	// The invariant must hold from here on. A violation now means repair itself
	// is broken, which is ours to fix, not the conversation's to absorb.
	if violations := ValidateToolPairing(msgs); len(violations) > 0 {
		logging.ErrorContext(ctx, "[ToolPairing] INVARIANT VIOLATION after repair — refusing to build an LLM request",
			"chatID", chatID,
			"thread", thread,
			"violationCount", len(violations),
			"violations", summarizeViolations(violations),
			"messageCount", len(msgs))
		return nil, fmt.Errorf(
			"tool-pairing invariant violated after repair (chat=%s thread=%s): %s",
			chatID, thread, summarizeViolations(violations))
	}

	// Tool media is durable history now (persistToolMedia), so a long session
	// of screenshots would otherwise replay every one of them on every turn
	// until the provider refuses the request — and keeps refusing it, since
	// each retry rebuilds the same history. Only the newest window is sent.
	msgs = message.LimitToolResultMedia(msgs, message.MaxReplayedToolMediaParts, message.MaxReplayedToolMediaBytes)

	return msgs, nil
}

// dropOwnReplies returns msgs without the messages saved under keys, which the
// calling activity's reply will take the place of. One whose tool calls have a
// result stays: its row is not replaced either (threads.SaveMessage), so the
// reply is saved after those results and must have read them.
func dropOwnReplies(msgs []message.Message, rows []*db.Message, keys []string) []message.Message {
	own := make(map[string]bool)
	for _, row := range rows {
		if slices.ContainsFunc(keys, func(key string) bool { return threads.IsOwnMessageKey(ptr.From(row.ActivityID), key) }) {
			own[row.ID] = true
		}
	}
	if len(own) == 0 {
		return msgs
	}
	answered := make(map[string]bool)
	for i := range msgs {
		for _, result := range msgs[i].ToolResults() {
			answered[result.ToolCallID] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(msgs), func(m message.Message) bool {
		return own[m.ID] && !slices.ContainsFunc(m.ToolCalls(), func(c message.ToolCall) bool { return answered[c.ID] })
	})
}

// dropTranscriptOnly returns rows without the TRANSCRIPT ones
// (core.Message.TranscriptOnly), reusing rows' backing array only when there
// is nothing to drop.
func dropTranscriptOnly(rows []*db.Message) []*db.Message {
	for i, m := range rows {
		if !m.TranscriptOnly() {
			continue
		}
		kept := make([]*db.Message, 0, len(rows)-1)
		kept = append(kept, rows[:i]...)
		for _, rest := range rows[i+1:] {
			if !rest.TranscriptOnly() {
				kept = append(kept, rest)
			}
		}
		return kept
	}
	return rows
}

// dropBlocklessAssistantMessages removes assistant messages that carry no
// content, no tool calls and no reasoning — rows that came from a turn which
// produced literally nothing.
//
// Returns the filtered slice and how many were removed. Non-assistant messages
// are never touched: a tool message with no results or a user message with no
// text are different bugs with different repairs, and silently dropping either
// would hide them.
func dropBlocklessAssistantMessages(msgs []message.Message) ([]message.Message, int) {
	dropped := 0
	kept := make([]message.Message, 0, len(msgs))
	for i := range msgs {
		m := &msgs[i]
		if m.Role == message.Assistant && isBlocklessAssistant(m) {
			dropped++
			continue
		}
		kept = append(kept, msgs[i])
	}
	if dropped == 0 {
		// Nothing to do — return the original slice so the common path does
		// not pay for a copy.
		return msgs, 0
	}
	return kept, dropped
}

// isBlocklessAssistant reports whether an assistant message would render as
// zero content blocks. Mirrors the inputs threads.createAssistantContentBlocks
// uses, so the two cannot disagree about what "empty" means.
//
// The reasoning checks below deliberately do NOT go through
// ReasoningContent.String(). That method returns only the Thinking text, so a
// turn the provider signed but left textless reads as empty through it — while
// threads.validateSaveMessageOpts, which gates the WRITE, admits the same row
// because ThinkingContent.HasContent() counts a signature or a sealed redacted
// payload as content. A row the write guard allows and the read guard discards
// is dropped from history on every single load, forever, and it is the
// signature that makes a thinking turn replayable: without it the provider's
// cached prefix breaks and the model re-derives work it already did.
//
// Observed on chat 2308c394: one 226KB signature-only row, re-dropped on every
// turn (messageCountBefore 57 → 59 → 61), with cacheReadPct pinned at 16%.
//
// Keep this predicate in lockstep with ThinkingContent.HasContent(). If it ever
// becomes STRICTER than that one, rows start vanishing again with only a WARN.
func isBlocklessAssistant(m *message.Message) bool {
	if strings.TrimSpace(m.Content().String()) != "" {
		return false
	}
	if len(m.ToolCalls()) > 0 {
		return false
	}
	// Signature is opaque provider bytes, not prose: it is never trimmed, and
	// its mere presence means the provider did real work worth replaying.
	reasoning := m.ReasoningContent()
	if strings.TrimSpace(reasoning.Thinking) != "" || reasoning.Signature != "" {
		return false
	}
	// Redacted reasoning has no readable text by construction — String() is
	// hardcoded empty so ciphertext can never reach a display surface — so it
	// has to be detected structurally rather than by content.
	if len(m.RedactedReasoningContent()) > 0 {
		return false
	}
	return true
}

// recoverPersistedToolResults fills in tool results that exist in the durable
// tool_call_results table but never made it into the message history as a
// tool_result content block.
//
// Returns history with a synthetic TOOL message appended for each recovered
// result, placed immediately after the assistant message that made the call so
// the tool-pairing invariant holds. Messages are otherwise untouched.
//
// This runs BEFORE repairMessageHistory so that recovered results win over the
// "unknown outcome" placeholder that repair would otherwise synthesize. A call
// with no durable row is left alone — repair's placeholder is the right answer
// for a tool that genuinely never reported. So is a result whose call record
// does not point at this assistant message: that result is another call's.
func recoverPersistedToolResults(ctx context.Context, repo ToolResultRecoveryStore, msgs []message.Message) []message.Message {
	if len(msgs) == 0 || repo == nil {
		return msgs
	}

	// Which tool calls already have a result in history?
	answered := make(map[string]bool)
	for i := range msgs {
		if msgs[i].Role != message.Tool {
			continue
		}
		for _, tr := range msgs[i].ToolResults() {
			answered[tr.ToolCallID] = true
		}
	}

	out := make([]message.Message, 0, len(msgs))
	recovered := 0
	for i := range msgs {
		out = append(out, msgs[i])
		if msgs[i].Role != message.Assistant {
			continue
		}

		var parts []message.ContentPart
		assistantMessageID := msgs[i].ID
		for _, tc := range msgs[i].ToolCalls() {
			if answered[tc.ID] {
				continue
			}
			// The result recorded for the call THIS message carries, not
			// merely one recorded under its id: the id is the provider's and
			// can name another chat's call, whose output the model must
			// never be handed as this call's.
			row, err := repo.FindToolCallResultForMessage(ctx, tc.ID, assistantMessageID)
			if err != nil || row == nil || row.Content == "" {
				// No durable result — leave it for repairMessageHistory, which
				// synthesizes the "outcome unknown" placeholder.
				continue
			}
			parts = append(parts, message.ToolResult{
				ToolCallID: tc.ID,
				Name:       tc.Name,
				Content:    row.Content,
				IsError:    row.IsError,
			})
			answered[tc.ID] = true
			recovered++
		}

		if len(parts) > 0 {
			out = append(out, message.Message{
				ID:    fmt.Sprintf("recovered-tool-result-%s", msgs[i].ID), //nolint:gosec // G602: i ranges over msgs
				Role:  message.Tool,
				Parts: parts,
			})
		}
	}

	if recovered == 0 {
		return msgs
	}
	logging.WarnContext(ctx, "[LoadHistory] Recovered tool result(s) from tool_call_results that were missing from message history",
		"recovered", recovered,
		"messageCountBefore", len(msgs),
		"messageCountAfter", len(out))
	return out
}

// authorTurns describes each loaded row's authorship for authortag.Render, in
// order. A human turn is a user-role row no agent sent (no sender) that the
// transcript shows; a HIDDEN row is LLM-only text (a mailbox envelope, an
// agent's result, an async answer shown on its question card), never a turn a
// person typed into the chat.
func authorTurns(rows []*db.Message) []authortag.Turn {
	turns := make([]authortag.Turn, len(rows))
	for i, m := range rows {
		hidden := m.DisplayStyle != nil && *m.DisplayStyle == reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN
		turns[i].Human = m.Role == reliantv1.MessageRole_MESSAGE_ROLE_USER &&
			m.SenderKind == nil && m.SenderThreadID == nil && !hidden
		if m.AuthorUserID != nil {
			turns[i].AuthorUserID = *m.AuthorUserID
		}
		if m.AuthorName != nil {
			turns[i].AuthorName = *m.AuthorName
		}
	}
	return turns
}

// ownerNameFor is the name the owner's turns render under: the stored name
// of the latest owner turn at or before the first collaborator's turn (the
// threshold), else "" (authortag.FallbackOwnerName). Only rows up to the
// threshold are read, and history only grows after it, so the name a turn was
// sent with never changes when the owner later renames or names themselves
// for the first time (prompt cache).
func ownerNameFor(rows []*db.Message, turns []authortag.Turn) string {
	name := ""
	for i, t := range turns {
		if t.AuthorUserID != "" {
			break
		}
		if t.Human && rows[i].AuthorName != nil && strings.TrimSpace(*rows[i].AuthorName) != "" {
			name = *rows[i].AuthorName
		}
	}
	return name
}
