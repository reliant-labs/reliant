// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/dbconn"
	"github.com/reliant-labs/reliant/internal/logging"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"github.com/reliant-labs/reliant/internal/workflow/stopreason"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// ============================================================================
// Rule 1 — a node's save_message is written by whoever executes the node.
// ============================================================================
//
// For an activity-backed node that is the worker: the ActivityWrapper writes
// the message right after the activity returns, for every activity, with no
// per-activity code. The workflow attaches a types.SaveMessageRequest at
// dispatch; its presence is the whole decision. The workflow never dispatches
// a separate SaveMessage activity for such a node, so the activity's result is
// not carried through history a second time as that activity's input.

// MessageWriter persists one resolved message. Implemented by the SaveMessage
// activity's write path and injected at registration (runtime cannot import
// the handlers or threads packages), so a message written by the wrapper and
// one written by the SaveMessage activity go through the same code.
//
// identity carries the same retry semantics as the activity: attempt 1
// converges on an existing row with its key, and a later attempt replaces that
// row when identity allows it.
type MessageWriter interface {
	WriteMessage(
		ctx context.Context,
		rtx types.RuntimeContext,
		args *reliantv1.SaveMessageNodeArgs,
		identity types.MessageIdentity,
	) (*reliantv1.SaveMessageOutput, error)
}

// SetMessageWriter installs the writer every wrapped activity uses for its
// delegated save_message. Read at execution time, so registration order does
// not matter.
func (r *ActivityRegistry) SetMessageWriter(w MessageWriter) {
	r.messageWriter = w
}

// messageWriteBudget bounds how long the wrapper keeps retrying a failed
// message write before failing the activity (and handing the retry to
// Temporal). Short, for an error the database answered with. A database that
// did not answer at all is waited out for far longer (dbOutageRideOut; see
// writeMessageWithRetry): 15s was the whole budget on 2026-11-02, and a
// 28-second restart outlasted it (reliant#2100).
const messageWriteBudget = 15 * time.Second

// messageWriteBackoff is the first retry delay; it doubles per attempt.
const messageWriteBackoff = 500 * time.Millisecond

// messageWriteRetry is the retry policy one wrapper applies to its message
// writes. Each wrapper carries its own copy, taken from its registry, so a test
// that wants faster retries sets it on its own registry instead of changing a
// package variable every other wrapper in the process is reading.
type messageWriteRetry struct {
	budget  time.Duration // total time spent retrying before giving up
	backoff time.Duration // first retry delay; doubles per attempt
}

// defaultMessageWriteRetry is the production policy.
func defaultMessageWriteRetry() messageWriteRetry {
	return messageWriteRetry{budget: messageWriteBudget, backoff: messageWriteBackoff}
}

