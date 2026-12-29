package pgtest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// A shared server can be ALIVE and still BROKEN: its postmaster answers, but
// the data directory it runs from has been deleted underneath it (a /tmp
// cleaner aging out template1's files, a reaper or a person removing the
// runtime dir). Every CREATE DATABASE then fails with SQLSTATE 58P01
// (`could not open file "base/1/pg_filenode.map"`), for every process that
// shares the server, until someone kills it by hand: probeShared saw a live
// postmaster that answered a ping and called it ready. On 2026-11-07 this
// turned a release cut red (control-plane refs/rc/sets/v1.9.0-rc.18).
//
// These are the checks that tell the two apart, and the stop that ends a
// broken server even when its pid file is gone with the rest of its data.

// dataIntact reports why the data directory of the server at runtimeDir(port)
// cannot serve a CREATE DATABASE, or nil when it can. It checks the files
// every new database needs: the cluster's version stamp, the shared catalog
// map, and template1's (OID 1, the default template) relation map.
func dataIntact(port uint32) error { return dataIntactAt(runtimeDir(port)) }

// dataIntactAt is dataIntact for the runtime dir dir.
func dataIntactAt(dir string) error {
	data := filepath.Join(dir, "data")
	for _, rel := range []string{"PG_VERSION", "global/pg_filenode.map", "base/1/pg_filenode.map"} {
		if _, err := os.Stat(filepath.Join(data, rel)); err != nil {
			return fmt.Errorf("data directory %s lost %s: %w", data, rel, err)
		}
	}
	return nil
}

// cwdDeleted reports whether pid runs in a directory that no longer exists:
// the postmaster chdirs into its data directory, so a deleted one shows as
// "<path> (deleted)" in /proc/<pid>/cwd. Linux only; elsewhere it reports
// false and dataIntact is the check.
func cwdDeleted(pid int) bool {
	if runtime.GOOS != "linux" || pid <= 0 {
		return false
	}
	cwd, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/cwd")
	return err == nil && strings.HasSuffix(cwd, " (deleted)")
}

// isOurPostgres reports whether pid is a postgres running the binary the
// runtime dir at port extracted. Unlike verifyRecordedPid it needs no pid
// file (it may have gone with the data directory) and reads no start time
// (btime moves when the wall clock is stepped); the executable path alone
// names a binary only this runtime dir holds. Unreadable facts are false:
// never signal what cannot be identified.
func isOurPostgres(pid int, port uint32) bool { return isPostgresOf(pid, runtimeDir(port)) }

// isPostgresOf is isOurPostgres for the runtime dir dir.
func isPostgresOf(pid int, dir string) bool {
	if pid <= 0 || !processAlive(pid) {
		return false
	}
	f := readProcFacts(pid)
	return f.exeOK && samePath(f.exe, postgresBinary(dir))
}

