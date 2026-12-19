// Copyright (c) 2025 Reliant Labs
package dbtest

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"
)

// RunTxInline runs fn once with ctx, as db.Repo.RunTx would on a first attempt
// that commits. It is the RunTxFunc for a generated mock of a role that lists
// RunTx: `RunTxFunc: dbtest.RunTxInline`. There is no transaction, rollback or
// retry behind it, so a test that asserts any of those stays DB-backed
// (db.SetupTestDB).
func RunTxInline(ctx context.Context, _ orm.TxPolicy, fn func(context.Context) error) error {
	return fn(ctx)
}

// TxOpener is a role's transaction opener: *db.Repo, *orm.Client, or a
// package's TxRunner over either.
type TxOpener interface {
	RunTx(ctx context.Context, policy orm.TxPolicy, fn func(context.Context) error) error
}

// TxCounter is a TxOpener that counts the transactions it opens and the
// attempts they took, for a test asserting that a write never conflicted (or
// that it did). A transaction's body runs once per attempt, so the count does
// not depend on whose retry loop the opener runs. A RunTx inside a
// transaction already on ctx joins it and counts nothing.
//
// Wire it where the code under test takes its opener, in place of the
// repository: a package's Deps.Tx, or the RunTx of a test's own wrapper of a
// wider role.
type TxCounter struct {
	opener TxOpener
	txs    atomic.Int64
	bodies atomic.Int64
}

// CountTx returns a TxCounter opening its transactions through opener.
func CountTx(opener TxOpener) *TxCounter {
	return &TxCounter{opener: opener}
}

// RunTx runs fn through the opener, counting the transaction and each
// attempt at it.
func (c *TxCounter) RunTx(ctx context.Context, policy orm.TxPolicy, fn func(context.Context) error) error {
	if orm.InTx(ctx) {
		return c.opener.RunTx(ctx, policy, fn)
	}
	c.txs.Add(1)
	return c.opener.RunTx(ctx, policy, func(ctx context.Context) error {
		c.bodies.Add(1)
		return fn(ctx)
	})
}

// Transactions is how many transactions it opened: a test asserting no
// retries checks it too, so the counter provably sat on the path.
func (c *TxCounter) Transactions() int {
	return int(c.txs.Load())
}

// Retries is how many attempts the transactions took beyond their first:
// zero when none conflicted. Read it once they have returned.
func (c *TxCounter) Retries() int {
	return int(c.bodies.Load() - c.txs.Load())
}

// RequireTxPolicy fails t unless policy runs at level with attempts and
// re-runs exactly what the repository's transactions name: the
// store.RetryTxAborted failures and, only when racedInsert, a 23505
// (store.RetryRacedInsert). A policy with classifiers compares equal only to
// itself, so a test checks one through what it does.
func RequireTxPolicy(t testing.TB, policy orm.TxPolicy, level orm.Isolation, attempts int, racedInsert bool) {
	t.Helper()
	opts, err := orm.ResolveTxPolicy("dbtest.RequireTxPolicy", policy)
	require.NoError(t, err)
	require.Equal(t, level, opts.Isolation, "isolation of %v", policy)
	require.Equal(t, attempts, opts.MaxAttempts, "attempt budget of %v", policy)
	for _, code := range []string{"40002", "25P02"} {
		require.True(t, opts.Retryable(&pgconn.PgError{Code: code}), "%v retries %s", policy, code)
	}
	require.True(t, opts.Retryable(pgx.ErrTxCommitRollback), "%v retries a COMMIT that rolled back", policy)
	require.Equal(t, racedInsert, opts.Retryable(&pgconn.PgError{Code: "23505"}), "%v retries 23505", policy)
}
