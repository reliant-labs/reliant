// Copyright (c) 2025 Reliant Labs

// Package runevents writes the run-event outbox that workflow-event triggers
// fire from: one core.RunEvent per run transition another run may react to.
//
// Every write happens INSIDE the transaction of the state change it reports —
// the root workflow's terminal status, or the approval or question that
// blocked the run. That is the whole durability argument: the event commits
// exactly when the transition does, so a worker that dies after the commit
// still leaves the event for the relay, and one that dies before it leaves
// neither (and the activity's retry writes both). The (dedupe_key) constraint
// makes that retry a no-op instead of a second event.
//
// It is a leaf package (db + core only) because its callers sit on both sides
// of the runtime: the WorkflowStatus/ApprovalCreate/QuestionCreate activities
// and the reconciler, which repairs a run Temporal killed outright.
package runevents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/ptr"
)

// TriggerKind is the stored trigger kind that fires on run events, and
// TriggerEventKind the trigger_events kind its firings record (dedupe key
// "<trigger id>:<run event id>"). They are the core kinds, named here for the
// readers of this package.
const (
	TriggerKind      = core.TriggerKindWorkflowEvent
	TriggerEventKind = core.TriggerEventKindWorkflowEvent
)

// EndUserRunKey is the payload key that marks a run for an Engine end user,
// or started from such a run; EndUserRunOfKey names that end user when there
// is exactly one; EndUserFieldsKey names the fields of its payload that may
// then carry that user's words.
const (
	EndUserRunKey    = core.PayloadEndUserRun
	EndUserRunOfKey  = core.PayloadEndUserRunOf
	EndUserFieldsKey = "end_user_fields"
)

// endUserFields are the payload's free-text fields about the run.
var endUserFields = []string{"summary", "prompt", "error", "chat_title"}

// EndUserMark says whether a run is for an end user, or started from such a
// run, and which end user when there is exactly one.
type EndUserMark struct {
	Marked    bool
	EndUserID string
}

// MarkOfEndUser is the mark of a run for endUserID; "" marks nothing.
func MarkOfEndUser(endUserID string) EndUserMark {
	return EndUserMark{Marked: endUserID != "", EndUserID: endUserID}
}

// With is the mark of a run that both m and other are behind. It names an end
// user only when every marked one names the same.
func (m EndUserMark) With(other EndUserMark) EndUserMark {
	switch {
	case !m.Marked:
		return other
	case !other.Marked, m.EndUserID == other.EndUserID:
		return m
	}
	return EndUserMark{Marked: true}
}

// MarkEndUserRun sets payload's end-user keys for a run marked, or not, with
// no end user named.
func MarkEndUserRun(payload map[string]any, endUser bool) {
	WriteEndUserMark(payload, EndUserMark{Marked: endUser})
}

// WriteEndUserMark sets payload's end-user keys, removing any it already had.
func WriteEndUserMark(payload map[string]any, mark EndUserMark) {
	fields := []any{}
	if mark.Marked {
		for _, field := range endUserFields {
			fields = append(fields, field)
		}
	}
	payload[EndUserRunKey] = mark.Marked
	payload[EndUserFieldsKey] = fields
	delete(payload, EndUserRunOfKey)
	if mark.Marked && mark.EndUserID != "" {
		payload[EndUserRunOfKey] = mark.EndUserID
	}
}

// DropEndUserMark removes the end-user keys from payload.
func DropEndUserMark(payload map[string]any) {
	delete(payload, EndUserRunKey)
	delete(payload, EndUserRunOfKey)
	delete(payload, EndUserFieldsKey)
}

// ReadEndUserMark is the mark payload carries. An end user named without the
// mark is not read.
func ReadEndUserMark(payload map[string]any) EndUserMark {
	if !IsEndUserRun(payload) {
		return EndUserMark{}
	}
	endUserID, _ := payload[EndUserRunOfKey].(string)
	return EndUserMark{Marked: true, EndUserID: endUserID}
}

// IsEndUserRun reports whether payload is marked (MarkEndUserRun).
func IsEndUserRun(payload map[string]any) bool {
	marked, _ := payload[EndUserRunKey].(bool)
	return marked
}

