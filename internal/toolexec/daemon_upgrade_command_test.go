// Copyright (c) 2026 Reliant Labs
package toolexec

import (
	"context"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// refusingCommandMgr is an updatingDaemonMgr whose daemon refuses commands
// that start work while it drains, answering with refusal.
type refusingCommandMgr struct {
	*updatingDaemonMgr
	refusal *reliantv1.DaemonCommandResponse
}

func (m refusingCommandMgr) SendDaemonCommandToDaemon(ctx context.Context, userID, daemonID string, req *reliantv1.DaemonCommandRequest) (*reliantv1.DaemonCommandResponse, error) {
	if m.updating() {
		m.mu.Lock()
		m.refused++
		m.mu.Unlock()
		return m.refusal, nil
	}
	return m.updatingDaemonMgr.SendDaemonCommandToDaemon(ctx, userID, daemonID, req)
}

func refusingCommandRouter(t *testing.T, refusal *reliantv1.DaemonCommandResponse) (*NATSDaemonRouter, *reconnectingDaemon, *updatingDaemonMgr) {
	t.Helper()
	router, daemon, mgr := updatingTestRouter(t, true)
	daemon.disconnect()
	daemon.bridge.mgr = refusingCommandMgr{updatingDaemonMgr: mgr, refusal: refusal}
	daemon.connect()
	return router, daemon, mgr
}

// Prod issues 35241d67 and 43bddcf9: a draining machine's refusal of
// worktree.create reached the server as bare text and was taken for a server
// fault. It is the machine's state, whichever daemon said it.
func TestDaemonCommand_RefusedByADrainingDaemonIsTheMachinesState(t *testing.T) {
	for name, refusal := range map[string]*reliantv1.DaemonCommandResponse{
		"with the code": {ErrorMessage: "reworded one day", ErrorCode: ErrorCodeDaemonUpdating},
		"a daemon that predates the code": {
			ErrorMessage: "this machine is restarting and does not start worktree.create until it is back; retry after the restart"},
		"a daemon older than #4501": {ErrorMessage: "this machine is restarting for an update; retry after the restart"},
	} {
		t.Run(name, func(t *testing.T) {
			router, _, mgr := refusingCommandRouter(t, refusal)
			_, err := router.SendDaemonCommandToDaemon(context.Background(), reconnectUser, reconnectDaemon, "worktree.create", []byte(`{}`), 5000)
			require.Error(t, err)
			assert.ErrorIs(t, err, ErrDaemonUpdating)
			assert.ErrorIs(t, err, ErrNotDispatched, "nothing ran")
			assert.Equal(t, svcerr.ClassUser, svcerr.Classify(err), "never an ERROR line, so never an issue")
			assert.Equal(t, mgr.updatingUntil.UnixMilli(), DaemonUpdatingUntil(err).UnixMilli(), "the caller hears when the drain ends")
		})
	}
}

// A failure that only quotes the sentence, or that carries another code, is
// the command's own.
func TestDaemonCommand_OtherFailuresAreNotARestart(t *testing.T) {
	sentence := RestartRefusal("worktree.create").Error()
	for name, failure := range map[string]*reliantv1.DaemonCommandResponse{
		"quotes the sentence": {ErrorMessage: "git: exit status 1: " + sentence},
		"another failure":     {ErrorMessage: "fatal: not a git repository"},
	} {
		t.Run(name, func(t *testing.T) {
			router, _, _ := refusingCommandRouter(t, failure)
			_, err := router.SendDaemonCommandToDaemon(context.Background(), reconnectUser, reconnectDaemon, "worktree.create", []byte(`{}`), 5000)
			require.Error(t, err)
			assert.NotErrorIs(t, err, ErrDaemonUpdating)
		})
	}
	assert.False(t, isRestartRefusal("worktree.create", "SOMETHING_ELSE", sentence), "the code decides when there is one")
}

// A caller that waits for its machine (an agent's tool call) has the command
// sent once more, after the restart.
func TestDaemonCommand_WaitsForTheRestartWhenAsked(t *testing.T) {
	router, daemon, mgr := refusingCommandRouter(t, &reliantv1.DaemonCommandResponse{ErrorCode: ErrorCodeDaemonUpdating})
	mgr.restartAfter(daemon, 300*time.Millisecond)

	_, err := router.SendDaemonCommandToDaemon(WithDaemonReconnectWait(context.Background(), nil), reconnectUser, reconnectDaemon,
		"worktree.create", []byte(`{}`), 5000)
	require.NoError(t, err)
	assert.Len(t, daemon.commandRequests(), 1, "it ran once, after the restart")
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	assert.Equal(t, 1, mgr.refused, "refused once, then waited without re-sending into the drain")
}
