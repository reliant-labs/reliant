package migratekit

import (
	"bufio"
	"flag"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// noteFile inserts a row and then waits behind a reader of items. A second run
// of it would fail on both statements, so a schema with the column, one row and
// the version has run it exactly once.
const noteFile = "INSERT INTO other VALUES (1);\n" + addColumn

var noteFiles = merged(lockBase, map[string]string{"2_note.up.sql": noteFile})

// assertRunOnce checks that a schema holds everything of files, with noteFile's
// changes made and every version recorded once.
func assertRunOnce(t *testing.T, dsn string, want State, record map[uint]string) {
	t.Helper()
	if st := stateAt(t, dsn); st != want {
		t.Errorf("schema is %+v, want %+v", st, want)
	}
	if got := appliedVersions(t, dsn); !maps.Equal(got, record) {
		t.Errorf("record = %v, want %v", got, record)
	}
	db := openRecordDB(t, dsn)
	var rows, versions int
	if err := db.QueryRow("SELECT (SELECT count(*) FROM other), (SELECT count(*) FROM schema_migrations)").Scan(&rows, &versions); err != nil {
		t.Fatal(err)
	}
	applied := hasColumn(t, dsn, "note")
	if wantApplied := want.Version >= 2; applied != wantApplied || (rows == 1) != wantApplied || versions != 1 {
		t.Errorf("column = %v, %d rows, %d versions; want the migration applied = %v, and one version", applied, rows, versions, wantApplied)
	}
}

// TestKilledMigrator is not a test: it is the process killMigrator starts and
// kills, with dsn and in as its arguments. Run as a test, it does nothing.
func TestKilledMigrator(t *testing.T) {
	if flag.NArg() != 2 {
		return
	}
	limits := Limits{LockTimeout: 60 * time.Second}
	if flag.Arg(1) == "pause" {
		limits = Limits{LockTimeout: 200 * time.Millisecond, RetryBackoff: 60 * time.Second}
	}
	_, err := upWith(release(noteFiles), flag.Arg(0), RunOptions{Logger: slog.New(slog.NewTextHandler(os.Stderr, nil)), Limits: limits})
	t.Fatalf("not killed: %v", err)
}

// killMigrator runs noteFiles against dsn in a process of its own, behind an
// open reader of items, and kills the process in the lock wait or in the pause
// before the next attempt.
func killMigrator(t *testing.T, dsn, in string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestKilledMigrator$", dsn, in)
	logs, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	if in == "lock wait" {
		pid := waitForBlocked(t, openRecordDB(t, dsn), "ADD COLUMN note")
		t.Logf("killing the migrator while its session %d waits for the lock", pid)
		return
	}
	retrying := make(chan bool, 1)
	go func() {
		s := bufio.NewScanner(logs)
		for s.Scan() {
			if strings.Contains(s.Text(), "retrying") {
				retrying <- true
				return
			}
		}
		retrying <- false
	}()
	select {
	case ok := <-retrying:
		if !ok {
			t.Fatal("the migrator ended before its first retry")
		}
	case <-time.After(time.Minute):
		t.Fatal("the migrator logged no retry")
	}
}

// TestAKilledMigratorNeedsNoRepair: a migrate job is killed while its migration
// waits for a lock, or in the pause before the next attempt, and the blocker
// ends right after. The schema used to stay dirty, and in the first case
// postgres applied the migration after the process was gone, so the next run
// was refused and stepping back made it fail. Now the next run works, and the
// migration is applied and recorded exactly once.
func TestAKilledMigratorNeedsNoRepair(t *testing.T) {
	for _, in := range []string{"lock wait", "pause"} {
		t.Run(in, func(t *testing.T) {
			dsn := baseSchema(t)
			releaseReader := holdReader(t, dsn)
			killMigrator(t, dsn, in)
			releaseReader()
			res, err := upWith(release(noteFiles), dsn, RunOptions{})
			if err != nil {
				t.Fatalf("the next run: %v", err)
			}
			if !res.Changed || res.Before != (State{Version: 1, Applied: true}) {
				t.Errorf("the next run = %+v, want it to go from 1 to 2", res)
			}
			assertRunOnce(t, dsn, State{Version: 2, Applied: true}, map[uint]string{1: "items", 2: "note"})
		})
	}
}
