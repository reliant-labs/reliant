package migratekit

import (
	"bytes"
	"context"
	"encoding/binary"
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

// queryCutProxy forwards connections to a postgres and ends one of them at the nth
// message that is exactly query.
type queryCutProxy struct {
	t      *testing.T
	server string
	query  []byte
	// answered lets postgres run the query and withholds its answer; without
	// it the query never arrives.
	answered bool
	// stay is whether connections after the cut are let through.
	stay bool

	mu   sync.Mutex
	left int
}

func startQueryCutProxy(t *testing.T, dsn, query string, nth int, answered, stay bool) (*queryCutProxy, string) {
	t.Helper()
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	p := &queryCutProxy{t: t, server: u.Host, query: append([]byte(query), 0), answered: answered, stay: stay, left: nth}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go p.serve(c)
		}
	}()
	u.Host = l.Addr().String()
	return p, u.String()
}

func (p *queryCutProxy) cut() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.left <= 0
}

func (p *queryCutProxy) serve(client net.Conn) {
	defer func() { _ = client.Close() }()
	if p.cut() && !p.stay {
		return
	}
	server, err := net.Dial("tcp", p.server)
	if err != nil {
		p.t.Errorf("proxy: %v", err)
		return
	}
	defer func() { _ = server.Close() }()
	answers := make(chan []byte)
	go func() {
		defer close(answers)
		for {
			b := make([]byte, 64<<10)
			n, err := server.Read(b)
			if err != nil {
				_ = client.Close()
				return
			}
			answers <- b[:n]
		}
	}()
	requests := make(chan []byte)
	go func() {
		defer close(requests)
		// Startup has only a length prefix; subsequent frontend messages have
		// a type byte followed by a length that includes the four length bytes.
		for startup := true; ; startup = false {
			b, err := readProxyMessage(client, startup)
			if err != nil {
				return
			}
			requests <- b
		}
	}()
	defer func() {
		go func() { _, _ = io.Copy(io.Discard, client) }()
		go func() {
			for range requests { //nolint:revive // drained so the reader ends
			}
		}()
		go func() {
			for range answers { //nolint:revive // drained so the reader ends
			}
		}()
	}()
	for {
		select {
		case b, ok := <-answers:
			if !ok {
				return
			}
			if _, err := client.Write(b); err != nil {
				return
			}
		case b, ok := <-requests:
			if !ok {
				return
			}
			// A simple query is 'Q', a length, and the text up to a zero byte.
			if len(b) > 5 && b[0] == 'Q' && bytes.Equal(b[5:], p.query) {
				p.mu.Lock()
				p.left--
				now := p.left == 0
				p.mu.Unlock()
				if now {
					if p.answered {
						_, _ = server.Write(b)
						<-answers
					}
					return
				}
			}
			if _, err := server.Write(b); err != nil {
				return
			}
		}
	}
}

// readProxyMessage uses ReadFull so neither fragmented nor coalesced TCP reads
// change which query is inspected. These test connections use sslmode=disable.
func readProxyMessage(r io.Reader, startup bool) ([]byte, error) {
	header := 5
	if startup {
		header = 4
	}
	b := make([]byte, header)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint32(b[header-4:]))
	if n < 4 || n > 64<<20 {
		return nil, errors.New("invalid frontend message length")
	}
	b = append(b, make([]byte, n-4)...)
	_, err := io.ReadFull(r, b[header:])
	return b, err
}

