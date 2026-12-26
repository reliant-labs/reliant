package tools

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

func pipelinePool() MachinePoolSummary {
	return MachinePoolSummary{ID: "pool-pipeline", Spec: MachinePoolSpec{Name: "pipeline", Selector: map[string]string{"pool": "pipeline"}, MaxRunsPerMember: 8, MemberIdleTimeout: "10m"},
		Members: []MachinePoolMember{{ID: "default-id", Name: "default", State: "connected"}}}
}

// label changes which pools a machine is in, so it runs only with an
// approval for exactly the resulting label set, and the card says which
// pools it joins and leaves.
func TestManageMachineLabelNeedsACardForTheExactResult(t *testing.T) {
	f := &fakeMachines{labels: map[string]map[string]string{"cicd-id": {"team": "infra", "old": "x"}}, pools: []MachinePoolSummary{pipelinePool()}}
	tool := newTestMachineTool(f)
	call := ToolCall{ID: "call", Name: ToolManageMachine, Input: `{"machine_id":"cicd-id","action":"label","labels":{"pool":"pipeline"},"remove":["old"]}`}
	preview, ask, err := tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}), call, false)
	require.NoError(t, err)
	require.True(t, ask)
	require.Contains(t, preview.Title, "Set the labels of machine cicd (cicd-id) to: pool=pipeline, team=infra (now: old=x, team=infra)")
	require.Contains(t, preview.Title, "It joins machine pool(s): pipeline; it leaves: none")
	require.Equal(t, labelApprovalHash("owner", "cicd-id", map[string]string{"pool": "pipeline", "team": "infra"}, []string{"pipeline"}, nil), preview.Hash)

	// No approval, or one for another label set, runs nothing.
	resp, err := tool.Run(machineToolCtx(automationpolicy.Execution{}), call)
	require.NoError(t, err)
	require.True(t, resp.IsError)
	other := labelApprovalHash("owner", "cicd-id", map[string]string{"pool": "gate", "team": "infra"}, nil, nil)
	resp, err = tool.Run(machineToolCtx(automationpolicy.Execution{Approvals: map[string]string{"call": other}}), call)
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Empty(t, f.calls)

	resp, err = tool.Run(machineToolCtx(automationpolicy.Execution{Approvals: map[string]string{"call": preview.Hash}}), call)
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, []machineCall{{op: "label pool=pipeline, team=infra", user: "owner", id: "cicd-id"}}, f.calls)
	require.Equal(t, []string{"call"}, f.cards, "the write carries the card the person approved, which the registry requires")

	// Applied: the same call is now a no-op, with no card.
	_, ask, err = tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}), call, false)
	require.NoError(t, err)
	require.False(t, ask)
}

// The label card names the pools the machine joins and leaves, and its
// approval is bound to them: a pool whose selector changed after the card
// would move the machine somewhere nobody approved, so the apply is refused.
func TestManageMachineLabelRefusedWhenItsPoolMovesChangedAfterApproval(t *testing.T) {
	f := &fakeMachines{pools: []MachinePoolSummary{pipelinePool()}}
	tool := newTestMachineTool(f)
	call := ToolCall{ID: "call", Name: ToolManageMachine, Input: `{"machine_id":"cicd-id","action":"label","labels":{"pool":"pipeline"}}`}
	preview, ask, err := tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}), call, false)
	require.NoError(t, err)
	require.True(t, ask)
	require.Contains(t, preview.Title, "It joins machine pool(s): pipeline; it leaves: none")

	// After approval, another pool starts selecting the same label.
	gate := MachinePoolSummary{ID: "pool-gate", Spec: MachinePoolSpec{Name: "gate", Selector: map[string]string{"pool": "pipeline"}, MemberIdleTimeout: "10m"}}
	f.pools = []MachinePoolSummary{pipelinePool(), gate}
	approved := machineToolCtx(automationpolicy.Execution{Approvals: map[string]string{"call": preview.Hash}})
	resp, err := tool.Run(approved, call)
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "changed since you approved (now it joins: pipeline, gate;")
	require.Contains(t, resp.Content, "ask again")
	require.Empty(t, f.calls)

	f.pools = []MachinePoolSummary{pipelinePool()}
	resp, err = tool.Run(approved, call)
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, []machineCall{{op: "label pool=pipeline", user: "owner", id: "cicd-id"}}, f.calls)
}

