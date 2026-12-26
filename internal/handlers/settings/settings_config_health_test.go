package settings

import (
	"context"
	"strings"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/accesstoken"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A legacy-format reliant key is silently dropped from the available drivers;
// config health must tell the user to reconnect rather than leave models
// vanishing unexplained.
func TestGetConfigHealth_ReportsStaleReliantKey(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()

	svc := newTestService(t, Deps{Timezones: &MockTimezones{}, Repo: rowreads.WithRepo(repo)})
	ctx := newSettingsServiceTestContext()

	find := func() *reliantv1.ConfigError {
		resp, err := svc.GetConfigHealth(ctx, connect.NewRequest(&reliantv1.GetConfigHealthRequest{}))
		require.NoError(t, err)
		for _, e := range resp.Msg.Errors {
			if e.Source == "provider:reliant" {
				return e
			}
		}
		return nil
	}

	assert.Nil(t, find(), "no key stored: nothing to report")

	db.SeedProviderAccount(t, repo, "test-user", "reliant", "rlnt_abcdef0123456789")
	got := find()
	require.NotNil(t, got, "legacy key must be reported")
	assert.Contains(t, got.Message, "Reconnect")
	assert.NotContains(t, got.Message, "rlnt_", "never echo the key")
	assert.Contains(t, got.Message, "cannot replace it automatically", "no healer installed: say why")
}

type stubMinter struct {
	key string
	err error
}

func (m stubMinter) MintForUser(context.Context, accesstokenclient.MintRequest) (accesstokenclient.Minted, error) {
	return accesstokenclient.Minted{Plaintext: m.key}, m.err
}

// GetConfigHealth is a read (NO_SIDE_EFFECTS): with a healer installed it
// reports a legacy key as not yet replaced and leaves the stored key alone,
// even when the healer would succeed. Replacing it is the sweep's.
func TestGetConfigHealth_ReportsLegacyKeyWithoutReplacingIt(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	t.Cleanup(func() { drivers.SetReliantKeyHealer(nil) })

	svc := newTestService(t, Deps{Timezones: &MockTimezones{}, Repo: rowreads.WithRepo(repo)})
	ctx := newSettingsServiceTestContext()
	const legacy = "rlnt_abcdef0123456789"
	db.SeedProviderAccount(t, repo, "test-user", "reliant", legacy)
	validKey := accesstoken.Prefix + strings.Repeat("a", accesstoken.TokenLen-len(accesstoken.Prefix))
	drivers.SetReliantKeyHealer(drivers.NewReliantKeyHealer(db.TestAccounts(t, repo), locks.NewFromORM(repo.ORM()), stubMinter{key: validKey}))

	resp, err := svc.GetConfigHealth(ctx, connect.NewRequest(&reliantv1.GetConfigHealthRequest{}))
	require.NoError(t, err)
	var got *reliantv1.ConfigError
	for _, e := range resp.Msg.Errors {
		if e.Source == "provider:reliant" {
			got = e
		}
	}
	require.NotNil(t, got, "a legacy key is reported")
	assert.Contains(t, got.Message, "has not succeeded yet")
	assert.Contains(t, got.Message, "Reconnect")

	accounts, err := db.TestAccounts(t, repo).ListProviderAccountsWithSecrets(ctx, "test-user")
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	assert.Equal(t, legacy, accounts[0].Secrets.Secret, "a read replaces nothing")
}
