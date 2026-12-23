// Copyright (c) 2026 Reliant Labs
package workspacecreate

import (
	"context"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// fakeRestarting stands in for the router's error for a machine draining for a
// restart (toolexec.ErrDaemonUpdating), which this package cannot import.
type fakeRestarting struct{}

func (fakeRestarting) Error() string          { return "no daemon connected for new tool calls" }
func (fakeRestarting) DaemonRestarting() bool { return true }

// The two lines behind prod issues 35241d67 and 43bddcf9: a machine that is
// restarting is not a fault, so neither is an ERROR, and the row says why.
func TestFinishOnARestartingMachineIsTheMachinesState(t *testing.T) {
	lines := installProcessLogging(t)
	waits := waitsNoTime(t)
	st := &fakeStore{}
	m := &fakeMachine{root: "/w/r", failRepo: "app", sendErr: fmt.Errorf("daemon command worktree.create: %w", fakeRestarting{})}
	req := oneRepoReq()
	wt, err := Insert(context.Background(), st, nil, req)
	require.NoError(t, err)

	err = Finish(context.Background(), st, m, req, wt)
	require.Error(t, err)
	assert.Equal(t, connect.CodeUnavailable, svcerr.Code(err))
	assert.True(t, isRestarting(err), "the refusal stays on the chain, for the caller's retry")
	assert.Empty(t, *waits, "a caller that did not ask to wait is told at once")
	require.Len(t, m.sent, 1, "a refusal is not an answer to look into: nothing else is sent")
	assert.Equal(t, "worktree.create", m.sent[0].cmd)

	for _, msg := range []string{"Failed to create git worktree via daemon", "Worktree creation failed"} {
		assert.Equal(t, "INFO", logLine(t, lines, msg)["level"], msg)
	}
	row := st.rows[wt.ID]
	assert.Equal(t, int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_FAILED), row.Status)
	assert.Contains(t, row.FailureReason, "your machine is restarting for an update")
	assert.NotContains(t, row.FailureReason, "no daemon connected")
}

// A caller that waits for its machine does so inside Send. The finalization
// budget is shorter than a drain, so a wait it cut short goes on under the
// caller's own deadline, less what the rollback needs.
func TestRestartWaitOutlivesTheRecoveryBudget(t *testing.T) {
	prev := recoveryWaitBudget
	recoveryWaitBudget = 20 * time.Millisecond
	t.Cleanup(func() { recoveryWaitBudget = prev })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	caller, _ := ctx.Deadline()

	calls := 0
	m := slowRefusingMachine{send: func(sendCtx context.Context) error {
		calls++
		if calls == 1 {
			<-sendCtx.Done() // the router waiting for the machine
			return fakeRestarting{}
		}
		got, ok := sendCtx.Deadline()
		require.True(t, ok)
		assert.Equal(t, caller.Add(-rollbackTime), got)
		return nil
	}}
	require.NoError(t, (recoveryPatientMachine{Machine: m}).Send(ctx, "worktree.create", nil, nil, 120000))
	assert.Equal(t, 2, calls)
}
