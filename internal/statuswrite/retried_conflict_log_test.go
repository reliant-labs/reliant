// Copyright (c) 2026 Reliant Labs
package statuswrite_test

import (
	"bytes"
	"context"
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/statuswrite"
)

// The cascade's caller runs it again after a lost serialization race, so the
// lost attempt is not an ERROR (an issue); any other failure still is one,
// and both reach the caller unchanged.
//
// Not parallel: it reads what the instrumented service writes to the default
// logger.
func TestInstrumentedCascadeLogsARetriedConflictBelowError(t *testing.T) {
	for _, tc := range []struct {
		code      string
		wantError bool
	}{{"40001", false}, {"23503", true}} {
		t.Run(tc.code, func(t *testing.T) {
			var buf bytes.Buffer
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
			t.Cleanup(func() { slog.SetDefault(prev) })

			f := newFixture(t)
			cause := &pgconn.PgError{Code: tc.code}
			f.threads.CascadeTerminalStatusToThreadSubtreeFunc = func(context.Context, string, core.ThreadStatus) error { return cause }

			err := statuswrite.NewServiceWithForgeMiddleware(f.svc).
				CascadeTerminalStatusToThreadSubtree(context.Background(), "w1", core.StopReasonFailed)

			require.ErrorIs(t, err, cause)
			require.Contains(t, buf.String(), "statuswrite.CascadeTerminalStatusToThreadSubtree")
			assert.Equal(t, tc.wantError, bytes.Contains(buf.Bytes(), []byte("level=ERROR")), buf.String())
		})
	}
}