func TestQueryCutProxyFramesQueries(t *testing.T) {
	for _, fragmented := range []bool{true, false} {
		name := "coalesced"
		if fragmented {
			name = "fragmented"
		}
		t.Run(name, func(t *testing.T) {
			backend, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = backend.Close() }()
			// A minimal startup packet, then two queries. Only BEGIN may reach
			// the backend: COMMIT must be decoded and cut in either layout.
			startup := []byte{0, 0, 0, 8, 0, 3, 0, 0}
			query := func(s string) []byte {
				b := append([]byte{'Q', 0, 0, 0, 0}, []byte(s)...)
				b = append(b, 0)
				binary.BigEndian.PutUint32(b[1:5], uint32(len(b)-1))
				return b
			}
			want := append(startup, query("BEGIN")...)
			wire := append(append([]byte(nil), want...), query("COMMIT")...)
			got := make(chan []byte, 1)
			go func() {
				c, err := backend.Accept()
				if err != nil {
					got <- nil
					return
				}
				defer func() { _ = c.Close() }()
				b, _ := io.ReadAll(c)
				got <- b
			}()
			client, proxyClient := net.Pipe()
			defer func() { _ = client.Close() }()
			if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			p := &queryCutProxy{t: t, server: backend.Addr().String(), query: []byte("COMMIT\x00"), left: 1}
			go p.serve(proxyClient)
			if fragmented {
				// net.Pipe makes each byte a separate read, deterministically
				// splitting both length fields and query bodies across writes.
				for _, b := range wire {
					if _, err := client.Write([]byte{b}); err != nil {
						t.Fatal(err)
					}
				}
			} else if _, err := client.Write(wire); err != nil {
				t.Fatal(err)
			}
			var b [1]byte
			if _, err := client.Read(b[:]); !errors.Is(err, io.EOF) {
				t.Fatalf("cut read = %v, want EOF", err)
			}
			if !p.cut() {
				t.Fatal("COMMIT was not cut")
			}
			select {
			case b := <-got:
				if !bytes.Equal(b, want) {
					t.Fatalf("forwarded %q, want %q", b, want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("backend did not disconnect")
			}
		})
	}
}

// TestALostCommitIsReadBack: the connection breaks when COMMIT was sent, once
// before postgres got it and once after postgres committed. The run does not
// guess: it opens a new session, reads the version and goes on, and the file
// after it runs too.
func TestALostCommitIsReadBack(t *testing.T) {
	files := merged(noteFiles, map[string]string{"3_audit.up.sql": "CREATE TABLE audit (id INT PRIMARY KEY);"})
	for name, committed := range map[string]bool{"not committed": false, "committed": true} {
		for _, entry := range []string{"Up", "Apply"} {
			t.Run(name+"/"+entry, func(t *testing.T) {
				dsn := baseSchema(t)
				proxy, through := startQueryCutProxy(t, dsn, "COMMIT", 1, committed, true)
				var logs bytes.Buffer
				run := RunOptions{Logger: logTo(&logs)}
				var res Result
				var err error
				if entry == "Up" {
					res, err = upWith(release(files), through, run)
				} else {
					res, err = ApplyWith(context.Background(), openRecordDB(t, through), release(files), "migrations", run)
				}
				if err != nil {
					t.Fatalf("%s: %v\n%s", entry, err, logs.String())
				}
				if !proxy.cut() {
					t.Fatal("no COMMIT was cut")
				}
				if want := (State{Version: 3, Applied: true}); !res.Changed || res.Before != (State{Version: 1, Applied: true}) || res.After != want {
					t.Errorf("result = %+v, want 1 to 3", res)
				}
				if n := strings.Count(logs.String(), "the connection was lost while a migration was committed"); n != 1 {
					t.Errorf("the lost COMMIT is logged %d times, want once:\n%s", n, logs.String())
				}
				assertRunOnce(t, dsn, State{Version: 3, Applied: true}, map[uint]string{1: "items", 2: "note", 3: "audit"})
			})
		}
	}
}

// TestALostCommitWithoutANewConnection: the run ends saying that it does not
// know, the schema is clean, and the next run goes on from what it says.
func TestALostCommitWithoutANewConnection(t *testing.T) {
	was := reconnectWait
	reconnectWait = time.Second
	t.Cleanup(func() { reconnectWait = was })
	for name, committed := range map[string]bool{"not committed": false, "committed": true} {
		t.Run(name, func(t *testing.T) {
			dsn := baseSchema(t)
			_, through := startQueryCutProxy(t, dsn, "COMMIT", 1, committed, false)
			_, err := upWith(release(noteFiles), through, RunOptions{})
			var unknown *CommitUnknownError
			if !errors.As(err, &unknown) || unknown.Version != 2 || unknown.Name != "2_note.up.sql" {
				t.Fatalf("Up = %v, want a *CommitUnknownError for 2", err)
			}
			res, err := upWith(release(noteFiles), dsn, RunOptions{})
			if err != nil || res.Changed == committed {
				t.Errorf("the next run = %+v, %v; want it to apply 2 = %v", res, err, !committed)
			}
			assertRunOnce(t, dsn, State{Version: 2, Applied: true}, map[uint]string{1: "items", 2: "note"})
		})
	}
}

// TestARunCutBetweenTwoFiles: the first is applied and recorded, the second
// untouched, and the next run starts with the second.
func TestARunCutBetweenTwoFiles(t *testing.T) {
	dsn := baseSchema(t)
	files := merged(noteFiles, map[string]string{"3_audit.up.sql": "CREATE TABLE audit (id INT PRIMARY KEY);"})
	_, through := startQueryCutProxy(t, dsn, "BEGIN", 2, false, true)
	if _, err := upWith(release(files), through, RunOptions{}); err == nil {
		t.Fatal("a run whose connection was cut reported success")
	}
	assertRunOnce(t, dsn, State{Version: 2, Applied: true}, map[uint]string{1: "items", 2: "note"})
	if res := mustUp(t, release(files), dsn); res.Before.Version != 2 || res.After != (State{Version: 3, Applied: true}) {
		t.Errorf("the next run = %+v, want 2 to 3", res)
	}
}

// TestAFileRefusedInATransactionRunsTheOldWay: SQLSTATE 25001, and only that,
// runs the file once more without a transaction of ours, and says so.
func TestAFileRefusedInATransactionRunsTheOldWay(t *testing.T) {
	const why = "refuses a statement of the migration in a transaction block"
	dsn := baseSchema(t)
	files := merged(lockBase, map[string]string{"2_note.up.sql": "SET TRANSACTION ISOLATION LEVEL SERIALIZABLE;\n" + noteFile})
	var logs bytes.Buffer
	if _, err := upWith(release(files), dsn, RunOptions{Logger: logTo(&logs)}); err != nil {
		t.Fatalf("Up: %v\n%s", err, logs.String())
	}
	if n := strings.Count(logs.String(), why); n != 1 || !strings.Contains(logs.String(), "2_note.up.sql") || !strings.Contains(logs.String(), "25001") {
		t.Errorf("the log names the file and the reason %d times, want once:\n%s", n, logs.String())
	}
	assertRunOnce(t, dsn, State{Version: 2, Applied: true}, map[uint]string{1: "items", 2: "note"})

	// The error of the second way is the file's own, and leaves it dirty.
	files["3_twice.up.sql"] = files["2_note.up.sql"]
	logs.Reset()
	if _, err := upWith(release(files), dsn, RunOptions{Logger: logTo(&logs)}); err == nil || strings.Count(logs.String(), why) != 1 {
		t.Errorf("Up = %v, want the file's error after one fallback:\n%s", err, logs.String())
	}
	if st := stateAt(t, dsn); st != (State{Version: 3, Dirty: true, Applied: true}) {
		t.Errorf("schema is %+v, want dirty at 3", st)
	}
}

// TestAnErrorOfTheFileMarksItDirty: a file that fails by itself is rolled back
// and marked dirty, as before, also when a deferred constraint fails only at
// COMMIT.
func TestAnErrorOfTheFileMarksItDirty(t *testing.T) {
	for name, tc := range map[string]struct{ file, says string }{
		"statement": {"INSERT INTO other VALUES (1);\nALTER TABLE items ADD COLUMN v TEXT;", `column "v" of relation "items" already exists`},
		"deferred constraint": {"CREATE TABLE child (id INT REFERENCES items (id) DEFERRABLE INITIALLY DEFERRED);\n" +
			"INSERT INTO other VALUES (1);\nINSERT INTO child VALUES (-1);", "violates foreign key constraint"},
	} {
		t.Run(name, func(t *testing.T) {
			dsn := baseSchema(t)
			files := merged(lockBase, map[string]string{"2_bad.up.sql": tc.file})
			_, err := upWith(release(files), dsn, RunOptions{})
			if err == nil || !strings.Contains(err.Error(), "migration failed") || !strings.Contains(err.Error(), tc.says) {
				t.Fatalf("Up = %v, want the migration to fail with %q", err, tc.says)
			}
			if st := stateAt(t, dsn); st != (State{Version: 2, Dirty: true, Applied: true}) {
				t.Errorf("schema is %+v, want dirty at 2", st)
			}
			var rows int
			if err := openRecordDB(t, dsn).QueryRow("SELECT count(*) FROM other").Scan(&rows); err != nil || rows != 0 {
				t.Errorf("%d rows of the failed file are left (%v)", rows, err)
			}
			if got := appliedVersions(t, dsn); !maps.Equal(got, map[uint]string{1: "items"}) {
				t.Errorf("record = %v, want only 1", got)
			}
		})
	}
}

// TestReadersDoNotWaitForAMigration: while one runs, everything that reads the
// version without the run lock is answered at once, with the version before it.
func TestReadersDoNotWaitForAMigration(t *testing.T) {
	dsn := baseSchema(t)
	releaseReader := holdReader(t, dsn)
	done := make(chan error, 1)
	go func() {
		_, err := upWith(release(noteFiles), dsn, RunOptions{Limits: Limits{LockTimeout: time.Minute}})
		done <- err
	}()
	db := openRecordDB(t, dsn)
	waitForBlocked(t, db, "ADD COLUMN note")
	if _, err := db.Exec("SET lock_timeout = '2s'"); err != nil {
		t.Fatal(err)
	}
	st, err := readVersion(context.Background(), db)
	if err != nil || st != (State{Version: 1, Applied: true}) {
		t.Errorf("a reader sees %+v, %v; want clean at 1", st, err)
	}
	var pending *SchemaPendingError
	err = AwaitSchema(context.Background(), db, release(noteFiles), "migrations", AwaitOptions{Timeout: 100 * time.Millisecond, Poll: 20 * time.Millisecond})
	if !errors.As(err, &pending) || pending.State != (State{Version: 1, Applied: true}) {
		t.Errorf("a waiting server says %v, want the schema pending at 1", err)
	}
	if err := AwaitSchema(context.Background(), db, release(lockBase), "migrations", AwaitOptions{Timeout: time.Second}); err != nil {
		t.Errorf("the previous release waits: %v", err)
	}
	releaseReader()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	assertRunOnce(t, dsn, State{Version: 2, Applied: true}, map[uint]string{1: "items", 2: "note"})
}

// TestAFileThatChangesItsRole: the version is written before SET LOCAL ROLE
// takes the right to write it away.
func TestAFileThatChangesItsRole(t *testing.T) {
	dsn := baseSchema(t)
	db := openRecordDB(t, dsn)
	role := "app_" + strings.ToLower(strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", ""))
	if _, err := db.Exec("CREATE ROLE " + role + "; CREATE SCHEMA app AUTHORIZATION " + role); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = db.Exec("DROP SCHEMA app CASCADE; DROP ROLE " + role) })
	files := merged(lockBase, map[string]string{
		"2_app.up.sql":  "SET LOCAL ROLE " + role + ";\nCREATE TABLE app.t (id INT);",
		"3_next.up.sql": "CREATE TABLE next (id INT);",
	})
	if res := mustUp(t, release(files), dsn); res.After != (State{Version: 3, Applied: true}) {
		t.Errorf("up = %+v, want 3", res)
	}
	if got := appliedVersions(t, dsn); !maps.Equal(got, map[uint]string{1: "items", 2: "app", 3: "next"}) {
		t.Errorf("record = %v", got)
	}
}

