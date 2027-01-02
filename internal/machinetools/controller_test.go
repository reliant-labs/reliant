// Copyright (c) 2025 Reliant Labs
package machinetools

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	controlplanev1 "github.com/reliant-labs/reliant/gen/controlplane/controlplane/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/daemon_registry"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/stretchr/testify/require"
)

type fakeMachineRegistry struct {
	daemons map[string]*db.Daemon
	event   *core.TriggerEvent
	trigger *core.Trigger
	chat    *db.Chat
	pools   []*core.MachinePool
	members map[string][]core.MachinePoolMemberRow
}

func (f *fakeMachineRegistry) ListDaemonsByUserID(_ context.Context, userID string) ([]*db.Daemon, error) {
	var out []*db.Daemon
	for _, d := range f.daemons {
		if d.UserID == userID {
			out = append(out, d)
		}
	}
	return out, nil
}
func (f *fakeMachineRegistry) GetDaemon(_ context.Context, id string) (*db.Daemon, error) {
	if d, ok := f.daemons[id]; ok {
		return d, nil
	}
	return nil, errors.New("daemon not found")
}
func (f *fakeMachineRegistry) GetTriggerEventByChatID(context.Context, string) (*core.TriggerEvent, error) {
	if f.event == nil {
		return nil, core.ErrTriggerEventNotFound
	}
	return f.event, nil
}
func (f *fakeMachineRegistry) GetTrigger(context.Context, string) (*core.Trigger, error) {
	return f.trigger, nil
}
func (f *fakeMachineRegistry) GetChat(_ context.Context, id string) (*db.Chat, error) {
	if f.chat == nil || f.chat.ID != id {
		return nil, core.ErrChatNotFound
	}
	return f.chat, nil
}
func (f *fakeMachineRegistry) ListMachinePoolsForUser(context.Context, string) ([]*core.MachinePool, error) {
	return f.pools, nil
}
func (f *fakeMachineRegistry) ListMachinePoolMembers(_ context.Context, p *core.MachinePool, _ string) ([]core.MachinePoolMemberRow, error) {
	return f.members[p.ID], nil
}

type fakeWaker struct {
	woke []string
	err  error
}

func (f *fakeWaker) Wake(_ context.Context, _ string, s *toolexec.DaemonSelector) (toolexec.WakeResult, error) {
	f.woke = append(f.woke, s.ID)
	return toolexec.WakeResult{DaemonID: s.ID, Resumed: true}, f.err
}

type fakeMachineActions struct {
	calls []string
	// resized is the machine's status after a resize.
	resized controlplanev1.DaemonStatus
}

func (f *fakeMachineActions) SuspendDaemon(_ context.Context, jwt, id string) error {
	f.calls = append(f.calls, "suspend "+id+" as "+jwt)
	return nil
}
func (f *fakeMachineActions) ResizeDaemon(_ context.Context, jwt, id, size string) (controlplanev1.DaemonStatus, error) {
	f.calls = append(f.calls, "resize "+id+" "+size+" as "+jwt)
	return f.resized, nil
}

func TestMachineControllerActsOnlyOnTheUsersMachinesAsTheUser(t *testing.T) {
	size, phase := "xl", "suspended"
	repo := &fakeMachineRegistry{daemons: map[string]*db.Daemon{
		"cicd":   {ID: "cicd", UserID: "machine-owner", Name: "cicd", Size: &size, LifecyclePhase: &phase},
		"others": {ID: "others", UserID: "someone-else", Name: "theirs"},
	}}
	waker, actions := &fakeWaker{}, &fakeMachineActions{}
	m := New(Deps{Registry: repo, PoolRows: repo, Waker: waker, Actions: actions})
	ctx := context.Background()

	list, err := m.ListMachines(ctx, "machine-owner")
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, "xl", list[0].Size)
	require.Equal(t, "suspended", list[0].State)

	require.Error(t, m.StartMachine(ctx, "machine-owner", "others", false))
	require.Error(t, m.StopMachine(ctx, "machine-owner", "others"))
	require.Empty(t, waker.woke)

	auth.SetUserJWT("machine-owner", "")
	_, err = m.ResizeMachine(ctx, "machine-owner", "cicd", "2xl")
	require.ErrorContains(t, err, "no live sign-in")
	auth.SetUserJWT("machine-owner", "owner-session")
	_, err = m.ResizeMachine(ctx, "machine-owner", "cicd", "2xl")
	require.NoError(t, err)
	require.NoError(t, m.StopMachine(ctx, "machine-owner", "cicd"))
	require.Equal(t, []string{"resize cicd 2xl as owner-session", "suspend cicd as owner-session"}, actions.calls)
	require.NoError(t, m.StartMachine(ctx, "machine-owner", "cicd", true))
	require.Equal(t, []string{"cicd"}, waker.woke)

	// A run held to its own session never acts with the owner's.
	own := auth.WithRunSession(ctx, "machine-owner", "")
	require.ErrorContains(t, m.StopMachine(own, "machine-owner", "cicd"), "no live sign-in")
	require.Len(t, actions.calls, 2)
}

