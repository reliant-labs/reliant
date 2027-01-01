// Copyright (c) 2025 Reliant Labs

package toolexec

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/callmachine"
	"github.com/reliant-labs/reliant/internal/daemonoffline"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/nomachine"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// endUserRecords is a daemon registry that also says which chats have an end
// user.
type endUserRecords struct {
	fakeDaemonRecords

	mu      sync.Mutex
	endUser map[string]bool
	err     error
	asked   int
	// registryErr fails the daemon registry's read, as err fails the chat's.
	registryErr error
}

func (f *endUserRecords) ListDaemonsByUserID(ctx context.Context, userID string) ([]*db.Daemon, error) {
	if f.registryErr != nil {
		return nil, f.registryErr
	}
	return f.fakeDaemonRecords.ListDaemonsByUserID(ctx, userID)
}

func (f *endUserRecords) ChatHasEndUser(_ context.Context, chatID string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked++
	if f.err != nil {
		return false, f.err
	}
	return f.endUser[chatID], nil
}

func (f *endUserRecords) reads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asked
}

func (f *endUserRecords) fail(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.err = err
}

// fencedRig is a router whose user has one connected machine, with everything
// published to any daemon recorded.
func fencedRig(t *testing.T, opts ...NATSRouterOption) (*NATSDaemonRouter, *endUserRecords, func() []string) {
	t.Helper()
	nc := onlineTestNATS(t)
	records := &endUserRecords{
		fakeDaemonRecords: fakeDaemonRecords{daemons: []*db.Daemon{{ID: "d1", UserID: "u", IsDefault: true}}, attached: []string{"d1"}},
		endUser:           map[string]bool{"for-an-end-user": true},
	}
	// The machine answers, so a call that wrongly reaches it succeeds.
	answerDispatch(t, nc, "u", "d1")
	sub, err := nc.SubscribeSync(">")
	require.NoError(t, err)
	require.NoError(t, nc.Flush())
	var sent []string
	// A flush returns once the server has delivered what was published before
	// it to the subscription's queue, so the queue is complete.
	published := func() []string {
		require.NoError(t, nc.Flush())
		for {
			queued, _, err := sub.Pending()
			require.NoError(t, err)
			if queued == 0 {
				return sent
			}
			m, err := sub.NextMsg(time.Second)
			require.NoError(t, err)
			sent = append(sent, m.Subject)
		}
	}
	return NewNATSDaemonRouter(nc, append([]NATSRouterOption{WithDatabase(records)}, opts...)...), records, published
}

// forChat is a context for chatID's work, bounded so a call that wrongly goes
// out fails the test instead of waiting for an answer.
func forChat(t *testing.T, chatID string) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return nomachine.WithChat(ctx, chatID)
}

