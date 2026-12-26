// Copyright (c) 2026 Reliant Labs
package app

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/retention"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// endlessChats is a chat whose log never ends; onBatch runs in every batch
// with its number, from 1.
func endlessChats(t *testing.T, onBatch func(n int)) retention.Service {
	t.Helper()
	n := 0
	svc, err := retention.New(retention.Deps{
		ChatUpdates: &retention.MockChatUpdates{
			ChatsDueForCompactionFunc: func(context.Context, time.Time, string, int) ([]store.ChatCompactionDue, error) {
				return []store.ChatCompactionDue{{ChatID: "chat-endless"}}, nil
			},
			CompactChatUpdatesFunc: func(context.Context, string, int64, time.Time, int) (store.ChatCompactionBatch, error) {
				n++
				onBatch(n)
				return store.ChatCompactionBatch{Examined: 1, Deleted: 1}, nil
			},
		},
		Steps: &retention.MockSteps{}, Observations: &retention.MockObservations{}, Cursors: &retention.MockCursors{},
		RunLogs: &retention.MockRunLogs{}, StartKeys: &retention.MockStartKeys{},
	})
	require.NoError(t, err)
	return svc
}

// retentionWorker is one worker's ledger retention on env's database.
func retentionWorker(t *testing.T, env *storetest.Env, passes retention.Service) *LedgerRetention {
	t.Helper()
	l, err := NewLedgerRetention(LedgerRetentionDeps{
		Retention: passes, Turns: store.NewLedgerRetentionTurnExtStore(env.ORM), ChatUpdateRetention: time.Hour,
	})
	require.NoError(t, err)
	return l
}

// While one worker's pass runs, another's does nothing and asks again later.
// `reliant db retention stop` ends the running pass before its next batch and
// keeps every worker out until a start.
func TestLedgerRetention_OneWorkerAtATimeUntilStopped(t *testing.T) {
	t.Parallel()
	env, ctx := storetest.New(t), context.Background()
	turns := store.NewLedgerRetentionTurnExtStore(env.ORM)

	secondRan := false
	second := retentionWorker(t, env, endlessChats(t, func(int) { secondRan = true }))
	batches := 0
	first := retentionWorker(t, env, endlessChats(t, func(n int) {
		batches = n
		switch n {
		case 2:
			require.Equal(t, ledgerRetentionLease, second.pass(ctx, time.Now()))
		case 3:
			require.NoError(t, turns.StopLedgerRetention(ctx, "a test"))
		}
	}))

	require.Equal(t, ledgerRetentionLease, first.pass(ctx, time.Now()))
	require.Equal(t, 3, batches, "the batch that saw the stop is the last")
	require.Equal(t, ledgerRetentionLease, second.pass(ctx, time.Now()))
	require.Equal(t, ledgerRetentionLease, first.pass(ctx, time.Now()))
	require.False(t, secondRan, "a second worker ran beside the first, or while stopped")
	require.Equal(t, 3, batches)
}

// A worker that dies in its pass keeps the others out only until its turn
// runs out. One that ends its pass gives the turn up at once.
func TestLedgerRetention_ADeadWorkerIsReplaced(t *testing.T) {
	t.Parallel()
	env, ctx := storetest.New(t), context.Background()
	dead := retentionWorker(t, env, endlessChats(t, func(int) {}))
	require.NoError(t, dead.turn(ctx)) // and nothing after it

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	batches := 0
	next := retentionWorker(t, env, endlessChats(t, func(n int) { batches = n; cancel() }))
	require.Equal(t, ledgerRetentionLease, next.pass(runCtx, time.Now()))
	require.Zero(t, batches, "the dead worker's turn has not run out")

	_, err := env.ORM.Exec(ctx, `UPDATE ledger_retention_turns SET held_until = now() - interval '1 second'`)
	require.NoError(t, err)
	next.pass(runCtx, time.Now())
	require.Equal(t, 1, batches, "the next worker runs, until its own shutdown")

	// Shut down, it gave the turn up rather than letting it run out.
	require.NoError(t, retentionWorker(t, env, endlessChats(t, func(int) {})).turn(ctx))
}

// With every period at 0 the worker does not touch the database, not even for
// a turn.
func TestLedgerRetention_OffTakesNoTurn(t *testing.T) {
	t.Parallel()
	env, ctx := storetest.New(t), context.Background()
	l, err := NewLedgerRetention(LedgerRetentionDeps{
		Retention: endlessChats(t, func(int) { t.Error("a batch ran while ledger retention is off") }),
		Turns:     store.NewLedgerRetentionTurnExtStore(env.ORM), RowsPerHour: 500_000,
	})
	require.NoError(t, err)
	require.NoError(t, l.Run(ctx))
	turn, err := store.ReadLedgerRetentionTurn(ctx, env.ORM)
	require.NoError(t, err)
	require.Empty(t, turn.Holder)
}
