package pgtest

import (
	"database/sql"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
)

// shuttingDownServer listens like a postgres server that has begun shutting
// down: it answers every connection's startup with FATAL 57P03 "the database
// system is shutting down", as the shared server did to reliant's
// `forge generate` on the loaded gate host (control-plane#5222). It returns
// the server's DSN and a count of the connections it refused.
func shuttingDownServer(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	return refusingServer(t, "the database system is shutting down")
}

// refusingServer is shuttingDownServer answering 57P03 with message, as a
// server starting up ("the database system is starting up") or recovering
// does too.
func refusingServer(t *testing.T, message string) (string, *atomic.Int32) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var refused atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				be := pgproto3.NewBackend(c, c)
				if _, err := be.ReceiveStartupMessage(); err != nil {
					return
				}
				refused.Add(1)
				be.Send(&pgproto3.ErrorResponse{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: "57P03",
					Message: message})
				_ = be.Flush()
			}()
		}
	}()
	return "postgres://forge:forge@" + ln.Addr().String() + "/postgres?sslmode=disable", &refused
}

// A scratch database whose server starts shutting down between its CREATE and
// its first ping is made again on the healed binding, instead of failing the
// caller after 15s of pings (control-plane#5222, #5252).
func TestScratchOpen_HealsAServerShuttingDownAtTheFirstPing(t *testing.T) {
	down, refused := shuttingDownServer(t)
	// The replacement is never connected to: its handle is returned unpinged.
	healthy := "postgres://forge:forge@127.0.0.1:1/postgres?sslmode=disable"
	var created []string
	healed := 0
	o := scratchOpener{
		connect: func(dsn string) (*sql.DB, error) {
			if len(created) == 1 {
				return connectScratch(dsn) // the real ping, answered with 57P03
			}
			return open(dsn)
		},
		heal: func(time.Time) error { healed++; return nil },
	}
	s, name, db, err := o.open(func(name string) (*server, error) {
		created = append(created, name)
		return &server{baseURL: []string{down, healthy}[len(created)-1]}, nil
	})
	if err != nil {
		t.Fatalf("open after the server shut down at the first ping: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if healed != 1 || len(created) != 2 {
		t.Fatalf("healed %d times and created %d databases, want one heal and a second database", healed, len(created))
	}
	if created[0] == created[1] || name != created[1] || s.baseURL != healthy {
		t.Errorf("open returned %q on %s, want the second database %q on the healed server (first: %q)", name, s.baseURL, created[1], created[0])
	}
	if n := refused.Load(); n != 1 {
		t.Errorf("the shutting-down server was connected to %d times, want once: its 57P03 is not pinged again", n)
	}
}

// A server that fails the connect several times is healed after each, and the
// database made again until one connects: one retry was not enough for a
// server still shutting down (control-plane#5542).
func TestScratchOpen_RetriesUntilTheServerConnects(t *testing.T) {
	const failures = 3
	var created []string
	healed := 0
	o := scratchOpener{
		connect: func(dsn string) (*sql.DB, error) {
			if len(created) <= failures {
				return nil, &pgconn.PgError{Severity: "FATAL", Code: "57P03", Message: "the database system is shutting down"}
			}
			return open(dsn) // unpinged: nothing listens
		},
		heal: func(time.Time) error { healed++; return nil },
	}
	_, name, db, err := o.open(func(name string) (*server, error) {
		created = append(created, name)
		return &server{baseURL: "postgres://forge:forge@127.0.0.1:1/postgres?sslmode=disable"}, nil
	})
	if err != nil {
		t.Fatalf("open on a server that failed %d connects: %v", failures, err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if healed != failures || len(created) != failures+1 {
		t.Fatalf("healed %d times and created %d databases, want %d heals and %d databases", healed, len(created), failures, failures+1)
	}
	if name != created[failures] {
		t.Errorf("open returned %q, want the last database made, %q", name, created[failures])
	}
}

// A server that stays shutting down through every heal fails the open before
// its deadline, with the server's own 57P03 and why the attempts stopped.
func TestScratchOpen_GivesUpOnAServerThatStaysShuttingDown(t *testing.T) {
	down, _ := shuttingDownServer(t)
	const patience = 300 * time.Millisecond
	created := 0
	o := scratchOpener{
		connect:  connectScratch,
		heal:     func(time.Time) error { time.Sleep(50 * time.Millisecond); return nil },
		patience: patience,
	}
	start := time.Now()
	_, _, _, err := o.open(func(string) (*server, error) {
		created++
		return &server{baseURL: down}, nil
	})
	took := time.Since(start)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "57P03" {
		t.Fatalf("open on a server that stays shutting down: %v, want its 57P03", err)
	}
	if !strings.Contains(err.Error(), "shutting down") || !strings.Contains(err.Error(), "gave up after") {
		t.Errorf("open: %v, want the cause and why the attempts stopped", err)
	}
	if created < 2 {
		t.Errorf("created %d databases, want more than one attempt", created)
	}
	if took > 10*time.Second {
		t.Errorf("open gave up after %s, want it to stop at its %s deadline, not wait on", took, patience)
	}
}

// A heal that answers at once never makes the open spin: the attempts stop
// at maxHealAttempts.
func TestScratchOpen_AttemptsAreCapped(t *testing.T) {
	created := 0
	o := scratchOpener{
		connect: func(string) (*sql.DB, error) { return nil, &pgconn.PgError{Code: "57P03"} },
		heal:    func(time.Time) error { return nil },
	}
	_, _, _, err := o.open(func(string) (*server, error) {
		created++
		return &server{baseURL: "postgres://forge@127.0.0.1:1/postgres"}, nil
	})
	if err == nil || created != maxHealAttempts {
		t.Fatalf("open: %v after %d creates, want a failure after %d", err, created, maxHealAttempts)
	}
}

// A heal that runs out of time is the open's error too, naming its reason.
func TestScratchOpen_ReportsAFailedHeal(t *testing.T) {
	healErr := errors.New("the shared server on port 1 neither answered nor went away")
	o := scratchOpener{
		connect: func(string) (*sql.DB, error) { return nil, &pgconn.PgError{Code: "57P03"} },
		heal:    func(time.Time) error { return healErr },
	}
	_, _, _, err := o.open(func(string) (*server, error) {
		return &server{baseURL: "postgres://forge@127.0.0.1:1/postgres"}, nil
	})
	if !errors.Is(err, healErr) {
		t.Fatalf("open: %v, want the heal's reason", err)
	}
}

// Only a server failing the connect is healed: another failure, or a server
// healShared declines to retry (an external one), is returned at once.
func TestScratchOpen_RetriesOnlyAHealableServerFailure(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		heal error
	}{
		"not a server failure": {errors.New("password authentication failed"), nil},
		"an external server":   {&pgconn.PgError{Code: "57P03"}, errNotHealable},
	} {
		t.Run(name, func(t *testing.T) {
			created, healed := 0, 0
			o := scratchOpener{
				connect: func(string) (*sql.DB, error) { return nil, tc.err },
				heal:    func(time.Time) error { healed++; return tc.heal },
			}
			_, _, _, err := o.open(func(string) (*server, error) {
				created++
				return &server{baseURL: "postgres://forge@127.0.0.1:1/postgres"}, nil
			})
			if !errors.Is(err, tc.err) || created != 1 {
				t.Errorf("open: %v after %d creates, want %v after one", err, created, tc.err)
			}
		})
	}
}

// A create that fails is returned as it is, unhealed: createOnShared and
// cloneTemplate heal their own.
func TestScratchOpen_ReturnsACreateFailureUnchanged(t *testing.T) {
	want := errors.New("boot failed")
	o := scratchOpener{
		connect: func(string) (*sql.DB, error) { t.Fatal("connected after a failed create"); return nil, nil },
		heal:    func(time.Time) error { t.Fatal("healed after a failed create"); return nil },
	}
	if _, _, _, err := o.open(func(string) (*server, error) { return nil, want }); err != want {
		t.Fatalf("open: %v, want the create's own error", err)
	}
}
