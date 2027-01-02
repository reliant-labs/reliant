package tools

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rctx"
)

type machineCall struct {
	op, user, id, size string
	unattended         bool
}

type fakeMachines struct {
	calls      []machineCall
	activation string
	listErr    error
	// state is cicd's, "suspended" when empty; resized what a resize answers.
	state   string
	resized ResizeOutcome
	// labels are each machine's labels, by id; pools the user's pools.
	labels map[string]map[string]string
	pools  []MachinePoolSummary
	// cards is the approved card (auth.WithApprovedCard) each label or pool
	// write carried, "" for none: the registry refuses a write without one.
	cards []string
	// mode is the owner's approvals setting; modeErr fails its read. standing
	// counts the writes that carried it instead of a card.
	mode     automationpolicy.ApprovalMode
	modeErr  error
	standing int
}

func (f *fakeMachines) recordCard(ctx context.Context) {
	card, _ := auth.ApprovedCardFromContext(ctx)
	f.cards = append(f.cards, card)
	if auth.StandingApprovalFromContext(ctx) {
		f.standing++
	}
}

func (f *fakeMachines) ApprovalMode(context.Context, *db.Chat) (automationpolicy.ApprovalMode, error) {
	return f.mode, f.modeErr
}

func (f *fakeMachines) ListMachines(context.Context, string) ([]MachineSummary, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return []MachineSummary{
		{ID: "cicd-id", Name: "cicd", Type: "managed", State: cmp.Or(f.state, "suspended"), Size: "xl", Labels: f.labels["cicd-id"]},
		{ID: "default-id", Name: "default", Type: "managed", State: "ready", Size: "xl", Labels: f.labels["default-id"], Load: "CPU 98% busy"},
	}, nil
}
func (f *fakeMachines) ListMachinePools(context.Context, string) ([]MachinePoolSummary, error) {
	return f.pools, nil
}
func (f *fakeMachines) SetMachineLabels(ctx context.Context, user, id string, labels map[string]string) error {
	f.recordCard(ctx)
	f.calls = append(f.calls, machineCall{op: "label " + formatLabels(labels), user: user, id: id})
	if f.labels == nil {
		f.labels = map[string]map[string]string{}
	}
	f.labels[id] = labels
	return nil
}
func (f *fakeMachines) PutMachinePool(ctx context.Context, user string, spec MachinePoolSpec) (MachinePoolSummary, error) {
	f.recordCard(ctx)
	f.calls = append(f.calls, machineCall{op: "put " + spec.Name + ": " + describeSpec(spec), user: user})
	return MachinePoolSummary{ID: "pool-" + spec.Name, Spec: spec}, nil
}
func (f *fakeMachines) DeleteMachinePool(ctx context.Context, user, name string) error {
	f.recordCard(ctx)
	f.calls = append(f.calls, machineCall{op: "delete " + name, user: user})
	return nil
}
func (f *fakeMachines) StartMachine(_ context.Context, user, id string, unattended bool) error {
	f.calls = append(f.calls, machineCall{op: "start", user: user, id: id, unattended: unattended})
	return nil
}
func (f *fakeMachines) StopMachine(_ context.Context, user, id string) error {
	f.calls = append(f.calls, machineCall{op: "stop", user: user, id: id})
	return nil
}
func (f *fakeMachines) ResizeMachine(_ context.Context, user, id, size string) (ResizeOutcome, error) {
	f.calls = append(f.calls, machineCall{op: "resize", user: user, id: id, size: size})
	return f.resized, nil
}
func (f *fakeMachines) ActivationMachine(context.Context, string) (string, error) {
	return f.activation, nil
}

func machineToolCtx(exec automationpolicy.Execution) *rctx.ToolContext {
	ctx := rctx.NewToolContext(context.Background(), "chat", "thread", nil, nil)
	ctx.Context = automationpolicy.WithExecution(ctx.Context, exec)
	return ctx
}

func newTestMachineTool(f *fakeMachines) Tool {
	own := "default-id"
	return NewManageMachineTool(triggerCallerStore{chat: &db.Chat{UserID: "owner", ActiveDaemonID: &own}}, f)
}

