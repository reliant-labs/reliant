package migratekit

import (
	"context"
	"database/sql/driver"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/golang-migrate/migrate/v4/database"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestPlanFileFindsTheIndexFilesThatCanBeRunAgain(t *testing.T) {
	long := strings.Repeat("x", 64)
	for name, c := range map[string]struct {
		sql  string
		want string // "" for a file that runs as any other
	}{
		"drop":                       {"DROP INDEX CONCURRENTLY IF EXISTS ix;", "drop .ix"},
		"drop, with a schema":        {`DROP INDEX CONCURRENTLY IF EXISTS "S a".ix`, "drop S a.ix"},
		"drop, after a comment":      {"-- why\ndrop index concurrently if exists IX;", "drop .ix"},
		"build":                      {"CREATE INDEX CONCURRENTLY IF NOT EXISTS ix ON t (a);", `create ix "t"`},
		"unique build, with schema":  {"CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS ix ON s.t USING btree (a) WHERE a > 0;", `create ix "s"."t"`},
		"drop without if exists":     {"DROP INDEX CONCURRENTLY ix;", ""},
		"build without if not":       {"CREATE INDEX CONCURRENTLY ix ON t (a);", ""},
		"drop of two":                {"DROP INDEX CONCURRENTLY IF EXISTS ix, iy;", ""},
		"drop cascade":               {"DROP INDEX CONCURRENTLY IF EXISTS ix CASCADE;", ""},
		"plain drop":                 {"DROP INDEX IF EXISTS ix;", ""},
		"plain build":                {"CREATE INDEX IF NOT EXISTS ix ON t (a);", ""},
		"two statements":             {"DROP INDEX CONCURRENTLY IF EXISTS ix; SELECT 1;", ""},
		"a name postgres shortens":   {"DROP INDEX CONCURRENTLY IF EXISTS " + long + ";", ""},
		"a name postgres folds":      {"DROP INDEX CONCURRENTLY IF EXISTS É;", ""},
		"a quoted name beyond ascii": {`DROP INDEX CONCURRENTLY IF EXISTS "é";`, "drop .é"},
		"a table name with escapes":  {`CREATE INDEX CONCURRENTLY IF NOT EXISTS ix ON U&"\0061" (a);`, ""},
		"in a comment":               {"-- DROP INDEX CONCURRENTLY IF EXISTS ix;\nSELECT 1;", ""},
		"empty":                      {"", ""},
	} {
		got := ""
		if f := planFile([]byte(c.sql)).index; f != nil && f.create != nil {
			got = "create " + f.create.index + " " + f.create.table
		} else if f != nil {
			got = "drop " + f.schema + "." + f.name
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestOnlyWhatStoppedAStatementFromOutsideIsAnInterruption(t *testing.T) {
	for code, want := range map[string]bool{
		"55P03": true, "57014": true, "40P01": true, "57P01": true, "57P02": true, "57P03": true, "08P01": true, "08006": true,
		"23505": false, "42P07": false, "42P01": false, "42501": false, "53100": false, "2BP01": false,
	} {
		if got := interrupted(database.Error{OrigErr: &pgconn.PgError{Code: code}}); got != want {
			t.Errorf("interrupted(%s) = %v, want %v", code, got, want)
		}
	}
	for _, err := range []error{driver.ErrBadConn, &database.Error{OrigErr: io.ErrUnexpectedEOF}} {
		if !interrupted(err) {
			t.Errorf("a lost connection (%v) is an interruption", err)
		}
	}
}

func TestLockTimeoutErrorOfADropSaysWhatIsLeft(t *testing.T) {
	err := &LockTimeoutError{Version: 7, Name: "7_x.up.sql", Attempts: 5, Timeout: 5 * time.Second, Drop: true,
		Err: &pgconn.PgError{Code: "55P03"}}
	if msg := err.Error(); !strings.Contains(msg, "Nothing was applied") {
		t.Errorf("a drop that never began applied nothing:\n%s", msg)
	}
	err.Leftover = []string{"public.ix"}
	msg := err.Error()
	if strings.Contains(msg, "Nothing was applied") || strings.Count(msg, "public.ix") != 1 || !strings.Contains(msg, "INVALID") {
		t.Errorf("a drop that began must name the INVALID index once, and not say nothing was applied:\n%s", msg)
	}
}

// idleDriver is a database driver at version 2 whose Run does nothing.
type idleDriver struct {
	database.Driver
	sets int
}

func (*idleDriver) Version() (int, bool, error) { return 2, false, nil }
func (*idleDriver) Run(io.Reader) error         { return nil }
func (d *idleDriver) SetVersion(int, bool) error {
	d.sets++
	return nil
}

// TestAnIndexFileFinishesOnlyWhenTheDatabaseShowsIt: a statement that reports
// success without its result does not count, and leaves the version alone.
func TestAnIndexFileFinishesOnlyWhenTheDatabaseShowsIt(t *testing.T) {
	dsn := requirePG(t)
	mustUp(t, release(merged(lockBase, map[string]string{"2_items_v.up.sql": concurrentlyIndex})), dsn)
	conn, err := openRecordDB(t, dsn).Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	for file, want := range map[string]string{
		"DROP INDEX CONCURRENTLY IF EXISTS items_v;":                        "still exists",
		"CREATE INDEX CONCURRENTLY IF NOT EXISTS items_id_v ON items (id);": "does not exist",
	} {
		drv := &idleDriver{}
		g := newLockGuard(conn, drv, nil, RunOptions{}, true)
		g.indexFiles = map[uint]*indexFile{3: planFile([]byte(file)).index}
		if err := g.SetVersion(3, true); err != nil {
			t.Fatal(err)
		}
		if err := g.Run(strings.NewReader(file)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\nreturned %v, want an error containing %q", file, err, want)
		}
		if drv.sets != 0 {
			t.Errorf("%s\nwrote the version %d time(s), want none", file, drv.sets)
		}
	}
}
