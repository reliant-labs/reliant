// Copyright (c) 2027 Reliant Labs
package reconciliation

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/enums/v1"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// A run that ended in a held chat does not ask for the message that would be
// refused. When that cannot be read, it says what it always did.
func TestReconciler_RunEndedInAHeldChat_DoesNotAskForAMessage(t *testing.T) {
	for name, tc := range map[string]struct {
		holds []core.ChatHold
		err   error
		want  string
	}{
		"held":       {holds: []core.ChatHold{{Reason: core.ChatHoldOrgSuspended}}, want: silentTerminationHeldSummary},
		"not held":   {want: silentTerminationSummary},
		"unreadable": {err: errors.New("connection reset"), want: silentTerminationSummary},
	} {
		t.Run(name, func(t *testing.T) {
			repo := newTerminationRepo(terminatedChatWorkflow())
			repo.holds, repo.holdsErr = tc.holds, tc.err
			reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: terminatedRunClient("terminated"), Config: DefaultConfig(), Mailbox: repo, Orphans: repo})
			reconciler.SetQueuedDelivery(&fakeQueuedDelivery{start: false})

			_, errs := reconciler.ReconcileRunningWorkflows(context.Background())

			require.Empty(t, errs)
			require.Len(t, repo.errorUpdates(), 1)
			assert.Equal(t, tc.want, repo.errorUpdates()[0].data["error_summary"])
		})
	}
	timedOut := silentEnd{closeStatus: enums.WORKFLOW_EXECUTION_STATUS_TIMED_OUT}
	assert.Equal(t, silentTimeoutHeldSummary, timedOut.userSummary(false, true))
	assert.Equal(t, silentTimeoutSummary, timedOut.userSummary(false, false))
	assert.NotContains(t, silentTimeoutHeldSummary+silentTerminationHeldSummary, "Send a message")
}
