package drivers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	accesstoken "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeCodexJWT(t *testing.T, exp time.Time) string {
	t.Helper()

	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims := map[string]interface{}{
		"exp": exp.Unix(),
		"https://api.openai.com/auth": map[string]interface{}{
			"chatgpt_account_id": "test-account-id",
		},
	}
	claimsJSON, err := json.Marshal(claims)
	require.NoError(t, err)

	payload := base64.RawURLEncoding.EncodeToString(claimsJSON)
	signature := base64.RawURLEncoding.EncodeToString([]byte("test-signature"))
	return header + "." + payload + "." + signature
}

func TestBuildAvailableDrivers_CodexUsesPersistedAccessToken(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	userID := "test-user"
	validToken := makeCodexJWT(t, time.Now().Add(1*time.Hour))

	seedCodex(t, repo, userID, validToken, "refresh-token")

	availableDrivers, err := buildAvailableDrivers(ctx, db.TestAccounts(t, repo), PersonalScope(userID), noReportClients)
	require.NoError(t, err)

	cfg, ok := availableDrivers.Drivers["codex"]
	require.True(t, ok, "codex should be available when oauth token is persisted")
	assert.Equal(t, validToken, cfg.APIKey)
	assert.True(t, cfg.Enabled)
}

// An expired access token is NOT a reason to drop Codex: the driver's
// transport refreshes it before the request, exactly as it does for Claude.
// Dropping the provider here is what made an expired token fail the whole
// workflow ("401 token_expired") while a perfectly good refresh token sat
// unused in the database.
func TestBuildAvailableDrivers_CodexExpiredTokenIsRefreshable(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	userID := "test-user"
	expiredToken := makeCodexJWT(t, time.Now().Add(-10*time.Minute))

	seedCodex(t, repo, userID, expiredToken, "refresh-token")
	db.SeedProviderAccount(t, repo, userID, "openai", "sk-openai-test")

	availableDrivers, err := buildAvailableDrivers(ctx, db.TestAccounts(t, repo), PersonalScope(userID), noReportClients)
	require.NoError(t, err)

	cfg, hasCodex := availableDrivers.Drivers["codex"]
	require.True(t, hasCodex, "codex must stay available when an expired token can be refreshed")
	assert.Equal(t, "refresh-token", cfg.RefreshToken,
		"the refresh token must reach the driver or the transport cannot refresh")
	assert.False(t, cfg.TokenExpiresAt.IsZero(),
		"expiry must be derived from the JWT so the transport knows to refresh")

	openAI, hasOpenAI := availableDrivers.Drivers["openai"]
	require.True(t, hasOpenAI, "non-codex provider should still be available")
	assert.Equal(t, "sk-openai-test", openAI.APIKey)
}

// Without a refresh token there is nothing to recover with, so an expired
// session is genuinely unusable and Codex is dropped.
func TestBuildAvailableDrivers_CodexExpiredWithoutRefreshTokenIsSkipped(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	userID := "test-user"
	expiredToken := makeCodexJWT(t, time.Now().Add(-10*time.Minute))

	seedCodex(t, repo, userID, expiredToken, "")

	availableDrivers, err := buildAvailableDrivers(ctx, db.TestAccounts(t, repo), PersonalScope(userID), noReportClients)
	require.NoError(t, err)

	_, hasCodex := availableDrivers.Drivers["codex"]
	assert.False(t, hasCodex, "codex should be skipped when expired and unrecoverable")
}

func TestBuildAvailableDrivers_ReliantConfiguredViaProviderAPIKey(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()

	SetReliantBaseURLForTest(t, "https://proxy.example.com/v1")

	ctx := context.Background()
	userID := "test-user"

	db.SeedProviderAccount(t, repo, userID, "reliant", validRlat)

	availableDrivers, err := buildAvailableDrivers(ctx, db.TestAccounts(t, repo), PersonalScope(userID), noReportClients)
	require.NoError(t, err)

	cfg, ok := availableDrivers.Drivers["reliant"]
	require.True(t, ok, "reliant should be available when an rlat_ key is persisted")
	assert.Equal(t, validRlat, cfg.APIKey)
	assert.Equal(t, "https://proxy.example.com/v1", cfg.BaseURL)
	assert.True(t, cfg.Enabled)
}

func TestBuildAvailableDrivers_ReliantNotConfiguredWithoutKey(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	userID := "test-user"

	db.SeedProviderAccount(t, repo, userID, "anthropic", "sk-ant-test")

	availableDrivers, err := buildAvailableDrivers(ctx, db.TestAccounts(t, repo), PersonalScope(userID), noReportClients)
	require.NoError(t, err)

	_, hasReliant := availableDrivers.Drivers["reliant"]
	assert.False(t, hasReliant, "reliant should not be available without a stored API key")
}

// A well-formed rlat_ access token: prefix plus base62 padding to TokenLen.
var validRlat = accesstoken.Prefix + strings.Repeat("a", accesstoken.TokenLen-len(accesstoken.Prefix))

// The gateway answers 401 to anything but an rlat_ token, so a legacy rlnt_ key
// must not make the reliant provider (and its models) look available.
func TestBuildAvailableDrivers_ReliantLegacyKeyIsSkippedAndReported(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	userID := "test-user"
	db.SeedProviderAccount(t, repo, userID, "reliant", "rlnt_abcdef0123456789")

	available, err := buildAvailableDrivers(ctx, db.TestAccounts(t, repo), PersonalScope(userID), noReportClients)
	require.NoError(t, err)
	_, has := available.Drivers["reliant"]
	assert.False(t, has, "legacy rlnt_ key must not register the reliant driver")

	stale, err := HasStaleReliantKey(ctx, db.TestAccounts(t, repo), userID)
	require.NoError(t, err)
	assert.True(t, stale)

	db.SeedProviderAccount(t, repo, userID, "reliant", validRlat)
	stale, err = HasStaleReliantKey(ctx, db.TestAccounts(t, repo), userID)
	require.NoError(t, err)
	assert.False(t, stale, "a valid rlat_ key is not stale")
}

func TestHasStaleReliantKey_FalseWithoutKey(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	stale, err := HasStaleReliantKey(context.Background(), db.TestAccounts(t, repo), "test-user")
	require.NoError(t, err)
	assert.False(t, stale)
}

// seedCodex connects userID to Codex with the given tokens.
func seedCodex(t *testing.T, repo *db.TestDB, userID, access, refresh string) {
	t.Helper()
	_, _, err := db.TestAccounts(t, repo).UpsertProviderAccount(context.Background(), core.AccountUpsert{
		UserID: userID, Provider: "codex", AuthKind: core.AuthKindOAuth,
		IdentityKey: core.CodexIdentityKey("test-account-id", "test-user"), ExternalAccountID: "test-account-id",
		Secrets: core.AccountSecrets{Secret: access, Refresh: refresh},
	})
	require.NoError(t, err)
}