// A machine that was never created starts as soon as it is resized: the card
// says so before, and the answer says what happened.
func TestManageMachineResizeSaysWhetherTheMachineStarts(t *testing.T) {
	call := ToolCall{ID: "call", Name: ToolManageMachine, Input: `{"machine_id":"cicd-id","action":"resize","size":"2xl"}`}
	approved := automationpolicy.Execution{Approvals: map[string]string{"call": machineApprovalHash("resize", "cicd-id", "2xl")}}
	for _, tc := range []struct {
		state        string
		resized      ResizeOutcome
		card, answer string
	}{
		{"suspended", ResizeAtNextStart, "It takes effect when the machine next starts.", "it takes effect when it next starts."},
		{"failed", ResizeStarting, "and start it now? Compute is billed while it runs.", "is starting now."},
		{"failed", ResizeNotStarted, "and start it now? Compute is billed while it runs.", "Saved, but the machine didn't start."},
	} {
		t.Run(tc.answer, func(t *testing.T) {
			tool := newTestMachineTool(&fakeMachines{state: tc.state, resized: tc.resized})
			preview, ask, err := tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}), call, false)
			require.NoError(t, err)
			require.True(t, ask)
			require.Contains(t, preview.Title, tc.card)

			resp, err := tool.Run(machineToolCtx(approved), call)
			require.NoError(t, err)
			require.False(t, resp.IsError, resp.Content)
			require.Contains(t, resp.Content, tc.answer)
		})
	}
}

// start and resize spend money: they run only with an approval for exactly
// that action, machine and size.
func TestManageMachineCostlyActionsNeedTheirOwnApproval(t *testing.T) {
	for _, tc := range []struct{ input, action, size, title string }{
		{`{"machine_id":"cicd-id","action":"start"}`, "start", "", "Start machine cicd (cicd-id, size xl)"},
		{`{"machine_id":"cicd-id","action":"resize","size":"2xl"}`, "resize", "2xl", "from xl to 2xl"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			f := &fakeMachines{}
			tool := newTestMachineTool(f)
			call := ToolCall{ID: "call", Name: ToolManageMachine, Input: tc.input}
			preview, ask, err := tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}), call, false)
			require.NoError(t, err)
			require.True(t, ask)
			require.Contains(t, preview.Title, tc.title)
			require.Equal(t, machineApprovalHash(tc.action, "cicd-id", tc.size), preview.Hash)

			resp, err := tool.Run(machineToolCtx(automationpolicy.Execution{}), call)
			require.NoError(t, err)
			require.True(t, resp.IsError)
			resp, err = tool.Run(machineToolCtx(automationpolicy.Execution{Approvals: map[string]string{"call": machineApprovalHash(tc.action, "default-id", tc.size)}}), call)
			require.NoError(t, err)
			require.True(t, resp.IsError, "an approval for another machine does not carry over")
			require.Empty(t, f.calls)

			resp, err = tool.Run(machineToolCtx(automationpolicy.Execution{Approvals: map[string]string{"call": preview.Hash}}), call)
			require.NoError(t, err)
			require.False(t, resp.IsError, resp.Content)
			require.Equal(t, []machineCall{{op: tc.action, user: "owner", id: "cicd-id", size: tc.size}}, f.calls)
		})
	}
}

// The owner's approvals setting decides whether an attended change asks: never
// runs it without a card, every other value and an unreadable one ask, and an
// unattended run gains nothing from it.
func TestMachineChangesFollowTheOwnersApprovalsSetting(t *testing.T) {
	calls := []ToolCall{
		{ID: "call", Name: ToolManageMachine, Input: `{"machine_id":"cicd-id","action":"start"}`},
		{ID: "call", Name: ToolManageMachine, Input: `{"machine_id":"cicd-id","action":"resize","size":"2xl"}`},
		{ID: "call", Name: ToolManageMachine, Input: `{"machine_id":"cicd-id","action":"label","labels":{"pool":"pipeline"}}`},
		{ID: "call", Name: ToolManageMachinePool, Input: `{"action":"put","name":"pipeline","max_runs_per_member":24}`},
		{ID: "call", Name: ToolManageMachinePool, Input: `{"action":"delete","name":"pipeline"}`},
	}
	for name, tc := range map[string]struct {
		mode       automationpolicy.ApprovalMode
		err        error
		unattended bool
		runs       bool
	}{
		"never":                {mode: automationpolicy.ApprovalNever, runs: true},
		"skip all":             {mode: automationpolicy.ApprovalSkipAll, runs: true},
		"skip all, unattended": {mode: automationpolicy.ApprovalSkipAll, unattended: true},
		"on capability change": {mode: automationpolicy.ApprovalOnCapabilityChange},
		"always":               {mode: automationpolicy.ApprovalAlways},
		"unreadable":           {mode: automationpolicy.ApprovalNever, err: errors.New("down")},
		"never, unattended":    {mode: automationpolicy.ApprovalNever, unattended: true},
	} {
		for _, call := range calls {
			t.Run(name+" "+call.Input, func(t *testing.T) {
				f := &fakeMachines{mode: tc.mode, modeErr: tc.err, pools: []MachinePoolSummary{pipelinePool()}}
				tool := newTestMachineTool(f)
				if call.Name == ToolManageMachinePool {
					tool = newTestPoolTool(f)
				}
				exec := automationpolicy.Execution{Unattended: tc.unattended}
				_, ask, err := tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(exec), call, tc.unattended)
				if tc.unattended {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
					require.Equal(t, !tc.runs, ask)
				}
				resp, err := tool.Run(machineToolCtx(exec), call)
				require.NoError(t, err)
				require.Equal(t, !tc.runs, resp.IsError, resp.Content)
				if !tc.runs {
					require.Empty(t, f.calls)
					return
				}
				require.Len(t, f.calls, 1)
				require.Len(t, f.cards, f.standing, "a label or pool write carries the owner's standing approval, which the registry requires")
				for _, card := range f.cards {
					require.Empty(t, card, "no card was approved, so none is claimed")
				}
			})
		}
	}
}

