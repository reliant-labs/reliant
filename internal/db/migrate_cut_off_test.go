// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"testing"
	"testing/fstest"
	"time"

	"github.com/reliant-labs/forge/pkg/migratekit"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

// Stopping a migrate Job ends its client only: Postgres does not look at the
// connection while a statement runs, so an index build goes on. The next
// attempt waits until that session has ended, then records the index it
// finished instead of building a second one.
func TestMigrate_NextAttemptWaitsForACutOffIndexBuild(t *testing.T) {
	t.Parallel()
	dsn := newEmptyTestDB(t)
	observer := openTestDSN(t, dsn)
	apply := func(dsn string, files fstest.MapFS) error {
		// Longer than the test: the migrator's own lock timeout would end the
		// build that is held up below.
		_, err := migratekit.ApplyWith(context.Background(), openTestDSN(t, dsn), files, "migrations", migratekit.RunOptions{Limits: migratekit.Limits{LockTimeout: 5 * time.Minute}})
		return err
	}
	start := func(dsn string, files fstest.MapFS) <-chan error {
		done := make(chan error, 1)
		go func() { done <- apply(dsn, files) }()
		return done
	}
	count := func(query string) int {
		t.Helper()
		var n int
		require.NoError(t, observer.QueryRow(query).Scan(&n))
		return n
	}
	const (
		others   = `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid() `
		building = others + `AND state = 'active' AND query LIKE '%INDEX CONCURRENTLY%'`
		waiting  = others + `AND query LIKE '%pg_try_advisory_lock%'`
		index    = `SELECT coalesce(to_regclass('items_v')::oid::int8, 0)`
	)

	files := fstest.MapFS{"migrations/1_items.up.sql": {Data: []byte("CREATE TABLE items (v text);")}}
	require.NoError(t, apply(dsn, files))
	files["migrations/2_items_v.up.sql"] = &fstest.MapFile{Data: []byte("-- forge:backward-compatible\nCREATE INDEX CONCURRENTLY IF NOT EXISTS items_v ON items (v);")}

	// The build waits for this writer, so it lasts as long as the test needs.
	writer, err := openTestDSN(t, dsn).Begin()
	require.NoError(t, err)
	defer func() { _ = writer.Rollback() }()
	_, err = writer.Exec(`INSERT INTO items VALUES ('x')`)
	require.NoError(t, err)

	proxy := newTestProxy(t, dsn, 0)
	stopped := start(proxy.dsn, files)
	testkit.Eventually(t, "the first attempt builds the index", func() bool { return count(building) == 1 && count(index) != 0 })
	first := count(index)
	proxy.cut()
	require.Error(t, testkit.Receive(t, "the end of the first attempt", stopped))

	next := start(dsn, files)
	testkit.Eventually(t, "the second attempt waits for the lock", func() bool { return count(waiting) == 1 })
	require.Equal(t, 1, count(building), "the first session builds on, and nothing builds beside it")

	require.NoError(t, writer.Commit())
	require.NoError(t, testkit.Receive(t, "the second attempt", next))
	require.Equal(t, first, count(index), "the index is the one the first attempt built")
	require.Equal(t, 1, count(`SELECT count(*) FROM pg_index WHERE indexrelid = 'items_v'::regclass AND indisvalid`))
	state, err := ReadMigrationState(observer)
	require.NoError(t, err)
	require.Equal(t, migratekit.State{Version: 2, Applied: true}, state)
}
