// Copyright (c) 2025 Reliant Labs
package app

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/dblock"
)

// recordingDriver is a database/sql driver whose connections record every
// statement they run, keyed by the DSN they were opened with. It answers any
// query with a single `true`, which is all dblock's TryLock reads.
type recordingDriver struct {
	mu   sync.Mutex
	seen map[string][]string
}

func (d *recordingDriver) Open(dsn string) (driver.Conn, error) {
	return &recordingConn{driver: d, dsn: dsn}, nil
}

func (d *recordingDriver) record(dsn, query string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seen[dsn] = append(d.seen[dsn], query)
}

func (d *recordingDriver) statements(dsn string) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.seen[dsn]...)
}

type recordingConn struct {
	driver *recordingDriver
	dsn    string
}

func (c *recordingConn) Prepare(string) (driver.Stmt, error) { return nil, driver.ErrSkip }
func (c *recordingConn) Close() error                        { return nil }
func (c *recordingConn) Begin() (driver.Tx, error)           { return nil, driver.ErrSkip }

func (c *recordingConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.driver.record(c.dsn, query)
	return &oneTrueRow{}, nil
}

func (c *recordingConn) ExecContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Result, error) {
	c.driver.record(c.dsn, query)
	return driver.RowsAffected(0), nil
}

type oneTrueRow struct{ done bool }

func (r *oneTrueRow) Columns() []string { return []string{"locked"} }
func (r *oneTrueRow) Close() error      { return nil }
func (r *oneTrueRow) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = true
	return nil
}

var (
	recorder     = &recordingDriver{seen: map[string][]string{}}
	registerOnce sync.Once
	recorderRuns atomic.Uint64
)

// recordingPool opens a pool on the recorder under a key naming one test
// RUN's pool: keyed by t.Name() alone, a second run of the same test
// (-count=N) would read the statements its earlier runs recorded.
func recordingPool(t *testing.T, name string) (*sql.DB, string) {
	t.Helper()
	registerOnce.Do(func() { sql.Register("reliant-session-recorder", recorder) })
	key := fmt.Sprintf("%s#%d/%s", t.Name(), recorderRuns.Add(1), name)
	pool, err := sql.Open("reliant-session-recorder", key)
	require.NoError(t, err)
	return pool, key
}

// recordingPools is the DBPools db.Open builds: forge's client over main, and
// sessions, a pool of its own (DirectURL) or nil for main itself.
func recordingPools(t *testing.T, main, sessions *sql.DB) *DBPools {
	t.Helper()
	client, err := orm.NewClientWithDB(main, "postgres")
	require.NoError(t, err)
	if sessions == nil {
		sessions = main
	}
	return &DBPools{Client: client, Sessions: sessions}
}

func countContaining(statements []string, needle string) int {
	n := 0
	for _, s := range statements {
		if strings.Contains(s, needle) {
			n++
		}
	}
	return n
}

// tryLock takes a dblock lock through the Sessions node over pools, as every
// leader-elected job does.
func tryLock(t *testing.T, pools *DBPools) {
	t.Helper()
	sessions, err := NewSessions(SessionsDeps{Pools: pools})
	require.NoError(t, err)
	locks, err := dblock.New(dblock.Deps{Sessions: sessions})
	require.NoError(t, err)
	release, ok, err := locks.TryLock(context.Background(), dblock.WorktreeSweep)
	require.NoError(t, err)
	require.True(t, ok, "TryLock reported the lock as not taken; the fake answers true")
	release()
}

// dblock takes a SESSION-level lock, so behind a transaction-pooling
// PgBouncer it must not run on the main pool: the lock would land on whichever
// server backend served that one statement, the unlock on another, and a
// second replica handed the first backend would re-enter the lock and think it
// won. With a session pool configured (DatabaseConfig.DirectURL), the Sessions
// node is that pool: the lock AND its release must both go there, and nothing
// about it may touch the main pool.
func TestSessionsLockOnTheSessionPool(t *testing.T) {
	t.Parallel()

	main, mainKey := recordingPool(t, "pooled")
	session, sessionKey := recordingPool(t, "session")
	pools := recordingPools(t, main, session)
	t.Cleanup(func() { _ = pools.Close(context.Background()) })
	before := len(recorder.statements(mainKey))

	tryLock(t, pools)

	sessionStatements := recorder.statements(sessionKey)
	mainStatements := recorder.statements(mainKey)[before:]
	require.Equal(t, 1, countContaining(sessionStatements, "pg_try_advisory_lock"),
		"pg_try_advisory_lock on the session pool (session pool saw %q, main pool saw %q)", sessionStatements, mainStatements)
	require.Equal(t, 1, countContaining(sessionStatements, "pg_advisory_unlock"),
		"pg_advisory_unlock on the session pool: the release must reach the session that holds the lock (session pool saw %q)", sessionStatements)
	require.Empty(t, mainStatements, "the main (possibly transaction-pooled) pool must never see the advisory lock")
}

// Without a session pool the main pool is the session pool: every deployment
// that does not run a transaction pooler keeps behaving exactly as before.
func TestSessionsAreTheMainPoolWhenNoSessionPoolIsConfigured(t *testing.T) {
	t.Parallel()

	main, mainKey := recordingPool(t, "pooled")
	pools := recordingPools(t, main, nil)
	t.Cleanup(func() { _ = pools.Close(context.Background()) })

	tryLock(t, pools)

	statements := recorder.statements(mainKey)
	require.Equal(t, 1, countContaining(statements, "pg_try_advisory_lock"), "main pool statements = %q", statements)
	require.Equal(t, 1, countContaining(statements, "pg_advisory_unlock"), "main pool statements = %q", statements)
}

// DBPools closes a session pool of its own beside the client's, and closes
// the client's pool once when it is also the session pool.
func TestDBPoolsCloseEachPoolOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	t.Run("separate session pool", func(t *testing.T) {
		main, _ := recordingPool(t, "pooled")
		session, _ := recordingPool(t, "session")
		pools := recordingPools(t, main, session)
		require.NoError(t, pools.Ready(ctx))

		require.NoError(t, pools.Close(ctx))
		require.ErrorContains(t, main.PingContext(ctx), "database is closed")
		require.ErrorContains(t, session.PingContext(ctx), "database is closed")
	})

	t.Run("the main pool is the session pool", func(t *testing.T) {
		main, _ := recordingPool(t, "pooled")
		pools := recordingPools(t, main, nil)

		require.NoError(t, pools.Close(ctx), "the shared pool is closed once, with the client")
		require.ErrorContains(t, main.PingContext(ctx), "database is closed")
	})
}

// A process with a database handle was given a URL: there is no running one
// without a database. A worker decides what a run may do from what the database
// records of how it was launched.
func TestNewDBPoolsRefusesNoDatabase(t *testing.T) {
	t.Parallel()
	// Short waits, and the cases that carry them first: without the refusal the
	// driver dials its default server, and the test says so instead of hanging.
	short := func(url string) *config.DatabaseConfig {
		return &config.DatabaseConfig{DatabaseUrl: url, DbConnectTimeout: durationpb.New(time.Second), DbSchemaWaitSeconds: 1}
	}
	for _, database := range []*config.DatabaseConfig{short(""), short("  "), {}, nil} {
		_, err := NewDBPools(DBPoolsDeps{Database: database})
		require.ErrorContains(t, err, "DATABASE_URL is required")
	}
}