func TestManageMachinePreviewRefusesAMachineTheUserDoesNotHave(t *testing.T) {
	tool := newTestMachineTool(&fakeMachines{})
	call := ToolCall{ID: "call", Name: ToolManageMachine, Input: `{"machine_id":"someone-elses","action":"start"}`}
	_, _, err := tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}), call, false)
	require.ErrorContains(t, err, "not one of the user's machines")
}

// stop saves money: no card, but never the machine the run executes on.
func TestManageMachineStopNeedsNoCardButSparesTheRunsOwnMachine(t *testing.T) {
	f := &fakeMachines{}
	tool := newTestMachineTool(f)
	call := ToolCall{ID: "call", Name: ToolManageMachine, Input: `{"machine_id":"cicd-id","action":"stop"}`}
	_, ask, err := tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}), call, false)
	require.NoError(t, err)
	require.False(t, ask)
	resp, err := tool.Run(machineToolCtx(automationpolicy.Execution{}), call)
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)

	resp, err = tool.Run(machineToolCtx(automationpolicy.Execution{}), ToolCall{ID: "call", Name: ToolManageMachine, Input: `{"machine_id":"default-id","action":"stop"}`})
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "would stop this run")
	require.Equal(t, []machineCall{{op: "stop", user: "owner", id: "cicd-id"}}, f.calls)
}

// Unattended: only a start of the machine the run's activation targets.
func TestManageMachineUnattendedStartsOnlyTheActivationsMachine(t *testing.T) {
	f := &fakeMachines{activation: "cicd-id"}
	tool := newTestMachineTool(f)
	unattended := automationpolicy.Execution{Unattended: true, Approvals: map[string]string{"call": "anything"}}
	for _, input := range []string{
		`{"machine_id":"default-id","action":"start"}`,
		`{"machine_id":"cicd-id","action":"stop"}`,
		`{"machine_id":"cicd-id","action":"resize","size":"2xl"}`,
	} {
		call := ToolCall{ID: "call", Name: ToolManageMachine, Input: input}
		_, _, err := tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(unattended), call, true)
		require.Error(t, err, input)
		resp, err := tool.Run(machineToolCtx(unattended), call)
		require.NoError(t, err)
		require.True(t, resp.IsError, input)
	}
	require.Empty(t, f.calls)

	call := ToolCall{ID: "call", Name: ToolManageMachine, Input: `{"machine_id":"cicd-id","action":"start"}`}
	_, ask, err := tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(unattended), call, true)
	require.NoError(t, err)
	require.False(t, ask)
	resp, err := tool.Run(machineToolCtx(unattended), call)
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, []machineCall{{op: "start", user: "owner", id: "cicd-id", unattended: true}}, f.calls)

	f.activation = ""
	_, _, err = tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(unattended), call, true)
	require.Error(t, err, "a run no activation launched may start nothing")
}

