package migratekit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"testing"
	"time"
)

// Every test here starts from failedAtThird: 1 and 2 applied, 3 stopped
// part-way, the schema dirty at 3. The repair ForceStopped makes is the
// step back: force 2, and the repaired release's Up runs 3 again.

func openFiles(t *testing.T, files map[string]string, dsn string) *Migrator {
	t.Helper()
	mg, err := Open(Options{FS: release(files), Dir: "migrations", DSN: dsn})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = mg.Close() })
	return mg
}

func stateWith(t *testing.T, files map[string]string, dsn string) State {
	t.Helper()
	st, err := openFiles(t, files, dsn).State()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func backendPID(t *testing.T, mg *Migrator) int {
	t.Helper()
	var pid int
	if err := mg.conn.QueryRowContext(context.Background(), "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	return pid
}

// waitUntil polls cond until it holds, failing the test after a minute.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Minute)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting until %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// pollsTheRunLock reports whether the backend pid is waiting for the run lock:
// its last statement is the poll, and it does not hold the lock.
func pollsTheRunLock(t *testing.T, admin *sql.DB, pid int) bool {
	t.Helper()
	var n int
	err := admin.QueryRow(`SELECT count(*) FROM pg_stat_activity
		WHERE pid = $1 AND query = $2
		AND NOT EXISTS (SELECT 1 FROM pg_locks WHERE pid = $1 AND locktype = 'advisory' AND granted
			AND ((classid::bigint << 32) | objid::bigint) = $3)`,
		pid, fmt.Sprintf("SELECT pg_try_advisory_lock(%d)", runLockKey), int64(runLockKey)).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n == 1
}

// The repair: step back from the stopped migration, and the repaired release
// runs it again.
func TestForceStoppedStepsBackSoUpRerunsTheStoppedMigration(t *testing.T) {
	dsn, _ := failedAtThird(t)
	mg := openFiles(t, merged(olderFiles, brokenThird), dsn)
	if err := mg.ForceStopped(3, 2); err != nil {
		t.Fatalf("ForceStopped(3, 2): %v", err)
	}
	if st, _ := mg.State(); st != (State{Version: 2, Applied: true}) {
		t.Fatalf("state after ForceStopped(3, 2) = %+v; want clean at 2", st)
	}
	if got, want := appliedVersions(t, dsn), map[uint]string{1: "accounts", 2: "plans"}; !maps.Equal(got, want) {
		t.Errorf("record after the step back = %v; want %v", got, want)
	}
	res := mustUp(t, release(merged(olderFiles, fixedThird)), dsn)
	if !res.Changed || res.After != (State{Version: 3, Applied: true}) {
		t.Fatalf("up after the step back = %+v; want 3 applied", res)
	}
	if got, want := appliedVersions(t, dsn), map[uint]string{1: "accounts", 2: "plans", 3: "ledger"}; !maps.Equal(got, want) {
		t.Errorf("record after up = %v; want %v", got, want)
	}
}

// Each refusal leaves the state and the record exactly as they were.
func TestForceStoppedRefusesAndWritesNothing(t *testing.T) {
	dsn, _ := failedAtThird(t)
	files := merged(olderFiles, brokenThird)
	mg := openFiles(t, files, dsn)
	for _, tc := range []struct {
		stoppedAt, version uint
		want               ForceRefusal
	}{
		{2, 1, ForceStoppedElsewhere},
		{3, 3, ForceNotBelow},
		{3, 0, ForceNotEmbedded},
	} {
		err := mg.ForceStopped(tc.stoppedAt, tc.version)
		var refused *ForceRefusedError
		if !errors.As(err, &refused) || refused.Reason != tc.want {
			t.Errorf("ForceStopped(%d, %d) = %v; want a %s refusal", tc.stoppedAt, tc.version, err, tc.want)
		}
	}
	if st, _ := mg.State(); st != (State{Version: 3, Dirty: true, Applied: true}) {
		t.Errorf("state after the refusals = %+v; want still dirty at 3", st)
	}
	if got, want := appliedVersions(t, dsn), map[uint]string{1: "accounts", 2: "plans"}; !maps.Equal(got, want) {
		t.Errorf("record after the refusals = %v; want %v", got, want)
	}

	// Repaired and migrated on: a repair that saw it stopped is now stale.
	if err := mg.ForceStopped(3, 2); err != nil {
		t.Fatal(err)
	}
	mustUp(t, release(merged(olderFiles, fixedThird)), dsn)
	err := mg.ForceStopped(3, 2)
	var refused *ForceRefusedError
	if !errors.As(err, &refused) || refused.Reason != ForceNotDirty || refused.State != (State{Version: 3, Applied: true}) {
		t.Fatalf("stale ForceStopped(3, 2) = %v; want a not-dirty refusal reading clean at 3", err)
	}
	if st := stateWith(t, files, dsn); st != (State{Version: 3, Applied: true}) {
		t.Errorf("state after the stale repair = %+v; want clean at 3", st)
	}
}

// Two repairs of the same stopped migration, the second waiting on the run
// lock while the first holds it between its check and its writes: the second
// reads the state again once it has the lock, finds nothing stopped, and
// writes nothing.
func TestForceStoppedSecondRepairReadsTheStateUnderTheLock(t *testing.T) {
	dsn, _ := failedAtThird(t)
	files := merged(olderFiles, brokenThird)
	admin := openRecordDB(t, dsn)
	first, second := openFiles(t, files, dsn), openFiles(t, files, dsn)
	secondPID := backendPID(t, second)

	checked, proceed := make(chan struct{}), make(chan struct{})
	first.afterStoppedCheck = func() { close(checked); <-proceed }
	firstErr := make(chan error, 1)
	go func() { firstErr <- first.ForceStopped(3, 2) }()
	<-checked

	secondErr := make(chan error, 1)
	go func() { secondErr <- second.ForceStopped(3, 2) }()
	waitUntil(t, "the second repair waits on the run lock", func() bool { return pollsTheRunLock(t, admin, secondPID) })

	close(proceed)
	if err := <-firstErr; err != nil {
		t.Fatalf("first ForceStopped(3, 2): %v", err)
	}
	var refused *ForceRefusedError
	if err := <-secondErr; !errors.As(err, &refused) || refused.Reason != ForceNotDirty {
		t.Fatalf("second ForceStopped(3, 2) = %v; want a not-dirty refusal", err)
	}
	if st := stateWith(t, files, dsn); st != (State{Version: 2, Applied: true}) {
		t.Errorf("state = %+v; want clean at 2, the first repair's", st)
	}
}

// THE LOST SESSION. A repair checks the state and, before it writes, its
// session dies: the run lock goes with it. A second run then takes the lock,
// repairs the same migration and migrates on to 3. The first repair must fail
// when it goes on, not rewind the schema to 2 under the migration that just
// ran — which it would if its writes went over any session but the one its
// check held the lock on.
func TestForceStoppedLosingItsSessionFailsInsteadOfRewinding(t *testing.T) {
	dsn, _ := failedAtThird(t)
	files := merged(olderFiles, brokenThird)
	admin := openRecordDB(t, dsn)
	stale := openFiles(t, files, dsn)
	stalePID := backendPID(t, stale)

	checked, proceed := make(chan struct{}), make(chan struct{})
	stale.afterStoppedCheck = func() { close(checked); <-proceed }
	staleErr := make(chan error, 1)
	go func() { staleErr <- stale.ForceStopped(3, 2) }()
	<-checked

	if _, err := admin.Exec("SELECT pg_terminate_backend($1)", stalePID); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "the terminated session is gone", func() bool {
		var n int
		if err := admin.QueryRow("SELECT count(*) FROM pg_stat_activity WHERE pid = $1", stalePID).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n == 0
	})

	// The second run completes while the first is still between its check
	// and its writes.
	fixed := merged(olderFiles, fixedThird)
	if err := openFiles(t, fixed, dsn).ForceStopped(3, 2); err != nil {
		t.Fatalf("second run's ForceStopped(3, 2): %v", err)
	}
	if res := mustUp(t, release(fixed), dsn); res.After != (State{Version: 3, Applied: true}) {
		t.Fatalf("second run's up = %+v; want 3 applied", res)
	}

	close(proceed)
	err := <-staleErr
	if err == nil {
		t.Fatal("the repair whose session died went on and succeeded")
	}
	var refused *ForceRefusedError
	if errors.As(err, &refused) {
		t.Fatalf("the repair whose session died = %v; want a failed write, not a refusal it could only make on a live session", err)
	}
	if st := stateWith(t, fixed, dsn); st != (State{Version: 3, Applied: true}) {
		t.Fatalf("state after the dead repair went on = %+v; want clean at 3, untouched", st)
	}
	if got, want := appliedVersions(t, dsn), map[uint]string{1: "accounts", 2: "plans", 3: "ledger"}; !maps.Equal(got, want) {
		t.Errorf("record = %v; want %v", got, want)
	}
	if res := mustUp(t, release(fixed), dsn); res.Changed {
		t.Errorf("up after it all = %+v; want nothing to apply", res)
	}
}