// TestClientCheckIsOptionalAndLeavesNothing: a server that refuses the setting
// runs the migration without it, one that has a value keeps it, and the
// session has its own again after the run.
func TestClientCheckIsOptionalAndLeavesNothing(t *testing.T) {
	const show = "SELECT current_setting('client_connection_check_interval')"
	dsn := baseSchema(t)
	ctx := context.Background()
	conn, err := openRecordDB(t, dsn).Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	g := newLockGuard(conn, nil, nil, RunOptions{}, true)
	inTx := func(query string) (refused error, value string) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
			t.Fatal(err)
		}
		defer func() { _, _ = conn.ExecContext(ctx, "ROLLBACK") }()
		refused, err := g.optional(ctx, query)
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.QueryRowContext(ctx, show).Scan(&value); err != nil {
			t.Fatalf("the transaction is not usable after %s: %v", query, err)
		}
		return refused, value
	}
	if refused, v := inTx(clientCheck); refused != nil || v != "1s" {
		t.Errorf("the check is %q (%v), want 1s", v, refused)
	}
	if refused, v := inTx(strings.Replace(clientCheck, "'1s'", "'never'", 1)); refused == nil || v != "0" {
		t.Errorf("a refused check gives %q (%v), want the refusal and 0", v, refused)
	}
	if _, err := conn.ExecContext(ctx, "SET client_connection_check_interval = '7s'"); err != nil {
		t.Fatal(err)
	}
	if _, v := inTx(clientCheck); v != "7s" {
		t.Errorf("a value the session has became %q", v)
	}

	db := onePool(t, dsn)
	if _, err := Apply(ctx, db, release(noteFiles), "migrations"); err != nil {
		t.Fatal(err)
	}
	var after string
	if err := db.QueryRow(show).Scan(&after); err != nil || after != "0" {
		t.Errorf("the session has %q after the run (%v), want 0", after, err)
	}
}
