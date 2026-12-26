// Copyright (c) 2026 Reliant Labs
package daemonplacement

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/diskwatch"
)

// fakeLoads answers ListMachineLoads from rows, as the store does: only for
// the ids asked about.
type fakeLoads struct {
	rows map[string]core.MachineLoadRow
	err  error
}

func (l fakeLoads) ListMachineLoads(_ context.Context, _, _ string, daemonIDs []string) ([]core.MachineLoadRow, error) {
	var out []core.MachineLoadRow
	for _, id := range daemonIDs {
		if row, ok := l.rows[id]; ok {
			out = append(out, row)
		}
	}
	return out, l.err
}

// load is a machine that can take a chat, with runs live runs on cpus CPUs.
func load(runs int, cpus float64, change ...func(*core.MachineLoadRow)) core.MachineLoadRow {
	row := core.MachineLoadRow{Connected: true, Verified: true, LiveRuns: runs, CPUs: cpus}
	for _, c := range change {
		c(&row)
	}
	return row
}

func diskState(t *testing.T, pressure bool, at time.Time) string {
	t.Helper()
	stored, err := diskwatch.Encode(&reliantv1.DiskReport{
		ReportedAtMs: at.UnixMilli(),
		Volumes:      []*reliantv1.DiskVolume{{Pressure: pressure}},
	})
	require.NoError(t, err)
	return stored
}

func TestPlaceNewChat(t *testing.T) {
	isDefault := func(m *core.MachineLoadRow) { m.IsDefault = true }
	offline := func(m *core.MachineLoadRow) { m.Connected = false }
	draining := func(m *core.MachineLoadRow) { m.Restarting = true }
	degraded := func(m *core.MachineLoadRow) { m.Degraded = true }
	unverified := func(m *core.MachineLoadRow) { m.Verified = false }
	fullDisk := func(m *core.MachineLoadRow) { m.StorageState = diskState(t, true, time.Now()) }
	oldFullDisk := func(m *core.MachineLoadRow) { m.StorageState = diskState(t, true, time.Now().Add(-24*time.Hour)) }
	lastChat := func(ago time.Duration) func(*core.MachineLoadRow) {
		return func(m *core.MachineLoadRow) { m.LastChatAt = time.Now().Add(-ago) }
	}
	without := func(id string) func(context.Context, string) bool {
		return func(_ context.Context, daemonID string) bool { return daemonID != id }
	}

	// Three machines, a (the router's default), b and c, all with the project.
	for _, tc := range []struct {
		name      string
		a, b, c   core.MachineLoadRow
		leastBusy bool
		provides  func(context.Context, string) bool
		want      string
		automatic bool
		passed    map[string]string
	}{
		{name: "fewest live runs", a: load(5, 48), b: load(2, 48), c: load(3, 48), want: "b", automatic: true},
		{name: "unequal sizes: a third the machine takes a third the runs", a: load(4, 16), b: load(9, 48), c: load(11, 48), want: "b", automatic: true},
		{name: "unequal sizes: the small machine when it is the least loaded", a: load(2, 16), b: load(9, 48), c: load(11, 48), want: "a", automatic: true},
		{name: "equal load: the machine whose newest chat is oldest", a: load(0, 48, lastChat(time.Minute)), b: load(0, 48, lastChat(time.Hour)), c: load(0, 48, lastChat(time.Second)), want: "b", automatic: true},
		{name: "equal load: a machine never used first", a: load(1, 48, lastChat(time.Hour)), b: load(1, 48, lastChat(time.Hour)), c: load(1, 48), want: "c", automatic: true},
		{name: "the user's default wins, however busy", a: load(0, 48), b: load(30, 48, isDefault), c: load(0, 48), want: "b"},
		{name: "the user's default wins, offline too", a: load(0, 48), b: load(0, 48, isDefault, offline), c: load(0, 48), want: "b", passed: map[string]string{"b": PassedOffline}},
		{name: "least busy asked for: past the default", a: load(1, 48), b: load(30, 48, isDefault), c: load(0, 48), leastBusy: true, want: "c", automatic: true},
		{name: "least busy asked for: the default, when it is", a: load(1, 48), b: load(0, 48, isDefault), c: load(1, 48), leastBusy: true, want: "b", automatic: true},
		{
			name: "offline and draining machines are passed over",
			a:    load(0, 48, offline), b: load(0, 48, draining), c: load(20, 48), want: "c", automatic: true,
			passed: map[string]string{"a": PassedOffline, "b": PassedRestarting},
		},
		{
			name: "low disk and degraded machines are passed over",
			a:    load(0, 48, fullDisk), b: load(0, 48, degraded), c: load(20, 48), want: "c", automatic: true,
			passed: map[string]string{"a": PassedDisk, "b": PassedDegraded},
		},
		{name: "a stale disk report is no report", a: load(0, 48, oldFullDisk), b: load(1, 48), c: load(1, 48), want: "a", automatic: true},
		{
			name: "a checkout not seen since the machine connected",
			a:    load(0, 48, unverified), b: load(3, 48), c: load(4, 48), want: "b", automatic: true,
			passed: map[string]string{"a": PassedVerifying},
		},
		{
			name: "a machine without the workflow",
			a:    load(0, 48), b: load(3, 48), c: load(4, 48), provides: without("a"), want: "b", automatic: true,
			passed: map[string]string{"a": PassedNoWorkflow},
		},
		{
			name: "none can take a chat: default resolution",
			a:    load(0, 48, offline), b: load(0, 48, draining), c: load(0, 48, fullDisk), want: "a",
			passed: map[string]string{"a": PassedOffline, "b": PassedRestarting, "c": PassedDisk},
		},
		{
			name: "none can take a chat, least busy asked for: default resolution",
			a:    load(0, 48, offline), b: load(0, 48, offline), c: load(0, 48, offline), leastBusy: true, want: "a",
			passed: map[string]string{"a": PassedOffline, "b": PassedOffline, "c": PassedOffline},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := newRegistry()
			loads := fakeLoads{rows: map[string]core.MachineLoadRow{}}
			for id, row := range map[string]core.MachineLoadRow{"a": tc.a, "b": tc.b, "c": tc.c} {
				row.DaemonID = id
				loads.rows[id] = row
				reg.addDaemon(id, owner)
				reg.install(project, id, core.ProjectInstallInstalled)
			}
			machines := &fakeMachines{registry: reg, owner: owner, order: []string{"a"}}

			got, err := PlaceNewChat(context.Background(), reg, loads, machines,
				NewChat{UserID: owner, ProjectID: project, LeastBusy: tc.leastBusy, Provides: tc.provides})
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.DaemonID)
			assert.Equal(t, tc.automatic, got.Automatic)
			passed := map[string]string{}
			for _, m := range got.Machines {
				if m.PassedOver != "" {
					passed[m.DaemonID] = m.PassedOver
				}
			}
			if tc.passed == nil {
				tc.passed = map[string]string{}
			}
			assert.Equal(t, tc.passed, passed)
		})
	}
}

