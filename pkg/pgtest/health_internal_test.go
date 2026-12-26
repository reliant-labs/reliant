//go:build !windows

package pgtest

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// loseTemplate1 deletes template1's directory from under the running server
// at port, as a /tmp cleaner aging out its never-rewritten files does. The
// postmaster keeps running and answering; every CREATE DATABASE then fails
// with 58P01 `could not open file "base/1/pg_filenode.map"` (control-plane's
// v1.9.0-rc.18 cut, 2026-11-07).
func loseTemplate1(t *testing.T, port uint32) {
	t.Helper()
	if err := os.RemoveAll(filepath.Join(runtimeDir(port), "data", "base", "1")); err != nil {
		t.Fatal(err)
	}
}

func createOn(url, name string) error {
	db, err := openBase(url)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	_, err = db.Exec("CREATE DATABASE " + name)
	return err
}

// A shared server whose data directory was deleted under it is replaced by
// the next attach, even while a live user holds it: it can serve none of
// them, and before this it failed every caller until killed by hand.
func TestAttach_ABrokenSharedServerIsReplaced(t *testing.T) {
	if testing.Short() {
		t.Skip("boots two embedded postgres servers; runs in task test")
	}
	privatePool(t)
	port, url, pid := sharedPostmaster(t)
	loseTemplate1(t, port)

	err := createOn(url, "broken_probe")
	if err == nil || !brokenServerError(err) {
		t.Fatalf("CREATE DATABASE on the broken server: %v, want a 58P01 failure (the premise)", err)
	}

	gotURL, gotPort, mode, err := attachEmbedded()
	if err != nil {
		t.Fatalf("attach to a broken shared server: %v", err)
	}
	t.Cleanup(func() { stopSharedByPort(gotPort) })
	if mode != poolModePooled || gotPort == port {
		t.Fatalf("attach returned port %d mode %d, want a fresh pooled server replacing %d", gotPort, mode, port)
	}
	for i := 0; i < 50 && processAlive(pid); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if processAlive(pid) {
		t.Errorf("the broken shared server's postmaster %d is still running", pid)
	}
	if st := readPoolState(); st.Port != gotPort || st.PID <= 0 {
		t.Errorf("pool state %+v, want the new server on %d with its postmaster recorded", st, gotPort)
	}
	if err := createOn(gotURL, "healed_probe"); err != nil {
		t.Errorf("CREATE DATABASE on the replacement: %v", err)
	}
}

// The public path heals itself: New after the shared server lost its data
// re-attaches and succeeds, instead of returning 58P01 to every caller.
func TestNew_SucceedsAfterTheSharedServerLosesItsData(t *testing.T) {
	if testing.Short() {
		t.Skip("boots two embedded postgres servers; runs in task test")
	}
	privatePool(t)
	Shutdown()
	t.Cleanup(Shutdown)

	db, cleanup, err := New()
	if err != nil {
		t.Fatalf("first New: %v", err)
	}
	cleanup()
	_ = db.Close()
	st := readPoolState()
	if st.Port == 0 {
		t.Fatal("no shared server recorded after New")
	}
	loseTemplate1(t, st.Port)

	db, cleanup, err = New()
	if err != nil {
		t.Fatalf("New after the shared server lost template1: %v", err)
	}
	defer cleanup()
	defer func() { _ = db.Close() }()
	if err := db.Ping(); err != nil {
		t.Fatalf("ping the healed scratch database: %v", err)
	}
	if now := readPoolState(); now.Port == st.Port {
		t.Errorf("the pool still records the broken server on %d", st.Port)
	}
}

// The public path heals a shared server that goes away between a scratch
// database's CREATE and its first ping, on a real server: New re-attaches and
// makes the database again, instead of failing `forge generate`'s shadow
// database (reliant's v1.58.0-rc.27, v1.60.0-rc.2 and v1.60.0-rc.3 release
// gates: `pgtest: ping forge_test_…: 57P03`, control-plane#5298).
func TestNew_SucceedsWhenTheSharedServerStopsAtTheFirstPing(t *testing.T) {
	if testing.Short() {
		t.Skip("boots two embedded postgres servers; runs in task test")
	}
	privatePool(t)
	Shutdown()
	t.Cleanup(Shutdown)

	db, cleanup, err := New()
	if err != nil {
		t.Fatalf("first New: %v", err)
	}
	cleanup()
	_ = db.Close()
	st := readPoolState()
	if st.Port == 0 {
		t.Fatal("no shared server recorded after New")
	}

	saved := sharedScratch
	t.Cleanup(func() { sharedScratch = saved })
	connects := 0
	sharedScratch.connect = func(dsn string) (*sql.DB, error) {
		connects++
		if connects == 1 {
			// The database was just created; the server stops before the ping.
			if !stopSharedByPort(st.Port) {
				t.Fatalf("stop the shared server on %d", st.Port)
			}
		}
		return connectScratch(dsn)
	}

	db, cleanup, err = New()
	if err != nil {
		t.Fatalf("New when the shared server stopped at the first ping: %v", err)
	}
	defer cleanup()
	defer func() { _ = db.Close() }()
	if err := db.Ping(); err != nil {
		t.Fatalf("ping the healed scratch database: %v", err)
	}
	if connects != 2 {
		t.Errorf("connected %d times, want the failed first ping and one on the healed server", connects)
	}
	if now := readPoolState(); now.Port == st.Port {
		t.Errorf("the pool still records the stopped server on %d", st.Port)
	}
}

