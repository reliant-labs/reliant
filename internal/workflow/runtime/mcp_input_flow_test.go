// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/toolinput"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

const inputTestState = "opaque-vendor-request-state"

func googleInput(tool string) *toolinput.InputRequired {
	return &toolinput.InputRequired{
		Source:       toolinput.SourceVendor,
		Integration:  "google_drive",
		Tool:         tool,
		Key:          "approval_choice",
		Title:        "Google Drive: Allow creating a file?",
		BodyMarkdown: "Create **report.txt** in My Drive",
		Options: toolinput.OptionsFromChoices(
			[]string{"ALLOW_ONCE", "ALLOW_TOOL_ALWAYS", "DENY_ONCE"},
			[]string{"Allow once", "Always allow this tool", "Don't allow"},
		),
		RequestState: inputTestState,
	}
}

func confirmInput(tool string) *toolinput.InputRequired {
	return &toolinput.InputRequired{
		Source:       toolinput.SourceReliant,
		Integration:  "attio",
		Tool:         tool,
		Key:          "confirm",
		Title:        "Attio: Create record",
		BodyMarkdown: "```json\n{\"name\":\"Acme\"}\n```",
		Options:      []toolinput.Option{{Value: "ALLOW_ONCE", Label: "Allow once"}, {Value: "DENY_ONCE", Label: "Don't allow", Denies: true}},
		RequestState: toolinput.ArgsHash(tool, map[string]any{"name": "Acme"}),
	}
}

// pausedBatch is an ExecuteTools result whose calls in paused answered
// input_required (as the activity reports them) and whose others ran.
func pausedBatch(ran []string, paused map[string]*toolinput.InputRequired) map[string]interface{} {
	var results []interface{}
	for _, id := range ran {
		results = append(results, map[string]interface{}{"tool_call_id": id, "name": "read_file", "content": "ran " + id})
	}
	byID := map[string]interface{}{}
	for id, ir := range paused {
		results = append(results, map[string]interface{}{"tool_call_id": id, "name": ir.Tool, "content": "Waiting for approval"})
		byID[id] = toolinput.Encode(ir)[toolinput.MetadataKey]
	}
	out := map[string]interface{}{"tool_results": results, "response_data": map[string]interface{}{}, "total_result_chars": 100}
	if len(byID) > 0 {
		out["response_data"].(map[string]interface{})[types.InputRequiredResponseKey] = byID
	}
	return out
}

func doneBatch(ids ...string) map[string]interface{} {
	var results []interface{}
	for _, id := range ids {
		results = append(results, map[string]interface{}{"tool_call_id": id, "name": "google_drive__create_file", "content": "replayed " + id})
	}
	return map[string]interface{}{"tool_results": results, "response_data": map[string]interface{}{}, "thread_token_count": 42}
}

// inputHarness runs executeWithInputRequired over a batch, with fake
// ExecuteTools / ApprovalCreate / ApprovalResolve activities.
type inputHarness struct {
	t          *testing.T
	env        *testsuite.TestWorkflowEnvironment
	mu         sync.Mutex
	executes   []types.ActivityInput
	creates    []map[string]interface{}
	resolves   []map[string]interface{}
	unattended bool
	cancelAt   time.Duration
}

func newInputHarness(t *testing.T, execute func(n int, in types.ActivityInput) map[string]interface{}) *inputHarness {
	h := &inputHarness{t: t}
	var suite temporaltest.WorkflowTestSuite
	h.env = suite.NewTestWorkflowEnvironment()
	h.env.RegisterActivityWithOptions(func(_ context.Context, in types.ActivityInput) (map[string]interface{}, error) {
		h.mu.Lock()
		h.executes = append(h.executes, in)
		n := len(h.executes)
		h.mu.Unlock()
		return execute(n, in), nil
	}, activity.RegisterOptions{Name: "ExecuteTools"})
	h.env.RegisterActivityWithOptions(func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.creates = append(h.creates, in)
		// Per call, so cards raised together are named in any order.
		round := 0
		for _, c := range h.creates {
			if c["tool_call_id"] == in["tool_call_id"] {
				round++
			}
		}
		return map[string]interface{}{"approval_id": fmt.Sprintf("approval-%s-%d", in["tool_call_id"], round)}, nil
	}, activity.RegisterOptions{Name: "ApprovalCreate"})
	h.env.RegisterActivityWithOptions(func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.resolves = append(h.resolves, in)
		return map[string]interface{}{"success": true}, nil
	}, activity.RegisterOptions{Name: "ApprovalResolve"})
	return h
}

