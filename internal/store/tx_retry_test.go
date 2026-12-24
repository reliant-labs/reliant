// Copyright (c) 2025 Reliant Labs
package store

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// The two classifiers split the deleted db.Repo's retry ladder: RetryTxAborted is what
// every repository transaction keeps, RetryRacedInsert the 23505 only a
// racing insert names. Neither claims the other's errors, so 23505 stays
// an immediate AlreadyExists wherever a call site does not ask for it.
func TestRetryClassifiers(t *testing.T) {
	t.Parallel()
	pg := func(code string) error { return fmt.Errorf("insert: %w", &pgconn.PgError{Code: code}) }
	for _, tc := range []struct {
		name          string
		err           error
		aborted, race bool
	}{
		{"deferred constraint at commit", pg("40002"), true, false},
		{"statement after a swallowed failure", pg("25P02"), true, false},
		{"commit that rolled back", fmt.Errorf("commit: %w", pgx.ErrTxCommitRollback), true, false},
		{"unique violation", pg("23505"), false, true},
		{"serialization failure is the default, not a classifier's", pg("40001"), false, false},
		{"check violation", pg("23514"), false, false},
		{"not a postgres error", errors.New("boom"), false, false},
		{"nil", nil, false, false},
	} {
		if got := RetryTxAborted(tc.err); got != tc.aborted {
			t.Errorf("RetryTxAborted(%s) = %v, want %v", tc.name, got, tc.aborted)
		}
		if got := RetryRacedInsert(tc.err); got != tc.race {
			t.Errorf("RetryRacedInsert(%s) = %v, want %v", tc.name, got, tc.race)
		}
	}
}
