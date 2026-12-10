// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"encoding/json"
	"testing"
	"time"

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

// A state this gateway has no name for is stored as none, not guessed at.
func TestUpgradeFromHeartbeat_UnknownStateIsNone(t *testing.T) {
	assert.Equal(t, db.DaemonUpgrade{}, upgradeFromHeartbeat(&reliantv1.DaemonUpgradeStatus{State: reliantv1.DaemonUpgradeState(99)}))
	assert.Equal(t, db.DaemonUpgrade{State: "awaiting_owner", Detail: "x"},
		upgradeFromHeartbeat(&reliantv1.DaemonUpgradeStatus{State: reliantv1.DaemonUpgradeState_DAEMON_UPGRADE_STATE_AWAITING_OWNER, Detail: "x"}))
}