// signal answers approval id at workflow time at.
func (h *inputHarness) signal(at time.Duration, id string, decision map[string]interface{}) {
	h.env.RegisterDelayedCallback(func() { h.env.SignalWorkflow("signal.approval."+id, decision) }, at)
}

func (h *inputHarness) run(calls ...*pb.ToolCallMsg) (map[string]interface{}, error) {
	h.env.ExecuteWorkflow(func(ctx workflow.Context) (map[string]interface{}, error) {
		child, cancel := workflow.WithCancel(ctx)
		if h.cancelAt > 0 {
			workflow.Go(ctx, func(g workflow.Context) { _ = workflow.Sleep(g, h.cancelAt); cancel() })
		}
		ac := workflow.WithActivityOptions(child, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
		node := &pb.Node{Id: "tools", Args: &pb.Node_ExecuteTools{ExecuteTools: &pb.ExecuteToolsArgs{ResolvedToolCalls: calls}}}
		var out map[string]interface{}
		err := executeWithInputRequired(ctx, ac, types.RuntimeContext{ChatID: "chat", Thread: "thread", StepID: "agent"}, node, h.unattended).Get(ctx, &out)
		return out, err
	})
	if err := h.env.GetWorkflowError(); err != nil {
		return nil, err
	}
	var out map[string]interface{}
	require.NoError(h.t, h.env.GetWorkflowResult(&out))
	return out, nil
}

func resultFor(t *testing.T, out map[string]interface{}, id string) map[string]interface{} {
	t.Helper()
	results, _ := out["tool_results"].([]interface{})
	for _, r := range results {
		if m := r.(map[string]interface{}); m["tool_call_id"] == id {
			return m
		}
	}
	t.Fatalf("no tool result for %s in %v", id, out["tool_results"])
	return nil
}

// requireNoRequestState fails when v, serialized, carries the vendor's
// request state.
func requireNoRequestState(t *testing.T, v interface{}, where string) {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	require.NotContains(t, string(b), inputTestState, where)
	require.NotContains(t, string(b), types.InputRequiredResponseKey, where)
}

// Each card outcome maps to the decision the paused call is replayed with
// (design §5.4), for the vendor's elicitation and Reliant's confirm alike.
func TestInputRequiredReplaysWithTheDecision(t *testing.T) {
	const tool = "google_drive__create_file"
	for _, tc := range []struct {
		name   string
		input  *toolinput.InputRequired
		signal map[string]interface{} // nil: nobody answers before the timeout
		want   toolinput.Decision
	}{
		{name: "vendor approve with an allow value", input: googleInput(tool), signal: map[string]interface{}{"status": "approved", "action_taken": "ALLOW_ONCE"}, want: toolinput.Decision{Action: toolinput.ActionAccept, Value: "ALLOW_ONCE"}},
		{name: "vendor approve always", input: googleInput(tool), signal: map[string]interface{}{"status": "approved", "action_taken": "ALLOW_TOOL_ALWAYS"}, want: toolinput.Decision{Action: toolinput.ActionAccept, Value: "ALLOW_TOOL_ALWAYS"}},
		{name: "old client approve with no value", input: googleInput(tool), signal: map[string]interface{}{"status": "approved"}, want: toolinput.Decision{Action: toolinput.ActionAccept, Value: "ALLOW_ONCE"}},
		{name: "deny with a deny value", input: googleInput(tool), signal: map[string]interface{}{"status": "denied", "action_taken": "DENY_ONCE"}, want: toolinput.Decision{Action: toolinput.ActionAccept, Value: "DENY_ONCE"}},
		{name: "deny with no value", input: googleInput(tool), signal: map[string]interface{}{"status": "denied"}, want: toolinput.Decision{Action: toolinput.ActionDecline}},
		{name: "timeout", input: googleInput(tool), want: toolinput.Decision{Action: toolinput.ActionCancel}},
		{name: "reliant confirm approved", input: confirmInput(tool), signal: map[string]interface{}{"status": "approved", "action_taken": "ALLOW_ONCE"}, want: toolinput.Decision{Action: toolinput.ActionAccept, Value: "ALLOW_ONCE"}},
		{name: "reliant confirm denied", input: confirmInput(tool), signal: map[string]interface{}{"status": "denied", "action_taken": "DENY_ONCE"}, want: toolinput.Decision{Action: toolinput.ActionAccept, Value: "DENY_ONCE"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newInputHarness(t, func(n int, in types.ActivityInput) map[string]interface{} {
				if n == 1 {
					return pausedBatch([]string{"x"}, map[string]*toolinput.InputRequired{"g": tc.input})
				}
				return doneBatch("g")
			})
			if tc.signal != nil {
				h.signal(time.Second, "approval-g-1", tc.signal)
			}
			out, err := h.run(
				&pb.ToolCallMsg{Id: "x", Name: "read_file", Input: `{"path":"a"}`},
				&pb.ToolCallMsg{Id: "g", Name: tool, Input: `{"name":"report.txt"}`},
			)
			require.NoError(t, err)

			require.Len(t, h.executes, 2, "the batch, then the paused call's replay")
			require.True(t, h.executes[0].Runtime.CollectsInputRequired)
			require.Empty(t, h.executes[0].Runtime.InputResumes)
			replay := h.executes[1]
			require.True(t, replay.Runtime.CollectsInputRequired)
			calls := replay.Node.GetExecuteTools().GetResolvedToolCalls()
			require.Len(t, calls, 1, "only the paused call is replayed")
			require.Equal(t, "g", calls[0].GetId())
			require.Equal(t, `{"name":"report.txt"}`, calls[0].GetInput(), "the identical input")
			require.Equal(t, map[string]*toolinput.Resume{"g": {
				Source: tc.input.Source, RequestState: tc.input.RequestState, Key: tc.input.Key, Decision: tc.want, Round: 1,
			}}, replay.Runtime.InputResumes)

			require.Len(t, h.creates, 1)
			card := h.creates[0]
			require.Equal(t, "g", card["tool_call_id"])
			require.Equal(t, tool, card["tool_name"])
			require.Equal(t, tc.input.Title, card["title"])
			require.Equal(t, tc.input.BodyMarkdown, card["body_markdown"])
			require.Len(t, card["options"], len(tc.input.Options))
			require.NotContains(t, card, "batch_id")
			requireNoRequestState(t, card, "the card never carries the request state")
			if tc.signal == nil {
				require.Len(t, h.resolves, 1)
				require.Equal(t, "timeout", h.resolves[0]["status"])
			}

			require.Equal(t, "replayed g", resultFor(t, out, "g")["content"])
			require.Equal(t, "ran x", resultFor(t, out, "x")["content"])
			require.EqualValues(t, 42, out["thread_token_count"])
			requireNoRequestState(t, out, "the result never carries the request state")
		})
	}
}

// An unattended run shows no card and never replays: the paused call is
// answered as needing a person's approval.
func TestInputRequiredUnattendedRaisesNoCard(t *testing.T) {
	h := newInputHarness(t, func(int, types.ActivityInput) map[string]interface{} {
		return pausedBatch(nil, map[string]*toolinput.InputRequired{"g": googleInput("google_drive__create_file")})
	})
	h.unattended = true
	out, err := h.run(&pb.ToolCallMsg{Id: "g", Name: "google_drive__create_file", Input: `{}`})
	require.NoError(t, err)
	require.Empty(t, h.creates)
	require.Len(t, h.executes, 1)
	g := resultFor(t, out, "g")
	require.Equal(t, inputRequiredUnattendedContent, g["content"])
	require.Equal(t, true, g["is_error"])
	requireNoRequestState(t, out, "an unanswered pause leaves no request state")
}

// A call that keeps pausing asks for at most 3 cards; the pause after the
// third replay is answered with an error.
func TestInputRequiredStopsAfterThreeRounds(t *testing.T) {
	h := newInputHarness(t, func(int, types.ActivityInput) map[string]interface{} {
		return pausedBatch(nil, map[string]*toolinput.InputRequired{"g": googleInput("google_drive__create_file")})
	})
	for i := 1; i <= 3; i++ {
		h.signal(time.Duration(i)*time.Second, fmt.Sprintf("approval-g-%d", i), map[string]interface{}{"status": "approved", "action_taken": "ALLOW_ONCE"})
	}
	out, err := h.run(&pb.ToolCallMsg{Id: "g", Name: "google_drive__create_file", Input: `{}`})
	require.NoError(t, err)
	require.Len(t, h.creates, 3)
	require.Len(t, h.executes, 4, "the batch and three replays")
	for round := 1; round <= 3; round++ {
		require.Equal(t, round, h.executes[round].Runtime.InputResumes["g"].Round)
	}
	g := resultFor(t, out, "g")
	require.Equal(t, inputRequiredRoundsContent, g["content"])
	require.Equal(t, true, g["is_error"])
	requireNoRequestState(t, out, "the stopped call leaves no request state")
}

// A turn's paused calls raise their cards together, as one batch, and are
// replayed together, each with its own decision.
func TestInputRequiredBatchesCards(t *testing.T) {
	h := newInputHarness(t, func(n int, in types.ActivityInput) map[string]interface{} {
		if n == 1 {
			return pausedBatch(nil, map[string]*toolinput.InputRequired{"a": googleInput("google_drive__create_file"), "b": confirmInput("attio__create_record")})
		}
		return doneBatch("a", "b")
	})
	h.env.RegisterDelayedCallback(func() {
		h.mu.Lock()
		require.Len(t, h.creates, 2, "both cards exist before either is decided")
		h.mu.Unlock()
		h.env.SignalWorkflow("signal.approval.approval-a-1", map[string]interface{}{"status": "approved", "action_taken": "ALLOW_ONCE"})
		h.env.SignalWorkflow("signal.approval.approval-b-1", map[string]interface{}{"status": "denied"})
	}, time.Second)
	out, err := h.run(
		&pb.ToolCallMsg{Id: "a", Name: "google_drive__create_file", Input: `{}`},
		&pb.ToolCallMsg{Id: "b", Name: "attio__create_record", Input: `{"name":"Acme"}`},
	)
	require.NoError(t, err)
	require.Len(t, h.creates, 2)
	batch, _ := h.creates[0]["batch_id"].(string)
	require.NotEmpty(t, batch)
	require.Equal(t, batch, h.creates[1]["batch_id"])
	require.Len(t, h.executes, 2, "one replay for both calls")
	resumes := h.executes[1].Runtime.InputResumes
	require.Equal(t, toolinput.Decision{Action: toolinput.ActionAccept, Value: "ALLOW_ONCE"}, resumes["a"].Decision)
	require.Equal(t, toolinput.Decision{Action: toolinput.ActionDecline}, resumes["b"].Decision)
	require.Len(t, h.executes[1].Node.GetExecuteTools().GetResolvedToolCalls(), 2)
	require.Equal(t, "replayed a", resultFor(t, out, "a")["content"])
	require.Equal(t, "replayed b", resultFor(t, out, "b")["content"])
}

// A run cancelled while it waits closes its card as interrupted and settles
// with the cancellation; nothing is replayed.
func TestInputRequiredInterruptedClosesTheCard(t *testing.T) {
	h := newInputHarness(t, func(int, types.ActivityInput) map[string]interface{} {
		return pausedBatch(nil, map[string]*toolinput.InputRequired{"g": googleInput("google_drive__create_file")})
	})
	h.cancelAt = time.Second
	_, err := h.run(&pb.ToolCallMsg{Id: "g", Name: "google_drive__create_file", Input: `{}`})
	require.Error(t, err)
	require.Len(t, h.executes, 1)
	require.Len(t, h.creates, 1)
	var statuses []string
	for _, r := range h.resolves {
		statuses = append(statuses, fmt.Sprint(r["status"]))
	}
	require.Contains(t, statuses, "interrupted")
}

// A batch with no paused call returns the ExecuteTools result as it is.
func TestInputRequiredNoPausePassesThrough(t *testing.T) {
	h := newInputHarness(t, func(int, types.ActivityInput) map[string]interface{} {
		return pausedBatch([]string{"x"}, nil)
	})
	out, err := h.run(&pb.ToolCallMsg{Id: "x", Name: "read_file", Input: `{}`})
	require.NoError(t, err)
	require.Len(t, h.executes, 1)
	require.Empty(t, h.creates)
	require.Equal(t, "ran x", resultFor(t, out, "x")["content"])
}

// A history recorded before integrationInputRequiredChangeID runs the batch
// the old way: the activity is not asked to collect pauses, so it answers a
// paused call itself, and no card is raised.
func TestInputRequiredVersionGate(t *testing.T) {
	h := newInputHarness(t, func(int, types.ActivityInput) map[string]interface{} {
		return doneBatch("g")
	})
	h.env.OnGetVersion(integrationInputRequiredChangeID, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	out, err := h.run(&pb.ToolCallMsg{Id: "g", Name: "google_drive__create_file", Input: `{}`})
	require.NoError(t, err)
	require.Len(t, h.executes, 1)
	require.False(t, h.executes[0].Runtime.CollectsInputRequired)
	require.Empty(t, h.creates)
	require.Equal(t, "replayed g", resultFor(t, out, "g")["content"])
}
