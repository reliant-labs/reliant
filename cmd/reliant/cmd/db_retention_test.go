// Copyright (c) 2026 Reliant Labs
package cmd

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// `reliant db retention` on the servers' DATABASE_URL: stop refuses a worker's
// turn, start gives it back, and each says what state it left.
func TestDBRetention_StopAndStart(t *testing.T) {
	env, ctx := storetest.New(t), context.Background()
	t.Setenv("DATABASE_URL", env.DSN)
	run := func(args ...string) (string, error) {
		var out bytes.Buffer
		// The path is what DatabaseConfig's subtrees are checked against.
		cmd := &cobra.Command{Use: "reliant"}
		db := &cobra.Command{Use: "db"}
		db.AddCommand(newDBRetentionCmd())
		cmd.AddCommand(db)
		cmd.SetArgs(append([]string{"db", "retention"}, args...))
		cmd.SetOut(&out)
		cmd.SetErr(&out)
		err := cmd.ExecuteContext(ctx)
		return out.String(), err
	}
	take := func() error { return store.TakeLedgerRetentionTurn(ctx, env.ORM, "worker-a", time.Hour) }

	out, err := run("status")
	require.NoError(t, err, out)
	require.Contains(t, out, "not stopped")
	require.Contains(t, out, "no worker has it")
	require.NoError(t, take())

	out, err = run("stop")
	require.Error(t, err, "a stop without a reason: %s", out)
	require.NoError(t, take())

	out, err = run("stop", "--reason", "the database is slow")
	require.NoError(t, err, out)
	require.Contains(t, out, "stopped since")
	require.Contains(t, out, "the database is slow")
	require.ErrorIs(t, take(), store.ErrLedgerRetentionStopped)

	out, err = run("start")
	require.NoError(t, err, out)
	require.Contains(t, out, "not stopped")
	require.NoError(t, take())
	out, err = run("status")
	require.NoError(t, err, out)
	require.Contains(t, out, "worker-a")
}
