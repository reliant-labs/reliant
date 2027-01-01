// Copyright (c) 2027 Reliant Labs
package drivers

import (
	"context"
	"errors"
	"testing"
	"time"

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

// Only the time limit is the database's. What the store answered keeps its own meaning.
func TestLoadAccount_OtherFailuresAreNotAnOutage(t *testing.T) {
	store := newFakeStore(claudeAcct("a1", "access", "rt-1", live()))
	for name, cause := range map[string]error{
		"a secret that does not open": errors.New("opening provider account a1.secret: cipher: message authentication failed"),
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