// machineCalls is every router method that reaches, wakes or places on a
// machine, each made the way a caller that names its machine would.
func machineCalls(ctx context.Context, r *NATSDaemonRouter) map[string]func() error {
	d1 := &DaemonSelector{ID: "d1"}
	tool := func() *ToolExecutionRequest { return &ToolExecutionRequest{RequestID: "r1", ToolName: "shell"} }
	first := func(_ any, err error) error { return err }
	return map[string]func() error{
		"DispatchReachable": func() error {
			if r.DispatchReachable(ctx, "u", d1) {
				return nil
			}
			return nomachine.ErrNoMachine
		},
		"EnqueueDaemonCommand": func() error { return first(r.EnqueueDaemonCommand(ctx, "u", "x.y", nil, 100)) },
		"EnsureAwake":          func() error { return first(r.EnsureAwake(ctx, "u", d1)) },
		"OpenLocalModelHTTP": func() error {
			return first(r.OpenLocalModelHTTP(ctx, "u", "d1", &reliantv1.LocalModelHTTPRequest{EndpointId: "e"}))
		},
		"PlacementDaemonID": func() error { return first(r.PlacementDaemonID(ctx, "u", "d1")) },
		// Reattach reports why it could not as text.
		"ReattachToolRequest": func() error {
			_, _, err := r.ReattachToolRequest(ctx, "u", "req_1", d1)
			if errors.Is(err, ErrReattachUndetermined) && strings.Contains(err.Error(), nomachine.ErrNoMachine.Error()) {
				return nomachine.ErrNoMachine
			}
			return err
		},
		"RefreshLocalModels":            func() error { return first(r.RefreshLocalModels(ctx, "u", "d1")) },
		"RequestDaemonRestart":          func() error { return r.RequestDaemonRestart(ctx, "u", "d1", &reliantv1.RestartRequested{}) },
		"ResolveDaemonID":               func() error { return first(r.ResolveDaemonID(ctx, "u")) },
		"ResolveDaemonIDForSelector":    func() error { return first(r.ResolveDaemonIDForSelector(ctx, "u", d1)) },
		"SendDaemonCommand":             func() error { return first(r.SendDaemonCommand(ctx, "u", "x.y", nil, 100)) },
		"SendDaemonCommandToDaemon":     func() error { return first(r.SendDaemonCommandToDaemon(ctx, "u", "d1", "x.y", nil, 100)) },
		"SendDaemonCommandWithSelector": func() error { return first(r.SendDaemonCommandWithSelector(ctx, "u", d1, "x.y", nil, 100)) },
		"SendKillProcess":               func() error { return r.SendKillProcess(ctx, "u", "p1") },
		"SendLoadProjectConfigs":        func() error { return r.SendLoadProjectConfigs(ctx, "u", "/p", "r1") },
		"SendLoadProjectConfigsToDaemon": func() error {
			return r.SendLoadProjectConfigsToDaemon(ctx, "u", "d1", "/p", "r1")
		},
		"SendTerminalInput":       func() error { return r.SendTerminalInput(ctx, "u", "s1", nil) },
		"SendTerminalResize":      func() error { return r.SendTerminalResize(ctx, "u", "s1", 80, 24) },
		"SendToolRequest":         func() error { return r.SendToolRequest(ctx, "u", tool()) },
		"SendToolRequestSync":     func() error { return first(r.SendToolRequestSync(ctx, "u", tool())) },
		"SendWatchProjectConfigs": func() error { return r.SendWatchProjectConfigs(ctx, "u", "/p", false) },
		"SendWatchProjectConfigsToDaemon": func() error {
			return r.SendWatchProjectConfigsToDaemon(ctx, "u", "d1", "/p", false)
		},
		"SendToolRequestSyncWithSelector": func() error { return first(r.SendToolRequestSyncWithSelector(ctx, "u", tool(), d1)) },
		"SubscribeProcessOutput": func() error {
			_, _, err := r.SubscribeProcessOutput(ctx, "u", "p1", false)
			return err
		},
		"SubscribeResumableTerminalOutput": func() error {
			_, _, _, err := r.SubscribeResumableTerminalOutput(ctx, "u", "s1")
			return err
		},
		"SubscribeTerminalOutput": func() error {
			_, _, err := r.SubscribeTerminalOutput(ctx, "u", "s1")
			return err
		},
		"Wake":       func() error { return first(r.Wake(ctx, "u", d1)) },
		"WakeForRun": func() error { return first(r.WakeForRun(ctx, "u", d1)) },
	}
}

// notMachineCall is a router method that does not ask the chat whether it may
// use a machine: why it need not, the call, and what the call sends a machine.
type notMachineCall struct {
	why   string
	call  func(ctx context.Context, r *NATSDaemonRouter) error
	sends []string
}

// notMachineCalls is every other exported router method.
var notMachineCalls = map[string]notMachineCall{
	"Close": {
		why:  "closes the router",
		call: func(_ context.Context, r *NATSDaemonRouter) error { return r.Close() },
	},
	"IsDaemonOnline": {
		why: "asks the gateway and the records whether a machine is connected; runs nothing on it",
		call: func(ctx context.Context, r *NATSDaemonRouter) error {
			_, err := r.IsDaemonOnline(ctx, "u", nil)
			return err
		},
	},
	"MachineHealth": {
		why: "reads the machine's record",
		call: func(ctx context.Context, r *NATSDaemonRouter) error {
			_, err := r.MachineHealth(ctx, "u", nil)
			return err
		},
	},
	"MachineState": {
		why: "reads the machine's record",
		call: func(ctx context.Context, r *NATSDaemonRouter) error {
			_, err := r.MachineState(ctx, "u", nil)
			return err
		},
	},
	"SendToolExecutionCancel": {
		why: "ends a request already sent and starts nothing, so it goes out whatever the chat would answer",
		call: func(ctx context.Context, r *NATSDaemonRouter) error {
			return r.SendToolExecutionCancel(ctx, "u", "req-1", "stop")
		},
		sends: []string{"tools.cancel.u.d1"},
	},
	"SendToolExecutionBackground": {
		why: "detaches a request already sent and starts nothing, so it goes out whatever the chat would answer",
		call: func(ctx context.Context, r *NATSDaemonRouter) error {
			return r.SendToolExecutionBackground(ctx, "u", "req-1", "call-1")
		},
		sends: []string{"tools.background.u.d1"},
	},
}

