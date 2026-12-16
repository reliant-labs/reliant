// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/telemetry"
)

type fakeNodeReporter struct {
	outcome NodeExecutionOutcome
	charged int64
	err     error
	got     []ReportNodeExecutionInput
}

func (f *fakeNodeReporter) ReportNodeExecution(_ context.Context, in ReportNodeExecutionInput) (NodeExecutionOutcome, int64, error) {
	f.got = append(f.got, in)
	return f.outcome, f.charged, f.err
}

// Only a transient failure is returned (so the activity's retry policy sends
// the same report again); every final answer — no control plane, a refused
// report, RATE_NOT_CONFIGURED — is logged and returned as success, so it is
// never retried and never reaches the run.
func TestReportNodeExecutionActivity_RetriesOnlyTransientFailures(t *testing.T) {
	t.Parallel()
	in := ReportNodeExecutionInput{OrgID: "org-1", RunID: "run-1", NodeID: "r/fix", Attempt: 2, ExecutedAt: time.Unix(1, 0)}
	for name, tc := range map[string]struct {
		reporter *fakeNodeReporter
		outcome  NodeExecutionOutcome
		retried  bool
	}{
		"charged":             {reporter: &fakeNodeReporter{outcome: NodeExecutionCharged, charged: 5000}, outcome: NodeExecutionCharged},
		"already reported":    {reporter: &fakeNodeReporter{outcome: NodeExecutionAlreadyReported}, outcome: NodeExecutionAlreadyReported},
		"drained":             {reporter: &fakeNodeReporter{outcome: NodeExecutionDrained, charged: 7}, outcome: NodeExecutionDrained},
		"rate not configured": {reporter: &fakeNodeReporter{outcome: NodeExecutionRateNotConfigured}, outcome: NodeExecutionRateNotConfigured},
		"no metering service": {reporter: &fakeNodeReporter{err: fmt.Errorf("%w: 404", ErrNodeMeteringUnavailable)}, outcome: NodeExecutionSkipped},
		"refused":             {reporter: &fakeNodeReporter{err: fmt.Errorf("%w: invalid_argument", ErrNodeReportRefused)}, outcome: NodeExecutionRefused},
		"transient":           {reporter: &fakeNodeReporter{err: errors.New("connection refused")}, retried: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := NewReportNodeExecutionActivity(tc.reporter).Execute(context.Background(), in)
			if tc.retried {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, string(tc.outcome), out.Outcome)
			assert.Equal(t, tc.reporter.charged, out.ChargedUSDNanos)
			assert.Equal(t, []ReportNodeExecutionInput{in}, tc.reporter.got, "the report is sent as the workflow keyed it")
		})
	}
}

// A self-hosted worker has no reporter: the report is skipped, not failed.
func TestReportNodeExecutionActivity_NoReporterSkips(t *testing.T) {
	t.Parallel()
	out, err := NewReportNodeExecutionActivity(nil).Execute(context.Background(), ReportNodeExecutionInput{OrgID: "o", RunID: "r", NodeID: "n", Attempt: 1})
	require.NoError(t, err)
	assert.Equal(t, string(NodeExecutionSkipped), out.Outcome)
}

type engineSwitchFunc func(ctx context.Context, orgID string) (bool, error)

func (f engineSwitchFunc) EngineEnabled(ctx context.Context, orgID string) (bool, error) {
	return f(ctx, orgID)
}

// The root load asks the Engine switch once, for the run's org. An unavailable
// switch fails the load so it can retry rather than permanently disabling billing.
// No org, no switch, or a non-root load leaves the run unmetered.
func TestLoadWorkflowActivity_DecidesEngineMeteringOnTheRootLoad(t *testing.T) {
	t.Parallel()
	scoped := telemetry.WithRunScope(context.Background(), telemetry.RunScope{ChatID: "chat-1", OrgID: "org-1"})
	var asked []string
	on := engineSwitchFunc(func(_ context.Context, orgID string) (bool, error) {
		asked = append(asked, orgID)
		return true, nil
	})

	out, err := NewLoadWorkflowActivity(nil, nil).WithEngineSwitch(on).Execute(scoped, LoadWorkflowInput{WorkflowName: "builtin://agent", Root: true})
	require.NoError(t, err)
	assert.True(t, out.EngineMetered)
	assert.Equal(t, []string{"org-1"}, asked)

	out, err = NewLoadWorkflowActivity(nil, nil).WithEngineSwitch(on).Execute(scoped, LoadWorkflowInput{WorkflowName: "builtin://agent"})
	require.NoError(t, err)
	assert.False(t, out.EngineMetered, "only the root load decides")
	assert.Len(t, asked, 1)

	out, err = NewLoadWorkflowActivity(nil, nil).WithEngineSwitch(on).Execute(context.Background(), LoadWorkflowInput{WorkflowName: "builtin://agent", Root: true})
	require.NoError(t, err)
	assert.False(t, out.EngineMetered, "a run with no org is never metered")

	broken := engineSwitchFunc(func(context.Context, string) (bool, error) { return true, errors.New("switch store down") })
	out, err = NewLoadWorkflowActivity(nil, nil).WithEngineSwitch(broken).Execute(scoped, LoadWorkflowInput{WorkflowName: "builtin://agent", Root: true})
	require.EqualError(t, err, "read Engine entitlement: switch store down", "an unavailable switch must retry the load")
	require.Nil(t, out, "never record an unmetered root load after a switch failure")

	out, err = NewLoadWorkflowActivity(nil, nil).WithEngineSwitch(DenyAllEngineSwitch()).Execute(scoped, LoadWorkflowInput{WorkflowName: "builtin://agent", Root: true})
	require.NoError(t, err)
	assert.False(t, out.EngineMetered)

	out, err = NewLoadWorkflowActivity(nil, nil).Execute(scoped, LoadWorkflowInput{WorkflowName: "builtin://agent", Root: true})
	require.NoError(t, err)
	assert.False(t, out.EngineMetered, "no switch is Engine off")
}
