// Copyright (c) 2026 Reliant Labs
package reconciliation

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type owedAnswers struct{ passes int }

func (a *owedAnswers) DeliverOwedAnswers(context.Context) (int, error) {
	a.passes++
	return 1, nil
}

type owedDecisions struct{ passes int }

func (d *owedDecisions) DeliverOwedDecisions(context.Context) (int, error) {
	d.passes++
	return 1, nil
}

// A pass sends the recorded answers and decisions no request is going to: it is all that
// does, once the request that recorded one is gone.
func TestReconciler_APassSendsWhatIsOwed(t *testing.T) {
	repo := newTerminationRepo()
	reconciler := New(Deps{Store: repo, Messages: repo, RunEvents: repo, Chats: repo, PendingApprovals: repo, ToolCalls: repo, Workflows: repo, Daemons: repo, Questions: repo, Temporal: terminatedRunClient("terminated"), Config: DefaultConfig(), Mailbox: repo, Orphans: repo})

	_, errs := reconciler.ReconcileRunningWorkflows(context.Background())
	require.Empty(t, errs, "with no sender a pass sends none")

	answers, decisions := &owedAnswers{}, &owedDecisions{}
	reconciler.SetOwedAnswers(answers)
	reconciler.SetOwedDecisions(decisions)
	_, errs = reconciler.ReconcileRunningWorkflows(context.Background())
	require.Empty(t, errs)
	assert.Equal(t, 1, answers.passes)
	assert.Equal(t, 1, decisions.passes)
}
