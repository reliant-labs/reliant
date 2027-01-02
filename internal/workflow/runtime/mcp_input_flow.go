// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"fmt"
	"time"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/toolinput"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"go.temporal.io/sdk/workflow"
)

// integrationInputRequiredChangeID gates pausing a turn's tool calls that
// answered input_required (toolinput) on an approval card and replaying them
// with the person's decision (design integration-mcp-backend §5.4).
// Histories recorded before it ran the batch through
// executeWithActivationApprovals alone, and replay so.
const integrationInputRequiredChangeID = "integration-input-required"

// inputRequiredMaxRounds bounds the cards one call may ask for. A replay that
// pauses again after the last one is answered with inputRequiredRoundsContent.
const inputRequiredMaxRounds = 3

// What the model reads for a paused call that is not replayed.
const (
	// An unattended run shows no card and never allows a call on anyone's
	// behalf (§5.4).
	inputRequiredUnattendedContent = "This call needs a person's approval, and nobody is attending this run to give it; nothing was done. Do not retry it in this run."
	inputRequiredRoundsContent     = "This call kept asking for a person's input (3 rounds), so it was stopped; nothing more was done. Do not retry it."
	inputRequiredIncompleteContent = "The approval this call asked for could not be completed; nothing was done."
)

// executeWithInputRequired runs a turn's regular tool calls through
// executeWithActivationApprovals, then settles every call that paused for a
// person's input: it raises the call's card (batched like activation cards),
// waits for the decision, and re-executes only the paused calls, with their
// tool call ids and input unchanged and the decisions in
// rtx.InputResumes, until none pauses. The future is set with the batch's
// ExecuteTools result, each paused call's result replaced by its replay's.
//
// The vendor's request state travels in the ExecuteTools results and the
// replay's input, which is workflow state; it is never logged, and never
// leaves this function in the result (takePausedCalls removes it).
func executeWithInputRequired(ctx, activityCtx workflow.Context, rtx types.RuntimeContext, node *pb.Node, unattended bool) workflow.Future {
	if workflow.GetVersion(ctx, integrationInputRequiredChangeID, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return executeWithActivationApprovals(ctx, activityCtx, rtx, node, unattended)
	}
	rtx.CollectsInputRequired = true
	first := executeWithActivationApprovals(ctx, activityCtx, rtx, node, unattended)
	future, set := workflow.NewFuture(ctx)
	workflow.Go(activityCtx, func(gctx workflow.Context) {
		var result map[string]interface{}
		if err := first.Get(gctx, &result); err != nil {
			set.Set(nil, err)
			return
		}
		rtx.Unattended = unattended
		flow := inputRequiredFlow{rtx: rtx, node: node, unattended: unattended, rounds: map[string]int{}}
		settled, err := flow.run(gctx, result)
		set.Set(settled, err)
	})
	return future
}

// inputRequiredFlow settles one batch's paused calls.
type inputRequiredFlow struct {
	rtx        types.RuntimeContext
	node       *pb.Node
	unattended bool
	// rounds counts the cards each call has asked for, by tool call id.
	rounds map[string]int
	// asks counts this batch's rounds of cards, to name their batches.
	asks int
}

// pausedCall is one call of the batch waiting on a person's input.
type pausedCall struct {
	call *pb.ToolCallMsg
	ir   *toolinput.InputRequired
}

// run settles result's paused calls and returns result with their final
// answers. It returns an error only when the run was cancelled meanwhile.
func (f *inputRequiredFlow) run(gctx workflow.Context, result map[string]interface{}) (map[string]interface{}, error) {
	paused := takePausedCalls(result, f.node)
	for len(paused) > 0 {
		var cards []pausedCall
		for _, p := range paused {
			id := p.call.GetId()
			f.rounds[id]++
			switch {
			// Before any decision is mapped: an unattended run gets no card
			// and no replay, never an allow (§5.4).
			case f.unattended:
				answerToolCall(result, p.call, inputRequiredUnattendedContent)
			case f.rounds[id] > inputRequiredMaxRounds:
				answerToolCall(result, p.call, inputRequiredRoundsContent)
			default:
				cards = append(cards, p)
			}
		}
		if len(cards) == 0 {
			break
		}
		replays, resumes, err := f.ask(gctx, result, cards)
		if err != nil {
			return nil, err
		}
		if len(replays) == 0 {
			break
		}
		replayed, err := f.replay(gctx, replays, resumes)
		if err != nil {
			return nil, err
		}
		paused = takePausedCalls(replayed, f.node)
		mergeReplayedTools(result, replayed)
	}
	return result, nil
}