// Labels the registry would refuse are refused before a card is raised, and
// labelling is never unattended.
func TestManageMachineLabelRefusals(t *testing.T) {
	f := &fakeMachines{}
	tool := newTestMachineTool(f)
	for _, input := range []string{
		`{"machine_id":"cicd-id","action":"label"}`,
		`{"machine_id":"cicd-id","action":"label","labels":{"Pool":"x"}}`,
		`{"machine_id":"cicd-id","action":"label","labels":{"pool":"a"},"remove":["pool"]}`,
		`{"machine_id":"cicd-id","action":"label","labels":{"pool":"a"},"size":"xl"}`,
		`{"machine_id":"cicd-id","action":"start","labels":{"pool":"a"}}`,
		`{"machine_id":"someone-elses","action":"label","labels":{"pool":"a"}}`,
	} {
		_, _, err := tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}), ToolCall{ID: "call", Name: ToolManageMachine, Input: input}, false)
		require.Error(t, err, input)
	}
	unattended := automationpolicy.Execution{Unattended: true, Approvals: map[string]string{"call": "anything"}}
	call := ToolCall{ID: "call", Name: ToolManageMachine, Input: `{"machine_id":"cicd-id","action":"label","labels":{"pool":"pipeline"}}`}
	_, _, err := tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(unattended), call, true)
	require.ErrorContains(t, err, "unattended runs cannot label machines")
	resp, err := tool.Run(machineToolCtx(unattended), call)
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Empty(t, f.calls)
}

func newTestPoolTool(f *fakeMachines) Tool {
	own := "default-id"
	return NewManageMachinePoolTool(triggerCallerStore{chat: &db.Chat{UserID: "owner", ActiveDaemonID: &own}}, f)
}

// put creates or changes a pool: the card shows the full resulting
// definition and its members, and the approval binds to exactly that
// definition and to the pool as it was when the card was raised.
func TestManageMachinePoolPutNeedsACardForTheExactDefinition(t *testing.T) {
	f := &fakeMachines{labels: map[string]map[string]string{"cicd-id": {"pool": "gate"}}, pools: []MachinePoolSummary{pipelinePool()}}
	tool := newTestPoolTool(f)

	create := ToolCall{ID: "call", Name: ToolManageMachinePool, Input: `{"action":"put","name":"gate","max_runs_per_member":1}`}
	preview, ask, err := tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}), create, false)
	require.NoError(t, err)
	require.True(t, ask)
	require.Contains(t, preview.Title, "Create machine pool gate: selector pool=gate; max_runs_per_member 1")
	require.Contains(t, preview.Title, "member_idle_timeout 10m")
	require.Contains(t, preview.Title, "Members: cicd (cicd-id)")

	change := ToolCall{ID: "call", Name: ToolManageMachinePool, Input: `{"action":"put","name":"pipeline","max_runs_per_member":24}`}
	card, ask, err := tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}), change, false)
	require.NoError(t, err)
	require.True(t, ask)
	require.Contains(t, card.Title, "Change machine pool pipeline (id pool-pipeline): max_runs_per_member 8 -> 24.")
	require.Contains(t, card.Title, "selector pool=pipeline", "an omitted field keeps its current value")
	require.NotEqual(t, preview.Hash, card.Hash)

	resp, err := tool.Run(machineToolCtx(automationpolicy.Execution{Approvals: map[string]string{"call": preview.Hash}}), change)
	require.NoError(t, err)
	require.True(t, resp.IsError, "another call's approval does not carry over")
	// The pool changed after the card: its approval no longer applies.
	moved := pipelinePool()
	moved.Spec.MemberIdleTimeout = "20m"
	f.pools = []MachinePoolSummary{moved}
	resp, err = tool.Run(machineToolCtx(automationpolicy.Execution{Approvals: map[string]string{"call": card.Hash}}), change)
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Empty(t, f.calls)

	f.pools = []MachinePoolSummary{pipelinePool()}
	resp, err = tool.Run(machineToolCtx(automationpolicy.Execution{Approvals: map[string]string{"call": card.Hash}}), change)
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.Len(t, f.calls, 1)
	require.Contains(t, f.calls[0].op, "put pipeline: selector pool=pipeline; max_runs_per_member 24")
	require.Equal(t, []string{"call"}, f.cards, "the write carries the card the person approved, which the registry requires")

	// A put that changes nothing needs no card.
	_, ask, err = tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}),
		ToolCall{ID: "call", Name: ToolManageMachinePool, Input: `{"action":"put","name":"pipeline","max_runs_per_member":8}`}, false)
	require.NoError(t, err)
	require.False(t, ask)
}