// EndUserRunsHaveNoMachine tells the author of a trigger with end_user_runs
// why it cannot name a machine, and what to choose instead.
const EndUserRunsHaveNoMachine = "Runs for your end users have no machine, so choose no_machine " +
	"(the GitHub steps can read your repository) or remove end_user_runs."

// LaunchEvents reads the event that launched a chat.
type LaunchEvents interface {
	GetTriggerEventByChat(ctx context.Context, kind core.TriggerEventKind, chatID string) (*core.TriggerEvent, error)
}

// markedKinds are the launch event kinds that carry the mark.
var markedKinds = []core.TriggerEventKind{core.TriggerEventKindWorkflowEvent, core.TriggerEventKindAgentStartRun}

// CarriesEndUserMark reports whether a launch event of kind may carry the
// mark. The server builds these events' payloads and writes it on them alone,
// so it is read from no other kind.
func CarriesEndUserMark(kind core.TriggerEventKind) bool {
	return slices.Contains(markedKinds, kind)
}

// LaunchEndUserMark is the mark on the event that launched chatID.
func LaunchEndUserMark(ctx context.Context, events LaunchEvents, chatID string) (EndUserMark, error) {
	for _, kind := range markedKinds {
		event, err := events.GetTriggerEventByChat(ctx, kind, chatID)
		if errors.Is(err, core.ErrTriggerEventNotFound) {
			continue
		}
		if err != nil {
			return EndUserMark{}, err
		}
		return ReadEndUserMark(event.Payload), nil
	}
	return EndUserMark{}, nil
}

// ChatReader reads a chat; core.ErrChatNotFound for one that is gone.
type ChatReader interface {
	GetChat(ctx context.Context, id string) (*core.Chat, error)
}

// RunEndUserMark is LaunchEndUserMark asked while chatID's run may still be
// going. A chat's delete takes the link to its launch event with it, so no
// event means no mark only while the chat is there: the event is read first,
// then the chat, and a chat that is gone, or that nothing can read, counts as
// marked. settled reports an answer that will not change, which that one does
// not claim.
func RunEndUserMark(ctx context.Context, events LaunchEvents, chats ChatReader, chatID string) (mark EndUserMark, settled bool, err error) {
	for _, kind := range markedKinds {
		event, err := events.GetTriggerEventByChat(ctx, kind, chatID)
		if errors.Is(err, core.ErrTriggerEventNotFound) {
			continue
		}
		if err != nil {
			return EndUserMark{}, false, err
		}
		return ReadEndUserMark(event.Payload), true, nil
	}
	if chats == nil {
		return EndUserMark{Marked: true}, false, nil
	}
	switch _, err := chats.GetChat(ctx, chatID); {
	case errors.Is(err, core.ErrChatNotFound):
		return EndUserMark{Marked: true}, false, nil
	case err != nil:
		return EndUserMark{}, false, err
	}
	return EndUserMark{}, true, nil
}

// StartedFromEndUserRun reports whether the event that launched chatID marks
// its run as started from an end user's run.
func StartedFromEndUserRun(ctx context.Context, events LaunchEvents, chatID string) (bool, error) {
	mark, err := LaunchEndUserMark(ctx, events, chatID)
	return mark.Marked, err
}

// DropEndUserWords empties the payload's free-text fields.
func DropEndUserWords(payload map[string]any) {
	for _, field := range endUserFields {
		if _, ok := payload[field]; ok {
			payload[field] = ""
		}
	}
}

// endUserErrorText stands for the text of an error about an end user's run.
const endUserErrorText = "its text is left out, because it can quote what an end user wrote"

// ErrorFor is err as a firing of payload may keep it: in its record, a log, a
// span or the error it returns. An evaluation, validation or launch error can
// quote the values it was given, so for a marked payload the result says only
// kind (what failed) and that the text is left out. It is still err to
// errors.Is; it neither unwraps to it nor answers errors.As.
func ErrorFor(payload map[string]any, kind string, err error) error {
	if err == nil || !IsEndUserRun(payload) {
		return err
	}
	var fixed *fixedTextError
	if errors.As(err, &fixed) {
		return fixed
	}
	return &endUserError{text: kind + ": " + endUserErrorText, cause: err}
}

// FixedText marks err's text as quoting nothing the failing step was given, so
// ErrorFor keeps it for a marked payload too.
func FixedText(err error) error { return &fixedTextError{err} }

