//go:build integration

package migratekit

import (
	"context"
	"crypto/rand"
	"database/sql"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/testdocker"
	"github.com/reliant-labs/forge/internal/testhost"
)

// The shape the session cap was found in, for real: PG 16 behind a
// session-mode PgBouncer allowing two server connections — reliant's prod
// pool per PgBouncer replica — and concurrent runs against a fresh database.
// A Migrator held two sessions, so two `db migrate up` runs at once deadlocked
// until PgBouncer's query_wait_timeout (45s here, as in prod) killed one with
// "open migrator: failed to open database: driver: bad connection".
//
// Tagged integration because it starts two containers (named
// migratekit-pgb-<nanos>-*, removed with their volumes on every exit path).
// sessions_pg_test.go pins the same invariant without docker.

const (
	// Pinned: `latest` let a PgBouncer release decide main's gate.
	pgbouncerImage = "edoburu/pgbouncer:v1.26.2-p0"
	pgbouncerPG    = "postgres:16-alpine"
	// pgbouncerWait is PgBouncer's query_wait_timeout. The test's own
	// deadline is shorter, so a regression fails here instead of being
	// rescued by PgBouncer killing one of the runs.
	pgbouncerWait = 45 * time.Second
)

func docker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// sessionPooler starts postgres and a session-mode PgBouncer capped at limit
// server connections in front of it, and returns a DSN through PgBouncer.
func sessionPooler(t *testing.T, limit int) string {
	t.Helper()
	if testing.Short() {
		t.Skip("-short: starts a postgres and a pgbouncer container")
	}
	if exec.Command("docker", "version").Run() != nil {
		testdocker.Unavailable(t, "docker is not available")
	}
	for _, image := range []string{pgbouncerImage, pgbouncerPG} {
		if err := testhost.PullDockerImage(context.Background(), image); err != nil {
			testdocker.Unavailable(t, "cannot pull %s: %v", image, err)
		}
	}
	name := fmt.Sprintf("migratekit-pgb-%d", time.Now().UnixNano())
	pg, bouncer, password := name+"-pg", name+"-bouncer", rand.Text()
	labels := testdocker.Labels("migratekit")
	docker(t, append(append([]string{"network", "create"}, labels...), name)...)
	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "-fv", bouncer, pg).Run()
		_ = exec.Command("docker", "network", "rm", name).Run()
	})
	docker(t, append(append([]string{"run", "-d", "--name", pg, "--network", name}, labels...), "-e", "POSTGRES_PASSWORD="+password, pgbouncerPG)...)
	// The image's init phase runs a server on the unix socket only; TCP
	// answering means the real server is up.
	waitFor(t, "postgres", func() error {
		return exec.Command("docker", "exec", pg, "pg_isready", "-h", "127.0.0.1", "-U", "postgres").Run()
	})
	docker(t, append(append([]string{"run", "-d", "--name", bouncer, "--network", name, "-p", "127.0.0.1::5432"}, labels...),
		"-e", "DB_HOST="+pg, "-e", "DB_USER=postgres", "-e", "DB_PASSWORD="+password, "-e", "AUTH_TYPE=scram-sha-256",
		"-e", "POOL_MODE=session", "-e", fmt.Sprintf("DEFAULT_POOL_SIZE=%d", limit), "-e", fmt.Sprintf("MAX_DB_CONNECTIONS=%d", limit),
		"-e", fmt.Sprintf("QUERY_WAIT_TIMEOUT=%d", int(pgbouncerWait.Seconds())),
		pgbouncerImage)...)
	addr := docker(t, "port", bouncer, "5432/tcp")
	dsn := fmt.Sprintf("postgres://postgres:%s@%s/postgres?sslmode=disable", password, strings.Split(addr, "\n")[0])
	waitFor(t, "pgbouncer", func() error {
		db, err := sql.Open("pgx/v5", dsn)
		if err != nil {
			return err
		}
		defer func() { _ = db.Close() }()
		return db.Ping()
	})
	return dsn
}