// The status the control plane answers a resize with says what the machine does.
func TestMachineControllerResizeReportsWhetherTheMachineStarts(t *testing.T) {
	repo := &fakeMachineRegistry{daemons: map[string]*db.Daemon{"cicd": {ID: "cicd", UserID: "machine-owner", Name: "cicd"}}}
	auth.SetUserJWT("machine-owner", "owner-session")
	for status, want := range map[controlplanev1.DaemonStatus]tools.ResizeOutcome{
		controlplanev1.DaemonStatus_DAEMON_STATUS_SUSPENDED: tools.ResizeAtNextStart,
		controlplanev1.DaemonStatus_DAEMON_STATUS_PENDING:   tools.ResizeStarting,
		controlplanev1.DaemonStatus_DAEMON_STATUS_FAILED:    tools.ResizeNotStarted,
	} {
		m := New(Deps{Registry: repo, PoolRows: repo, Waker: &fakeWaker{}, Actions: &fakeMachineActions{resized: status}, Pools: &daemon_registry.Service{}})
		got, err := m.ResizeMachine(context.Background(), "machine-owner", "cicd", "2xl")
		require.NoError(t, err)
		require.Equal(t, want, got, status)
	}
}

// A run with nothing to wake a machine with is told how it gets a sign-in,
// whether or not a trigger launched it.
func TestMachineControllerStartWithoutASignInSaysHowToGetOne(t *testing.T) {
	repo := &fakeMachineRegistry{daemons: map[string]*db.Daemon{"cicd": {ID: "cicd", UserID: "machine-owner", Name: "cicd"}}}
	for _, wakeErr := range []error{toolexec.ErrAutomationAccessNotGranted, toolexec.ErrNoSessionToWake} {
		m := New(Deps{Registry: repo, PoolRows: repo, Waker: &fakeWaker{err: wakeErr}, Actions: &fakeMachineActions{}, Pools: &daemon_registry.Service{}})
		require.ErrorContains(t, m.StartMachine(context.Background(), "machine-owner", "cicd", false), "no live sign-in to act as the user")
	}
}

func TestMachineControllerActivationMachineIsTheUnattendedTriggersMachine(t *testing.T) {
	triggerID := "trigger"
	repo := &fakeMachineRegistry{trigger: &core.Trigger{ID: triggerID, DaemonID: "cicd"}}
	m := New(Deps{Registry: repo, PoolRows: repo})
	ctx := context.Background()

	got, err := m.ActivationMachine(ctx, "chat")
	require.NoError(t, err)
	require.Empty(t, got, "no launch event: no activation")

	repo.event = &core.TriggerEvent{Kind: core.TriggerEventKindChatStart, TriggerID: &triggerID}
	got, err = m.ActivationMachine(ctx, "chat")
	require.NoError(t, err)
	require.Empty(t, got, "an attended launch is no activation")

	repo.event = &core.TriggerEvent{Kind: core.TriggerEventKindSchedule, TriggerID: &triggerID}
	got, err = m.ActivationMachine(ctx, "chat")
	require.NoError(t, err)
	require.Equal(t, "cicd", got)

	// A pool-bound activation's machine is the member its chat was placed on.
	member := "cicd-2"
	repo.trigger = &core.Trigger{ID: triggerID, MachinePoolID: "pool-cicd"}
	repo.chat = &db.Chat{ID: "chat", ActiveDaemonID: &member}
	got, err = m.ActivationMachine(ctx, "chat")
	require.NoError(t, err)
	require.Equal(t, "cicd-2", got)
}