type fixedTextError struct{ error }

func (e *fixedTextError) Unwrap() error { return e.error }

type endUserError struct {
	text  string
	cause error
}

func (e *endUserError) Error() string        { return e.text }
func (e *endUserError) Is(target error) bool { return errors.Is(e.cause, target) }

// ErrorClass is the cause's, so who has to act on it does not change.
func (e *endUserError) ErrorClass() svcerr.Class { return svcerr.Classify(e.cause) }

// MaxTextBytes bounds every free-text payload field (summary, error, blocked
// prompt). Payloads are templated into prompts and evaluated by CEL filters;
// an unbounded transcript in either place is a cost and an injection surface.
const MaxTextBytes = 4096

// Terminal describes a root run reaching a terminal state.
type Terminal struct {
	ChatID       string
	WorkflowID   string // the root workflow id (== chat id)
	WorkflowName string
	// RunID is the Temporal run id of the execution that ended. A chat's root
	// workflow is restarted under the same workflow id for every follow-up
	// turn, so the run id is what makes "turn 1 finished" and "turn 2
	// finished" two events rather than one.
	RunID   string
	Outcome core.RunEventOutcome // finished | failed
	// Summary is the run's final assistant text; Error the failure message.
	// Both are truncated to MaxTextBytes.
	Summary string
	Error   string
}

// Blocked describes a run that started waiting on a human.
type Blocked struct {
	ChatID       string
	WorkflowID   string
	WorkflowName string
	// BlockerID is the approval or question id; it is the dedupe key, since
	// each pending item is one transition into "blocked" at most.
	BlockerID   string
	BlockerKind string // "approval" | "question"
	Prompt      string // the approval title or question text
}

// EmitTerminal records a root run's terminal transition. It is a no-op —
// and a single indexed EXISTS — for an owner with no enabled workflow-event
// trigger. Call it inside the transaction that writes the terminal status.
func EmitTerminal(ctx context.Context, store Store, t Terminal, now time.Time) (bool, error) {
	if t.Outcome != core.RunEventFinished && t.Outcome != core.RunEventFailed {
		return false, fmt.Errorf("terminal run event outcome %q", t.Outcome)
	}
	chat, ok, err := ownerWantsEvents(ctx, store, t.ChatID)
	if err != nil || !ok {
		return false, err
	}
	runKey := t.RunID
	if runKey == "" {
		// No run id (a caller outside Temporal): fall back to the workflow id,
		// which still dedupes retries of the same report.
		runKey = t.WorkflowID
	}
	payload := basePayload(chat, t.WorkflowID, t.WorkflowName, t.Outcome)
	payload["temporal_run_id"] = t.RunID
	payload["summary"] = Truncate(t.Summary, MaxTextBytes)
	payload["error"] = Truncate(t.Error, MaxTextBytes)

	return store.CreateRunEvent(ctx, &core.RunEvent{
		ID:           uuid.NewString(),
		UserID:       chat.UserID,
		ChatID:       chat.ID,
		WorkflowName: t.WorkflowName,
		Outcome:      t.Outcome,
		DedupeKey:    fmt.Sprintf("%s:%s:%s", chat.ID, runKey, t.Outcome),
		Payload:      payload,
		OccurredAt:   now,
		CreatedAt:    now,
	})
}

// EmitBlocked records that the run became blocked on b — but only when b is
// the run's FIRST pending approval or question. A run that already waits on
// a human is not newly blocked by a second item, and firing again would turn
// one stuck run into a burst of triggered runs.
//
// Call it inside the transaction that inserts the approval or question row.
// It takes the chat's run-event lock (Store.LockChatForRunEvent, an advisory
// lock, not a lock on the chats row) so two concurrent creations cannot both
// see the other as absent.
func EmitBlocked(ctx context.Context, store Store, b Blocked, now time.Time) (bool, error) {
	chat, ok, err := ownerWantsEvents(ctx, store, b.ChatID)
	if err != nil || !ok {
		return false, err
	}
	if err := store.LockChatForRunEvent(ctx, chat.ID); err != nil {
		return false, err
	}
	others, err := store.CountOtherPendingBlockers(ctx, chat.ID, b.BlockerID)
	if err != nil {
		return false, err
	}
	if others > 0 {
		return false, nil
	}

	workflowID := b.WorkflowID
	if workflowID == "" {
		workflowID = chat.ID
	}
	payload := basePayload(chat, workflowID, b.WorkflowName, core.RunEventBlocked)
	payload["blocked_on"] = b.BlockerKind
	payload["blocker_id"] = b.BlockerID
	payload["prompt"] = Truncate(b.Prompt, MaxTextBytes)

	return store.CreateRunEvent(ctx, &core.RunEvent{
		ID:           uuid.NewString(),
		UserID:       chat.UserID,
		ChatID:       chat.ID,
		WorkflowName: b.WorkflowName,
		Outcome:      core.RunEventBlocked,
		DedupeKey:    fmt.Sprintf("%s:blocked:%s", chat.ID, b.BlockerID),
		Payload:      payload,
		OccurredAt:   now,
		CreatedAt:    now,
	})
}

