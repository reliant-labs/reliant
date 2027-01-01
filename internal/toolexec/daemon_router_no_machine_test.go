// Copyright (c) 2025 Reliant Labs

package toolexec

import (
	"context"
	"errors"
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
	"github.com/reliant-labs/reliant/internal/daemonoffline"
	"github.com/reliant-labs/reliant/internal/db"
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
func fencedRig(t *testing.T) (*NATSDaemonRouter, *endUserRecords, func() []string) {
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
	return NewNATSDaemonRouter(nc, WithDatabase(records)), records, published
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

// notMachineCalls is every other exported router method, and why it needs no
// check of its own.
var notMachineCalls = map[string]string{
	"Close":                       "closes the router",
	"IsDaemonOnline":              "asks the gateway and the records whether a machine is connected; runs nothing on it",
	"MachineHealth":               "reads the machine's record",
	"MachineState":                "reads the machine's record",
	"SendToolExecutionCancel":     "stops a request already sent; a refused run sends none",
	"SendToolExecutionBackground": "detaches a request already sent; a refused run sends none",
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