// toMachines is the published subjects a machine would receive: a reply and a
// question to the gateway are neither.
func toMachines(subjects []string) []string {
	var out []string
	for _, s := range subjects {
		if !strings.HasPrefix(s, "_INBOX.") && !strings.HasPrefix(s, "daemon.v1.query.") {
			out = append(out, s)
		}
	}
	return out
}

func TestEveryRouterMethodRefusesAnEndUsersChatOrSaysWhyNot(t *testing.T) {
	t.Parallel()
	router, _, published := fencedRig(t)
	calls := machineCalls(forChat(t, "for-an-end-user"), router)

	methods := reflect.TypeOf(router)
	for i := range methods.NumMethod() {
		name := methods.Method(i).Name
		_, called := calls[name]
		_, exempt := notMachineCalls[name]
		assert.True(t, called != exempt, "router method %s must refuse a chat with an end user, or be listed in notMachineCalls with its reason", name)
	}
	for name, call := range calls {
		err := call()
		assert.ErrorIs(t, err, nomachine.ErrNoMachine, name)
	}
	assert.Empty(t, published(), "nothing may be published for a chat with an end user")
}

func TestAFailedEndUserReadRefusesTheMachineCallAndIsNotRemembered(t *testing.T) {
	t.Parallel()
	router, records, published := fencedRig(t)
	records.fail(errors.New("database is away"))
	ctx := forChat(t, "of-the-owner")

	_, err := router.SendDaemonCommandToDaemon(ctx, "u", "d1", "x.y", nil, 100)
	require.ErrorIs(t, err, ErrMachineCheckFailed)
	assert.NotErrorIs(t, err, nomachine.ErrNoMachine, "an unread chat is not a chat with no machine")
	assert.False(t, daemonoffline.IsToolResultContent(err.Error()), "it must not count as a machine gone offline")
	_, err = router.SendToolRequestSync(ctx, "u", &ToolExecutionRequest{RequestID: "r1", ToolName: "shell"})
	require.ErrorIs(t, err, ErrMachineCheckFailed)
	assert.Empty(t, published())

	// The read works again: the same chat's next call goes through.
	records.fail(nil)
	require.NoError(t, router.SendLoadProjectConfigsToDaemon(ctx, "u", "d1", "/p", "r1"))
	assert.Len(t, published(), 1)
}

// Each entry of notMachineCalls, held to its reason: the method reads no chat,
// so one that cannot be read does not stop it, and it sends a machine nothing
// but what the entry names.
func TestARouterCallThatAsksNoChatDoesWhatItsReasonSays(t *testing.T) {
	t.Parallel()
	for name, method := range notMachineCalls {
		router, records, published := fencedRig(t)
		respondOnline(t, router.nc, "d1")
		records.fail(errors.New("database is away"))

		require.NoError(t, method.call(forChat(t, "of-the-owner"), router), "%s: %s", name, method.why)
		assert.Zero(t, records.reads(), "%s: %s", name, method.why)
		assert.Equal(t, method.sends, toMachines(published()), "%s: %s", name, method.why)
	}
}

