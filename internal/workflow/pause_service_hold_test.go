// Copyright (c) 2027 Reliant Labs
package workflow

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/serviceerror"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/chathold"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// Every way a PauseService makes a run go on is refused in a held chat, and
// when that cannot be read: nothing reaches Temporal and no row changes.
func TestPauseService_HeldChatsRunIsNotWoken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	wakes := map[string]func(*PauseService) error{
		"ResumeWorkflow": func(ps *PauseService) error { return ps.ResumeWorkflow(ctx, "wf-1", "chat-1", nil) },
		"SignalWithRecovery": func(ps *PauseService) error {
			return ps.SignalWithRecovery(ctx, "wf-1", "signal.approval.a", nil, map[string]interface{}{"model": "m"})
		},
		"ResumeExpiredWorkflow": func(ps *PauseService) error { _, err := ps.ResumeExpiredWorkflow(ctx, "wf-1", "chat-1"); return err },
		"ResumeInterruptedWorkflow": func(ps *PauseService) error {
			_, err := ps.ResumeInterruptedWorkflow(ctx, "wf-1", "chat-1", nil)
			return err
		},
	}
	for name, wake := range wakes {
		for state, set := range map[string]func(*mockPauseRepo){
			"held":       func(r *mockPauseRepo) { r.holds = []core.ChatHold{{Reason: core.ChatHoldOrgSuspended}} },
			"ended":      func(r *mockPauseRepo) { r.holds = []core.ChatHold{{Reason: core.ChatHoldOrgSuspended, Ended: true}} },
			"unreadable": func(r *mockPauseRepo) { r.holdsErr = errors.New("connection reset") },
		} {
			t.Run(name+" "+state, func(t *testing.T) {
				t.Parallel()
				repo := newMockPauseRepo()
				set(repo)
				// Gone from Temporal too, which would otherwise reset it.
				tc := &mockPauseTemporalClient{signalErr: serviceerror.NewNotFound("workflow not found")}

				err := wake(newPauseServiceOver(tc, repo))

				require.Error(t, err)
				assert.True(t, chathold.Refused(err), "err = %v", err)
				assert.Equal(t, state != "unreadable", chathold.Held(err))
				want := connect.CodeFailedPrecondition
				if state == "unreadable" {
					want = connect.CodeUnavailable
				}
				assert.Equal(t, want, svcerr.Code(err))
				assert.Empty(t, tc.signalCalls, "nothing is signalled, an input update included")
				assert.False(t, tc.resetCalled)
				assert.Empty(t, repo.updatedStatuses)
			})
		}
	}
}

// Pausing a held chat's run is not refused.
func TestPauseService_HeldChatsRunCanBePaused(t *testing.T) {
	t.Parallel()
	repo := newMockPauseRepo()
	repo.holds = []core.ChatHold{{Reason: core.ChatHoldOrgSuspended}}
	tc := &mockPauseTemporalClient{}
	require.NoError(t, newPauseServiceOver(tc, repo).PauseWorkflow(context.Background(), "wf-1", "", "why"))
	assert.Len(t, tc.signalCalls, 1)
}
