package migratekit

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"maps"
	"net"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// Index migrations that are interrupted, against real postgres: the waits
// between the commits of CREATE and DROP INDEX CONCURRENTLY, and what they
// leave behind, are the server's.

const (
	dropIndex  = "-- forge:backward-compatible\nDROP INDEX CONCURRENTLY IF EXISTS items_v;"
	buildIndex = "-- forge:backward-compatible\nCREATE INDEX CONCURRENTLY IF NOT EXISTS items_v ON items (v);"
	pendingLog = "pending migrations build or drop indexes that are INVALID now"
)

var (
	withIndex = merged(lockBase, map[string]string{"2_items_v.up.sql": concurrentlyIndex})
	dropFiles = merged(withIndex, map[string]string{"3_drop.up.sql": dropIndex})
	// quick gives up after three short attempts.
	quick = Limits{LockTimeout: 200 * time.Millisecond, LockAttempts: 3, RetryBackoff: 10 * time.Millisecond}
)

func indexedSchema(t *testing.T) string {
	t.Helper()
	dsn := requirePG(t)
	mustUp(t, release(withIndex), dsn)
	return dsn
}

func execAll(t *testing.T, dsn string, stmts ...string) {
	t.Helper()
	db := openRecordDB(t, dsn)
	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func wantClean(t *testing.T, dsn string, version uint) {
	t.Helper()
	if st := stateAt(t, dsn); st != (State{Version: version, Applied: true}) {
		t.Errorf("schema is %+v, want clean at %d", st, version)
	}
}

func wantDirty(t *testing.T, dsn string, version uint) {
	t.Helper()
	if st := stateAt(t, dsn); !st.Dirty || st.Version != version {
		t.Errorf("schema is %+v, want dirty at %d", st, version)
	}
}

func wantIndex(t *testing.T, dsn string, wantExists, wantValid bool) {
	t.Helper()
	if exists, valid := indexState(t, openRecordDB(t, dsn)); exists != wantExists || valid != wantValid {
		t.Errorf("items_v exists=%v valid=%v, want %v and %v", exists, valid, wantExists, wantValid)
	}
}

// waitForDeadIndex returns once a drop is in its second wait: the first
// marked items_v invalid, and this one follows the commit that marks it dead.
func waitForDeadIndex(t *testing.T, dsn string) {
	t.Helper()
	db := openRecordDB(t, dsn)
	deadline := time.Now().Add(30 * time.Second)
	for {
		var live bool
		err := db.QueryRow(`SELECT i.indislive FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid WHERE c.relname = 'items_v'`).Scan(&live)
		if err == nil && !live {
			return
		}
		if err != nil || time.Now().After(deadline) {
			t.Fatalf("the drop did not reach its second wait: live=%v err=%v", live, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestAKilledIndexDropIsFinishedByTheNextRun: the process dies in either of
// the drop's two waits. The index is INVALID, the schema is clean, and the
// next run needs nobody.
func TestAKilledIndexDropIsFinishedByTheNextRun(t *testing.T) {
	for _, second := range []bool{false, true} {
		name := "first wait"
		if second {
			name = "second wait"
		}
		t.Run(name, func(t *testing.T) {
			dsn := indexedSchema(t)
			releaseFirst := holdReader(t, dsn)
			releaseLast := releaseFirst
			if second {
				done := make(chan error, 1)
				go func() {
					_, err := upWith(release(dropFiles), dsn, RunOptions{Limits: Limits{LockTimeout: Off}})
					done <- err
				}()
				db := openRecordDB(t, dsn)
				waitForBlocked(t, db, "IF EXISTS items_v")
				// This reader came after the first wait began, so only the
				// second one waits for it.
				releaseLast = holdReader(t, dsn)
				releaseFirst()
				waitForDeadIndex(t, dsn)
				if _, err := db.Exec("SELECT pg_terminate_backend($1)", waitForBlocked(t, db, "IF EXISTS items_v")); err != nil {
					t.Fatal(err)
				}
				if err := <-done; err == nil {
					t.Fatal("a run whose session was ended reported success")
				}
			} else {
				killRun(t, dropFiles, dsn, "IF EXISTS items_v")
			}
			wantClean(t, dsn, 2)
			wantIndex(t, dsn, true, false)

			releaseLast()
			mustUp(t, release(dropFiles), dsn)
			wantClean(t, dsn, 3)
			wantIndex(t, dsn, false, false)
			if got, want := appliedVersions(t, dsn), (map[uint]string{1: "items", 2: "items_v", 3: "drop"}); !maps.Equal(got, want) {
				t.Errorf("record = %v, want %v", got, want)
			}
		})
	}
}

// TestAKilledIndexBuildIsFinishedByTheNextRun: IF NOT EXISTS would keep the
// INVALID index the killed build left, and report success. The build is the
// second of the run's two files, and the first stays recorded.
func TestAKilledIndexBuildIsFinishedByTheNextRun(t *testing.T) {
	dsn := baseSchema(t)
	files := merged(lockBase, map[string]string{"2_audit.up.sql": "CREATE TABLE audit (id INT);", "3_items_v.up.sql": buildIndex})
	releaseSnapshot := holdSnapshot(t, dsn)
	killRun(t, files, dsn, "IF NOT EXISTS items_v")
	wantClean(t, dsn, 2)
	wantIndex(t, dsn, true, false)

	releaseSnapshot()
	var logs bytes.Buffer
	if _, err := ApplyWith(context.Background(), openRecordDB(t, dsn), release(files), "migrations", RunOptions{Logger: logTo(&logs)}); err != nil {
		t.Fatal(err)
	}
	wantClean(t, dsn, 3)
	wantIndex(t, dsn, true, true)
	if n := strings.Count(logs.String(), pendingLog); n != 1 || !strings.Contains(logs.String(), "public.items_v") {
		t.Errorf("%d warnings about the INVALID index, want one that names it:\n%s", n, logs.String())
	}
	logs.Reset()
	if _, err := upWith(release(files), dsn, RunOptions{Logger: logTo(&logs)}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), pendingLog) {
		t.Errorf("a run with nothing pending warned:\n%s", logs.String())
	}
}

func TestAnIndexDropRetriesUntilTheBlockerReleases(t *testing.T) {
	dsn := indexedSchema(t)
	logs := newReleaseOnRetry(holdReader(t, dsn), "migration lock wait timed out; retrying")
	limits := quick
	limits.LockAttempts = 10
	if _, err := upWith(release(dropFiles), dsn, RunOptions{Logger: logs.logger(), Limits: limits}); err != nil {
		t.Fatalf("Up: %v\n%s", err, logs)
	}
	if !strings.Contains(logs.String(), "retrying") {
		t.Errorf("the drop never timed out, so nothing was retried:\n%s", logs)
	}
	wantClean(t, dsn, 3)
	wantIndex(t, dsn, false, false)
}

func TestAnIndexDropThatGivesUpNamesTheInvalidIndex(t *testing.T) {
	dsn := indexedSchema(t)
	releaseReader := holdReader(t, dsn)
	_, err := upWith(release(dropFiles), dsn, RunOptions{Limits: quick})
	var lerr *LockTimeoutError
	if !errors.As(err, &lerr) || lerr.Attempts != 3 || lerr.PartlyApplied {
		t.Fatalf("Up returned %v, want a *LockTimeoutError after 3 attempts", err)
	}
	if msg := err.Error(); !strings.Contains(msg, "public.items_v is INVALID") || strings.Contains(msg, "Nothing was applied") {
		t.Errorf("the error does not say what the drop left: %v", err)
	}
	wantClean(t, dsn, 2)
	wantIndex(t, dsn, true, false)

	releaseReader()
	mustUp(t, release(dropFiles), dsn)
	wantClean(t, dsn, 3)
	wantIndex(t, dsn, false, false)
}

// TestAnIndexDropThatNeverBeganLeavesTheIndexValid: here the lock that times
// out is the drop's first, before it changes anything.
func TestAnIndexDropThatNeverBeganLeavesTheIndexValid(t *testing.T) {
	dsn := indexedSchema(t)
	holdLock(t, dsn, "READ COMMITTED", "LOCK TABLE items IN SHARE UPDATE EXCLUSIVE MODE")
	_, err := upWith(release(dropFiles), dsn, RunOptions{Limits: quick})
	if err == nil || !strings.Contains(err.Error(), "Nothing was applied") {
		t.Errorf("Up returned %v, want a lock timeout that says nothing was applied", err)
	}
	wantClean(t, dsn, 2)
	wantIndex(t, dsn, true, true)
}

// TestAnInterruptedIndexBuildStaysClean: postgres cancels the build, for its
// statement_timeout or because somebody cancelled it.
func TestAnInterruptedIndexBuildStaysClean(t *testing.T) {
	files := merged(lockBase, map[string]string{"2_items_v.up.sql": buildIndex})
	for name, limits := range map[string]Limits{
		"statement timeout": {LockTimeout: Off, StatementTimeout: 400 * time.Millisecond},
		"cancelled":         {LockTimeout: Off},
	} {
		t.Run(name, func(t *testing.T) {
			dsn := baseSchema(t)
			releaseSnapshot := holdSnapshot(t, dsn)
			done := make(chan error, 1)
			go func() {
				_, err := upWith(release(files), dsn, RunOptions{Limits: limits})
				done <- err
			}()
			if name == "cancelled" {
				db := openRecordDB(t, dsn)
				if _, err := db.Exec("SELECT pg_cancel_backend($1)", waitForBlocked(t, db, "IF NOT EXISTS items_v")); err != nil {
					t.Fatal(err)
				}
			}
			if err := <-done; err == nil {
				t.Fatal("a cancelled build reported success")
			}
			wantClean(t, dsn, 1)
			releaseSnapshot()
			mustUp(t, release(files), dsn)
			wantClean(t, dsn, 2)
			wantIndex(t, dsn, true, true)
		})
	}
}

// TestAnIndexBuildThatFailsOnItsDataMarksTheSchemaDirty: duplicate values are
// not an interruption, and running again would not help.
func TestAnIndexBuildThatFailsOnItsDataMarksTheSchemaDirty(t *testing.T) {
	dsn := baseSchema(t)
	execAll(t, dsn, "INSERT INTO items VALUES (5000, 'twice'), (5001, 'twice')")
	files := merged(lockBase, map[string]string{"2_items_v.up.sql": "CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS items_v ON items (v);"})
	if _, err := upWith(release(files), dsn, RunOptions{}); err == nil || !strings.Contains(err.Error(), "could not create unique index") {
		t.Fatalf("Up returned %v, want the unique index's error", err)
	}
	wantDirty(t, dsn, 2)
}

// TestADirtySchemaIsStillRefused: a pending index file does not clear a dirty
// mark, through either entry point.
func TestADirtySchemaIsStillRefused(t *testing.T) {
	dsn := indexedSchema(t)
	execAll(t, dsn, "UPDATE schema_migrations SET dirty = true")
	if _, err := upWith(release(dropFiles), dsn, RunOptions{}); err == nil {
		t.Error("Up ran over a dirty schema")
	}
	if _, err := Apply(context.Background(), openRecordDB(t, dsn), release(dropFiles), "migrations"); err == nil {
		t.Error("Apply ran over a dirty schema")
	}
	wantDirty(t, dsn, 2)
	wantIndex(t, dsn, true, true)
}

// TestAnIndexNameOnAnotherTableIsLeftAloneAndReported: postgres skips the
// build, and so the migration passes, as it always did. The log says so.
func TestAnIndexNameOnAnotherTableIsLeftAloneAndReported(t *testing.T) {
	dsn := baseSchema(t)
	execAll(t, dsn, "CREATE INDEX items_v ON other (id)", "UPDATE pg_index SET indisvalid = false WHERE indexrelid = 'items_v'::regclass")
	var logs bytes.Buffer
	files := merged(lockBase, map[string]string{"2_items_v.up.sql": "CREATE INDEX CONCURRENTLY IF NOT EXISTS items_v ON public.items (v);"})
	if _, err := upWith(release(files), dsn, RunOptions{Logger: logTo(&logs)}); err != nil {
		t.Fatal(err)
	}
	wantClean(t, dsn, 2)
	wantIndex(t, dsn, true, false)
	for _, want := range []string{"built no index", "exists_on=public.other", "items"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("the log lacks %q:\n%s", want, logs.String())
		}
	}
}

// TestIndexFilesThatMayMeanAnotherIndexNextTimeRunAsBefore: one attempt, and
// dirty when it times out.
func TestIndexFilesThatMayMeanAnotherIndexNextTimeRunAsBefore(t *testing.T) {
	const twin = "CREATE SCHEMA schema_a; CREATE TABLE schema_a.items (id INT, v TEXT); CREATE INDEX items_v ON schema_a.items (v)"
	for name, tc := range map[string]struct {
		param string
		files map[string]string
		dirty uint
	}{
		"the name is in two schemas of the search path": {
			param: "search_path=public,schema_a", files: map[string]string{"3_drop.up.sql": dropIndex}, dirty: 3,
		},
		"an earlier migration of the run changed the search path": {
			files: map[string]string{"3_path.up.sql": "CREATE SCHEMA schema_b; SET search_path TO public, schema_b;", "4_drop.up.sql": dropIndex}, dirty: 4,
		},
		"files run statement by statement": {
			param: "x-multi-statement=true", files: map[string]string{"3_drop.up.sql": dropIndex}, dirty: 3,
		},
	} {
		t.Run(name, func(t *testing.T) {
			dsn := indexedSchema(t)
			execAll(t, dsn, twin)
			holdReader(t, dsn)
			_, err := upWith(release(merged(withIndex, tc.files)), withParam(t, dsn, tc.param), RunOptions{Limits: quick})
			var lerr *LockTimeoutError
			if !errors.As(err, &lerr) || lerr.Attempts != 1 || !lerr.PartlyApplied {
				t.Errorf("Up returned %v, want a *LockTimeoutError after ONE attempt, marked partly applied", err)
			}
			wantDirty(t, dsn, tc.dirty)
		})
	}
}

func withParam(t *testing.T, dsn, param string) string {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if k, v, ok := strings.Cut(param, "="); ok {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// TestTwoRunsOverAnIndexDrop: the second waits its turn and finds nothing to
// do, although the schema looks clean while the first one drops.
func TestTwoRunsOverAnIndexDrop(t *testing.T) {
	dsn := indexedSchema(t)
	releaseReader := holdReader(t, dsn)
	type outcome struct {
		res Result
		err error
	}
	done := make(chan outcome, 2)
	run := func() {
		res, err := upWith(release(dropFiles), dsn, RunOptions{Limits: Limits{LockTimeout: Off}})
		done <- outcome{res, err}
	}
	go run()
	waitForBlocked(t, openRecordDB(t, dsn), "IF EXISTS items_v")
	go run()
	select {
	case o := <-done:
		t.Fatalf("a run ended while the drop was blocked: %+v, %v", o.res, o.err)
	case <-time.After(500 * time.Millisecond):
	}
	releaseReader()
	changed := 0
	for range 2 {
		o := <-done
		if o.err != nil {
			t.Errorf("run failed: %v", o.err)
		}
		if o.res.Changed {
			changed++
		}
	}
	if changed != 1 {
		t.Errorf("%d runs applied the drop, want 1", changed)
	}
	wantClean(t, dsn, 3)
	wantIndex(t, dsn, false, false)
}

// cutProxy forwards TCP connections to the server dsn names, and returns dsn
// through it. cut closes every connection, which is what the server sees of a
// client whose machine is gone: nothing, until it next writes.
func cutProxy(t *testing.T, dsn string) (through string, cut func()) {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	target := u.Host
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var (
		mu    sync.Mutex
		conns []net.Conn
	)
	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp", target)
			if err != nil {
				_ = client.Close()
				continue
			}
			mu.Lock()
			conns = append(conns, client, server)
			mu.Unlock()
			go func() { _, _ = io.Copy(server, client) }()
			go func() { _, _ = io.Copy(client, server) }()
		}
	}()
	cut = func() {
		_ = ln.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	}
	t.Cleanup(cut)
	u.Host = ln.Addr().String()
	return u.String(), cut
}

// blockedOnATransaction counts the backends in conn's database that wait for
// another transaction to end, read from pg_locks so that a session inside a transaction sees it live.
func blockedOnATransaction(t *testing.T, conn *sql.Conn) (n int) {
	t.Helper()
	if err := conn.QueryRowContext(context.Background(), `SELECT count(DISTINCT w.pid) FROM pg_locks w JOIN pg_locks h USING (pid)
		WHERE w.locktype = 'virtualxid' AND NOT w.granted AND h.locktype = 'relation'
		  AND h.database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// cutARunInItsDrop starts a run over dropFiles through a proxy, cuts its
// connection while the drop waits for reader's transaction, starts a second
// run on dsn, ends that transaction and expects the second run to finish the
// migration. While the first session is still at work the second must wait.
func cutARunInItsDrop(t *testing.T, dsn string) {
	t.Helper()
	pool, err := sql.Open("pgx/v5", sqlDSN(dsn))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pool.Close() }()
	reader, err := pool.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	for _, q := range []string{"BEGIN", "SELECT count(*) FROM items"} {
		if _, err := reader.ExecContext(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}

	run := func(dsn string) <-chan error {
		done := make(chan error, 1)
		go func() {
			_, err := upWith(release(dropFiles), dsn, RunOptions{Limits: Limits{LockTimeout: Off}})
			done <- err
		}()
		return done
	}
	through, cut := cutProxy(t, dsn)
	first := run(through)
	for deadline := time.Now().Add(30 * time.Second); blockedOnATransaction(t, reader) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the drop never waited for the reader")
		}
	}
	cut()
	select {
	case err := <-first:
		if err == nil {
			t.Fatal("a run whose connection was cut reported success")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the run did not notice that its connection was cut")
	}

	second := run(dsn)
	select {
	case err := <-second:
		t.Fatalf("the second run ended while the reader still blocked the drop: %v", err)
	case <-time.After(time.Second):
	}
	t.Logf("sessions still in the drop a second after the cut: %d", blockedOnATransaction(t, reader))
	if _, err := reader.ExecContext(context.Background(), "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()
	_ = pool.Close()
	select {
	case err := <-second:
		if err != nil {
			t.Fatalf("the second run failed: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the second run did not finish after the reader ended")
	}
	wantClean(t, dsn, 3)
	wantIndex(t, dsn, false, false)
}

// TestARunWhoseConnectionIsCutInADropIsFinishedByTheNext: the server does not
// notice the lost client, so the old session keeps dropping, and keeps the run
// lock, until its wait ends.
func TestARunWhoseConnectionIsCutInADropIsFinishedByTheNext(t *testing.T) {
	cutARunInItsDrop(t, indexedSchema(t))
}
