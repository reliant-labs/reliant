package runtime

import (
	"fmt"
	"strings"
	"time"

	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

type askQuestionExecution struct {
	ChatID        string
	WorkflowID    string
	ThreadID      string
	StepID        string
	LoopNodeID    string
	LoopIteration int
	// NodePath is the fully-qualified dotted graph position of the
	// ask_question node. Observability only; never written to loop_node_id.
	NodePath string
	// LoopPath is the iteration of every loop around the node
	// (ExecutionContext.LoopPath).
	LoopPath   string
	Metadata   string
	Unattended bool
	// ActingIdentity and Automation are who the run acts as (acting_identity.go).
	// Only an async question keeps them, for the run that acts on its answer.
	ActingIdentity string
	Automation     string
	// TimeoutStr is the node's timeout arg, evaluated; empty waits
	// defaultQuestionTimeout.
	TimeoutStr string
	// WaitWhenUnattended is the node's when_unattended: wait: in an
	// unattended run the question is asked of the run owner and waited on,
	// up to its timeout, instead of resolving at once with no answer. Absent
	// (false) in every history recorded before it.
	WaitWhenUnattended bool
	// Async, Key, Mode, WithdrawReason and OnAnswer are the node's async args
	// (question_async_flow.go).
	Async          bool
	Key            string
	Mode           string
	WithdrawReason string
	OnAnswer       string
	Logger         log.Logger
}

// askQuestionExecutionArgs fills the node's own args into exec from its
// evaluated config.
func askQuestionExecutionArgs(exec askQuestionExecution, evalResult *reliantv1.Node) askQuestionExecution {
	args := model.GetAskQuestionArgs(evalResult)
	if args == nil {
		return exec
	}
	exec.Metadata = model.CelStringValue(args.GetMetadata())
	exec.Async = model.CelBoolValue(args.GetAsync())
	exec.Key = strings.TrimSpace(model.CelStringValue(args.GetKey()))
	exec.Mode = strings.TrimSpace(model.CelStringValue(args.GetMode()))
	exec.WithdrawReason = model.CelStringValue(args.GetWithdrawReason())
	exec.OnAnswer = strings.TrimSpace(model.CelStringValue(args.GetOnAnswer()))
	exec.TimeoutStr = strings.TrimSpace(model.CelStringValue(args.GetTimeout()))
	exec.WaitWhenUnattended = model.WaitsWhenUnattended(model.CelStringValue(args.GetWhenUnattended()))
	return exec
}

// autoResolveUnattendedQuestion is what an ask_question node returns when the run
// has no human in it. It selects NOTHING: the shape is the same "no answer came
// back" shape the 24h timeout already produces, reached in zero seconds and
// labelled with the real reason instead of "the user did not respond in time".
//
// Selecting an option — even the recommended one — would put words in a person's
// mouth, and for get-it-right's stuck_checkpoint it would also be wrong: that
// loop's `while` re-enters unbounded on has_feedback == true, so a fabricated
// "I fixed it, continue" retries a broken environment forever. No answer means
// `stuck && !has_feedback`, which exits the loop with strategy=stuck — the
// correct unattended outcome for a problem outside the codebase.
//
// auto_resolved/resolved_by are what make this distinguishable in the record: a
// human reply goes through parseQuestionResponse, which never sets either.
func autoResolveUnattendedQuestion() map[string]interface{} {
	return map[string]interface{}{
		"has_feedback":  false,
		"response":      "",
		"auto_resolved": true,
		"resolved_by":   UnattendedResolver,
		"record": UnattendedMarker + " no human is available in this run — this checkpoint " +
			"was resolved with NO answer. No option was selected on anyone's behalf.",
	}
}

type askCountsKey struct{}

// withAskCounts installs the run's count of the questions its ask_question
// nodes asked, by position. A context value is no command: safe for every
// history.
func withAskCounts(ctx workflow.Context) workflow.Context {
	return workflow.WithValue(ctx, askCountsKey{}, map[string]int{})
}

// askPosition names this execution of an ask_question node within its run: the
// thread (agents running side by side can be at one node), the node, the
// iteration of every loop around it, and how often the run executed it there
// before. All of it is workflow state, so a run that is reset and
// replayed names it the same and finds the question it asked, whose activity
// id the reset may have shifted. Empty outside a run (a test that drives one
// piece of the runtime alone).
func askPosition(ctx workflow.Context, input askQuestionExecution) string {
	counts, _ := ctx.Value(askCountsKey{}).(map[string]int)
	if counts == nil {
		return ""
	}
	at := fmt.Sprintf("%s:%s:%s:loop:%s:%s:%d", input.WorkflowID, input.ThreadID, input.NodePath, input.LoopPath, input.LoopNodeID, input.LoopIteration)
	n := counts[at]
	counts[at] = n + 1
	return fmt.Sprintf("%s:exec:%d", at, n)
}

// defaultQuestionTimeout is how long a waiting ask_question waits for an
// answer when its node sets no timeout.
const defaultQuestionTimeout = 24 * time.Hour

func executeAskQuestionSignalFlow(ctx workflow.Context, input askQuestionExecution) (map[string]interface{}, error) {
	questionTimeout := defaultQuestionTimeout
	if input.TimeoutStr != "" {
		if parsed, err := time.ParseDuration(input.TimeoutStr); err == nil {
			questionTimeout = parsed
		}
	}
	if input.Unattended && input.WaitWhenUnattended {
		questionTimeout = capUnattendedWait(questionTimeout, input.Logger, input.StepID)
	}

	// Async: post the question and complete at once, attended or not.
	if input.Async && askQuestionIsAsync(ctx) {
		return executeAskQuestionAsync(ctx, input)
	}

	// Unattended: never create the questions row, never wait. There is nobody to
	// ask, so a pending row would only be a gate that can never be lifted.
	//
	// Unless the node opted in with when_unattended: wait: then the question
	// goes to the run owner (the automation's owner) like an attended one,
	// with the same command sequence, and waits up to its timeout.
	if input.Unattended && !input.WaitWhenUnattended {
		input.Logger.Info("[Unattended] ask_question auto-resolved with no answer",
			"stepID", input.StepID,
			"loopNodeID", input.LoopNodeID,
			"loopIteration", input.LoopIteration,
		)
		return autoResolveUnattendedQuestion(), nil
	}

	info := workflow.GetInfo(ctx)
	createCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts: humanWaitCreateMaxAttempts,
		},
	})

	questionInput := map[string]interface{}{
		"chat_id":              input.ChatID,
		"workflow_id":          input.WorkflowID,
		"temporal_workflow_id": info.WorkflowExecution.ID,
		// A reset gives the run a new id and keeps this one, so the replayed
		// run finds its own question and answer.
		"run_id":            info.OriginalRunID,
		"run_started_at_ms": info.WorkflowStartTime.UnixMilli(),
		"position":          askPosition(ctx, input),
		"thread_id":         input.ThreadID,
		"step_id":           input.StepID,
		"loop_node_id":      input.LoopNodeID,
		"loop_iteration":    input.LoopIteration,
		"node_path":         input.NodePath,
		"metadata":          input.Metadata,
	}

	var createOutput struct {
		QuestionID      string `json:"question_id"`
		AlreadyResolved bool   `json:"already_resolved"`
		ResponseData    string `json:"response_data"`
	}
	if err := workflow.ExecuteActivity(createCtx, "QuestionCreate", questionInput).Get(ctx, &createOutput); err != nil {
		return nil, fmt.Errorf("QuestionCreate failed: %w", err)
	}

	if createOutput.AlreadyResolved {
		input.Logger.Debug("[AskQuestion] Already resolved (replay)", "stepID", input.StepID, "questionID", createOutput.QuestionID)
		return parseQuestionResponse(createOutput.ResponseData), nil
	}

	signalName := "signal.question." + createOutput.QuestionID
	signalCh := workflow.GetSignalChannel(ctx, signalName)
	timeoutCtx, cancelTimer := withScopedCancel(ctx)
	timeoutFuture := workflow.NewTimer(timeoutCtx, questionTimeout)

	selector := workflow.NewSelector(ctx)
	var responseData string
	var actionTaken string

	selector.AddReceive(signalCh, func(ch workflow.ReceiveChannel, more bool) {
		var signalData map[string]interface{}
		ch.Receive(ctx, &signalData)
		runSessionFrom(ctx).offerFromSignal(ctx, signalData)
		if action, ok := signalData["action"].(string); ok {
			actionTaken = action
		}
		if data, ok := signalData["response_data"].(string); ok {
			responseData = data
		}
		cancelTimer()
	})

	selector.AddFuture(timeoutFuture, func(f workflow.Future) {
		actionTaken = "timeout"
	})

	selector.Select(ctx)

	if actionTaken == "timeout" {
		resolveCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: 30 * time.Second,
			RetryPolicy: &temporal.RetryPolicy{
				MaximumAttempts: 3,
			},
		})
		var resolveOutput map[string]interface{}
		if err := workflow.ExecuteActivity(resolveCtx, "QuestionResolve", map[string]interface{}{
			"question_id":   createOutput.QuestionID,
			"response_data": "",
		}).Get(ctx, &resolveOutput); err != nil {
			input.Logger.Warn("[AskQuestion] Failed to resolve question as timeout in DB",
				"stepID", input.StepID,
				"questionID", createOutput.QuestionID,
				"error", err,
			)
		}
	}

	return parseQuestionResponse(responseData), nil
}