// A pool approval is bound to the members its card showed: a machine
// labelled into or out of the pool after the card was approved refuses the
// apply, for put and for delete, until the card is asked again.
func TestManageMachinePoolRefusedWhenMembersChangedAfterApproval(t *testing.T) {
	f := &fakeMachines{labels: map[string]map[string]string{"cicd-id": {"pool": "gate"}}}
	tool := newTestPoolTool(f)
	put := ToolCall{ID: "call", Name: ToolManageMachinePool, Input: `{"action":"put","name":"gate","max_runs_per_member":1}`}
	card, ask, err := tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}), put, false)
	require.NoError(t, err)
	require.True(t, ask)
	require.Contains(t, card.Title, "Members: cicd (cicd-id).")
	approved := machineToolCtx(automationpolicy.Execution{Approvals: map[string]string{"call": card.Hash}})

	// A machine is labelled into the pool after approval.
	f.labels["default-id"] = map[string]string{"pool": "gate"}
	resp, err := tool.Run(approved, put)
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "The pool's members changed since you approved (now: cicd-id, default-id); ask again")
	// ...or the approved one is labelled out of it.
	f.labels = map[string]map[string]string{}
	resp, err = tool.Run(approved, put)
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "The pool's members changed since you approved (now: none)")
	require.Empty(t, f.calls)

	// The members the card showed: it applies.
	f.labels = map[string]map[string]string{"cicd-id": {"pool": "gate"}}
	resp, err = tool.Run(approved, put)
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.Len(t, f.calls, 1)

	// delete names the pool's members too.
	f.calls = nil
	f.pools = []MachinePoolSummary{pipelinePool()}
	del := ToolCall{ID: "call", Name: ToolManageMachinePool, Input: `{"action":"delete","name":"pipeline"}`}
	card, _, err = tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}), del, false)
	require.NoError(t, err)
	moved := pipelinePool()
	moved.Members = append(moved.Members, MachinePoolMember{ID: "cicd-id", Name: "cicd"})
	f.pools = []MachinePoolSummary{moved}
	resp, err = tool.Run(machineToolCtx(automationpolicy.Execution{Approvals: map[string]string{"call": card.Hash}}), del)
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "members changed since you approved")
	require.Empty(t, f.calls)
}

