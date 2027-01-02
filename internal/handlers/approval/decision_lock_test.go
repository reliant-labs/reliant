// Copyright (c) 2027 Reliant Labs
package approval

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	workflowpkg "github.com/reliant-labs/reliant/internal/workflow"
)

// lockWatch is the production signaler, and counts the decisions that came to
// take the chat's lock. Nobody may hold a lock by then: a caller that held this
// one would wait for itself. The lock refuses by itself inside a transaction.
type lockWatch struct {
	*workflowpkg.PauseService
	t     *testing.T
	repo  *db.TestDB
	saves int
}

func (w *lockWatch) SaveDecision(ctx context.Context, chatID string, save func(context.Context) error) error {
	w.saves++
	var held int
	require.NoError(w.t, w.repo.ORM().Bun().NewRaw(`
SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND granted
  AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(ctx, &held))
	require.Zero(w.t, held, "a decision takes the chat's lock with none held")
	return w.PauseService.SaveDecision(ctx, chatID, save)
}

func watchLocks(t *testing.T, repo *db.TestDB) *lockWatch {
	t.Helper()
	return &lockWatch{t: t, repo: repo, PauseService: workflowpkg.NewPauseService(workflowpkg.PauseServiceDeps{
		Temporal: &signalNames{}, Store: rowreads.WithRepo(repo), Workflows: store.NewWorkflowExtStore(repo.ORM()),
	})}
}

// Every way to decide an approval takes the chat's lock once, and never waits
// for itself.
func TestEveryDecision_TakesTheChatsLockOnce(t *testing.T) {
	for name, decide := range map[string]func(ctx context.Context, svc *Service, id string) error{
		"approve": func(ctx context.Context, svc *Service, id string) error {
			_, err := svc.Approve(ctx, connect.NewRequest(&reliantv1.ApproveRequest{RequestId: id}))
			return err
		},
		"deny": func(ctx context.Context, svc *Service, id string) error {
			_, err := svc.Deny(ctx, connect.NewRequest(&reliantv1.DenyRequest{RequestId: id}))
			return err
		},
		"approve several": func(ctx context.Context, svc *Service, id string) error {
			_, err := svc.BatchApprove(ctx, connect.NewRequest(&reliantv1.BatchApproveRequest{RequestIds: []string{id}}))
			return err
		},
		"deny several": func(ctx context.Context, svc *Service, id string) error {
			_, err := svc.BatchDeny(ctx, connect.NewRequest(&reliantv1.BatchDenyRequest{RequestIds: []string{id}}))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			var watch *lockWatch
			svc, _, card := pendingCard(t, func(repo *db.TestDB) Signaler {
				watch = watchLocks(t, repo)
				return watch
			}, chatRows)
			require.NoError(t, decide(approvalTestCtx(), svc, card.ID))
			require.Equal(t, 1, watch.saves)
		})
	}

	t.Run("an app's end user", func(t *testing.T) {
		f := newEngineFixture(t)
		watch := watchLocks(t, f.repo)
		f.svc.deps.Signals = watch
		id, _ := f.run(t, svcA, acme, f.euA, decider("end_user"))
		_, _, err := f.svc.DecideAsEndUser(f.endUser(t, f.acmeKey, acme, f.euA), id, true, "", "")
		require.NoError(t, err)
		require.Equal(t, 1, watch.saves)
	})
}

// lateAnswer saves and then runs out of time, so its caller sees an error over a
// decision that is saved.
type lateAnswer struct {
	*runSignals
	late bool
}

func (l *lateAnswer) SaveDecision(ctx context.Context, chatID string, save func(context.Context) error) error {
	if err := l.runSignals.SaveDecision(ctx, chatID, save); err != nil || !l.late {
		return err
	}
	return context.DeadlineExceeded
}

// A decision whose time ran out after its commit stands. Deciding again, either
// way, says what was decided and changes nothing, and its run is told once.
func TestDecision_TimeRunsOutAfterItsCommit(t *testing.T) {
	f := newOwedFixture(t)
	late := &lateAnswer{runSignals: f.signals, late: true}
	f.svc.deps.Signals = late
	require.Error(t, f.approve())
	requireApproved(t, f.repo, f.card.ID)
	require.Empty(t, f.signals.sent)

	late.late = false
	require.Equal(t, "This request was already approved.", notActionableErr(t, f.approve()))
	_, err := f.svc.Deny(approvalTestCtx(), connect.NewRequest(&reliantv1.DenyRequest{RequestId: f.card.ID}))
	require.Equal(t, "This request was already approved.", notActionableErr(t, err))
	requireApproved(t, f.repo, f.card.ID)
	require.Empty(t, f.signals.sent)

	require.Equal(t, 1, f.pass(), "the reconciler tells the run")
	require.Zero(t, f.pass())
	require.Len(t, f.signals.sent, 1)
	require.Equal(t, "approved", f.signals.sent[0]["status"])
}
