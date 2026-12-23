// Copyright (c) 2026 Reliant Labs
package statuswrite

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
)

// Prod issue 18806749 (2026-12-19..22): 205 ERROR records of a terminal
// cascade that lost a serialization race. Each one's transaction ran again
// and committed; none ran out of attempts.
func TestRetriedConflict(t *testing.T) {
	t.Parallel()
	pg := func(code string) error { return &pgconn.PgError{Code: code, Message: "could not serialize access"} }
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"a statement that lost the race", pg("40001"), true},
		{"wrapped by the write that ran it", fmt.Errorf("close pending questions of workflow w1: %w", pg("40001")), true},
		// What orm's RunTx returns when it gives up: the write did not happen.
		{"a transaction out of attempts", svcerr.WithCause(svcerr.Aborted("the operation conflicted with concurrent changes; retry it"),
			fmt.Errorf("orm: transaction still conflicting after 7 attempts: %w", pg("40001"))), false},
		// A deadlock can hit a statement outside any transaction, where
		// nothing runs it again.
		{"a deadlock", pg("40P01"), false},
		{"a constraint", pg("23503"), false},
		{"not a postgres error", errors.New("connection refused"), false},
	} {
		assert.Equal(t, tc.want, retriedConflict(tc.err), tc.name)
	}
}
