package tools

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/db"
)

// armStopChanges is new-checkout in prod, an experiment of control (the
// default) and treatment that its people opted in to Autopilot stopping.
func armStopChanges() *fakeChanges {
	f := newFakeChanges()
	f.change.AutopilotMayStop = true
	f.change.Split = []ChangeSplitArm{{Variant: "control", WeightBP: 5000}, {Variant: "treatment", WeightBP: 5000}}
	return f
}

func runArmStop(t *testing.T, f *fakeChanges, input string) (ToolResponse, StopChangeArmOutput) {
	t.Helper()
	tool := NewStopChangeArmTool(triggerCallerStore{chat: &db.Chat{UserID: "owner", ProjectID: "proj"}}, f)
	// Autopilot runs it unattended, from its own graph.
	resp, err := tool.Run(changeCtx(automationpolicy.Execution{Unattended: true}), ToolCall{ID: "call", Name: ToolStopChangeArm, Input: input})
	require.NoError(t, err)
	var out StopChangeArmOutput
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &out), resp.Content)
	return resp, out
}

const armStopInput = `{"environment":"env-prod","change_key":"new-checkout","variant":"treatment","run":"r_abcdefgh","reason":"AIErrorRateHigh on support: arm treatment fails 34% of calls, control 0%"}`

func TestStopChangeArmStopsAnOptedInArmWithItsReason(t *testing.T) {
	f := armStopChanges()
	resp, out := runArmStop(t, f, armStopInput)
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, StopChangeArmOutput{
		Status: ArmStopStopped, Why: "stopped", Detail: resp.Content,
		ChangeID: "chg-1", ChangeKey: "new-checkout", EnvironmentID: "env-prod", Variant: "treatment", Run: "r_abcdefgh", Revision: 8,
	}, out)
	require.Contains(t, resp.Content, "everyone gets the default (control) now")
	// Exactly one call, a stop at the revision it judged, carrying the reason:
	// never a launch, ramp, roll-out or edit.
	require.Equal(t, []ChangeOp{{Action: "stop", ChangeID: "chg-1", ExpectedRevision: 7,
		Reason: "AIErrorRateHigh on support: arm treatment fails 34% of calls, control 0%"}}, f.ops)
}

func TestStopChangeArmRefusesWhatAutopilotMayNotStop(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(c *ChangeSummary)
		input string
		why   string
	}{
		{"not opted in (the default)", func(c *ChangeSummary) { c.AutopilotMayStop = false }, armStopInput, "not_opted_in"},
		{"no such change", nil, strings.Replace(armStopInput, `"new-checkout"`, `"other-change"`, 1), "no_change"},
		{"already off", func(c *ChangeSummary) { c.Mode, c.Run = "off", nil }, armStopInput, "not_running"},
		{"everyone gets one variant", func(c *ChangeSummary) { c.Mode, c.EveryoneVariant = "everyone", "treatment" }, armStopInput, "not_running"},
		{"previewing only", func(c *ChangeSummary) { c.Mode = "preview" }, armStopInput, "not_running"},
		// The regression was measured on an earlier run of the change: a
		// newer run (stopped and launched again since) is never stopped for it.
		{"a newer run than the one measured", nil, strings.Replace(armStopInput, `"r_abcdefgh"`, `"r_earlier"`, 1), "run_changed"},
		{"no open run", func(c *ChangeSummary) { c.Run = nil }, armStopInput, "run_changed"},
		{"the release does not declare it", func(c *ChangeSummary) { c.Declaration = nil }, armStopInput, "undeclared"},
		{"the default arm", nil, strings.Replace(armStopInput, `"treatment"`, `"control"`, 1), "default_arm"},
		{"an arm with no share", func(c *ChangeSummary) { c.Split[1].WeightBP = 0; c.Split[0].WeightBP = 10000 }, armStopInput, "not_an_arm"},
		{"a variant outside the split", nil, strings.Replace(armStopInput, `"treatment"`, `"v9"`, 1), "not_an_arm"},
		{"a rollout of another variant", func(c *ChangeSummary) { c.Mode, c.RolloutVariant = "rollout", "v2" }, armStopInput, "not_an_arm"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := armStopChanges()
			if tc.edit != nil {
				tc.edit(&f.change)
			}
			resp, out := runArmStop(t, f, tc.input)
			require.Equal(t, ArmStopRefused, out.Status, resp.Content)
			require.Equal(t, tc.why, out.Why, resp.Content)
			require.False(t, resp.IsError, "a refusal is the answer, not a failure")
			require.Empty(t, f.ops, "nothing changed")
		})
	}
}

func TestStopChangeArmRefusesABlankReason(t *testing.T) {
	f := armStopChanges()
	resp, out := runArmStop(t, f, `{"environment":"env-prod","change_key":"new-checkout","variant":"treatment","run":"r_abcdefgh","reason":"  "}`)
	require.Equal(t, "invalid", out.Why, resp.Content)
	require.Contains(t, resp.Content, "reason is required")
	require.Empty(t, f.ops)
}