func TestManageMachineRejectsMalformedCalls(t *testing.T) {
	tool := newTestMachineTool(&fakeMachines{})
	for _, input := range []string{
		`{"machine_id":"cicd-id","action":"resize"}`,
		`{"machine_id":"cicd-id","action":"resize","size":"huge"}`,
		`{"machine_id":"cicd-id","action":"start","size":"xl"}`,
		`{"machine_id":"","action":"start"}`,
		`{"machine_id":"cicd-id","action":"delete"}`,
	} {
		_, _, err := tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}), ToolCall{ID: "call", Name: ToolManageMachine, Input: input}, false)
		require.Error(t, err, input)
	}
}

func TestMachineToolsRegistered(t *testing.T) {
	factory := NewToolsFactory(nil)
	for _, name := range []string{ToolListMachines, ToolManageMachine} {
		require.NotNil(t, factory.GetToolByName(name, nil))
		require.False(t, NeedsMachine(name), "acts through the control plane, not the run's machine")
	}
	require.Equal(t, PermissionOrchestrator, MinimumPermissionForTool(ToolManageMachine))
	require.NotEmpty(t, UnattendedWithholding(ToolManageMachine))
	require.True(t, (&Capabilities{Unattended: true, UnattendedOptIn: []string{ToolManageMachine}}).withheldUnattended(ToolManageMachine) == "",
		"a step that names manage_machine hands it to its unattended runs")
}

func TestListMachinesMarksTheRunsOwnMachine(t *testing.T) {
	own := "default-id"
	tool := NewListMachinesTool(triggerCallerStore{chat: &db.Chat{UserID: "owner", ActiveDaemonID: &own}}, &fakeMachines{})
	resp, err := tool.Run(machineToolCtx(automationpolicy.Execution{}), ToolCall{ID: "call", Name: ToolListMachines, Input: `{}`})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "cicd (id cicd-id), managed, suspended, xl")
	require.Contains(t, resp.Content, "default (id default-id), managed, ready, xl — this run executes on it\n  now: CPU 98% busy\n")
	require.Equal(t, 1, strings.Count(resp.Content, "now:"), "a machine that reported nothing has no line")
}

// A run whose workflow pins `daemon: cicd` executes there, whatever the
// chat's own machine is: list_machines marks cicd, and stop spares cicd.
// The selector may name the machine by id or by name.
func TestRunMachineFollowsTheRunsDaemonOverride(t *testing.T) {
	own := "default-id"
	store := triggerCallerStore{chat: &db.Chat{UserID: "owner", ActiveDaemonID: &own}}
	for _, sel := range []rctx.RunMachine{{ID: "cicd-id"}, {Name: "cicd"}, {Name: "cicd-id"}} {
		t.Run(sel.ID+sel.Name, func(t *testing.T) {
			ctx := machineToolCtx(automationpolicy.Execution{})
			ctx.RunMachine = sel
			resp, err := NewListMachinesTool(store, &fakeMachines{}).Run(ctx, ToolCall{ID: "call", Name: ToolListMachines, Input: `{}`})
			require.NoError(t, err)
			require.Contains(t, resp.Content, "cicd (id cicd-id), managed, suspended, xl — this run executes on it")
			require.NotContains(t, resp.Content, "default (id default-id), managed, ready, xl — this run executes on it")

			f := &fakeMachines{}
			resp, err = NewManageMachineTool(store, f).Run(ctx, ToolCall{ID: "call", Name: ToolManageMachine, Input: `{"machine_id":"cicd-id","action":"stop"}`})
			require.NoError(t, err)
			require.True(t, resp.IsError, resp.Content)
			require.Contains(t, resp.Content, "would stop this run")
			for _, c := range f.calls {
				require.NotEqual(t, "stop", c.op)
			}
		})
	}
}

// A selector naming the run's machine by name needs the machine list to
// resolve; when listing fails, stop changes nothing rather than guess.
func TestStopRefusesWhenTheRunsMachineNameCannotBeResolved(t *testing.T) {
	ctx := machineToolCtx(automationpolicy.Execution{})
	ctx.RunMachine = rctx.RunMachine{Name: "cicd"}
	f := &fakeMachines{listErr: errors.New("control plane unavailable")}
	resp, err := newTestMachineTool(f).Run(ctx, ToolCall{ID: "call", Name: ToolManageMachine, Input: `{"machine_id":"cicd-id","action":"stop"}`})
	require.NoError(t, err)
	require.True(t, resp.IsError, resp.Content)
	require.Contains(t, resp.Content, "Nothing changed")
	require.Empty(t, f.calls)
}