func waitFor(t *testing.T, what string, ready func() error) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	for {
		err := ready()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s not ready after 60s: %v", what, err)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func TestConcurrentRunsBehindASessionModePgBouncer(t *testing.T) {
	dsn := sessionPooler(t, 2)

	// Three `db migrate up` runs as the scaffolded command makes them (Open,
	// State, Up) and a server booting through the boot path, all at once,
	// for two server connections.
	migrateUp := func() (Result, error) {
		mg, err := Open(Options{FS: release(olderFiles), Dir: "migrations", DSN: dsn})
		if err != nil {
			return Result{}, fmt.Errorf("Open: %w", err)
		}
		defer func() { _ = mg.Close() }()
		if _, err := mg.State(); err != nil {
			return Result{}, fmt.Errorf("State: %w", err)
		}
		return mg.Up()
	}
	boot := func() (Result, error) {
		pool, err := sql.Open("pgx/v5", dsn)
		if err != nil {
			return Result{}, err
		}
		defer func() { _ = pool.Close() }()
		return Apply(context.Background(), pool, release(olderFiles), "migrations")
	}
	runs := []func() (Result, error){migrateUp, migrateUp, migrateUp, boot}

	type outcome struct {
		res Result
		err error
	}
	done := make(chan outcome, len(runs))
	start := time.Now()
	for _, run := range runs {
		go func() {
			res, err := run()
			done <- outcome{res, err}
		}()
	}
	deadline := time.After(pgbouncerWait - 10*time.Second)
	changed := 0
	for range runs {
		select {
		case o := <-done:
			if o.err != nil {
				t.Errorf("run failed: %v", o.err)
				continue
			}
			if o.res.Changed {
				changed++
			}
			if o.res.After.Version != 2 {
				t.Errorf("run ended at %+v; want version 2", o.res.After)
			}
		case <-deadline:
			t.Fatalf("runs still waiting after %s behind a two-connection session pool: each run must hold one session, including while it waits for the run lock", pgbouncerWait-10*time.Second)
		}
	}
	t.Logf("%d runs behind two server connections finished in %s", len(runs), time.Since(start).Round(time.Millisecond))
	if changed != 1 {
		t.Errorf("%d runs applied the migrations; want exactly 1", changed)
	}
}

// The run-lock wait behind a session-mode PgBouncer, with the migration the
// polling wait exists for: a CREATE INDEX CONCURRENTLY. One run builds the
// index on one server connection while another polls for the run lock on the
// second, holding no snapshot between polls, and the rest queue in PgBouncer
// for a server connection, holding none at all.
func TestConcurrentRunsOverCreateIndexConcurrentlyBehindASessionModePgBouncer(t *testing.T) {
	dsn := sessionPooler(t, 2)
	done := make(chan []replicaRun, 1)
	go func() { done <- raceReplicasQuiet(release(concurrentlyFiles), dsn, 4) }()
	select {
	case runs := <-done:
		for i, r := range runs {
			if r.Err != nil {
				t.Errorf("replica %d failed: %v", i, r.Err)
			}
		}
	case <-time.After(pgbouncerWait - 10*time.Second):
		t.Fatalf("runs over a CREATE INDEX CONCURRENTLY still waiting after %s behind a two-connection session pool",
			pgbouncerWait-10*time.Second)
	}
}

// The same cut behind a session-mode PgBouncer, which stands between the run
// and the session that holds its lock.
func TestARunCutInAnIndexDropBehindASessionModePgBouncerIsFinishedByTheNext(t *testing.T) {
	dsn := sessionPooler(t, 2)
	mustUp(t, release(withIndex), dsn)
	cutARunInItsDrop(t, dsn)
}

// A migrate job killed in its lock wait behind a session-mode PgBouncer: the
// pooler ends the server session, and the next run needs no repair. The reader
// and the test's own queries need sessions beside the migrator's.
func TestAKilledMigratorBehindASessionModePgBouncerNeedsNoRepair(t *testing.T) {
	dsn := sessionPooler(t, 10)
	mustUp(t, release(lockBase), dsn)
	releaseReader := holdReader(t, dsn)
	killMigrator(t, dsn, "lock wait")
	releaseReader()
	mustUp(t, release(noteFiles), dsn)
	assertRunOnce(t, dsn, State{Version: 2, Applied: true}, map[uint]string{1: "items", 2: "note"})
}