// A cancel and a move to the background that name no machine, for a request
// this process did not send, go out for a chat that is deleted or cannot be
// read. A call that would run something for the same chat is refused.
func TestASignalGoesOutWhenItsChatCannotBeRead(t *testing.T) {
	t.Parallel()
	for situation, readErr := range map[string]error{
		"the chat was deleted": fmt.Errorf("%w: of-the-owner", core.ErrChatNotFound),
		"the chat read fails":  errors.New("database is away"),
	} {
		t.Run(situation, func(t *testing.T) {
			t.Parallel()
			router, records, published := fencedRig(t)
			records.fail(readErr)
			ctx := forChat(t, "of-the-owner")

			require.NoError(t, router.SendToolExecutionCancel(ctx, "u", "req-1", "stop"))
			require.NoError(t, router.SendToolExecutionBackground(ctx, "u", "req-1", "call-1"))
			signals := []string{"tools.cancel.u.d1", "tools.background.u.d1"}
			assert.Equal(t, signals, published())
			assert.Zero(t, records.reads())

			_, err := router.SendToolRequestSync(ctx, "u", &ToolExecutionRequest{RequestID: "req-2", ToolName: "shell"})
			assert.ErrorIs(t, err, ErrMachineCheckFailed)
			_, err = router.SendDaemonCommandToDaemon(ctx, "u", "d1", "x.y", nil, 100)
			assert.ErrorIs(t, err, ErrMachineCheckFailed)
			assert.ErrorIs(t, router.SendKillProcess(ctx, "u", "p1"), ErrMachineCheckFailed)
			assert.Equal(t, signals, published(), "only the signals were sent")
		})
	}
}

// With the daemon registry away as well, a signal for a request this process
// sent, or one that names its machine, still goes out. One whose machine has to
// be chosen fails on the registry read.
func TestASignalWithTheDatabaseAway(t *testing.T) {
	t.Parallel()
	router, records, published := fencedRig(t)
	away := errors.New("database is away")
	records.fail(away)
	records.registryErr = away
	ctx := forChat(t, "of-the-owner")

	for _, err := range []error{
		router.SendToolExecutionCancel(ctx, "u", "req-1", "stop"),
		router.SendToolExecutionBackground(ctx, "u", "req-1", "call-1"),
	} {
		require.ErrorIs(t, err, away)
		assert.NotErrorIs(t, err, ErrMachineCheckFailed)
	}
	assert.Empty(t, published())

	router.inflight.record("u", "d1", "req-1")
	require.NoError(t, router.SendToolExecutionCancel(ctx, "u", "req-1", "stop"))
	require.NoError(t, router.SendToolExecutionCancel(callmachine.With(ctx, "d1"), "u", "req-9", "stop"))
	assert.Equal(t, []string{"tools.cancel.u.d1", "tools.cancel.u.d1"}, published())
}

// A signal for an end user's chat sends the signal and nothing else: nothing is
// started, woken or placed. A sleeping machine stays asleep.
func TestASignalForAnEndUsersChatStartsAndWakesNothing(t *testing.T) {
	t.Parallel()
	resumer := &fakeResumer{}
	router, records, published := fencedRig(t, WithDaemonResumer(resumer))
	ctx := forChat(t, "for-an-end-user")

	require.NoError(t, router.SendToolExecutionCancel(ctx, "u", "req-1", "stop"))
	require.NoError(t, router.SendToolExecutionBackground(ctx, "u", "req-1", "call-1"))
	signals := []string{"tools.cancel.u.d1", "tools.background.u.d1"}
	assert.Equal(t, signals, published())

	records.daemons[0].LifecyclePhase = strPtr("suspended")
	records.attached = nil
	err := router.SendToolExecutionCancel(ctx, "u", "req-1", "stop")
	assert.True(t, IsDaemonSuspended(err), "err = %v", err)
	err = router.SendToolExecutionBackground(ctx, "u", "req-1", "call-1")
	assert.True(t, IsDaemonSuspended(err), "err = %v", err)

	assert.Equal(t, signals, published())
	assert.Empty(t, resumer.calls)
}

// A run marked as having no machine chooses none for a signal either: the mark
// is on the context and costs no read. What this process sent can still be
// stopped.
func TestAMarkedRunChoosesNoMachineForASignal(t *testing.T) {
	t.Parallel()
	router, records, published := fencedRig(t)
	ctx := nomachine.With(forChat(t, "of-the-owner"))

	require.ErrorIs(t, router.SendToolExecutionCancel(ctx, "u", "req-1", "stop"), nomachine.ErrNoMachine)
	require.ErrorIs(t, router.SendToolExecutionBackground(ctx, "u", "req-1", "call-1"), nomachine.ErrNoMachine)
	assert.Empty(t, published())

	router.inflight.record("u", "d1", "req-1")
	require.NoError(t, router.SendToolExecutionCancel(ctx, "u", "req-1", "stop"))
	assert.Equal(t, []string{"tools.cancel.u.d1"}, published())
	assert.Zero(t, records.reads())
}

