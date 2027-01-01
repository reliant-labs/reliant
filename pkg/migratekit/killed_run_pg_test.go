package migratekit

import (
	"database/sql"
	"maps"
	"testing"
	"time"
)

// A RUN WHOSE PROCESS DIES. The tests end the migrator's session from outside
// while its migration waits for a lock: the run gets no chance to write
// anything more, which is what a killed pod leaves in the database.

// waitForBlocked returns the backend whose statement, containing fragment,
// waits for a lock in dsn's database.
func waitForBlocked(t *testing.T, db *sql.DB, fragment string) (pid int) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		err := db.QueryRow(`SELECT pid FROM pg_stat_activity
			WHERE datname = current_database() AND pid <> pg_backend_pid() AND state = 'active'
			  AND wait_event_type = 'Lock' AND position($1 IN query) > 0 LIMIT 1`, fragment).Scan(&pid)
		if err == nil {
			return pid
		}
		if time.Now().After(deadline) {
			t.Fatalf("no session waits for a lock in a statement containing %q: %v", fragment, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// killRun starts a run of files, ends its session once the statement
// containing fragment waits for a lock, and returns after the run did.
func killRun(t *testing.T, files map[string]string, dsn, fragment string) {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := upWith(release(files), dsn, RunOptions{Limits: Limits{LockTimeout: Off}})
		done <- err
	}()
	db := openRecordDB(t, dsn)
	pid := waitForBlocked(t, db, fragment)
	if _, err := db.Exec("SELECT pg_terminate_backend($1)", pid); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a run whose session was ended reported success")
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the run did not end with its session")
	}
}

// TestAKilledRunLeavesTheVersionsItFinishedRecorded: a run finishes 2, and its
// process dies in 3, a file that commits part of itself. The recovery every
// dirty refusal names is to force the version before and run again. It was
// refused: 2 had no row, so it was reported as a migration the schema had passed
// without running.
func TestAKilledRunLeavesTheVersionsItFinishedRecorded(t *testing.T) {
	dsn := baseSchema(t)
	files := merged(lockBase, map[string]string{
		"2_audit.up.sql": "CREATE TABLE audit (id INT PRIMARY KEY);",
		"3_note.up.sql":  "BEGIN;\n" + addColumn + "\nCOMMIT;",
	})
	releaseReader := holdReader(t, dsn)
	killRun(t, files, dsn, "ADD COLUMN note")
	releaseReader()

	if st := stateAt(t, dsn); !st.Dirty || st.Version != 3 {
		t.Fatalf("schema after the killed run = %+v; want dirty at 3", st)
	}
	if got, want := appliedVersions(t, dsn), (map[uint]string{1: "items", 2: "audit"}); !maps.Equal(got, want) {
		t.Errorf("record after a run killed in 3 = %v; want %v", got, want)
	}
	force(t, files, dsn, 2)
	if res := mustUp(t, release(files), dsn); !res.Changed || res.After != (State{Version: 3, Applied: true}) {
		t.Errorf("up after the recovery = %+v; want 3 applied", res)
	}
}

