// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"testing"

	"github.com/reliant-labs/reliant/internal/messagewrite"

	"github.com/reliant-labs/forge/pkg/orm"
)

// Isolation, READ ONLY DEFERRABLE and the rejected write are forge's to test
// (pkg/orm tx_options_pg_test.go, tx_pg_test.go): Repo.RunTx is the embedded
// orm.Client's. What stays here is the reason reliant's read paths use it.

// The payoff, asserted against a real database: a SERIALIZABLE READ ONLY
// DEFERRABLE transaction takes NO predicate locks. Those locks are what make
// two transactions on disjoint rows abort each other with 40001, so a read path
// that holds none can neither suffer nor cause a serialization failure.
//
// Compared against a read-write transaction running the same query, so the test
// measures the MODE rather than the query.
func TestReadOnlyTransactionTakesNoPredicateLocks(t *testing.T) {
	t.Parallel()

	repo, cleanup := setupTestDB(t)
	defer cleanup()

	chatID := "chat-predlocks"
	createActivityTestChat(t, repo, chatID)
	for i := 0; i < 50; i++ {
		if _, err := messagewrite.Over(repo).SaveMessageToThread(context.Background(), chatID, chatID, 1, "m", nil, nil, nil); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
	}

	countLocks := func(policy orm.TxPolicy) int {
		var locks int
		err := repo.RunTx(context.Background(), policy, func(ctx context.Context) error {
			// Force a scan that would take predicate locks under SERIALIZABLE.
			var n int
			if err := repo.SQLConn(ctx).QueryRowContext(ctx,
				"SELECT count(*) FROM messages WHERE chat_id = $1", chatID).Scan(&n); err != nil {
				return err
			}
			// THIS transaction's locks, by its virtual transaction id (every
			// transaction holds an ExclusiveLock on its own). Postgres keeps
			// a committed serializable transaction's SIRead locks while any
			// serializable transaction on the server overlaps it, still
			// listed under its backend's pid, so a count by pid also sees
			// the seed writes' leftovers whenever other tests run
			// serializable work at the same time.
			return repo.SQLConn(ctx).QueryRowContext(ctx, `
				SELECT count(*) FROM pg_locks
				 WHERE mode = 'SIReadLock'
				   AND virtualtransaction = (
				       SELECT virtualtransaction FROM pg_locks
				        WHERE locktype = 'virtualxid' AND mode = 'ExclusiveLock'
				          AND pid = pg_backend_pid())`,
			).Scan(&locks)
		})
		if err != nil {
			t.Fatalf("RunTx(%v): %v", policy, err)
		}
		return locks
	}

	readWrite := countLocks(orm.Serializable)
	readOnly := countLocks(orm.Serializable.WithReadOnly())

	t.Logf("SIReadLocks held — read-write: %d, read-only deferrable: %d", readWrite, readOnly)

	if readOnly != 0 {
		t.Fatalf("a READ ONLY DEFERRABLE transaction must take zero predicate locks, got %d", readOnly)
	}
	if readWrite == 0 {
		t.Skip("read-write transaction took no predicate locks either — the query was " +
			"served in a way that avoids them, so this comparison proves nothing")
	}
}
