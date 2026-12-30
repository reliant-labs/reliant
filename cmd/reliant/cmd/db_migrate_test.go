// Copyright (c) 2026 Reliant Labs
package cmd

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"os"
	"sync"
	"testing"

	"github.com/reliant-labs/forge/pkg/pgtest"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// `reliant db migrate up` as a migration Job runs it, beside what the
// api-server does at boot, on a schema in each state a release can meet. The
// two must agree: a Job that refuses where the api-server starts would block a
// rollback, and one that passes where the api-server refuses would let a
// release roll out that cannot serve.
func TestDBMigrateUp_AgreesWithTheAPIServersBoot(t *testing.T) {
	testkit.Slow(t, "a migrated database per case")
	ahead := func(compatible string) string {
		return `INSERT INTO schema_migrations_applied (version, name) VALUES (99990101000000, 'newer');
			INSERT INTO schema_migrations_compat (version, backward_compatible) VALUES (99990101000000, ` + compatible + `);
			UPDATE schema_migrations SET version = 99990101000000`
	}
	for _, tc := range []struct {
		name, setup string
		want        string // in the Job's output, or in its error when refused
		refused     bool
	}{
		{name: "current", want: "schema is current"},
		{name: "ahead, declared compatible", setup: ahead("true"), want: "nothing was applied"},
		{name: "ahead, breaks rollback", setup: ahead("false"), want: "NOTHING WAS APPLIED", refused: true},
		{name: "ahead, nothing declared", setup: `UPDATE schema_migrations SET version = 99990101000000`, want: "NOTHING WAS APPLIED", refused: true},
		{name: "dirty", setup: `UPDATE schema_migrations SET dirty = true`, want: "dirty", refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := storetest.New(t)
			if tc.setup != "" {
				_, err := env.SQL.Exec(tc.setup)
				require.NoError(t, err)
			}
			before := schemaState(t, env.SQL)

			t.Setenv("DATABASE_URL", env.DSN)
			out, err := migrateUp()
			pool, openErr := sql.Open("pgx", env.DSN)
			require.NoError(t, openErr)
			defer func() { _ = pool.Close() }()
			bootErr := db.ApplyOnBoot(context.Background(), pool, slog.New(slog.DiscardHandler))
			t.Logf("job: %v\n%s", err, out)

			if tc.refused {
				require.ErrorContains(t, err, tc.want)
				require.ErrorContains(t, bootErr, tc.want)
			} else {
				require.NoError(t, err)
				require.NoError(t, bootErr)
				require.Contains(t, out, tc.want)
			}
			require.Equal(t, before, schemaState(t, env.SQL), "nothing may change")
		})
	}
}

// A Job, a second one and an api-server at once take turns, and all succeed.
func TestDBMigrateUp_BesideAnotherJobAndAnAPIServer(t *testing.T) {
	testkit.Slow(t, "builds the whole schema")
	dsn, cleanup, err := pgtest.NewURL()
	require.NoError(t, err)
	t.Cleanup(cleanup)
	t.Setenv("DATABASE_URL", dsn)
	pool, err := sql.Open("pgx", dsn)
	require.NoError(t, err)
	defer func() { _ = pool.Close() }()

	var wg sync.WaitGroup
	outs, errs := make([]string, 2), make([]error, 3)
	for i := range 2 {
		wg.Go(func() { outs[i], errs[i] = migrateUp() })
	}
	wg.Go(func() { errs[2] = db.ApplyOnBoot(context.Background(), pool, slog.New(slog.DiscardHandler)) })
	wg.Wait()
	for _, err := range errs {
		require.NoError(t, err)
	}
	for _, out := range outs {
		require.Contains(t, out, "schema is current")
	}
}

// migrateUp runs the command on DATABASE_URL, which the test has set.
func migrateUp() (string, error) {
	var out bytes.Buffer
	cmd := &cobra.Command{Use: "reliant"}
	cmd.AddCommand(newDBCmd(Deps{Cmd: cmd, Out: os.Stdout, Err: os.Stderr}))
	cmd.SetArgs([]string{"db", "migrate", "up"})
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

// schemaState is every relation in public and what the migrator recorded.
func schemaState(t *testing.T, conn *sql.DB) string {
	t.Helper()
	var s string
	require.NoError(t, conn.QueryRow(`SELECT (SELECT md5(string_agg(c.oid::text || '/' || c.relname, ',' ORDER BY c.oid))
			FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public')
		|| ' ' || (SELECT version || '/' || dirty FROM schema_migrations)
		|| ' ' || (SELECT count(*) || '/' || max(version) FROM schema_migrations_applied)`).Scan(&s))
	return s
}
