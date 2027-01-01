package tdd_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/seedplan"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/tdd"
)

// verdictTB records what WriteTwice decides instead of failing the real test.
type verdictTB struct {
	testing.TB
	failed, skipped bool
	log             strings.Builder
}

func (v *verdictTB) Helper() {}
func (v *verdictTB) Errorf(format string, args ...any) {
	v.failed = true
	fmt.Fprintf(&v.log, format+"\n", args...)
}
func (v *verdictTB) Fatalf(format string, args ...any) {
	v.Errorf(format, args...)
	runtime.Goexit()
}
func (v *verdictTB) Skipf(format string, args ...any) {
	v.skipped = true
	fmt.Fprintf(&v.log, format+"\n", args...)
	runtime.Goexit()
}

func TestWriteTwice(t *testing.T) {
	if testing.Short() {
		t.Skip("boots real postgres; runs in task test")
	}
	const schema = `
CREATE TABLE orders (id TEXT PRIMARY KEY, status TEXT NOT NULL, note TEXT, seen_at TIMESTAMPTZ, updated_at TIMESTAMPTZ);
CREATE TABLE events (kind TEXT NOT NULL);
CREATE SCHEMA audit;
CREATE TABLE audit.calls (id BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY, at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp());
INSERT INTO orders VALUES ('o1', 'open', NULL, NULL, NULL);`

	const closeOrder = `UPDATE orders SET status = 'closed', updated_at = clock_timestamp() WHERE id = 'o1'`
	stmts := func(list ...string) func(*sql.DB, int) error {
		return func(db *sql.DB, _ int) error {
			for _, s := range list {
				if _, err := db.ExecContext(context.Background(), s); err != nil {
					return err
				}
			}
			return nil
		}
	}
	// thenErr closes the order on the first call and answers err on the second.
	thenErr := func(err error) func(*sql.DB, int) error {
		return func(db *sql.DB, n int) error {
			if n > 1 {
				return err
			}
			return stmts(closeOrder)(db, n)
		}
	}

	for _, tc := range []struct {
		name string
		call func(db *sql.DB, n int) error
		opts []tdd.WriteTwiceOption
		skip bool
		want []string // in the failure; none: it passes
		not  []string // never in the output
	}{
		{name: "safe update, updated_at ignored", call: stmts(closeOrder)},
		{name: "second delete answers NotFound", call: thenErr(svcerr.NotFound("order"))},
		{name: "scaffold stub skips", call: func(*sql.DB, int) error { return svcerr.ScaffoldStub("CloseOrder") }, skip: true},
		{name: "a row per call in a table without a key", call: stmts(`INSERT INTO events VALUES ('closed')`),
			want: []string{"changed the database", "events: 1 row(s) differ", `added    kind="closed"`}},
		{name: "a changed column names old and new", call: stmts(`UPDATE orders SET note = COALESCE(note, '') || 'x'`),
			want: []string{"orders: 1 row(s) differ", `changed  id="o1"`, `note: "x" -> "xx"`}},
		{name: "a removed row", call: func(db *sql.DB, n int) error {
			return stmts([]string{closeOrder, `DELETE FROM orders`}[n-1])(db, n)
		}, want: []string{"removed", `id="o1"`}},
		{name: "server fault on the second call", call: thenErr(errors.New("pq: boom")),
			want: []string{"server fault, internal", "boom"}, not: []string{"changed the database"}},
		{name: "first call fails", call: func(*sql.DB, int) error { return svcerr.InvalidArgument("id is required") },
			want: []string{"first call must succeed", "invalid_argument", "id is required"}},
		{name: "first call writes nothing", call: stmts(`UPDATE orders SET status = 'x' WHERE id = 'nope'`),
			want: []string{"changed no row"}},
		{name: "first call writes only what is ignored", call: stmts(`INSERT INTO audit.calls DEFAULT VALUES`),
			opts: []tdd.WriteTwiceOption{tdd.IgnoreTables("audit.calls")}, want: []string{"changed no row"}},
		{name: "ignored column and table", call: stmts(closeOrder, `UPDATE orders SET seen_at = clock_timestamp()`, `INSERT INTO audit.calls DEFAULT VALUES`),
			opts: []tdd.WriteTwiceOption{tdd.IgnoreColumns("orders.seen_at"), tdd.IgnoreTables("audit.calls")}},
		{name: "ignoring a name that does not exist", call: stmts(closeOrder),
			opts: []tdd.WriteTwiceOption{tdd.IgnoreColumns("orders.sen_at"), tdd.IgnoreTables("calls")},
			want: []string{`"orders.sen_at"`, `"calls"`}},
		{name: "output is capped", call: stmts(`INSERT INTO events SELECT repeat('long', 1000) FROM generate_series(1, 20)`),
			want: []string{"events: 20 row(s) differ", "... and 15 more"}, not: []string{strings.Repeat("long", 200)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := tdd.SetupMockDB(t)
			if _, err := db.Exec(schema); err != nil {
				t.Fatal(err)
			}
			v, calls, done := &verdictTB{TB: t}, 0, make(chan struct{})
			go func() {
				defer close(done)
				tdd.WriteTwice(v, seedplan.StdDB(db), func() error { calls++; return tc.call(db, calls) }, tc.opts...)
			}()
			<-done
			out := v.log.String()
			if v.skipped != tc.skip || v.failed != (len(tc.want) > 0) {
				t.Fatalf("failed = %v, skipped = %v:\n%s", v.failed, v.skipped, out)
			}
			for _, want := range tc.want {
				if !strings.Contains(out, want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			}
			for _, not := range tc.not {
				if strings.Contains(out, not) {
					t.Errorf("output contains %q:\n%s", not, out)
				}
			}
		})
	}
}
