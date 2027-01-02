// Copyright (c) 2027 Reliant Labs
package drivers

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/crypto"
	"github.com/reliant-labs/reliant/internal/credentials/provideraccounts"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dbconn"
	"github.com/reliant-labs/reliant/internal/vault"
)

// Reading an account takes two reads of the database: the account, and the key its secrets are
// sealed with once the vault's copy is due for a check. Whichever of them hangs, it is the database
// that did not answer.
func TestLoadAccount_HangingReadIsTheDatabase(t *testing.T) {
	repo, raw, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	ctx := context.Background()
	ring, err := crypto.ParseKeyring("v1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	require.NoError(t, err)
	now := time.Now()
	accounts, err := provideraccounts.New(provideraccounts.Deps{DB: repo.ORM(), Sealer: vault.New(vault.Deps{
		DB: repo.ORM(), Keys: vault.NewEnvKeyWrapper(ring), Now: func() time.Time { return now },
	})})
	require.NoError(t, err)
	a, _, err := accounts.UpsertProviderAccount(ctx, core.AccountUpsert{
		UserID: "outage", Provider: "claude", AuthKind: core.AuthKindOAuth, IdentityKey: "claude:outage",
		Secrets: core.AccountSecrets{Secret: "a1", Refresh: "r1"}, ExpiresAt: now.Add(time.Hour),
	})
	require.NoError(t, err)
	got, err := loadAccount(ctx, accounts, "outage", a.ID)
	require.NoError(t, err)
	require.Equal(t, "a1", got.Secrets.Secret)

	now = now.Add(vault.KeyRecheckInterval)
	SetAccountStoreTimeoutForTest(t, 200*time.Millisecond)
	for _, table := range []string{"provider_accounts", "vault_keys"} {
		t.Run(table, func(t *testing.T) {
			tx, err := raw.BeginTx(ctx, nil)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			_, err = tx.ExecContext(ctx, "LOCK TABLE "+table+" IN ACCESS EXCLUSIVE MODE")
			require.NoError(t, err)

			_, err = loadAccount(ctx, accounts, "outage", a.ID)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.True(t, dbconn.Unavailable(err), "%v", err)
		})
	}
}

// The connection breaks while the account is read: pgx says no more than "unexpected EOF" or what
// the socket said, and only loadAccount knows whose connection it was.
func TestLoadAccount_ConnectionCutMidRead(t *testing.T) {
	for name, cut := range map[string]error{
		"hung up": io.EOF,
		"reset":   &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			_, dsn := db.NewTestDatabase(t)
			cfg, err := pgx.ParseConfig(dsn)
			require.NoError(t, err)
			cfg.DefaultQueryExecMode = pgx.QueryExecModeExec // every statement is sent with its text
			var armed atomic.Bool
			dial := cfg.DialFunc
			cfg.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
				conn, err := dial(ctx, network, addr)
				return &cutConn{Conn: conn, armed: &armed, err: cut}, err
			}
			accounts := db.TestAccounts(t, db.TestDBOver(t, db.OpenWaitingTestPool(t, cfg)))
			a, _, err := accounts.UpsertProviderAccount(ctx, core.AccountUpsert{
				UserID: "outage", Provider: "claude", AuthKind: core.AuthKindOAuth, IdentityKey: "claude:outage",
				Secrets: core.AccountSecrets{Secret: "a1", Refresh: "r1"}, ExpiresAt: live(),
			})
			require.NoError(t, err)

			armed.Store(true)
			_, err = loadAccount(ctx, accounts, "outage", a.ID)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "failed to connect", "the read had begun")
			assert.True(t, dbconn.Unavailable(err), "%v", err)
			assert.True(t, dbconn.UnavailableText(err.Error()), "%v", err)

			armed.Store(false)
			got, err := loadAccount(ctx, accounts, "outage", a.ID)
			require.NoError(t, err, "the next read has a new connection")
			assert.Equal(t, "a1", got.Secrets.Secret)
		})
	}
}

// cutConn breaks with err once a statement on the accounts has been sent while armed.
type cutConn struct {
	net.Conn
	armed *atomic.Bool
	err   error
	cut   atomic.Bool
}

func (c *cutConn) Write(p []byte) (int, error) {
	if c.armed.Load() && bytes.Contains(p, []byte("provider_accounts")) {
		c.cut.Store(true)
	}
	return c.Conn.Write(p)
}

func (c *cutConn) Read(p []byte) (int, error) {
	if c.cut.Load() {
		return 0, c.err
	}
	return c.Conn.Read(p)
}

// What the store answered keeps its own meaning, and so does a deadline other than loadAccount's.
func TestLoadAccount_OtherFailuresAreNotAnOutage(t *testing.T) {
	store := newFakeStore(claudeAcct("a1", "access", "rt-1", live()))
	for name, cause := range map[string]error{
		"a secret that does not open": errors.New("opening provider account a1.secret: cipher: message authentication failed"),
		"a statement error":           &pgconn.PgError{Code: "42P01", Message: "relation does not exist"},
		"a deadline further down":     context.DeadlineExceeded,
		"cancelled":                   context.Canceled,
	} {
		t.Run(name, func(t *testing.T) {
			store.fail(cause, nil)
			_, err := loadAccount(context.Background(), store, "u1", "a1")
			require.ErrorIs(t, err, cause)
			assert.False(t, dbconn.Unavailable(err))
		})
	}
}
