// Copyright (c) 2026 Reliant Labs
package tools_daemon

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// TestSyncMachineDrives: the daemon is told the owner's setting and nothing
// before it was read, and each reading of the drives is stored once.
func TestSyncMachineDrives(t *testing.T) {
	var stored []string
	allowed, reads := false, 0
	var readErr, writeErr error
	svc := newTestService(&MockRepository{})
	t.Cleanup(svc.Close)
	svc.deps.Drives = &MockMachineDrives{
		GetMachineDrivesFunc: func(_ context.Context, userID, daemonID string) (core.MachineDrives, error) {
			assert.Equal(t, "user-1 daemon-1", userID+" "+daemonID)
			reads++
			return core.MachineDrives{SudoAllowed: allowed}, readErr
		},
		RecordMachineDrivesFunc: func(_ context.Context, _, _, report string) error {
			if writeErr == nil {
				stored = append(stored, report)
			}
			return writeErr
		},
	}
	conn := &daemonConnection{daemonID: "daemon-1", userID: "user-1"}
	ctx := context.Background()
	t0 := time.Date(2026, 12, 26, 6, 0, 0, 0, time.UTC)
	told := func() *bool { return newServerHeartbeat(conn, t0).GetHeartbeat().ReadDrivesWithSudo }
	beat := &reliantv1.DaemonHeartbeat{}

	readErr = errors.New("database away")
	svc.syncMachineDrives(ctx, conn, beat, t0)
	assert.Nil(t, told(), "not known is not said")
	readErr = nil
	svc.syncMachineDrives(ctx, conn, beat, t0.Add(time.Minute))
	require.NotNil(t, told())
	assert.False(t, *told())
	allowed = true
	svc.syncMachineDrives(ctx, conn, beat, t0.Add(75*time.Second))
	assert.False(t, *told(), "read once a minute")
	svc.syncMachineDrives(ctx, conn, beat, t0.Add(2*time.Minute))
	assert.True(t, *told())
	assert.Equal(t, 3, reads)
	readErr = errors.New("database away")
	svc.syncMachineDrives(ctx, conn, beat, t0.Add(3*time.Minute))
	assert.Nil(t, told(), "an allowed sudo is not said again when it cannot be read")
	assert.Empty(t, stored)

	beat.Drives = &reliantv1.DriveReport{ReadAtMs: 7, Drives: []*reliantv1.DriveHealth{
		{Name: "nvme1n1", Status: reliantv1.DriveReadStatus_DRIVE_READ_STATUS_NEEDS_ROOT},
		{Name: strings.Repeat("x", 500)},
	}}
	writeErr = errors.New("database away")
	svc.syncMachineDrives(ctx, conn, beat, t0.Add(200*time.Second))
	writeErr = nil
	for i := range 3 {
		svc.syncMachineDrives(ctx, conn, beat, t0.Add(time.Duration(215+15*i)*time.Second))
	}
	require.Len(t, stored, 1, "a failed write is made up for, and a stored reading is not stored again")
	assert.Contains(t, stored[0], "nvme1n1")
	assert.NotContains(t, stored[0], "xxx")
	beat.Drives.ReadAtMs = 8
	svc.syncMachineDrives(ctx, conn, beat, t0.Add(5*time.Minute))
	assert.Len(t, stored, 2)
}