func TestMachineControllerListsPoolsAndLabels(t *testing.T) {
	repo := &fakeMachineRegistry{
		daemons: map[string]*db.Daemon{"cicd": {ID: "cicd", UserID: "u", Name: "cicd", Labels: map[string]string{"pool": "cicd"}}},
		pools:   []*core.MachinePool{{ID: "p1", Name: "cicd"}},
		members: map[string][]core.MachinePoolMemberRow{"p1": {{DaemonID: "cicd", LiveRuns: 2}}},
	}
	list, err := New(Deps{Registry: repo, PoolRows: repo}).ListMachines(context.Background(), "u")
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, map[string]string{"pool": "cicd"}, list[0].Labels)
	require.Equal(t, []string{"cicd"}, list[0].Pools)
	require.Equal(t, 2, list[0].LiveRuns["cicd"])
}

// fakeLoads is the registry's ListDaemons; it answers no other rpc.
type fakeLoads struct {
	machinePoolAdmin
	daemons []*pb.DaemonInfo
	err     error
	asUser  string
}

func (f *fakeLoads) ListDaemons(ctx context.Context, _ *connect.Request[pb.ListDaemonsRequest]) (*connect.Response[pb.ListDaemonsResponse], error) {
	f.asUser, _ = auth.GetUserIDFromContext(ctx)
	if f.err != nil {
		return nil, f.err
	}
	return connect.NewResponse(&pb.ListDaemonsResponse{Daemons: f.daemons}), nil
}

func TestMachineControllerListsEachConnectedMachinesLoad(t *testing.T) {
	repo := &fakeMachineRegistry{daemons: map[string]*db.Daemon{
		"cicd": {ID: "cicd", UserID: "u", Name: "cicd"},
		"off":  {ID: "off", UserID: "u", Name: "off"},
	}}
	busy, disk := 0.98, &pb.DiskReport{Volumes: []*pb.DiskVolume{{TotalBytes: 100 << 30, FreeBytes: 40 << 30}}}
	loads := &fakeLoads{daemons: []*pb.DaemonInfo{
		{DaemonId: "cicd", Resources: &pb.DaemonResourceStats{Machine: &pb.MachineStats{CpuBusyRatio: &busy}}, Disk: disk},
		{DaemonId: "off", Disk: disk},
	}}
	m := New(Deps{Registry: repo, PoolRows: repo, Waker: &fakeWaker{}, Actions: &fakeMachineActions{}, Pools: loads})
	byID := func() map[string]string {
		list, err := m.ListMachines(context.Background(), "u")
		require.NoError(t, err)
		out := map[string]string{}
		for _, s := range list {
			out[s.ID] = s.Load
		}
		return out
	}
	require.Equal(t, map[string]string{"cicd": "CPU 98% busy, disk 40 GiB of 100 GiB free", "off": ""}, byID(),
		"a machine that is not connected shows no load, though its last disk report is stored")
	require.Equal(t, "u", loads.asUser)

	loads.err = errors.New("registry down")
	require.Equal(t, map[string]string{"cicd": "", "off": ""}, byID(), "a failed read of the load does not fail the list")
}