// ask raises the cards together and waits for every decision. It returns the
// calls to replay with their resumes; a call whose card could not complete
// is answered in result instead. It returns an error when the run was
// cancelled while it waited.
func (f *inputRequiredFlow) ask(gctx workflow.Context, result map[string]interface{}, cards []pausedCall) ([]*pb.ToolCallMsg, map[string]*toolinput.Resume, error) {
	f.asks++
	batchID := ""
	if len(cards) > 1 {
		// Deterministic and unique: tool call ids are unique within a run,
		// the execution id scopes them across runs, and the round tells one
		// round's batch from the next.
		batchID = fmt.Sprintf("%s/%s/input/%d", workflow.GetInfo(gctx).WorkflowExecution.ID, cards[0].call.GetId(), f.asks)
	}
	outputs := make([]map[string]interface{}, len(cards))
	errs := make([]error, len(cards))
	wg := workflow.NewWaitGroup(gctx)
	for i, card := range cards {
		wg.Add(1)
		workflow.Go(gctx, func(cctx workflow.Context) {
			defer wg.Done()
			outputs[i], errs[i] = executeApprovalSignalFlow(cctx, f.approval(gctx, card, batchID))
		})
	}
	wg.Wait(gctx)

	logger := workflow.GetLogger(gctx)
	if gctx.Err() != nil {
		for _, out := range outputs {
			closeInterruptedApproval(gctx, out)
		}
		return nil, nil, gctx.Err()
	}
	var replays []*pb.ToolCallMsg
	resumes := map[string]*toolinput.Resume{}
	for i, card := range cards {
		id := card.call.GetId()
		if errs[i] != nil {
			logger.Warn("[InputRequired] approval could not be completed; answering the call", "toolCallID", id, "error", errs[i])
			answerToolCall(result, card.call, inputRequiredIncompleteContent)
			continue
		}
		status, _ := outputs[i]["status"].(string)
		actionTaken, _ := outputs[i]["action_taken"].(string)
		// Nobody decided: the timer fired, or the card was closed with the
		// run. Both are MCP's cancel.
		undecided := status == "timeout" || status == "cancelled"
		decision := toolinput.DecisionFor(card.ir.Options, status == "approved", actionTaken, undecided)
		resumes[id] = &toolinput.Resume{
			Source:       card.ir.Source,
			RequestState: card.ir.RequestState,
			Key:          card.ir.Key,
			Decision:     decision,
			Round:        f.rounds[id],
		}
		replays = append(replays, card.call)
		logger.Info("[InputRequired] replaying a paused call with the decision",
			"toolCallID", id, "tool", card.call.GetName(), "round", f.rounds[id], "action", decision.Action)
	}
	return replays, resumes, nil
}

// approval is card's approval wait.
func (f *inputRequiredFlow) approval(gctx workflow.Context, card pausedCall, batchID string) approvalExecution {
	title := card.ir.Title
	if title == "" {
		title = card.call.GetName()
	}
	return approvalExecution{
		ChatID:        f.rtx.ChatID,
		WorkflowID:    f.rtx.WorkflowID,
		ThreadID:      f.rtx.Thread,
		StepID:        f.rtx.StepID,
		LoopNodeID:    f.rtx.LoopNodeID,
		LoopIteration: f.rtx.LoopIteration,
		NodePath:      f.rtx.NodePath,
		Title:         title,
		ToolCallID:    card.call.GetId(),
		ToolName:      card.call.GetName(),
		BatchID:       batchID,
		InputCard:     toolinput.ApprovalMetadata(card.ir),
		Logger:        workflow.GetLogger(gctx),
	}
}

