// Copyright (c) 2025 Reliant Labs
package db

import (
	"bytes"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/serverkit"
)

// sessionPooler stands in for PgBouncer's session pool: a client logs in at
// once, and its first statement waits until free is closed (every server
// connection is another client's). With refusal set, the login gets that error.
type sessionPooler struct {
	free    chan struct{}
	refusal *pgproto3.ErrorResponse
	logins  atomic.Int32
}

func (p *sessionPooler) start(t *testing.T) (url string) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go p.serve(t, conn)
		}
	}()
	return "postgres://reliant@" + l.Addr().String() + "/reliant_cp_session?sslmode=disable&default_query_exec_mode=simple_protocol"
}

func (p *sessionPooler) serve(t *testing.T, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	b := pgproto3.NewBackend(conn, conn)
	if _, err := b.ReceiveStartupMessage(); err != nil {
		return
	}
	p.logins.Add(1)
	if p.refusal != nil {
		b.Send(p.refusal)
		_ = b.Flush()
		return
	}
	b.Send(&pgproto3.AuthenticationOk{})
	b.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	for b.Flush() == nil {
		msg, err := b.Receive()
		if err != nil {
			return
		}
		if _, ok := msg.(*pgproto3.Query); !ok {
			continue
		}
		select {
		case <-p.free:
		case <-t.Context().Done():
			return
		}
		b.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
		b.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	}
}

// quickPolicy tries often enough for a test, and logs into the buffer.
func quickPolicy(total time.Duration) (serverkit.ConnectPolicy, *bytes.Buffer) {
	var logs bytes.Buffer
	return serverkit.ConnectPolicy{
		Timeout: total, AttemptTimeout: 50 * time.Millisecond, InitialBackoff: 10 * time.Millisecond, MaxBackoff: 20 * time.Millisecond,
		Logger: slog.New(slog.NewTextHandler(&logs, nil)),
	}, &logs
}

func failedTries(logs *bytes.Buffer) int {
	return strings.Count(logs.String(), `msg="direct (session) database pool not reachable yet`)
}

func TestSessionPoolGetsWhatIsLeftOfTheConnectTimeout(t *testing.T) {
	t.Parallel()

	for name, tt := range map[string]struct{ limit, spent, want time.Duration }{
		"the serving pool was there at once": {5 * time.Minute, 0, 5 * time.Minute},
		"it took a part":                     {5 * time.Minute, 2 * time.Minute, 3 * time.Minute},
		"it left less than the minimum":      {5 * time.Minute, 5*time.Minute - time.Second, sessionPoolMinTimeout},
		"it took more than the limit":        {5 * time.Minute, 7 * time.Minute, sessionPoolMinTimeout},
		"no limit set: the default":          {0, time.Minute, serverkit.DefaultDBConnectTimeout - time.Minute},
	} {
		require.Equal(t, tt.want, sessionPoolTimeout(tt.limit, tt.spent), name)
	}
}

func TestSessionPoolWaitsForAFreeConnection(t *testing.T) {
	t.Parallel()

	pooler := &sessionPooler{free: make(chan struct{})}
	policy, logs := quickPolicy(time.Minute)
	url := pooler.start(t)
	go func() {
		for pooler.logins.Load() < 3 {
			time.Sleep(time.Millisecond)
		}
		close(pooler.free)
	}()

	pool, err := openSessionPool(url, policy)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	require.GreaterOrEqual(t, failedTries(logs), 2, "one line for each try that got no connection:\n%s", logs)
}

func TestSessionPoolGivesUpWhenNoConnectionBecomesFree(t *testing.T) {
	t.Parallel()

	pooler := &sessionPooler{free: make(chan struct{})}
	policy, logs := quickPolicy(400 * time.Millisecond)

	start := time.Now()
	_, err := openSessionPool(pooler.start(t), policy)
	var gaveUp *serverkit.ConnectTimeoutError
	require.ErrorAs(t, err, &gaveUp)
	require.ErrorContains(t, err, "direct (session) database")
	require.GreaterOrEqual(t, time.Since(start), 390*time.Millisecond, "the whole budget is spent")
	require.Greater(t, failedTries(logs), 1)
}

func TestSessionPoolFailsAtOnceOnARefusalThatStays(t *testing.T) {
	t.Parallel()

	for name, refusal := range map[string]*pgproto3.ErrorResponse{
		"wrong password":              {Severity: "FATAL", Code: "28P01", Message: `password authentication failed for user "reliant"`},
		"no such database":            {Severity: "FATAL", Code: "3D000", Message: `database "reliant_cp_session" does not exist`},
		"PgBouncer: no such database": {Severity: "FATAL", Code: "08P01", Message: "no such database: reliant_cp_session"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pooler := &sessionPooler{refusal: refusal}
			policy, logs := quickPolicy(time.Minute)

			_, err := openSessionPool(pooler.start(t), policy)
			require.ErrorContains(t, err, refusal.Message)
			var gaveUp *serverkit.ConnectTimeoutError
			require.False(t, errors.As(err, &gaveUp))
			require.EqualValues(t, 1, pooler.logins.Load(), "tried again:\n%s", logs)
		})
	}
}

// PgBouncer's own "try again later" is not a refusal that stays.
func TestSessionPoolTriesAgainWhenThePoolerCannotReachPostgres(t *testing.T) {
	t.Parallel()

	pooler := &sessionPooler{refusal: &pgproto3.ErrorResponse{Severity: "FATAL", Code: "08P01", Message: "server login has been failing, try again later (server_login_retry)"}}
	policy, logs := quickPolicy(300 * time.Millisecond)

	_, err := openSessionPool(pooler.start(t), policy)
	require.ErrorContains(t, err, "server_login_retry")
	require.Greater(t, failedTries(logs), 1)
}