// The worker's label and pool writes reach the real registry rpcs with no
// request credential: they land only when the tool marked the ctx with the
// card a person approved, and are refused (person_required) otherwise.
func TestMachineControllerPoolWritesNeedTheApprovedCard(t *testing.T) {
	var writes []string
	registry, err := daemon_registry.New(daemon_registry.Deps{
		Logger: slog.New(slog.DiscardHandler), Config: &config.Config{},
		Mirror: &daemon_registry.MockMirror{},
		Repo: &daemon_registry.MockRepository{
			GetDaemonFunc:           func(_ context.Context, id string) (*db.Daemon, error) { return &db.Daemon{ID: id, UserID: "u"}, nil },
			ListDaemonsByUserIDFunc: func(context.Context, string) ([]*db.Daemon, error) { return nil, nil },
		},
		Pools: &daemon_registry.MockPools{
			SetDaemonLabelsFunc: func(_ context.Context, userID, id string, _ map[string]string) (bool, error) {
				writes = append(writes, "label "+id+" for "+userID)
				return true, nil
			},
			PutMachinePoolFunc: func(_ context.Context, p *core.MachinePool, _ string, _ time.Time) (*core.MachinePool, error) {
				writes = append(writes, "put "+p.Name+" for "+p.UserID)
				return p, nil
			},
			DeleteMachinePoolByNameFunc: func(_ context.Context, userID, name string) error {
				writes = append(writes, "delete "+name+" for "+userID)
				return nil
			},
			ListMachinePoolsForUserFunc: func(context.Context, string) ([]*core.MachinePool, error) { return nil, nil },
			ListMachinePoolMembersFunc: func(context.Context, *core.MachinePool, string) ([]core.MachinePoolMemberRow, error) {
				return nil, nil
			},
		},
	})
	require.NoError(t, err)
	repo := &fakeMachineRegistry{daemons: map[string]*db.Daemon{"cicd": {ID: "cicd", UserID: "u"}}}
	m := New(Deps{Registry: repo, PoolRows: repo, Pools: registry})
	spec := tools.MachinePoolSpec{Name: "cicd", MemberIdleTimeout: "10m"}

	bare := context.Background()
	for _, err := range []error{
		m.SetMachineLabels(bare, "u", "cicd", map[string]string{"pool": "cicd"}),
		func() error { _, err := m.PutMachinePool(bare, "u", spec); return err }(),
		m.DeleteMachinePool(bare, "u", "cicd"),
	} {
		require.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "a write with no approved card: %v", err)
	}
	require.Empty(t, writes)

	approved := auth.WithApprovedCard(bare, "call-1")
	require.NoError(t, m.SetMachineLabels(approved, "u", "cicd", map[string]string{"pool": "cicd"}))
	_, err = m.PutMachinePool(approved, "u", spec)
	require.NoError(t, err)
	require.NoError(t, m.DeleteMachinePool(approved, "u", "cicd"))
	require.Equal(t, []string{"label cicd for u", "put cicd for u", "delete cicd for u"}, writes)
}

type fakeSettings struct {
	rows []*core.Setting
	err  error
}

func (f fakeSettings) ListSettingsByKey(_ context.Context, _, key string) ([]*core.Setting, error) {
	if key != automationpolicy.ApprovalSettingKey {
		return nil, errors.New("unexpected key " + key)
	}
	return f.rows, f.err
}

// The approvals setting is the chat owner's, a project's own row first; what
// cannot be read is an error, so the tool asks for a card.
func TestMachineControllerApprovalMode(t *testing.T) {
	org, project := "org", "p"
	chat := &db.Chat{ID: "c", UserID: "u", ProjectID: project, OrgID: &org}
	never := &core.Setting{Key: automationpolicy.ApprovalSettingKey, Value: "never"}
	skipAll := &core.Setting{Key: automationpolicy.ApprovalSettingKey, Value: "skip_all"}
	always := &core.Setting{Key: automationpolicy.ApprovalSettingKey, Value: "always", ProjectID: &project}
	for name, tc := range map[string]struct {
		settings settingsReader
		chat     *db.Chat
		want     automationpolicy.ApprovalMode
		fails    bool
	}{
		"unset is the default":      {settings: fakeSettings{}, chat: chat, want: automationpolicy.DefaultApprovalMode},
		"the account's":             {settings: fakeSettings{rows: []*core.Setting{never}}, chat: chat, want: automationpolicy.ApprovalNever},
		"skip all":                  {settings: fakeSettings{rows: []*core.Setting{skipAll}}, chat: chat, want: automationpolicy.ApprovalSkipAll},
		"skip all, no organization": {settings: fakeSettings{rows: []*core.Setting{skipAll}}, chat: &db.Chat{ID: "c", UserID: "u", ProjectID: project}, fails: true},
		"the project's wins":        {settings: fakeSettings{rows: []*core.Setting{never, always}}, chat: chat, want: automationpolicy.ApprovalAlways},
		"a failed read":             {settings: fakeSettings{err: errors.New("down")}, chat: chat, fails: true},
		"never, no organization":    {settings: fakeSettings{rows: []*core.Setting{never}}, chat: &db.Chat{ID: "c", UserID: "u", ProjectID: project}, fails: true},
		"no settings in a runtime":  {chat: chat, fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			repo := &fakeMachineRegistry{}
			m := New(Deps{Registry: repo, PoolRows: repo, Waker: &fakeWaker{}, Actions: &fakeMachineActions{}, Pools: &daemon_registry.Service{}, Settings: tc.settings})
			got, err := m.ApprovalMode(context.Background(), tc.chat)
			if tc.fails {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}