// Only a failure to reach the server counts as losing it: an error the
// server itself returned is not one, whatever it says.
func TestLostServerError_IsAFailureToConnect(t *testing.T) {
	refused := &pgconn.ConnectError{}
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{refused, true},
		{fmt.Errorf("pgtest: create: %w", refused), true},
		{&pgconn.PgError{Code: "42P04"}, false}, // duplicate_database
		{errors.New("connection refused"), false},
		{nil, false},
	} {
		if got := lostServerError(tc.err); got != tc.want {
			t.Errorf("lostServerError(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

// reapStaleInstances never removes the runtime dir of a postmaster that is
// still running: a healthy young one is left alone entirely, and a broken
// one is STOPPED before its dir goes, so no live postgres is ever left
// serving from a deleted directory.
func TestReap_NeverRemovesALiveServersDir(t *testing.T) {
	if testing.Short() {
		t.Skip("boots two embedded postgres servers; runs in task test")
	}
	privatePool(t)
	boot := func() (uint32, int) {
		_, port, ep, claim, err := bootEmbedded()
		if err != nil {
			t.Fatal(err)
		}
		claim.release()
		retainEmbedded(ep)
		t.Cleanup(func() { stopSharedByPort(port) })
		pid, alive := postmaster(filepath.Join(runtimeDir(port), "data", "postmaster.pid"))
		if !alive {
			t.Fatal("no live postmaster after boot")
		}
		return port, pid
	}
	healthyPort, healthyPid := boot()
	brokenPort, brokenPid := boot()
	loseTemplate1(t, brokenPort)

	// Neither is in use (no pool user, no owner file) and both are young.
	reapStaleInstances()

	if !processAlive(healthyPid) {
		t.Error("the reaper killed a young, healthy server")
	}
	if _, err := os.Stat(filepath.Join(runtimeDir(healthyPort), "data")); err != nil {
		t.Errorf("the reaper removed a young, healthy server's data: %v", err)
	}
	for i := 0; i < 50 && processAlive(brokenPid); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	_, dirErr := os.Stat(runtimeDir(brokenPort))
	if processAlive(brokenPid) {
		if dirErr != nil {
			t.Fatalf("the reaper removed the dir of postmaster %d while it still runs", brokenPid)
		}
		t.Errorf("the reaper left the broken server %d running", brokenPid)
	} else if dirErr == nil {
		t.Errorf("the reaper stopped the broken server but left its dir %s", runtimeDir(brokenPort))
	}
}

// fakeServerDir lays out runtimeDir(port) as a live, intact server: a pid
// file naming this test process (alive, and in a directory that exists) and
// the data files dataIntact checks. No postgres runs.
func fakeServerDir(t *testing.T, port uint32) {
	t.Helper()
	data := filepath.Join(runtimeDir(port), "data")
	for _, rel := range []string{"PG_VERSION", "global/pg_filenode.map", "base/1/pg_filenode.map"} {
		p := filepath.Join(data, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(data, "postmaster.pid"), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A failed CREATE alone never drops a pooled binding: under the pool lock the
// recorded server is re-probed, and only one proven unusable (replaced,
// gone, or broken) is let go. A healthy one keeps every user's binding.
func TestPooledServerReplaceable_OnlyWhenProvenUnusable(t *testing.T) {
	privatePool(t)
	if err := os.MkdirAll(poolRoot(), 0o755); err != nil {
		t.Fatal(err)
	}
	const port = 54999
	fakeServerDir(t, port)
	writePoolState(poolState{URL: "postgres://x", Port: port})

	if pooledServerReplaceable(port) {
		t.Error("a live, intact recorded server was judged replaceable from one SQL error")
	}
	if !pooledServerReplaceable(port + 1) {
		t.Error("a binding to a server the pool no longer records was judged not replaceable")
	}
	if err := os.RemoveAll(filepath.Join(runtimeDir(port), "data", "base", "1")); err != nil {
		t.Fatal(err)
	}
	if !pooledServerReplaceable(port) {
		t.Error("a server whose data directory lost template1 was judged not replaceable")
	}
	if err := os.RemoveAll(runtimeDir(port)); err != nil {
		t.Fatal(err)
	}
	if !pooledServerReplaceable(port) {
		t.Error("a server whose postmaster is gone was judged not replaceable")
	}
}

// A recorded server that refuses connections as shutting down is proven
// unusable: it never serves again. One refusing them as starting up is not:
// it will.
func TestPooledServerReplaceable_AServerShuttingDown(t *testing.T) {
	privatePool(t)
	if err := os.MkdirAll(poolRoot(), 0o755); err != nil {
		t.Fatal(err)
	}
	const port = 54996
	fakeServerDir(t, port)

	starting, _ := refusingServer(t, "the database system is starting up")
	writePoolState(poolState{URL: starting, Port: port})
	if pooledServerReplaceable(port) {
		t.Error("a server starting up was judged replaceable")
	}
	down, _ := shuttingDownServer(t)
	writePoolState(poolState{URL: down, Port: port})
	if !pooledServerReplaceable(port) {
		t.Error("a server shutting down was judged not replaceable")
	}
}

// A pooled server that neither answers nor is proven unusable is waited on
// only until the heal's deadline, and the failure names the server and its
// last answer.
func TestHealShared_GivesUpAtTheDeadlineNamingTheCause(t *testing.T) {
	privatePool(t)
	t.Setenv(EnvBaseURL, "")
	if err := os.MkdirAll(poolRoot(), 0o755); err != nil {
		t.Fatal(err)
	}
	const port = 54995
	fakeServerDir(t, port)
	starting, refused := refusingServer(t, "the database system is starting up")
	writePoolState(poolState{URL: starting, Port: port})

	localMu.Lock()
	prevMode, prevPort, prevURL := poolMode, poolPort, poolURL
	poolMode, poolPort, poolURL = poolModePooled, port, starting
	localMu.Unlock()
	t.Cleanup(func() {
		localMu.Lock()
		poolMode, poolPort, poolURL = prevMode, prevPort, prevURL
		localMu.Unlock()
	})

	start := time.Now()
	err := healShared(start.Add(300 * time.Millisecond))
	took := time.Since(start)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "57P03" || !strings.Contains(err.Error(), strconv.Itoa(port)) {
		t.Fatalf("healShared on a server that never answers: %v, want its 57P03 naming port %d", err, port)
	}
	if took > 10*time.Second {
		t.Errorf("healShared gave up after %s, want it to stop at its 300ms deadline, not wait on", took)
	}
	if refused.Load() < 2 {
		t.Errorf("the server was probed %d times, want it re-probed until the deadline", refused.Load())
	}
}

// The public path gets past a shared server stuck shutting down, on a real
// server: a smart shutdown (SIGTERM) waits for every open session, this
// process's own maintenance connections included, so the server refuses
// every new connection with 57P03 while a CREATE DATABASE on a surviving
// connection still succeeds. That is how `forge generate`'s shadow database
// failed reliant's main (control-plane#5542): the one retry ran on the same
// server and its first connect got 57P03 again. Now the server is proven
// shutting down and replaced, even while another user holds it.
func TestNew_ReplacesASharedServerStuckShuttingDown(t *testing.T) {
	if testing.Short() {
		t.Skip("boots two embedded postgres servers; runs in task test")
	}
	privatePool(t)
	Shutdown()
	t.Cleanup(Shutdown)
	port, url, pid := sharedPostmaster(t) // another user holds it

	db, cleanup, err := New()
	if err != nil {
		t.Fatalf("first New: %v", err)
	}
	cleanup()
	_ = db.Close()
	if st := readPoolState(); st.Port != port {
		t.Fatalf("New bound to port %d, want the shared server's %d", st.Port, port)
	}

	// Another user's open session keeps the smart shutdown from ending.
	held, err := openBase(url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = held.Close() })
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for !shuttingDownError(reachErr(url)) {
		if time.Now().After(deadline) {
			t.Fatalf("the shared server never refused a connection as shutting down: %v", reachErr(url))
		}
		time.Sleep(50 * time.Millisecond)
	}

	db, cleanup, err = New()
	if err != nil {
		t.Fatalf("New while the shared server is stuck shutting down: %v", err)
	}
	defer cleanup()
	defer func() { _ = db.Close() }()
	if err := db.Ping(); err != nil {
		t.Fatalf("ping the healed scratch database: %v", err)
	}
	if now := readPoolState(); now.Port == port || now.Port == 0 {
		t.Errorf("the pool records port %d, want a server replacing the one shutting down on %d", now.Port, port)
	}
}

// A process whose server was replaced detaches without touching the server
// the pool now records, even when it finds no other user registered: that
// server is not the one it was bound to.
func TestDetach_LeavesAReplacementServerAlone(t *testing.T) {
	privatePool(t)
	if err := os.MkdirAll(poolRoot(), 0o755); err != nil {
		t.Fatal(err)
	}
	const oldPort, newPort = 54997, 54998
	fakeServerDir(t, newPort)
	writePoolState(poolState{URL: "postgres://new", Port: newPort})

	detachEmbedded(oldPort)

	if st := readPoolState(); st.Port != newPort {
		t.Errorf("pool state %+v after a stale detach, want the replacement on %d kept", st, newPort)
	}
	if _, err := os.Stat(filepath.Join(runtimeDir(newPort), "data")); err != nil {
		t.Errorf("a stale detach removed the replacement server's dir: %v", err)
	}
}