func TestManageMachinePoolDeleteAndRefusals(t *testing.T) {
	f := &fakeMachines{pools: []MachinePoolSummary{pipelinePool()}}
	tool := newTestPoolTool(f)
	del := ToolCall{ID: "call", Name: ToolManageMachinePool, Input: `{"action":"delete","name":"pipeline"}`}
	card, ask, err := tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}), del, false)
	require.NoError(t, err)
	require.True(t, ask)
	require.Contains(t, card.Title, "Delete machine pool pipeline (id pool-pipeline)?")
	resp, err := tool.Run(machineToolCtx(automationpolicy.Execution{Approvals: map[string]string{"call": card.Hash}}), del)
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, []machineCall{{op: "delete pipeline", user: "owner"}}, f.calls)
	require.Equal(t, []string{"call"}, f.cards, "the write carries the card the person approved, which the registry requires")

	for _, input := range []string{
		`{"action":"delete","name":"nope"}`,
		`{"action":"delete","name":"pipeline","max_runs_per_member":1}`,
		`{"action":"put","name":"Bad Name"}`,
		`{"action":"put","name":"p","selector":{"Pool":"x"}}`,
		`{"action":"put","name":"p","member_idle_timeout":"1s"}`,
		`{"action":"put","name":"p","min_members":3,"max_members":1}`,
		`{"action":"put","name":"p","member_size":"huge"}`,
		`{"action":"rename","name":"p"}`,
		`{"action":"put","name":"p","unknown":1}`,
	} {
		_, _, err := tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}), ToolCall{ID: "call", Name: ToolManageMachinePool, Input: input}, false)
		require.Error(t, err, input)
	}

	unattended := automationpolicy.Execution{Unattended: true, Approvals: map[string]string{"call": card.Hash}}
	_, _, err = tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(unattended), del, true)
	require.ErrorContains(t, err, "unattended runs cannot define or delete machine pools")
	f.calls = nil
	resp, err = tool.Run(machineToolCtx(unattended), del)
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Empty(t, f.calls)
}

func TestMachinePoolToolRegistered(t *testing.T) {
	factory := NewToolsFactory(nil)
	require.NotNil(t, factory.GetToolByName(ToolManageMachinePool, nil))
	require.False(t, NeedsMachine(ToolManageMachinePool))
	require.Equal(t, PermissionOrchestrator, MinimumPermissionForTool(ToolManageMachinePool))
	require.NotEmpty(t, UnattendedWithholding(ToolManageMachinePool))
}

// list_machines shows each machine's labels and pools, and every pool's
// definition and members.
func TestListMachinesShowsLabelsAndPools(t *testing.T) {
	own := "default-id"
	f := &fakeMachines{labels: map[string]map[string]string{"default-id": {"pool": "pipeline"}}, pools: []MachinePoolSummary{pipelinePool()}}
	resp, err := NewListMachinesTool(triggerCallerStore{chat: &db.Chat{UserID: "owner", ActiveDaemonID: &own}}, f).
		Run(machineToolCtx(automationpolicy.Execution{}), ToolCall{ID: "call", Name: ToolListMachines, Input: `{}`})
	require.NoError(t, err)
	require.Contains(t, resp.Content, "labels: pool=pipeline; pools: none")
	require.Contains(t, resp.Content, "- pipeline (id pool-pipeline): selector pool=pipeline; max_runs_per_member 8")
	require.Contains(t, resp.Content, "members: default (id default-id, connected, 0 live run(s))")
}

// reserved_slots and reserved_min_priority are part of the definition the
// card shows and the hash binds; an omitted one keeps the pool's value, and
// a reservation the registry would refuse is refused before any card.
func TestManageMachinePoolReservedSlots(t *testing.T) {
	f := &fakeMachines{labels: map[string]map[string]string{"cicd-id": {"pool": "pipeline"}}, pools: []MachinePoolSummary{pipelinePool()}}
	tool := newTestPoolTool(f)
	prepare := func(input string) (ActivationPreview, bool, error) {
		return tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}),
			ToolCall{ID: "call", Name: ToolManageMachinePool, Input: input}, false)
	}

	card, ask, err := prepare(`{"action":"put","name":"pipeline","reserved_slots":2,"reserved_min_priority":10}`)
	require.NoError(t, err)
	require.True(t, ask)
	require.Contains(t, card.Title, "reserved_slots 0 -> 2; reserved_min_priority 0 -> 10")
	require.Contains(t, card.Title, "reserved_slots 2 of each member's slots for runs of placement priority >= 10")

	resp, err := tool.Run(machineToolCtx(automationpolicy.Execution{Approvals: map[string]string{"call": card.Hash}}),
		ToolCall{ID: "call", Name: ToolManageMachinePool, Input: `{"action":"put","name":"pipeline","reserved_slots":2,"reserved_min_priority":10}`})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.Len(t, f.calls, 1)
	require.Contains(t, f.calls[0].op, "reserved_slots 2 of each member's slots for runs of placement priority >= 10")

	// An omitted field keeps the pool's value.
	reserved := pipelinePool()
	reserved.Spec.ReservedSlots, reserved.Spec.ReservedMinPriority = 2, 10
	f.pools = []MachinePoolSummary{reserved}
	card, ask, err = prepare(`{"action":"put","name":"pipeline","max_runs_per_member":12}`)
	require.NoError(t, err)
	require.True(t, ask)
	require.Contains(t, card.Title, "Result: selector pool=pipeline; max_runs_per_member 12 (0 is no limit); reserved_slots 2 of each member's slots for runs of placement priority >= 10")

	for input, want := range map[string]string{
		`{"action":"put","name":"pipeline","reserved_slots":8}`:                                     "must be below max_runs_per_member (8)",
		`{"action":"put","name":"pipeline","max_runs_per_member":0}`:                                "needs max_runs_per_member",
		`{"action":"put","name":"pipeline","reserved_min_priority":0}`:                              "reserved_min_priority of at least 1",
		`{"action":"delete","name":"pipeline","reserved_slots":1}`:                                  "delete accepts only name",
		`{"action":"put","name":"pipeline","reserved_slots":1,"reserved_min_priority":10000000000}`: "reserved_min_priority must be between",
	} {
		_, _, err := prepare(input)
		require.ErrorContains(t, err, want, input)
	}
}