// A stop names the run its regression was measured on, or it is not made.
func TestStopChangeArmRefusesAStopWithoutItsRun(t *testing.T) {
	f := armStopChanges()
	tool := NewStopChangeArmTool(triggerCallerStore{chat: &db.Chat{UserID: "owner", ProjectID: "proj"}}, f)
	for _, input := range []string{
		strings.Replace(armStopInput, `"run":"r_abcdefgh",`, "", 1),
		strings.Replace(armStopInput, `"r_abcdefgh"`, `"  "`, 1),
	} {
		resp, err := tool.Run(changeCtx(automationpolicy.Execution{Unattended: true}), ToolCall{ID: "call", Name: ToolStopChangeArm, Input: input})
		if err == nil {
			require.True(t, resp.IsError || strings.Contains(resp.Content, "run is required"), resp.Content)
			require.Contains(t, resp.Content, "run")
		}
	}
	require.Empty(t, f.ops)
}

func TestStopChangeArmStopsARolloutArm(t *testing.T) {
	f := armStopChanges()
	f.change.Mode, f.change.RolloutVariant, f.change.Split = "rollout", "treatment", nil
	_, out := runArmStop(t, f, armStopInput)
	require.Equal(t, ArmStopStopped, out.Status)
}

func TestStopChangeArmCutsALongReason(t *testing.T) {
	f := armStopChanges()
	long := strings.Repeat("é", 800)
	_, out := runArmStop(t, f, `{"environment":"env-prod","change_key":"new-checkout","variant":"treatment","run":"r_abcdefgh","reason":"`+long+`"}`)
	require.Equal(t, ArmStopStopped, out.Status)
	require.Len(t, []rune(f.ops[0].Reason), maxArmStopReason)
}

// A change a person edited between the read and the stop is judged again on
// what it is now: here they turned the opt-in off, so it is left running.
func TestStopChangeArmJudgesAgainAfterARevisionConflict(t *testing.T) {
	f := armStopChanges()
	f.applyErr = &ChangeAPIError{Code: "failed_precondition", Reason: "change_revision_conflict"}
	f.onApply = func(f *fakeChanges) { f.change.AutopilotMayStop, f.change.Revision = false, 8 }
	_, out := runArmStop(t, f, armStopInput)
	require.Equal(t, ArmStopRefused, out.Status)
	require.Equal(t, "not_opted_in", out.Why)
	require.Len(t, f.ops, 1, "one stop was tried, at the revision first read")
}

func TestStopChangeArmReportsAFailedStop(t *testing.T) {
	const not, unknown = "Change new-checkout was NOT stopped: a person has to stop it.", "It is not known whether change new-checkout was stopped: a person has to check it"
	for name, tc := range map[string]struct {
		err  error
		says string
	}{
		"no sign-in":               {svcerr.FailedPrecondition("no live sign-in to act as the user"), not},
		"refused":                  {&ChangeAPIError{Code: "permission_denied"}, not},
		"the connection broke off": {errors.New("controlplane: StopChange: EOF"), unknown},
		"the control plane failed": {&ChangeAPIError{Code: "internal"}, unknown},
	} {
		t.Run(name, func(t *testing.T) {
			f := armStopChanges()
			f.applyErr = tc.err
			resp, out := runArmStop(t, f, armStopInput)
			require.True(t, resp.IsError)
			require.Equal(t, ArmStopFailed, out.Status)
			require.Equal(t, "error", out.Why)
			require.True(t, strings.HasPrefix(out.Detail, tc.says), out.Detail)
		})
	}

	// Nor when the change, or the calling chat, cannot even be read.
	f := armStopChanges()
	f.listErr = errors.New("control plane unreachable")
	_, out := runArmStop(t, f, armStopInput)
	require.Equal(t, ArmStopFailed, out.Status)
	require.True(t, strings.HasPrefix(out.Detail, not), out.Detail)
	resp, err := NewStopChangeArmTool(nil, f).Run(changeCtx(automationpolicy.Execution{Unattended: true}), ToolCall{ID: "call", Name: ToolStopChangeArm, Input: armStopInput})
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &out))
	require.Equal(t, ArmStopFailed, out.Status)
	require.True(t, strings.HasPrefix(out.Detail, not), out.Detail)
}

func TestStopChangeArmWithoutAControlPlane(t *testing.T) {
	tool := NewStopChangeArmTool(triggerCallerStore{chat: &db.Chat{UserID: "owner", ProjectID: "proj"}}, nil)
	resp, err := tool.Run(changeCtx(automationpolicy.Execution{Unattended: true}), ToolCall{ID: "call", Name: ToolStopChangeArm, Input: armStopInput})
	require.NoError(t, err)
	var out StopChangeArmOutput
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &out))
	require.Equal(t, ArmStopFailed, out.Status)
	require.Equal(t, "unavailable", out.Why)
	require.Contains(t, out.Detail, "was NOT stopped: a person has to stop it")
}

// An unattended agent is never handed it unless its step names it: the arm to
// stop is the graph's attribution, never chosen by a model fed outside text.
func TestStopChangeArmIsWithheldFromUnattendedAgents(t *testing.T) {
	require.NotEmpty(t, UnattendedWithholding(ToolStopChangeArm))
	require.True(t, IsNodeExposedTool(ToolStopChangeArm))
}