// saveMessageRequestFrom finds the delegated save request in an activity input:
// ActivityInput carries it on Runtime, the run step's flat input at its top
// level. nil when the workflow attached none.
func saveMessageRequestFrom(input interface{}) (*types.SaveMessageRequest, error) {
	if ai, ok := input.(types.ActivityInput); ok {
		return ai.Runtime.SaveMessage, nil
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, nil
	}
	var envelope struct {
		SaveMessage *types.SaveMessageRequest `json:"save_message"`
		Runtime     *struct {
			SaveMessage *types.SaveMessageRequest `json:"save_message"`
		} `json:"runtime"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		// The input is not a JSON object (a primitive, a list): it cannot
		// carry a request.
		var syntaxErr *json.UnmarshalTypeError
		if errors.As(err, &syntaxErr) {
			return nil, nil
		}
		return nil, fmt.Errorf("decoding save_message request: %w", err)
	}
	if envelope.SaveMessage != nil {
		return envelope.SaveMessage, nil
	}
	if envelope.Runtime != nil {
		return envelope.Runtime.SaveMessage, nil
	}
	return nil, nil
}

// activityResultMap renders an activity result exactly as the workflow will
// decode it: the data converter writes proto results with protojson
// (UseProtoNames, unpopulated fields omitted) and everything else with
// encoding/json, and the workflow decodes that JSON into a map.
func activityResultMap(result interface{}) (map[string]interface{}, error) {
	var raw []byte
	var err error
	if pm := protoMessageOf(result); pm != nil {
		raw, err = protojson.MarshalOptions{UseProtoNames: true}.Marshal(pm)
	} else {
		raw, err = json.Marshal(result)
	}
	if err != nil {
		return nil, err
	}
	var out map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// MessageSaveAfterStop is how long after its activity was stopped a node's
// message may still be saved. It fits into the time a stopping worker gives its
// activities to report (workersetup's WorkerStopTimeout, 10s), with the rest
// left for the report itself.
const MessageSaveAfterStop = 5 * time.Second

// toldToStop reports whether an attempt was told to stop: by a pause, an
// interrupt or a cancel. The run does not wait for its answer then; if it goes
// on, it dispatches the step again. When only the worker is stopping, or a
// heartbeat RPC failed, the run does take the answer of an attempt that
// returns one: Temporal accepts it, whatever ended the attempt's context.
func toldToStop(ctx context.Context, workerStopCh <-chan struct{}) bool {
	if !errors.Is(ctx.Err(), context.Canceled) {
		return false
	}
	cause := context.Cause(ctx)
	if temporal.IsCanceledError(cause) || attemptUnknownToServer(cause) {
		return true
	}
	// No distinguishing cause: a real stop, as in spuriousHeartbeatCancel,
	// unless the worker is stopping.
	return errors.Is(cause, context.Canceled) && !workerStopped(workerStopCh)
}

// outliveStop returns ctx's values on a context that goes on for grace after
// ctx was cancelled. ctx's deadline still ends it.
func outliveStop(ctx context.Context, grace time.Duration) (context.Context, context.CancelFunc) {
	base, stopDeadline := context.WithoutCancel(ctx), context.CancelFunc(func() {})
	if deadline, ok := ctx.Deadline(); ok {
		base, stopDeadline = context.WithDeadline(base, deadline)
	}
	out, cancel := context.WithCancel(base)
	unwatch := context.AfterFunc(ctx, func() {
		timer := time.AfterFunc(grace, cancel)
		context.AfterFunc(out, func() { timer.Stop() })
	})
	return out, func() {
		unwatch()
		cancel()
		stopDeadline()
	}
}

// savedByActivity reports whether the activity saved its message itself:
// CallLLM's reply that was cut off mid-stream (persistInterruptedTurn).
func savedByActivity(result interface{}) bool {
	reply, ok := result.(*reliantv1.CallLLMOutput)
	return ok && reply.GetStopReason() == stopreason.Interrupted
}

// redispatchReads reports whether the step, dispatched again after a stop,
// finds this message in its history and goes on after it: a call_llm's reply in
// its own thread, under the id the re-dispatch is told
// (RuntimeContext.CutOffMessageID). Every other step does its work or returns
// its recorded answer again, and that dispatch saves the message.
func redispatchReads(activityType, ownThread string, in *types.SaveMessageInput) bool {
	return activityType == "CallLLM" && in.AssistantMessageID != "" && in.Thread == ownThread
}

// protoMessageOf returns result as a proto.Message, whether the activity
// returns a message pointer or a message value (the converter accepts both).
func protoMessageOf(result interface{}) proto.Message {
	if pm, ok := result.(proto.Message); ok {
		return pm
	}
	return nil
}

// saveActivityMessage performs a delegated save_message after a successful
// activity: resolve it against the result as the workflow will see it, write
// it, and record the "<node>-save" step row the UI keys on.
//
// This is the one place that decides what a stop does to a message that is not
// saved yet. If the run takes the answer, the message is saved. If the step was
// told to stop, only a reply the re-dispatch reads is saved: any other message
// would be stored twice. ctx is the activity's own context; saveCtx outlives
// its stop (outliveStop), so a save that has begun is finished.
//
// Returns an error only when the message should have been written and was
// not; the caller fails the activity so Temporal retries it.
func (w *ActivityWrapper[I, O]) saveActivityMessage(
	ctx, saveCtx context.Context,
	workerStopCh <-chan struct{},
	input I,
	inputInfo activityInputInfo,
	info activity.Info,
	result O,
) error {
	req, err := saveMessageRequestFrom(input)
	if err != nil {
		return err
	}
	if req == nil || req.Config == nil {
		return nil
	}
	activityType := info.ActivityType.Name
	stepID := inputInfo.StepID
	leftOut := func(why string) error {
		logging.InfoContext(ctx, "[ActivityWrapper] Activity stopped; not saving the node's message",
			"activityType", activityType, "activityID", info.ActivityID, "stepID", stepID, "why", why)
		return nil
	}
	if savedByActivity(result) && toldToStop(ctx, workerStopCh) {
		return leftOut("the activity saved the part of its reply that had arrived")
	}

	output, err := activityResultMap(resultForSave(result))
	if err != nil {
		return fmt.Errorf("rendering %s result for save_message: %w", activityType, err)
	}

	workflowID := inputInfo.WorkflowID
	if workflowID == "" {
		workflowID = info.WorkflowExecution.ID
	}

	saveInput, skip, err := resolveDelegatedSaveMessage(req, activityType, output, DelegatedSaveIdentity{
		ChatID:     inputInfo.ChatID,
		Thread:     extractThread(input),
		WorkflowID: workflowID,
		StepID:     stepID,
	})
	if err != nil {
		// Resolution is a pure function of the result and the request, so it
		// fails identically on every retry — and a retry of this activity
		// re-runs the work itself (for CallLLM, the whole LLM call). Fail the
		// step instead; the workflow's retry-exhaustion path pauses the chat
		// with the error rather than looping.
		return temporal.NewNonRetryableApplicationError(
			fmt.Sprintf("save_message for %s: %v", stepID, err), "SaveMessageResolution", err)
	}
	if saveInput == nil {
		logSaveMessageSkip(packageLogger{}, stepID, skip)
		return nil
	}
	if strings.EqualFold(saveInput.Role, "assistant") {
		saveInput.AssistantMessageID = extractInputString(input, "assistant_message_id", "AssistantMessageID")
	}
	if inputInfo.LoopNodeID != "" {
		saveInput.LoopNodeID = inputInfo.LoopNodeID
		saveInput.LoopIteration = inputInfo.LoopIteration
	}

	if !redispatchReads(activityType, extractThread(input), saveInput) {
		if toldToStop(ctx, workerStopCh) {
			return leftOut("the step's next dispatch saves it")
		}
		var cancel context.CancelFunc
		saveCtx, cancel = context.WithCancel(saveCtx)
		defer cancel()
		defer context.AfterFunc(ctx, func() {
			if toldToStop(ctx, workerStopCh) {
				cancel()
			}
		})()
	}

	// Nobody takes the answer of an attempt whose deadline has passed. saveCtx
	// ends at the same deadline, but on a timer of its own that may fire later.
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return fmt.Errorf("save_message for %s: %w", stepID, context.DeadlineExceeded)
	}

	writer := w.writer()
	if writer == nil {
		return fmt.Errorf("save_message for %s: no message writer registered", stepID)
	}

	// Same key shape as the SaveMessage activity's RunID-scoped key, suffixed
	// so it can never collide with the producing activity's own writes. The
	// partial of a turn an earlier attempt was cut off in is one of those: this
	// message, the finished one, takes its place.
	identity := types.MessageIdentity{
		Key:            types.NodeMessageKey(workflowID, info.WorkflowExecution.RunID, info.ActivityID),
		Attempt:        info.Attempt,
		ReplaceOnRetry: true,
		PartialKey: types.ActivityMessageKey(info.WorkflowExecution.ID, info.WorkflowExecution.RunID,
			info.ActivityID, types.MessageKindPartial),
	}
	rtx := saveMessageRuntimeContext(saveInput, inputAttribution(input))
	args := buildSaveMessageNode(saveInput).GetSaveMessageNode()

	start := time.Now()
	saveOutput, err := writeMessageWithRetry(saveCtx, w.messageWriteRetry, w.dbOutage, writer, rtx, args, identity)
	if err != nil {
		return fmt.Errorf("save_message for %s: %w", stepID, err)
	}
	durationMs := time.Since(start).Milliseconds()

	logging.DebugContext(ctx, "[ActivityWrapper] Saved node message",
		"activityType", activityType,
		"stepID", stepID,
		"messageID", saveOutput.GetMessageId(),
		"role", saveInput.Role,
		"thread", saveInput.Thread)

	saveStepID := stepID + "-save"
	w.writeStepExecution(ctx, stepAttempt{
		WorkflowID:   workflowID,
		StepID:       saveStepID,
		ActivityType: "SaveMessage",
		Scope:        inputInfo,
		Attempt:      int(info.Attempt),
		Output:       newSavedMessageStepRow(saveOutput),
		DurationMs:   durationMs,
	})
	end := time.Now()
	w.emitNodeExecutionEvent(ctx, "completed", false, saveStepID, inputInfo, "SaveMessage", inputInfo.ChatID, workflowID, info.ActivityID, &start, &end, &durationMs, nil, nil)
	return nil
}

// savedMessageStepRow is the output_json of a delegated save's "<node>-save"
// step row: which message was written, and its bookkeeping, not the message.
// Its text, tool calls and tool results are stored with the message itself
// (message_id), and the producing activity's own row (CallLLM, ExecuteTools,
// ...) records its whole result too, so a full SaveMessageOutput here stored
// every turn's content a second time in step_executions.
//
// What readers take from these rows is message_id: the saved_message_id
// generated column (step_id LIKE '%-save' AND output_json IS JSON OBJECT),
// which the chat timeline and step retention key on. ListRunNodeExecutions
// skips the rows, the builder's Run tab hides SaveMessage records, and the
// chat views withhold SaveMessage output. The keys kept are SaveMessageOutput's
// own at the same paths, plus counts in place of the lists; none is exit_code,
// so the recorded verdict is unchanged (deriveRecordedVerdict).
// content_in_message says the content was left out on purpose, so the row
// never reads as a save that wrote nothing.
//
// message_id is the message the write left in the thread, whether it inserted
// one, replaced one or kept one already there (threads.SaveMessage). The tool
// counts are of what this attempt's save carried, so after a retry the message
// can hold other calls or results; the thread counts are what that write
// returned.
//
// Only the stored row is reduced: the save's output never reaches the
// workflow (the activity returns its own result), and a save_message node's
// row, written from the SaveMessage activity's result, stays whole.
type savedMessageStepRow struct {
	MessageID        string                `json:"message_id,omitempty"`
	Thread           string                `json:"thread,omitempty"`
	Message          *savedMessageStepRole `json:"message,omitempty"`
	ThreadTokenCount int32                 `json:"thread_token_count,omitempty"`
	MessageCount     int32                 `json:"message_count,omitempty"`
	ToolCallCount    int                   `json:"tool_call_count,omitempty"`
	ToolResultCount  int                   `json:"tool_result_count,omitempty"`
	ToolErrorCount   int                   `json:"tool_error_count,omitempty"`
	ContentInMessage bool                  `json:"content_in_message"`
}

// savedMessageStepRole keeps the saved message's role at message.role, where
// a SaveMessageOutput has it.
type savedMessageStepRole struct {
	Role string `json:"role,omitempty"`
}

// newSavedMessageStepRow reduces a delegated save's output to the row
// savedMessageStepRow describes.
func newSavedMessageStepRow(out *reliantv1.SaveMessageOutput) savedMessageStepRow {
	row := savedMessageStepRow{
		MessageID:        out.GetMessageId(),
		Thread:           out.GetThread(),
		ThreadTokenCount: out.GetThreadTokenCount(),
		MessageCount:     out.GetMessageCount(),
		ToolCallCount:    len(out.GetToolCalls()),
		ToolResultCount:  len(out.GetToolResults()),
		ContentInMessage: true,
	}
	if role := out.GetMessage().GetRole(); role != "" {
		row.Message = &savedMessageStepRole{Role: role}
	}
	for _, result := range out.GetToolResults() {
		if result.GetIsError() {
			row.ToolErrorCount++
		}
	}
	return row
}

// DelegatedSaveIdentity is the runtime identity a delegated save is written
// under. Thread is the activity's own thread; the request's inputs.thread,
// when set, takes precedence (the same rule the workflow-side save applies).
type DelegatedSaveIdentity struct {
	ChatID     string
	Thread     string
	WorkflowID string
	StepID     string // the producing node's step id; the save uses "<StepID>-save"
}

// ResolveDelegatedSaveMessage resolves a node's delegated save_message against
// an activity result map exactly as the ActivityWrapper does after a real
// activity — normalization, condition, templates, content-free guard — without
// writing anything. It is the ONE resolution path: the wrapper calls it too.
//
// Exported for harnesses that mock activities (the scenario backend), so a
// scenario exercises the same save_message evaluation production runs rather
// than skipping it. Returns (nil, nil) when there is nothing to save.
func ResolveDelegatedSaveMessage(
	req *types.SaveMessageRequest,
	activityType string,
	output map[string]interface{},
	id DelegatedSaveIdentity,
) (*types.SaveMessageInput, error) {
	in, _, err := resolveDelegatedSaveMessage(req, activityType, output, id)
	return in, err
}

func resolveDelegatedSaveMessage(
	req *types.SaveMessageRequest,
	activityType string,
	output map[string]interface{},
	id DelegatedSaveIdentity,
) (*types.SaveMessageInput, saveMessageSkip, error) {
	if req == nil || req.Config == nil {
		return nil, saveSkipNoConfig, nil
	}
	output = normalizeActivityOutput(output, activityType)
	thread := id.Thread
	if req.Inputs != nil {
		if t, ok := req.Inputs["thread"].(string); ok && t != "" {
			thread = t
		}
	}
	workflowCtx := req.Workflow
	return resolveSaveMessage(req.Config, output, saveMessageScope{
		Inputs:     req.Inputs,
		Workflow:   &workflowCtx,
		Iter:       req.Iter,
		AgentName:  req.AgentName,
		ChatID:     id.ChatID,
		Thread:     thread,
		WorkflowID: id.WorkflowID,
		StepID:     id.StepID + "-save",
	})
}

// packageLogger adapts the logging package to the workflow logger shape
// logSaveMessageSkip takes, so the worker and workflow report skips alike.
type packageLogger struct{}

func (packageLogger) Debug(msg string, kv ...interface{}) { logging.Debug(msg, kv...) }
func (packageLogger) Warn(msg string, kv ...interface{})  { logging.Warn(msg, kv...) }

// resultForSave returns the result in the form activityResultMap expects:
// a proto message value (not pointer) is addressed so it marshals with
// protojson, as the data converter does.
func resultForSave[O any](result O) interface{} {
	if pm, ok := any(&result).(proto.Message); ok {
		if _, isPtr := any(result).(proto.Message); !isPtr {
			return pm
		}
	}
	return result
}

// writeMessageWithRetry writes through writer, retrying with doubling backoff
// until retry.budget is spent. The last error is returned, never swallowed: a
// message that could not be written must fail the activity.
//
// A database that is not answering (dbconn.Unavailable) is waited out for up
// to outage.rideOut instead: the activity's result is already in hand, and
// failing the activity would redo its work — for call_llm, a whole LLM turn —
// only to hit the same outage. Every retry reuses idempotencyKey and attempt,
// so a write that committed but lost its reply converges on its own row on the
// next try rather than duplicating it.
func writeMessageWithRetry(
	ctx context.Context,
	retry messageWriteRetry,
	outage dbOutagePolicy,
	writer MessageWriter,
	rtx types.RuntimeContext,
	args *reliantv1.SaveMessageNodeArgs,
	identity types.MessageIdentity,
) (*reliantv1.SaveMessageOutput, error) {
	clock := outage.clock
	deadline := clock.Now().Add(retry.budget)
	backoff := retry.backoff
	var outageSince time.Time
	outageTries := 0
	for try := 1; ; try++ {
		out, err := writer.WriteMessage(ctx, rtx, args, identity)
		if err == nil {
			if !outageSince.IsZero() {
				logging.InfoContext(ctx, "[ActivityWrapper] Database answering again; message written",
					"stepID", rtx.StepID, "try", try, "waited", clock.Now().Sub(outageSince).Round(time.Millisecond))
			}
			return out, nil
		}
		if ctx.Err() != nil {
			return nil, fmt.Errorf("writing message (after %d tries): %w", try, err)
		}

		var wait time.Duration
		if dbconn.Unavailable(err) {
			now := clock.Now()
			if outageSince.IsZero() {
				outageSince = now
				logging.WarnContext(ctx, "[ActivityWrapper] Database unavailable; waiting for it to write the message",
					"stepID", rtx.StepID, "try", try, "waitUpTo", outage.rideOut, "error", err)
			}
			if now.Sub(outageSince) >= outage.rideOut {
				return nil, fmt.Errorf("writing message (after %d tries, database unavailable for %s): %w",
					try, now.Sub(outageSince).Round(time.Second), err)
			}
			outageTries++
			wait = outage.backoff(outageTries)
		} else {
			if clock.Now().Add(backoff).After(deadline) {
				return nil, fmt.Errorf("writing message (after %d tries): %w", try, err)
			}
			logging.WarnContext(ctx, "[ActivityWrapper] Message write failed, retrying",
				"stepID", rtx.StepID, "try", try, "backoff", backoff, "error", err)
			wait = backoff
			backoff *= 2
		}
		if clock.Sleep(ctx, wait) != nil {
			return nil, fmt.Errorf("writing message (after %d tries): %w", try, err)
		}
	}
}

// ============================================================================
// Rule 2 — message-only fields never go back to the workflow.
// ============================================================================

// clearMessageOnlyFields clears every field annotated
// [(reliant) = {message_only: true}] on an activity's proto result, at any
// depth. Such a field exists to be persisted with the message (it is in the
// map the save evaluates) and must not enter workflow history. Non-proto
// results carry no annotations and are left alone.
//
// Depth matters: ToolCallMsg.thought_signature is message_only but reaches the
// workflow inside the repeated tool_calls field, which is not. A top-level-only
// sweep left every signature in history — kilobytes per tool call, on every
// turn.
func clearMessageOnlyFields[O any](result *O) {
	var pm proto.Message
	if m, ok := any(*result).(proto.Message); ok {
		pm = m
	} else if m, ok := any(result).(proto.Message); ok {
		pm = m
	}
	if pm == nil {
		return
	}
	msg := pm.ProtoReflect()
	if !msg.IsValid() {
		return
	}
	clearMessageOnlyIn(msg)
}

// clearMessageOnlyIn clears msg's message_only fields and recurses into every
// message it still holds: singular sub-messages, repeated-message elements and
// message-typed map values.
func clearMessageOnlyIn(msg protoreflect.Message) {
	var messageOnly []protoreflect.FieldDescriptor
	msg.Range(func(fd protoreflect.FieldDescriptor, value protoreflect.Value) bool {
		if wfcel.IsMessageOnly(fd) {
			// Collect rather than clear: mutating during Range is not defined.
			messageOnly = append(messageOnly, fd)
			return true
		}
		switch {
		case fd.IsMap():
			if fd.MapValue().Kind() == protoreflect.MessageKind || fd.MapValue().Kind() == protoreflect.GroupKind {
				value.Map().Range(func(_ protoreflect.MapKey, item protoreflect.Value) bool {
					clearMessageOnlyIn(item.Message())
					return true
				})
			}
		case fd.IsList():
			if fd.Kind() == protoreflect.MessageKind || fd.Kind() == protoreflect.GroupKind {
				list := value.List()
				for i := 0; i < list.Len(); i++ {
					clearMessageOnlyIn(list.Get(i).Message())
				}
			}
		case fd.Kind() == protoreflect.MessageKind, fd.Kind() == protoreflect.GroupKind:
			clearMessageOnlyIn(value.Message())
		}
		return true
	})
	for _, fd := range messageOnly {
		msg.Clear(fd)
	}
}