// Only machines with the project count, and only the user's own.
func TestPlaceNewChatWeighsOnlyTheUsersMachinesWithTheProject(t *testing.T) {
	reg := newRegistry()
	loads := fakeLoads{rows: map[string]core.MachineLoadRow{}}
	for id, user := range map[string]string{"with": owner, "cloning": owner, "without": owner, "foreign": "user-2"} {
		reg.addDaemon(id, user)
		row := load(0, 48)
		row.DaemonID = id
		loads.rows[id] = row
	}
	busy := loads.rows["with"]
	busy.LiveRuns = 40
	loads.rows["with"] = busy
	reg.install(project, "with", core.ProjectInstallInstalled)
	reg.install(project, "cloning", core.ProjectInstallInstalling)
	reg.install(project, "foreign", core.ProjectInstallInstalled)

	got, err := PlaceNewChat(context.Background(), reg, loads, nil, NewChat{UserID: owner, ProjectID: project})
	require.NoError(t, err)
	assert.Equal(t, "with", got.DaemonID)
	assert.Len(t, got.Machines, 1)
}

// A group chat attaches every project on its own machine, so a machine with
// only some of them is no choice, however idle.
func TestPlaceNewChatNeedsEveryAttachedProject(t *testing.T) {
	reg := newRegistry()
	loads := fakeLoads{rows: map[string]core.MachineLoadRow{}}
	for id, runs := range map[string]int{"idle": 0, "busy": 9} {
		reg.addDaemon(id, owner)
		reg.install(project, id, core.ProjectInstallInstalled)
		row := load(runs, 48)
		row.DaemonID = id
		loads.rows[id] = row
	}
	reg.install("proj-2", "busy", core.ProjectInstallInstalled)

	got, err := PlaceNewChat(context.Background(), reg, loads, nil,
		NewChat{UserID: owner, ProjectID: project, AttachedProjectIDs: []string{"proj-2", project, "proj-2"}})
	require.NoError(t, err)
	assert.Equal(t, "busy", got.DaemonID)
}

func TestPlaceNewChatWithNoMachine(t *testing.T) {
	reg := newRegistry()
	got, err := PlaceNewChat(context.Background(), reg, fakeLoads{}, &fakeMachines{registry: reg, owner: owner}, NewChat{UserID: owner, ProjectID: project})
	require.NoError(t, err)
	assert.Equal(t, NewChatPlacement{}, got)
}

// A project on no machine keeps plain default resolution.
func TestPlaceNewChatWithNoInstall(t *testing.T) {
	reg := newRegistry()
	reg.addDaemon("a", owner)
	got, err := PlaceNewChat(context.Background(), reg, fakeLoads{}, &fakeMachines{registry: reg, owner: owner, order: []string{"a"}}, NewChat{UserID: owner, ProjectID: project})
	require.NoError(t, err)
	assert.Equal(t, "a", got.DaemonID)
	assert.False(t, got.Automatic)
}

func TestPlaceNewChatReportsAFailedRead(t *testing.T) {
	reg := newRegistry()
	reg.addDaemon("a", owner)
	reg.install(project, "a", core.ProjectInstallInstalled)
	boom := errors.New("boom")
	_, err := PlaceNewChat(context.Background(), reg, fakeLoads{err: boom}, nil, NewChat{UserID: owner, ProjectID: project})
	assert.ErrorIs(t, err, boom)
}
