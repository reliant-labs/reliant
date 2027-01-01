package sqlrows

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strconv"
	"sync/atomic"
	"testing"
)

// fakeDriver serves every query the same rows: ints 1..n, then end (or the
// error the iteration ends on). closed counts the result sets closed.
type fakeDriver struct {
	n      int
	endErr error
	closed atomic.Int32
}

func (d *fakeDriver) Open(string) (driver.Conn, error) { return fakeConn{d}, nil }

type fakeConn struct{ d *fakeDriver }

func (fakeConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not supported") }
func (fakeConn) Close() error                        { return nil }
func (fakeConn) Begin() (driver.Tx, error)           { return nil, errors.New("not supported") }

func (c fakeConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return &fakeRows{d: c.d}, nil
}

type fakeRows struct {
	d    *fakeDriver
	next int
}

func (*fakeRows) Columns() []string { return []string{"n"} }

func (r *fakeRows) Close() error {
	r.d.closed.Add(1)
	return nil
}

func (r *fakeRows) Next(dest []driver.Value) error {
	if r.next == r.d.n {
		if r.d.endErr != nil {
			return r.d.endErr
		}
		return io.EOF
	}
	r.next++
	dest[0] = int64(r.next)
	return nil
}

var driverSeq atomic.Int32

func open(t *testing.T, d *fakeDriver) *sql.DB {
	t.Helper()
	name := "sqlrows-fake-" + strconv.Itoa(int(driverSeq.Add(1)))
	sql.Register(name, d)
	db, err := sql.Open(name, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func collect(ctx context.Context, db *sql.DB) ([]int, error) {
	var got []int
	err := Each(ctx, db, "SELECT n", nil, func(rows *sql.Rows) error {
		var n int
		if err := rows.Scan(&n); err != nil {
			return err
		}
		got = append(got, n)
		return nil
	})
	return got, err
}

func TestEachReadsEveryRow(t *testing.T) {
	d := &fakeDriver{n: 3}
	got, err := collect(t.Context(), open(t, d))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0] != 1 || got[2] != 3 {
		t.Fatalf("rows = %v, want [1 2 3]", got)
	}
	if d.closed.Load() != 1 {
		t.Fatalf("result sets closed = %d, want 1", d.closed.Load())
	}
}

// An iteration that ends on an error is not the end of the result: Each
// reports it instead of handing back the rows read so far as if whole.
func TestEachReportsTheErrorTheIterationEndedOn(t *testing.T) {
	dropped := errors.New("connection dropped")
	d := &fakeDriver{n: 2, endErr: dropped}
	got, err := collect(t.Context(), open(t, d))
	if !errors.Is(err, dropped) {
		t.Fatalf("err = %v, want %v (rows read: %v)", err, dropped, got)
	}
	if d.closed.Load() != 1 {
		t.Fatalf("result sets closed = %d, want 1", d.closed.Load())
	}
}

// A scan error stops the iteration and still closes the rows.
func TestEachStopsAtTheFirstScanErrorAndCloses(t *testing.T) {
	d := &fakeDriver{n: 3}
	stop := errors.New("stop")
	calls := 0
	err := Each(t.Context(), open(t, d), "SELECT n", nil, func(*sql.Rows) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("err = %v after %d calls, want %v after 1", err, calls, stop)
	}
	if d.closed.Load() != 1 {
		t.Fatalf("result sets closed = %d, want 1", d.closed.Load())
	}
}