func TestManageMachinePoolMemberLimits(t *testing.T) {
	none := 0
	stored := pipelinePool()
	stored.Spec.MemberLimits = map[string]core.MachinePoolMemberLimit{"gone-id": {MaxRuns: 3}}
	f := &fakeMachines{labels: map[string]map[string]string{"cicd-id": {"pool": "pipeline"}}, pools: []MachinePoolSummary{stored}}
	tool := newTestPoolTool(f)
	prepare := func(input string) (ActivationPreview, bool, error) {
		return tool.(AutomationApprovalTool).PrepareAutomation(machineToolCtx(automationpolicy.Execution{}),
			ToolCall{ID: "call", Name: ToolManageMachinePool, Input: input}, false)
	}

	// Only the machine named changes; the other entry stays.
	card, ask, err := prepare(`{"action":"put","name":"pipeline","member_limits":{"cicd-id":{"max_runs":2,"reserved_slots":0}}}`)
	require.NoError(t, err)
	require.True(t, ask)
	require.Contains(t, card.Title, "member_limits machine gone-id: max_runs 3 -> machine cicd-id: max_runs 2, reserved_slots 0 | machine gone-id: max_runs 3")

	// A put of another field, and one that repeats the stored entry, change no limit.
	card, ask, err = prepare(`{"action":"put","name":"pipeline","max_runs_per_member":12}`)
	require.NoError(t, err)
	require.True(t, ask)
	require.Contains(t, card.Title, "member_limits machine gone-id: max_runs 3;")
	stored.Spec.MemberLimits = map[string]core.MachinePoolMemberLimit{"cicd-id": {MaxRuns: 2, ReservedSlots: &none}}
	f.pools = []MachinePoolSummary{stored}
	_, ask, err = prepare(`{"action":"put","name":"pipeline","member_limits":{"cicd-id":{"max_runs":2,"reserved_slots":0}}}`)
	require.NoError(t, err)
	require.False(t, ask)

	card, ask, err = prepare(`{"action":"put","name":"pipeline","member_limits":{"cicd-id":null}}`)
	require.NoError(t, err)
	require.True(t, ask)
	require.Contains(t, card.Title, "member_limits machine cicd-id: max_runs 2, reserved_slots 0 -> none")

	for input, want := range map[string]string{
		`{"action":"put","name":"pipeline","member_limits":{"nope":{"max_runs":2}}}`:    `no machine with id "nope"`,
		`{"action":"put","name":"pipeline","member_limits":{"cicd-id":{"max_runs":0}}}`: "at least 1",
		`{"action":"delete","name":"pipeline","member_limits":{"cicd-id":null}}`:        "delete accepts only name",
	} {
		_, _, err := prepare(input)
		require.ErrorContains(t, err, want, input)
	}
}
