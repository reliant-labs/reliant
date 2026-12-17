// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
)

func upgradeLeases(writes *[]db.DaemonUpgrade) *MockAttachments {
	return &MockAttachments{
		SetDaemonAttachmentUpgradeFunc: func(_ context.Context, _ string, u db.DaemonUpgrade) error {
			*writes = append(*writes, u)
			return nil
		},
	}
}

func drainingHB(deadline time.Time, detail string) *reliantv1.DaemonUpgradeStatus {
	return &reliantv1.DaemonUpgradeStatus{
		State:          reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_UPDATING,
		DeadlineUnixMs: deadline.UnixMilli(),
		Detail:         detail, ToolCallsRunning: 15,
	}
}

// The gateway stores the restart a heartbeat reports on the lease, so the
// registry and the app can say a machine is restarting rather than gone
// (ovh-build-1, 2026-12-10). It writes on a change only, tells the user's
// clients to re-read the daemon list each time, and writes nothing for an
// ordinary session that never restarts.
func TestRecordUpgrade(t *testing.T) {
	var writes []db.DaemonUpgrade
	svc := newTestServiceWithLeases(&MockRepository{}, upgradeLeases(&writes), nil)
	t.Cleanup(svc.Close)
	hub := &recordingUserHub{}
	svc.deps.UserUpdateHub = hub
	conn := &daemonConnection{daemonID: "daemon-1", userID: "user-1"}
	ctx := context.Background()

	// An ordinary session: nothing to store, the new lease already says none.
	svc.recordUpgrade(ctx, conn, nil)
	svc.recordUpgrade(ctx, conn, &reliantv1.DaemonUpgradeStatus{State: reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_CURRENT})
	require.Empty(t, writes)

	// The owner's drain starts: written once, though every heartbeat repeats it
	// (with a falling running count, which is not stored).
	deadline := time.Date(2026, 12, 10, 20, 44, 51, 0, time.UTC)
	svc.recordUpgrade(ctx, conn, drainingHB(deadline, "restarting at its owner's request"))
	hb := drainingHB(deadline, "restarting at its owner's request")
	hb.ToolCallsRunning = 3
	svc.recordUpgrade(ctx, conn, hb)
	require.Equal(t, []db.DaemonUpgrade{{State: "updating", Deadline: deadline, Detail: "restarting at its owner's request"}}, writes)

	// Drained: a new state, written.
	svc.recordUpgrade(ctx, conn, &reliantv1.DaemonUpgradeStatus{
		State: reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_DRAINED, DeadlineUnixMs: deadline.UnixMilli(), Detail: "drained",
	})
	require.Len(t, writes, 2)
	assert.Equal(t, "drained", writes[1].State)

	// A self-update that declined goes back to current: cleared.
	svc.recordUpgrade(ctx, conn, &reliantv1.DaemonUpgradeStatus{State: reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_CURRENT})
	require.Len(t, writes, 3)
	assert.Equal(t, db.DaemonUpgrade{}, writes[2])

	// The renewer re-created the lease: a restart in progress is written again.
	svc.recordUpgrade(ctx, conn, drainingHB(deadline, "again"))
	conn.upgradeWritten = false
	svc.recordUpgrade(ctx, conn, drainingHB(deadline, "again"))
	require.Len(t, writes, 5)

	hub.mu.Lock()
	defer hub.mu.Unlock()
	require.Len(t, hub.events, 5, "each write tells the clients to re-read the list")
	var payload map[string]string
	require.NoError(t, json.Unmarshal(hub.events[0].Payload.Data, &payload))
	assert.Equal(t, map[string]string{"type": daemonListRefetchType, "daemon_id": "daemon-1"}, payload)
}

// Persisted upgrade metadata is private to its owner, including after a
// foreign registration attempts to take over the owner's daemon ID.
func TestUpgradeMetadataTenantIsolation(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	deadline := time.Date(2026, 12, 10, 20, 44, 51, 0, time.UTC)
	users := []string{"upgrade-owner-a", "upgrade-owner-b"}
	daemons := []string{"upgrade-daemon-a", "upgrade-daemon-b"}
	for i, user := range users {
		seedDaemon(t, repo, user, daemons[i], true)
		require.NoError(t, store.SetDaemonAttachmentUpgrade(ctx, repo.ORM(), daemons[i], db.DaemonUpgrade{
			State: "updating", Detail: "private to " + user, Deadline: deadline.Add(time.Duration(i) * time.Minute),
		}))
	}
	registry := newDaemonRegistry(t, rowreads.WithRepo(repo), nil)
	check := func() {
		t.Helper()
		for i, user := range users {
			fresh, err := rowreads.Of(repo).ListFreshDaemonAttachmentsForUser(ctx, user, time.Minute)
			require.NoError(t, err)
			require.Len(t, fresh, 1)
			assert.Equal(t, daemons[i], fresh[0].DaemonID)
			assert.Equal(t, "private to "+user, fresh[0].Upgrade.Detail)
			assert.True(t, fresh[0].Upgrade.Deadline.Equal(deadline.Add(time.Duration(i)*time.Minute)))
			list, err := registry.ListDaemons(userCtx(user), connect.NewRequest(&reliantv1.ListDaemonsRequest{}))
			require.NoError(t, err)
			require.Len(t, list.Msg.GetDaemons(), 1)
			got := list.Msg.GetDaemons()[0]
			assert.Equal(t, daemons[i], got.GetDaemonId())
			require.NotNil(t, got.GetUpgrade())
			assert.Equal(t, "private to "+user, got.GetUpgrade().GetDetail())
			assert.Equal(t, deadline.Add(time.Duration(i)*time.Minute).UnixMilli(), got.GetUpgrade().GetDeadlineUnixMs())
			assert.Equal(t, reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_UPDATING, got.GetUpgrade().GetState())
		}
	}
	check()
	gateway := newTestServiceWithLeases(rowreads.WithRepo(repo), store.NewDaemonAttachmentExtStore(repo.ORM()), nil)
	t.Cleanup(gateway.Close)
	out, err := gateway.RegisterOutboundConnection(ctx, users[1], daemons[0], "10.0.0.1", 9190,
		&reliantv1.DaemonRegister{Hostname: "foreign", Platform: "linux"}, nil, nil, MachineOrg{})
	require.Nil(t, out)
	require.Equal(t, connect.CodePermissionDenied, svcerr.Code(err))
	check()
}

// A state this gateway has no name for is stored as none, not guessed at.
func TestUpgradeFromHeartbeat_UnknownStateIsNone(t *testing.T) {
	assert.Equal(t, db.DaemonUpgrade{}, upgradeFromHeartbeat(&reliantv1.DaemonUpgradeStatus{State: reliantv1.DaemonUpgradeState(99)}))
	assert.Equal(t, db.DaemonUpgrade{State: "awaiting_owner", Detail: "x"},
		upgradeFromHeartbeat(&reliantv1.DaemonUpgradeStatus{State: reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_AWAITING_OWNER, Detail: "x"}))
}