// ownerWantsEvents loads the chat and reports whether its owner has any
// enabled workflow-event trigger. The check is the cost gate: without it every
// run of every user would write an outbox row nobody reads.
func ownerWantsEvents(ctx context.Context, store Store, chatID string) (*core.Chat, bool, error) {
	if chatID == "" {
		return nil, false, nil
	}
	chat, err := chatviews.Of(store).GetChat(ctx, chatID)
	if errors.Is(err, core.ErrChatNotFound) {
		// A chat deleted under a finishing run has nobody to fire for, and
		// must not fail the status write the event rides on.
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("load chat %s for run event: %w", chatID, err)
	}
	if chat == nil || chat.UserID == "" {
		return nil, false, nil
	}
	ok, err := store.HasEnabledTriggerOfKind(ctx, chat.UserID, TriggerKind)
	if err != nil {
		return nil, false, err
	}
	return chat, ok, nil
}

// basePayload is the part of every run event's payload that describes the
// source run. Keys are always present (empty when unknown) so a CEL filter
// over trigger.payload never fails with "no such key".
func basePayload(chat *core.Chat, workflowID, workflowName string, outcome core.RunEventOutcome) map[string]any {
	name := workflowName
	if name == "" && chat.WorkflowName != nil {
		name = *chat.WorkflowName
	}
	payload := map[string]any{
		"run_id":        chat.ID,
		"chat_id":       chat.ID,
		"workflow_id":   workflowID,
		"workflow_name": name,
		"workflow":      WorkflowRef(name),
		"project_id":    chat.ProjectID,
		"chat_title":    chat.Title,
		"outcome":       string(outcome),
		"summary":       "",
		"error":         "",
		"blocked_on":    "",
		"prompt":        "",
	}
	WriteEndUserMark(payload, MarkOfEndUser(ptr.From(chat.EndUserID)))
	return payload
}

// WorkflowRef is the comparable reference of a workflow name: builtin
// references are kept verbatim, everything else is the normalized slug the
// launcher resolves (lowercase, hyphenated). A source filter is compared
// through the same function, so "Code Review" and "code-review" match.
func WorkflowRef(name string) string {
	name = strings.TrimSpace(name)
	if strings.HasPrefix(name, "builtin://") {
		return name
	}
	slug := strings.ToLower(name)
	slug = strings.ReplaceAll(slug, " ", "-")
	return strings.ReplaceAll(slug, "_", "-")
}

// QuestionPrompt extracts the human-readable question text from a question
// row's metadata JSON: the "questions" array's "question" fields (ask_user and
// the ask_question node both use that shape), else a top-level "question" or
// "title". Unrecognized metadata yields "".
func QuestionPrompt(metadata *string) string {
	if metadata == nil || *metadata == "" {
		return ""
	}
	var meta struct {
		Question  string `json:"question"`
		Title     string `json:"title"`
		Questions []struct {
			Question string `json:"question"`
		} `json:"questions"`
	}
	if err := json.Unmarshal([]byte(*metadata), &meta); err != nil {
		return ""
	}
	var parts []string
	for _, q := range meta.Questions {
		if q.Question != "" {
			parts = append(parts, q.Question)
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "\n")
	}
	if meta.Question != "" {
		return meta.Question
	}
	return meta.Title
}

// Truncate cuts s to at most max bytes on a rune boundary, marking the cut.
func Truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	const marker = "…"
	cut := max - len(marker)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + marker
}