// replay re-executes calls, unchanged, with their resumes.
func (f *inputRequiredFlow) replay(gctx workflow.Context, calls []*pb.ToolCallMsg, resumes map[string]*toolinput.Resume) (map[string]interface{}, error) {
	args := f.node.GetExecuteTools()
	node := &pb.Node{
		Id:   f.node.GetId(),
		Type: f.node.GetType(),
		Args: &pb.Node_ExecuteTools{ExecuteTools: &pb.ExecuteToolsArgs{
			ResolvedToolCalls:     calls,
			ExpectedResponseTools: args.GetExpectedResponseTools(),
			ResponseToolSchemas:   args.GetResponseToolSchemas(),
			CompactionThreshold:   args.GetCompactionThreshold(),
			Capabilities:          args.GetCapabilities(),
		}},
	}
	rtx := f.rtx
	// The owner who answered may have handed the run a newer sign-in.
	rtx.UserJWT = runSessionFrom(gctx).newest(rtx.UserJWT)
	rtx.CollectsInputRequired = true
	rtx.InputResumes = resumes
	// The batch's activation verdicts are for other calls.
	rtx.ActivationApprovals, rtx.ActivationRefusals, rtx.ApprovedConnections, rtx.ChangeApprovalGrants = nil, nil, nil, nil
	rtx.StatusNoticeGrants = nil
	var out map[string]interface{}
	if err := workflow.ExecuteActivity(gctx, "ExecuteTools", types.ActivityInput{Runtime: rtx, Node: node}).Get(gctx, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// closeInterruptedApproval closes a card the run stopped waiting on because
// it was cancelled, as activationApprovalAsk.settle does.
func closeInterruptedApproval(gctx workflow.Context, output map[string]interface{}) {
	approvalID, _ := output["approval_id"].(string)
	if approvalID == "" {
		return
	}
	disconnected, _ := workflow.NewDisconnectedContext(gctx)
	closeCtx := workflow.WithActivityOptions(disconnected, workflow.ActivityOptions{StartToCloseTimeout: 30 * time.Second})
	_ = workflow.ExecuteActivity(closeCtx, "ApprovalResolve", map[string]interface{}{"approval_id": approvalID, "status": "interrupted"}).Get(closeCtx, nil)
}

// takePausedCalls removes the paused calls ExecuteTools reported in result's
// response_data (types.InputRequiredResponseKey) and returns them in the
// order node asked for them. The entry is removed whatever it holds, so the
// request state never leaves the flow.
func takePausedCalls(result map[string]interface{}, node *pb.Node) []pausedCall {
	data, _ := result["response_data"].(map[string]interface{})
	raw, ok := data[types.InputRequiredResponseKey]
	if !ok {
		return nil
	}
	delete(data, types.InputRequiredResponseKey)
	byID, _ := raw.(map[string]interface{})
	var paused []pausedCall
	for _, call := range node.GetExecuteTools().GetResolvedToolCalls() {
		payload, ok := byID[call.GetId()]
		if !ok {
			continue
		}
		ir, ok := toolinput.Decode(map[string]interface{}{toolinput.MetadataKey: payload})
		if !ok {
			answerToolCall(result, call, inputRequiredIncompleteContent)
			continue
		}
		paused = append(paused, pausedCall{call: call, ir: ir})
	}
	return paused
}

// answerToolCall replaces call's result in an ExecuteTools result with an
// error the model reads.
func answerToolCall(result map[string]interface{}, call *pb.ToolCallMsg, content string) {
	answer := map[string]interface{}{
		"tool_call_id": call.GetId(),
		"name":         call.GetName(),
		"content":      content,
		"is_error":     true,
	}
	results, _ := result["tool_results"].([]interface{})
	for i, r := range results {
		if m, ok := r.(map[string]interface{}); ok && m["tool_call_id"] == call.GetId() {
			setResultChars(result, m, answer)
			results[i] = answer
			return
		}
	}
	result["tool_results"] = append(results, answer)
}

// mergeReplayedTools folds a replay's ExecuteTools result into the batch's:
// each replayed call's result replaces the paused one, and the replay's
// response data, grants and token count are taken.
func mergeReplayedTools(result, replayed map[string]interface{}) {
	results, _ := result["tool_results"].([]interface{})
	replayedResults, _ := replayed["tool_results"].([]interface{})
	for _, rr := range replayedResults {
		next, ok := rr.(map[string]interface{})
		if !ok {
			continue
		}
		replacedAt := -1
		for i, r := range results {
			if m, ok := r.(map[string]interface{}); ok && m["tool_call_id"] == next["tool_call_id"] {
				setResultChars(result, m, next)
				replacedAt = i
				break
			}
		}
		if replacedAt >= 0 {
			results[replacedAt] = next
		} else {
			results = append(results, next)
		}
	}
	result["tool_results"] = results

	if data, ok := replayed["response_data"].(map[string]interface{}); ok {
		into, _ := result["response_data"].(map[string]interface{})
		if into == nil {
			into = map[string]interface{}{}
			result["response_data"] = into
		}
		for k, v := range data {
			into[k] = v
		}
	}
	if granted, ok := replayed["granted_tools"].([]interface{}); ok && len(granted) > 0 {
		prior, _ := result["granted_tools"].([]interface{})
		result["granted_tools"] = append(prior, granted...)
	}
	if count, ok := replayed["thread_token_count"]; ok {
		result["thread_token_count"] = count
	}
}

// setResultChars keeps result's total_result_chars in step when one call's
// result is replaced by another.
func setResultChars(result, old, next map[string]interface{}) {
	total, ok := result["total_result_chars"].(float64)
	if !ok {
		return
	}
	before, _ := old["content"].(string)
	after, _ := next["content"].(string)
	result["total_result_chars"] = total + float64(len(after)-len(before))
}