// A router whose records cannot say which chats have an end user reaches no
// machine for a chat. Work that names none goes through.
func TestARouterThatCannotTellRefusesAChatsMachineCall(t *testing.T) {
	t.Parallel()
	nc := onlineTestNATS(t)
	for name, router := range map[string]*NATSDaemonRouter{
		"records that do not say": NewNATSDaemonRouter(nc, WithDatabase(&fakeDaemonRecords{})),
		"no records":              NewNATSDaemonRouter(nc),
	} {
		err := router.SendLoadProjectConfigsToDaemon(forChat(t, "of-the-owner"), "u", "d1", "/p", "r1")
		assert.ErrorIs(t, err, ErrMachineCheckFailed, name)
		assert.NoError(t, router.SendLoadProjectConfigsToDaemon(context.Background(), "u", "d1", "/p", "r1"), name)
	}
}

func TestTheEndUserReadIsMadeOncePerChatAndOnlyForAMachine(t *testing.T) {
	t.Parallel()
	router, records, published := fencedRig(t)
	ctx := forChat(t, "of-the-owner")
	assert.Zero(t, records.reads())

	for range 3 {
		require.NoError(t, router.SendLoadProjectConfigsToDaemon(ctx, "u", "d1", "/p", "r1"))
	}
	assert.Equal(t, 1, records.reads())
	assert.Len(t, published(), 3)

	// Work for no chat goes through as it did, and asks nothing.
	require.NoError(t, router.SendLoadProjectConfigsToDaemon(context.Background(), "u", "d1", "/p", "r1"))
	assert.Equal(t, 1, records.reads())
}

// An MCP runtime lists and calls without a context, and is still judged for
// the chat it was bound to.
func TestAnMCPRuntimeKeepsItsChat(t *testing.T) {
	t.Parallel()
	router, _, published := fencedRig(t)
	ctx := context.WithValue(forChat(t, "for-an-end-user"), auth.UserIDContextKey, "u")
	bound := NewDaemonMCPContextBinder(router).Bind(&rctx.ToolContext{Context: ctx})

	_, err := bound.MCP.ListProjectTools("/p")
	assert.ErrorIs(t, err, nomachine.ErrNoMachine)
	_, err = bound.MCP.CallTool("s", "server", "tool", nil)
	assert.ErrorIs(t, err, nomachine.ErrNoMachine)
	load := bound.MCP.EnsureProjectServersLoaded(ctx, "/p")
	assert.Empty(t, load.LoadedServers)
	assert.Empty(t, published())
}

// The records both processes build their router on answer from the chat's row.
func TestTheRecordsRoutersAreBuiltOnRefuseAnEndUsersChat(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	now := time.Now().UTC()
	endUser := uuid.NewString()
	for id, who := range map[string]*string{"of-the-owner": nil, "for-an-end-user": &endUser} {
		require.NoError(t, rowreads.Of(env.Repo).CreateChat(context.Background(), &db.Chat{
			ID: id, Title: id, ProjectID: storetest.SeedProjectID, UserID: storetest.SeedUserID,
			EndUserID: who, State: db.ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now,
		}))
	}
	router := NewNATSDaemonRouter(nil, WithDatabase(rowreads.Of(env.Repo)))

	require.ErrorIs(t, router.refuseNoMachine(forChat(t, "for-an-end-user")), nomachine.ErrNoMachine)
	require.NoError(t, router.refuseNoMachine(forChat(t, "of-the-owner")))
	require.ErrorIs(t, router.refuseNoMachine(forChat(t, "no-such-chat")), ErrMachineCheckFailed)
}

// save_to and every other file a server tool writes goes through the daemon
// client the executor hands it, which sends through the router.
func TestAFileWriteForAnEndUsersChatReachesNoMachine(t *testing.T) {
	t.Parallel()
	router, _, published := fencedRig(t)
	client := RemoteDaemonClients(router)("u", &DaemonSelector{ID: "d1"})

	_, err := client.WriteBinaryFile(forChat(t, "for-an-end-user"), "/p/image.png", []byte("x"))
	require.ErrorIs(t, err, nomachine.ErrNoMachine)
	assert.Empty(t, published())
}