// TestEachVersionIsRecordedAsTheRunRecordedIt: recording a version as it
// finishes leaves the record a run always left: one row per version, under
// this binary's descriptor, in the run's own schema, and nothing about the
// versions recorded before.
func TestEachVersionIsRecordedAsTheRunRecordedIt(t *testing.T) {
	const appliedSchemas = `SELECT string_agg(schemaname, ',' ORDER BY schemaname) FROM pg_tables WHERE tablename = '` + appliedTable + `'`
	for name, tc := range map[string]struct {
		before map[string]string
		files  map[string]string
		want   map[uint]string
	}{
		"fresh database": {
			files: olderFiles,
			want:  map[uint]string{1: "accounts", 2: "plans"},
		},
		"a gap in the numbers, and a quote in a name": {
			before: olderFiles,
			files:  map[string]string{"7_o'brien.up.sql": "CREATE TABLE o (id INT);", "30_last.up.sql": "CREATE TABLE l (id INT);"},
			want:   map[uint]string{1: "accounts", 2: "plans", 7: "o'brien", 30: "last"},
		},
		"a file that leaves its transaction open": {
			before: olderFiles,
			files:  map[string]string{"3_open.up.sql": "BEGIN; CREATE TABLE o (id INT);", "4_next.up.sql": "CREATE TABLE n (id INT);"},
			want:   map[uint]string{1: "accounts", 2: "plans", 3: "open", 4: "next"},
		},
		"a file that leaves another search_path, put back by the next": {
			before: olderFiles,
			files: map[string]string{
				"3_there.up.sql": "CREATE SCHEMA there; SET search_path TO there; CREATE TABLE t (id INT);",
				"4_back.up.sql":  "SET search_path TO public; CREATE TABLE b (id INT);",
			},
			want: map[uint]string{1: "accounts", 2: "plans", 3: "there", 4: "back"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dsn := requirePG(t)
			if tc.before != nil {
				mustUp(t, release(tc.before), dsn)
			}
			files := merged(tc.before, tc.files)
			mustUp(t, release(files), dsn)
			if got := appliedVersions(t, dsn); !maps.Equal(got, tc.want) {
				t.Errorf("record = %v; want %v", got, tc.want)
			}
			var schemas string
			if err := openRecordDB(t, dsn).QueryRow(appliedSchemas).Scan(&schemas); err != nil || schemas != "public" {
				t.Errorf("the record is in schema(s) %q (err %v); want only public", schemas, err)
			}
			if res := mustUp(t, release(files), dsn); res.Changed {
				t.Errorf("a second run applied something: %+v", res)
			}
		})
	}
}

// TestTheStateAKilledRunLeavesIsFinishedByTheNext: the states a run leaves
// when it dies late, written by hand, so that the test also says what a
// binary with an older migrator makes of them after a rollback.
func TestTheStateAKilledRunLeavesIsFinishedByTheNext(t *testing.T) {
	const build = "-- forge:backward-compatible\nCREATE INDEX CONCURRENTLY IF NOT EXISTS items_v ON items (v);"
	for name, tc := range map[string]struct {
		second string // migration 2
		left   []string
		force  bool
	}{
		"recorded, and still marked dirty": {
			second: "CREATE TABLE IF NOT EXISTS audit (id INT PRIMARY KEY);",
			left: []string{
				"CREATE TABLE audit (id INT PRIMARY KEY)",
				"INSERT INTO schema_migrations_applied (version, name) VALUES (2, 'second')",
				"UPDATE schema_migrations SET version = 2, dirty = true",
			},
			force: true,
		},
		"an index built and recorded, the version not set": {
			second: build,
			left: []string{
				"CREATE INDEX items_v ON items (v)",
				"INSERT INTO schema_migrations_applied (version, name) VALUES (2, 'second')",
			},
		},
		"an INVALID index": {
			second: build,
			left: []string{
				"CREATE INDEX items_v ON items (v)",
				"UPDATE pg_index SET indisvalid = false WHERE indexrelid = 'items_v'::regclass",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			dsn := baseSchema(t)
			db := openRecordDB(t, dsn)
			for _, q := range tc.left {
				if _, err := db.Exec(q); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
			}
			files := merged(lockBase, map[string]string{"2_second.up.sql": tc.second})
			if tc.force {
				force(t, files, dsn, 1)
			}
			if res := mustUp(t, release(files), dsn); !res.Changed || res.After != (State{Version: 2, Applied: true}) {
				t.Errorf("up = %+v; want 2 applied", res)
			}
			if got, want := appliedVersions(t, dsn), (map[uint]string{1: "items", 2: "second"}); !maps.Equal(got, want) {
				t.Errorf("record = %v; want %v", got, want)
			}
			if tc.second == build {
				if exists, valid := indexState(t, db); !exists || !valid {
					t.Errorf("items_v exists=%v valid=%v, want a valid index", exists, valid)
				}
			}
		})
	}
}
