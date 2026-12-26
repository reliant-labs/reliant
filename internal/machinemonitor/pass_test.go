// Copyright (c) 2026 Reliant Labs
package machinemonitor_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/machinemonitor"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

type lock struct{ held bool }

func (l *lock) TryLock(context.Context, dblock.Key) (func(), bool, error) {
	return func() {}, !l.held, nil
}

type refetches []string

func (r *refetches) EmitUserRefetch(_ context.Context, userID string, kind core.RefetchType, _ core.RefetchOpts) error {
	*r = append(*r, userID+" "+string(kind))
	return nil
}

// TestStallIsAlerted replays the night of 2026-12-26 against a real database:
// a disk that stalls everything for seven minutes, twice. The owner is told
// while it lasts, sees it is over, and sees one alert for both.
func TestStallIsAlerted(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	_, err := env.SQL.Exec(`INSERT INTO daemons (id, user_id, hostname, daemon_type, name) VALUES ('m', 'owner', 'ns1', 'self_hosted', 'cicd')`)
	require.NoError(t, err)
	var told refetches
	held := &lock{}
	n := 0
	monitor, err := machinemonitor.New(machinemonitor.Deps{
		Samples: store.NewMachineSampleExtStore(env.ORM), Alerts: store.NewMachineAlertExtStore(env.ORM),
		Refetch: &told, Locks: held, NewID: func() string { n++; return fmt.Sprintf("alert-%d", n) },
	})
	require.NoError(t, err)

	start := time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)
	stalled := func(minute int) bool { return minute >= 10 && minute < 17 || minute >= 30 && minute < 37 }
	openAt := map[int]bool{}
	for minute := range 60 {
		now := start.Add(time.Duration(minute) * time.Minute)
		full := 0.01
		if stalled(minute) {
			full = 0.25
		}
		require.NoError(t, store.RecordMachineSample(ctx, env.ORM, core.MachineSample{DaemonID: "m", UserID: "owner", SampledAt: now, IOFull: &full}))
		require.NoError(t, monitor.Pass(ctx, now.Add(10*time.Second)))
		alerts, err := store.ListInboxMachineAlerts(ctx, env.ORM, "owner", start.Add(-time.Hour))
		require.NoError(t, err)
		require.LessOrEqual(t, len(alerts), 1)
		openAt[minute] = len(alerts) == 1 && alerts[0].EndedAt == nil
	}
	assert.False(t, openAt[9])
	assert.True(t, openAt[13], "told while the first stall lasts")
	assert.False(t, openAt[25], "and that it is over")
	assert.True(t, openAt[33], "told of the second")
	assert.False(t, openAt[59])
	assert.Equal(t, refetches{"owner inbox", "owner inbox", "owner inbox", "owner inbox"}, told, "opened, over, back, over; nothing for a reading that only moved")

	// Another worker is passing: this one does nothing.
	held.held = true
	require.NoError(t, monitor.Pass(ctx, start.Add(3*time.Hour)))
	assert.Len(t, told, 4)
}
