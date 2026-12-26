package daemon_registry_test

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	daemon_registry "github.com/reliant-labs/reliant/internal/handlers/daemon_registry"
)

func TestGetMachineHistory_Generated(t *testing.T) {
	t.Parallel()

	svc := daemon_registry.NewTestDaemonRegistry(t, daemon_registry.WithDaemonRegistryDeps(registryWithDaemons()))
	authed := daemon_registry.AuthedContext(t)
	tdd.RunRPCCases(t, []tdd.RPCCase[pb.GetMachineHistoryRequest, pb.GetMachineHistoryResponse]{
		{Name: "unauthenticated caller is rejected", Req: connect.NewRequest(&pb.GetMachineHistoryRequest{DaemonId: "offline"}),
			Ctx: context.Background(), WantErr: connect.CodeUnauthenticated},
		{Name: "daemon_id is required", Req: connect.NewRequest(&pb.GetMachineHistoryRequest{}),
			Ctx: authed, WantErr: connect.CodeInvalidArgument},
		{Name: "at most 7 days", Req: connect.NewRequest(&pb.GetMachineHistoryRequest{DaemonId: "offline", RangeSeconds: 7*86400 + 1}),
			Ctx: authed, WantErr: connect.CodeInvalidArgument},
		{Name: "another user's machine is not found", Req: connect.NewRequest(&pb.GetMachineHistoryRequest{DaemonId: "theirs"}),
			Ctx: authed, WantErr: connect.CodeNotFound},
		{Name: "a server that keeps no history says so", Req: connect.NewRequest(&pb.GetMachineHistoryRequest{DaemonId: "offline"}),
			Ctx: authed, WantErr: connect.CodeUnavailable},
	}, svc.GetMachineHistory)
}

// TestGetMachineHistory answers with steps that suit the range, and leaves a
// reading that was not sent unset.
func TestGetMachineHistory(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
	full := 0.28
	var from, to time.Time
	var step time.Duration
	deps := registryWithDaemons()
	deps.Samples = &daemon_registry.MockMachineSamples{MachineHistoryFunc: func(_ context.Context, _, id string, f, e time.Time, s time.Duration) ([]core.MachineHistoryPoint, error) {
		assert.Equal(t, "offline", id)
		from, to, step = f, e, s
		return []core.MachineHistoryPoint{{At: at, IOFull: &full}}, nil
	}, MachineWritersFunc: func(_ context.Context, _, id string, windows []core.WriterWindow, _ int) (map[string][]core.DiskWriter, error) {
		assert.Equal(t, "offline", id)
		assert.Equal(t, []core.WriterWindow{{ID: "a1", From: at.Add(-5 * time.Minute), To: to}}, windows, "only of the overloaded disk, up to now while it lasts")
		return map[string][]core.DiskWriter{"a1": {{Kind: core.DiskWriterChat, ChatID: "c1", ChatTitle: "Nightly build", Bytes: 7}}}, nil
	}}
	deps.Alerts = &daemon_registry.MockMachineAlerts{ListMachineAlertsFunc: func(_ context.Context, _, id string, since time.Time, _ int) ([]core.MachineAlert, error) {
		assert.Equal(t, from, since)
		return []core.MachineAlert{
			{ID: "a1", DaemonID: id, Kind: core.MachineAlertDiskSaturated, Value: 0.2, Peak: 0.28, StartedAt: at},
			{ID: "a2", DaemonID: id, Kind: core.MachineAlertDisconnected, StartedAt: at, EndedAt: &at},
		}, nil
	}}
	svc := daemon_registry.NewTestDaemonRegistry(t, daemon_registry.WithDaemonRegistryDeps(deps))
	for _, c := range []struct {
		seconds  int64
		wantSpan time.Duration
		wantStep time.Duration
	}{
		{3600, time.Hour, time.Minute},
		{0, 24 * time.Hour, 5 * time.Minute},
		{7 * 86400, 7 * 24 * time.Hour, 30 * time.Minute},
	} {
		resp, err := svc.GetMachineHistory(daemon_registry.AuthedContext(t), connect.NewRequest(&pb.GetMachineHistoryRequest{DaemonId: "offline", RangeSeconds: c.seconds}))
		require.NoError(t, err)
		assert.Equal(t, c.wantStep, step)
		assert.Equal(t, int64(c.wantStep/time.Second), resp.Msg.StepSeconds)
		assert.InDelta(t, c.wantSpan.Seconds(), to.Sub(from).Seconds(), c.wantStep.Seconds())
		assert.Equal(t, from, from.Truncate(step), "steps do not move between reads")
		require.Len(t, resp.Msg.Points, 1)
		assert.InDelta(t, 0.28, resp.Msg.Points[0].GetIoFullPressure(), 1e-9)
		assert.Nil(t, resp.Msg.Points[0].CpuBusyRatio)
		require.Len(t, resp.Msg.Alerts, 2)
		assert.Equal(t, pb.MachineAlertKind_MACHINE_ALERT_KIND_DISK_SATURATED, resp.Msg.Alerts[0].Kind)
		assert.Nil(t, resp.Msg.Alerts[0].EndedAt)
		require.Len(t, resp.Msg.Alerts[0].Writers, 1)
		assert.Equal(t, "Nightly build", resp.Msg.Alerts[0].Writers[0].ChatTitle)
		assert.Equal(t, pb.DiskWriterKind_DISK_WRITER_KIND_CHAT, resp.Msg.Alerts[0].Writers[0].Kind)
		assert.Empty(t, resp.Msg.Alerts[1].Writers)
		assert.NotNil(t, resp.Msg.Alerts[1].EndedAt)
	}
}