// stopPid asks the postgres at pid for a fast shutdown, waits up to 5s, then
// kills it. It reports whether the process is gone.
func stopPid(pid int) bool {
	if gracefulStop(pid) {
		for i := 0; i < 50 && processAlive(pid); i++ {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if processAlive(pid) {
		forceKill(pid)
		for i := 0; i < 20 && processAlive(pid); i++ {
			time.Sleep(100 * time.Millisecond)
		}
	}
	return !processAlive(pid)
}

// sharedBrokenReason reports why the live shared server recorded in st is
// unusable, or "" when nothing is known to be wrong with it. pid is the
// postmaster from its pid file (0 when that is gone too).
func sharedBrokenReason(st poolState, pid int) string {
	if pid == 0 && st.PID > 0 && isOurPostgres(st.PID, st.Port) {
		return fmt.Sprintf("postmaster %d is running but its pid file is gone", st.PID)
	}
	if pid == 0 {
		return ""
	}
	if err := dataIntact(st.Port); err != nil {
		return err.Error()
	}
	if cwdDeleted(pid) {
		return fmt.Sprintf("postmaster %d runs in a deleted directory", pid)
	}
	return ""
}

// stopBroken ends a broken shared server: the postmaster recorded at boot,
// by pid, once it is proven to be this runtime dir's postgres (its pid file
// may have gone with the data, so pg_ctl cannot reach it), then the orderly
// stop by data dir and the runtime dir's removal (stopSharedByPort).
func stopBroken(st poolState) {
	if isOurPostgres(st.PID, st.Port) {
		stopPid(st.PID)
	}
	stopSharedByPort(st.Port)
}

// brokenServerError reports whether err is the shared server failing for a
// reason a fresh server fixes: a file of its data directory missing (58P01
// undefined_file), or Postgres reporting it is shutting down (57P01) or not
// accepting connections (57P03).
func brokenServerError(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	switch pgErr.Code {
	case "58P01", // undefined_file: the data directory lost a file
		"57P01", // admin_shutdown
		"57P03": // cannot_connect_now
		return true
	}
	return false
}

// lostServerError reports whether err is a failure to reach the server at
// all (pgconn.ConnectError: refused, reset, timed out, gone socket), as when
// the shared server's postmaster died under this process. Whether it really
// is gone is decided under the pool lock (healShared): a server that is only
// slow to answer keeps every binding, and the retry waits for it.
func lostServerError(err error) bool {
	var connErr *pgconn.ConnectError
	return errors.As(err, &connErr)
}

// healPatience bounds how long one create or one scratch database's first
// connect keeps healing a shared server that fails it (healBudget). A server
// shutting down can take seconds to go on a loaded host, and its replacement
// seconds more to boot and answer; a server that has done neither by then is
// reported, naming why, rather than waited on forever. A var so tests can
// shorten it.
var healPatience = 2 * time.Minute

// maxHealAttempts caps the attempts one create or connect makes, so a server
// that answers every probe and fails every real use is not hammered until
// the deadline.
const maxHealAttempts = 8

// healPoll is how often healShared re-probes a server it is waiting on.
const healPoll = 500 * time.Millisecond

// errNotHealable is healShared's answer for a server this process does not
// heal: an external FORGE_TEST_POSTGRES_URL one, whose owner fixes it.
var errNotHealable = errors.New("pgtest: an external server is not healed")

// healBudget is the attempts and the deadline one create or connect has to
// get past a shared server failing it (brokenServerError, lostServerError).
type healBudget struct {
	start, deadline time.Time
	failed          int
}

func newHealBudget(patience time.Duration) *healBudget {
	now := time.Now()
	return &healBudget{start: now, deadline: now.Add(patience)}
}

// heal records a failed attempt and heals the shared server with heal before
// the next one. It returns nil when another attempt is worth making;
// errNotHealable when heal declined (the caller returns its own error as it
// is); otherwise why it gave up: the attempts or the deadline ran out, or the
// server neither answered nor went away in time.
func (b *healBudget) heal(heal func(deadline time.Time) error) error {
	b.failed++
	if b.failed >= maxHealAttempts || !time.Now().Before(b.deadline) {
		return fmt.Errorf("gave up after %d attempts in %s", b.failed, time.Since(b.start).Round(10*time.Millisecond))
	}
	if err := heal(b.deadline); err != nil {
		if errors.Is(err, errNotHealable) {
			return err
		}
		return fmt.Errorf("gave up after %d attempts in %s: %w", b.failed, time.Since(b.start).Round(10*time.Millisecond), err)
	}
	return nil
}

// healShared runs after a create or a scratch database's first connect failed
// with brokenServerError or lostServerError, and returns once a retry is worth
// making: nil when it is, errNotHealable for an external
// FORGE_TEST_POSTGRES_URL server (not this process's to heal), or why the
// server could not be healed before deadline.
//
// One SQL error is not proof the server is broken: 57P03 can be a server
// starting up or recovering, and another process may already have replaced
// it. So a pooled binding is dropped only when, under the pool lock, the
// recorded server is re-probed and proven unusable (pooledServerReplaceable):
// replaced, gone, broken, or shutting down. The next boot then re-attaches,
// and attachEmbedded's probe replaces a broken or shutting-down server under
// the same lock. A server not proven unusable keeps every user's binding,
// this one's included, and is re-probed until it answers (the retry runs on
// it) or is proven unusable (the binding is dropped), up to deadline.
//
// Waiting for it to answer was once the whole heal, and once was all it was
// tried: a server stuck shutting down (its existing sessions, this process's
// own maintenance connections among them, kept a smart shutdown from ending)
// answered no probe for 30s, the retry's CREATE DATABASE ran on a surviving
// connection, and its first connect got 57P03 again. reliant's main went red
// on it (control-plane#5542, after #5222 and #5252). A standalone server is
// this process's alone, so dropping it harms nobody.
func healShared(deadline time.Time) error {
	localMu.Lock()
	external := poolMode == poolModeExternal && poolURL != ""
	mode, port, url := poolMode, poolPort, poolURL
	localMu.Unlock()
	if external || strings.TrimSpace(os.Getenv(EnvBaseURL)) != "" {
		return errNotHealable
	}
	if mode != poolModePooled {
		Shutdown()
		return nil
	}
	for {
		if pooledServerReplaceable(port) {
			Shutdown()
			return nil
		}
		err := reachErr(url)
		if err == nil {
			return nil
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("the shared server on port %d neither answered nor went away: %w", port, err)
		}
		time.Sleep(healPoll)
	}
}

// pooledServerReplaceable reports, under the pool lock, whether this
// process's pooled server on port is proven unusable, so dropping the
// binding cannot take a working server from anyone: the pool already records
// another server (it was replaced; detachEmbedded leaves a server it is not
// bound to alone), its postmaster is gone, it is broken
// (sharedBrokenReason), or it refuses a new connection as shutting down
// (shuttingDownError). Without the lock nothing is proven: false.
func pooledServerReplaceable(port uint32) bool {
	unlock, err := lockPool()
	if err != nil {
		return false
	}
	defer unlock()
	st := readPoolState()
	if st.Port != port {
		return true
	}
	pid, alive := postmaster(filepath.Join(runtimeDir(port), "data", "postmaster.pid"))
	if !alive {
		pid = 0
	}
	if sharedBrokenReason(st, pid) != "" || pid == 0 {
		return true
	}
	return shuttingDownError(reachErr(st.URL))
}

// shuttingDownError reports whether err is a server refusing a connection
// because it is shutting down: 57P03 "the database system is shutting down".
// A postgres in that state never serves a new connection again; it ends with
// its postmaster's exit, which a smart shutdown defers for as long as any
// session stays open. The same code answers a server starting up or
// recovering, which will serve, so the message tells them apart (the embedded
// server runs with lc_messages C).
func shuttingDownError(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "57P03" && strings.Contains(pgErr.Message, "shutting down")
}
