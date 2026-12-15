// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestTestCloneResourceTimeout(t *testing.T) {
	const diagnostic = `pgtest: clone template seed into scratch: CREATE DATABASE "scratch" TEMPLATE "seed" STRATEGY = FILE_COPY did not finish within 2m0s on the shared embedded postgres at localhost:33035 (data dir /tmp/pgtest); its backend was waiting on IO/CopyFileRead for 167s in state "active" (set FORGE_TEST_CREATE_TIMEOUT to wait longer): %w`
	for _, tt := range []struct {
		name string
		err  error
		want bool
	}{
		{"copy capacity", fmt.Errorf(diagnostic, context.Canceled), true},
		{"wrapped", fmt.Errorf("template: %w", fmt.Errorf(diagnostic, context.Canceled)), true},
		{"running backend", fmt.Errorf(strings.ReplaceAll(diagnostic, "IO/CopyFileRead", "nothing (running)"), context.Canceled), true},
		{"migration cancellation", fmt.Errorf("migrate: %w", context.Canceled), false},
		{"deadline", context.DeadlineExceeded, false},
		{"copy error", fmt.Errorf(diagnostic, errors.New("disk error")), false},
		{"external server", fmt.Errorf(strings.ReplaceAll(diagnostic, "the shared embedded postgres", "the FORGE_TEST_POSTGRES_URL server"), context.Canceled), false},
		{"empty database", fmt.Errorf(strings.ReplaceAll(diagnostic, ` TEMPLATE "seed"`, ""), context.Canceled), false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := testCloneResourceTimeout(tt.err); got != tt.want {
				t.Fatalf("testCloneResourceTimeout(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

// The harness's contract: every test gets a database of its own, in every
// tier (-short included), from pgtest's server — and DATABASE_URL, which is
// process configuration and may name a server with real data in it, is never
// read.
func TestTestDatabaseIgnoresDatabaseURLAndIsPerTest(t *testing.T) {
	// Not parallel: t.Setenv. Port 1 refuses every connection, so a harness
	// that read DATABASE_URL would fail here instead of handing out a database.
	t.Setenv("DATABASE_URL", "postgres://nobody:nothing@127.0.0.1:1/real_data?sslmode=disable")

	_, rawA, dsnA, cleanupA := setupTestRepoWithDSN(t)
	t.Cleanup(cleanupA)
	_, rawB, dsnB, cleanupB := setupTestRepoWithDSN(t)
	t.Cleanup(cleanupB)

	if dsnA == dsnB {
		t.Fatalf("two SetupTestDB calls shared database %s; each must get its own", dsnA)
	}
	u, err := url.Parse(dsnA)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host == "127.0.0.1:1" || u.Path == "/real_data" {
		t.Fatalf("the test database %s is DATABASE_URL's server", dsnA)
	}

	// Each copy carries the template's seed, and a write to one is invisible
	// to the other.
	if _, err := rawA.Exec(`UPDATE projects SET name = 'renamed in A' WHERE id = 'test-project'`); err != nil {
		t.Fatalf("write to A: %v", err)
	}
	var name string
	if err := rawB.QueryRow(`SELECT name FROM projects WHERE id = 'test-project'`).Scan(&name); err != nil {
		t.Fatalf("B lacks the seeded test-project: %v", err)
	}
	if name != "Test Project" {
		t.Fatalf("B's test-project is named %q after a write to A; the databases must be independent", name)
	}
}

// The warm supply PrepareTestDatabases starts hands each caller a migrated,
// seeded database of its own, and leaves none behind: neither the ones it
// handed out (dropped in the background) nor the ready ones nobody took.
//
// It runs inside TestMain's supply, whose copies and background drops come and
// go meanwhile, so it checks the databases by name rather than counting the
// process's.
func TestTestDBSupplyHandsOutOwnDatabasesAndLeavesNoneBehind(t *testing.T) {
	// Not parallel: it installs the process's supply.
	key, err := migratedTemplateKey()
	if err != nil {
		t.Fatal(err)
	}
	probe, _ := NewTestDatabase(t) // watches pg_database; made before the supply
	outer := currentTestDBSupply()

	s := startTestDBSupply(key)
	t.Cleanup(s.stop)
	seen := map[string]bool{}
	for i := range 4 {
		raw, dsn, cleanup := newTestDatabase(t)
		u, err := url.Parse(dsn)
		if err != nil {
			t.Fatal(err)
		}
		if seen[u.Path] {
			t.Fatalf("database %s was handed out twice", u.Path)
		}
		seen[u.Path] = true
		var seeded int
		if err := raw.QueryRow(`SELECT count(*) FROM projects WHERE id = 'test-project'`).Scan(&seeded); err != nil || seeded != 1 {
			t.Fatalf("copy %d is not the migrated, seeded template: %d rows, %v", i, seeded, err)
		}
		cleanup()
	}
	s.stop()

	if got := currentTestDBSupply(); got != outer {
		t.Fatalf("the process's supply is %p after a nested one stopped, want the one it replaced, %p", got, outer)
	}
	for _, dsn := range s.made {
		u, err := url.Parse(dsn)
		if err != nil {
			t.Fatal(err)
		}
		seen[u.Path] = true
	}
	for path := range seen {
		var n int
		if err := probe.QueryRow(`SELECT count(*) FROM pg_database WHERE datname = $1`, strings.TrimPrefix(path, "/")).Scan(&n); err != nil {
			t.Fatalf("look up %s: %v", path, err)
		}
		if n != 0 {
			t.Fatalf("database %s is still there after the supply stopped", path)
		}
	}
}

// A test database's pool waits out a server that is out of connection slots
// (SQLSTATE 53300) and fails at once on any other connect error.
func TestTestPoolWaitsOutTooManyClients(t *testing.T) {
	t.Parallel()
	full := &pgconn.PgError{Code: "53300", Message: "sorry, too many clients already"}

	c := &scriptedConnector{errs: []error{full, full}}
	if _, err := (tooManyClientsConnector{Connector: c}).Connect(context.Background()); err != nil {
		t.Fatalf("Connect after two refusals: %v, want a connection", err)
	}
	if c.calls != 3 {
		t.Fatalf("Connect dialed %d times, want 3", c.calls)
	}

	other := &pgconn.PgError{Code: "28P01", Message: "password authentication failed"}
	c = &scriptedConnector{errs: []error{other}}
	if _, err := (tooManyClientsConnector{Connector: c}).Connect(context.Background()); !errors.Is(err, other) {
		t.Fatalf("Connect error = %v, want %v unretried", err, other)
	}
	if c.calls != 1 {
		t.Fatalf("Connect dialed %d times, want 1", c.calls)
	}
}

// scriptedConnector fails each Connect with the next of errs, then succeeds.
type scriptedConnector struct {
	errs  []error
	calls int
}

func (c *scriptedConnector) Connect(context.Context) (driver.Conn, error) {
	c.calls++
	if len(c.errs) > 0 {
		err := c.errs[0]
		c.errs = c.errs[1:]
		return nil, err
	}
	return nil, nil
}

func (c *scriptedConnector) Driver() driver.Driver { return nil }
