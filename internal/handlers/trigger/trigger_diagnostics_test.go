package trigger

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"

	"github.com/reliant-labs/reliant/internal/ptr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/stretchr/testify/require"
)

func TestTriggerProjectsMachineAndHistoricalLaunchNodeFailure(t *testing.T) {
	repo := &MockRepository{ListRunNodeExecutionsFunc: func(_ context.Context, id string, limit int) ([]*db.StepExecution, error) {
		require.Equal(t, "launched-chat", id, "never use the chat's later root workflow")
		return []*db.StepExecution{{StepID: "gate", ExitCode: ptr.Of(int64(2)), ErrorMessage: ptr.Of("build error api_key=secret")}}, nil
	}}
	svc := &Service{deps: Deps{Repo: repo, Projects: projectaccesstest.For(repo)}}
	chatID := "launched-chat"
	out := svc.renderFirings(context.Background(), &core.Trigger{ID: "trigger", Kind: core.TriggerKindSchedule, Config: json.RawMessage(`{"interval":"1h"}`), DaemonID: "d", DaemonName: "buildbox", MachineState: "suspended"}, nil, []*core.TriggerEventWithRun{
		{Event: &core.TriggerEvent{Outcome: core.TriggerEventLaunched, RunStatus: core.TriggerRunFailed, ChatID: &chatID}, Run: &core.TriggerEventRun{DisplayState: core.RunDisplayCompleted}},
	}, nil)
	require.Equal(t, "buildbox", out.DaemonName)
	require.Equal(t, "d", out.DaemonId)
	require.Equal(t, "suspended", out.MachineState)
	require.Equal(t, pb.TriggerHealthStatus_TRIGGER_HEALTH_STATUS_DEGRADED, out.Health.Status)
	require.Equal(t, "Node gate failed: [REDACTED: credential-bearing diagnostic omitted]", out.Health.LastFailureDetail)
}

// The detail of an alerting trigger that could not be connected is that, also
// when an older run failed.
func TestTriggerKeepsItsFailedAlertConnectionOverAnOlderRun(t *testing.T) {
	repo := &MockRepository{ListRunNodeExecutionsFunc: func(context.Context, string, int) ([]*db.StepExecution, error) {
		return []*db.StepExecution{{StepID: "gate", ErrorMessage: ptr.Of("build error")}}, nil
	}}
	svc := &Service{deps: Deps{Repo: repo, Projects: projectaccesstest.For(repo)}}
	chatID := "launched-chat"
	render := func(status string) *pb.TriggerHealth {
		return svc.renderFirings(context.Background(), &core.Trigger{ID: "trigger", Enabled: true, Kind: core.TriggerKindWebhook, Config: json.RawMessage(`{"source":"alerting"}`)}, nil,
			[]*core.TriggerEventWithRun{{Event: &core.TriggerEvent{Outcome: core.TriggerEventLaunched, RunStatus: core.TriggerRunFailed, ChatID: &chatID}}},
			&core.TriggerRegistration{Provider: core.TriggerProviderAlerts, Status: status, StatusDetail: "Alerts may not be arriving."}).Health
	}
	require.Equal(t, "Alerts may not be arriving.", render(core.TriggerRegistrationError).LastFailureDetail)
	require.Equal(t, "Node gate failed: build error", render(core.TriggerRegistrationActive).LastFailureDetail)
}

// Runs that keep failing keep their own detail beside a failed alert
// connection, also runs from before the failure's text was stored with them.
func TestTriggerWhoseRunsKeepFailingNamesTheCauseBesideAFailedAlertConnection(t *testing.T) {
	repo := &MockRepository{ListRunNodeExecutionsFunc: func(context.Context, string, int) ([]*db.StepExecution, error) {
		return []*db.StepExecution{{StepID: "gate", ErrorMessage: ptr.Of("build error")}}, nil
	}}
	svc := &Service{deps: Deps{Repo: repo, Projects: projectaccesstest.For(repo)}}
	failed := func(chatID string) *core.TriggerEventWithRun {
		return &core.TriggerEventWithRun{Event: &core.TriggerEvent{Outcome: core.TriggerEventLaunched, RunStatus: core.TriggerRunFailed, ChatID: &chatID}}
	}
	out := svc.renderFirings(context.Background(), &core.Trigger{ID: "trigger", Enabled: true, Kind: core.TriggerKindWebhook, Config: json.RawMessage(`{"source":"alerting"}`)}, nil,
		[]*core.TriggerEventWithRun{failed("newer"), failed("older")},
		&core.TriggerRegistration{Provider: core.TriggerProviderAlerts, Status: core.TriggerRegistrationError, StatusDetail: "Alerts may not be arriving."})
	require.Equal(t, pb.TriggerHealthStatus_TRIGGER_HEALTH_STATUS_FAILING, out.Health.Status)
	require.Equal(t, "Node gate failed: build error", out.Health.LastFailureDetail)
}
