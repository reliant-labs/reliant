// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// The OAuth client registrations behind mcp_oauth
// (dev-docs/design/integration-mcp-backend.md §7.4).

func newRegistration(id, clientID string) *core.OAuthClientRegistration {
	return &core.OAuthClientRegistration{
		ID: id, IntegrationID: "attio", Issuer: "https://app.attio.com",
		RedirectURI: "https://api.example/integrations/oauth/attio/callback",
		Method:      core.OAuthClientRegistrationDCR, ClientID: clientID, TokenEndpointAuthMethod: "none",
		AuthorizationEndpoint: "https://app.attio.com/authorize", TokenEndpoint: "https://app.attio.com/token",
	}
}

func TestOAuthClientRegistrationRoundTrip(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()

	expires := time.Now().UTC().Add(time.Hour).Truncate(time.Microsecond)
	full := newRegistration("reg-1", "client-1")
	full.Method, full.TokenEndpointAuthMethod = core.OAuthClientRegistrationCIMD, "client_secret_post"
	full.ClientSecretSealed, full.RegistrationAccessTokenSealed = []byte("sealed-secret"), []byte("sealed-rat")
	full.RegistrationClientURI, full.RevocationEndpoint = "https://app.attio.com/register/client-1", "https://app.attio.com/revoke"
	full.ClientSecretExpiresAt = &expires
	require.NoError(t, store.InsertOAuthClientRegistration(ctx, env.ORM, full))
	assert.False(t, full.CreatedAt.IsZero(), "created_at is filled from the database clock")

	active, err := store.ActiveOAuthClientRegistration(ctx, env.ORM, full.IntegrationID, full.Issuer, full.RedirectURI)
	require.NoError(t, err)
	assert.Equal(t, full.CreatedAt.UTC(), active.CreatedAt.UTC())
	active.CreatedAt = full.CreatedAt
	active.ClientSecretExpiresAt = ptrUTC(active.ClientSecretExpiresAt)
	assert.Equal(t, full, active)

	byClient, err := store.OAuthClientRegistrationByClient(ctx, env.ORM, "attio", "client-1")
	require.NoError(t, err)
	assert.Equal(t, "reg-1", byClient.ID)

	// Optional columns left empty read back empty, not as "".
	bare := newRegistration("reg-2", "client-2")
	bare.IntegrationID = "linear"
	require.NoError(t, store.InsertOAuthClientRegistration(ctx, env.ORM, bare))
	got, err := store.OAuthClientRegistrationByClient(ctx, env.ORM, "linear", "client-2")
	require.NoError(t, err)
	assert.Nil(t, got.ClientSecretSealed)
	assert.Empty(t, got.RevocationEndpoint)
	assert.Empty(t, got.RegistrationClientURI)
	assert.Nil(t, got.ClientSecretExpiresAt)
	assert.Nil(t, got.InvalidatedAt)
	var nulls int
	require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM oauth_client_registrations
		WHERE id = 'reg-2' AND revocation_endpoint IS NULL AND registration_client_uri IS NULL`).Scan(&nulls))
	assert.Equal(t, 1, nulls, "empty optional strings are stored as NULL")

	_, err = store.ActiveOAuthClientRegistration(ctx, env.ORM, "attio", full.Issuer, "https://other/callback")
	assert.ErrorIs(t, err, core.ErrOAuthClientRegistrationNotFound, "keyed by redirect URI")
	_, err = store.OAuthClientRegistrationByClient(ctx, env.ORM, "linear", "client-1")
	assert.ErrorIs(t, err, core.ErrOAuthClientRegistrationNotFound, "scoped by integration")
	assert.Equal(t, "oauth client registration not found", core.ErrOAuthClientRegistrationNotFound.Error())
}

// TestOAuthClientRegistrationActiveUnique: one active registration per key;
// invalidating it frees the key, and the old row stays readable by client
// id for the connections still bound to it.
func TestOAuthClientRegistrationActiveUnique(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()

	first := newRegistration("reg-1", "client-1")
	require.NoError(t, store.InsertOAuthClientRegistration(ctx, env.ORM, first))
	err := store.InsertOAuthClientRegistration(ctx, env.ORM, newRegistration("reg-2", "client-2"))
	require.ErrorIs(t, err, core.ErrOAuthClientRegistrationExists, "a second active registration for the key")

	require.NoError(t, store.InvalidateOAuthClientRegistration(ctx, env.ORM, "reg-1"))
	_, err = store.ActiveOAuthClientRegistration(ctx, env.ORM, first.IntegrationID, first.Issuer, first.RedirectURI)
	require.ErrorIs(t, err, core.ErrOAuthClientRegistrationNotFound)

	second := newRegistration("reg-2", "client-2")
	require.NoError(t, store.InsertOAuthClientRegistration(ctx, env.ORM, second))
	active, err := store.ActiveOAuthClientRegistration(ctx, env.ORM, first.IntegrationID, first.Issuer, first.RedirectURI)
	require.NoError(t, err)
	assert.Equal(t, "reg-2", active.ID)

	old, err := store.OAuthClientRegistrationByClient(ctx, env.ORM, "attio", "client-1")
	require.NoError(t, err)
	require.NotNil(t, old.InvalidatedAt, "an invalidated registration is still found by its client id")

	// A client id is unique per integration, invalidated or not.
	dup := newRegistration("reg-3", "client-1")
	dup.RedirectURI = "https://elsewhere/callback"
	require.ErrorIs(t, store.InsertOAuthClientRegistration(ctx, env.ORM, dup), core.ErrOAuthClientRegistrationExists)
	other := newRegistration("reg-4", "client-1")
	other.IntegrationID = "linear"
	require.NoError(t, store.InsertOAuthClientRegistration(ctx, env.ORM, other), "another integration may reuse the client id")

	bad := newRegistration("reg-5", "client-5")
	bad.IntegrationID, bad.Method = "notion", "preregistered"
	err = store.InsertOAuthClientRegistration(ctx, env.ORM, bad)
	require.Error(t, err, "method is dcr or cimd")
	assert.NotErrorIs(t, err, core.ErrOAuthClientRegistrationExists)
}

func TestOAuthClientRegistrationInvalidate(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()

	require.NoError(t, store.InsertOAuthClientRegistration(ctx, env.ORM, newRegistration("reg-1", "client-1")))
	require.NoError(t, store.InvalidateOAuthClientRegistration(ctx, env.ORM, "reg-1"))
	first, err := store.OAuthClientRegistrationByClient(ctx, env.ORM, "attio", "client-1")
	require.NoError(t, err)
	require.NotNil(t, first.InvalidatedAt)

	require.NoError(t, store.InvalidateOAuthClientRegistration(ctx, env.ORM, "reg-1"), "invalidating twice is fine")
	again, err := store.OAuthClientRegistrationByClient(ctx, env.ORM, "attio", "client-1")
	require.NoError(t, err)
	assert.Equal(t, *first.InvalidatedAt, *again.InvalidatedAt, "the first invalidation time is kept")

	require.ErrorIs(t, store.InvalidateOAuthClientRegistration(ctx, env.ORM, "nope"), core.ErrOAuthClientRegistrationNotFound)
}

// TestOAuthClientRegistrationLock: the advisory lock is held until the
// transaction ends, and only for its own key.
func TestOAuthClientRegistrationLock(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	const probe = `SELECT pg_try_advisory_xact_lock(hashtextextended($1, 0))`

	l6InTx(t, env, func(ctx context.Context) error {
		if err := store.LockOAuthClientRegistration(ctx, env.ORM, "attio|issuer|redirect"); err != nil {
			return err
		}
		if l6TryInOtherSession(t, env, probe, "oauth-client-registration:attio|issuer|redirect") {
			t.Error("another session took the lock while the transaction holds it")
		}
		if !l6TryInOtherSession(t, env, probe, "oauth-client-registration:linear|issuer|redirect") {
			t.Error("another key is locked too")
		}
		return nil
	})
	if !l6TryInOtherSession(t, env, probe, "oauth-client-registration:attio|issuer|redirect") {
		t.Error("the lock outlived its transaction")
	}
}

func TestOAuthFlowClientRegistrationID(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	flow := &core.OAuthFlow{
		StateHash: []byte("state-mcp"), UserID: "alice", SessionIDHash: []byte("sess"), IntegrationID: "attio",
		PKCEVerifierSealed: []byte("sealed-pkce"), ExpiresAt: now.Add(10 * time.Minute), ClientRegistrationID: "reg-1",
	}
	require.NoError(t, store.InsertOAuthFlow(ctx, env.ORM, flow))
	plain := *flow
	plain.StateHash, plain.ClientRegistrationID = []byte("state-plain"), ""
	require.NoError(t, store.InsertOAuthFlow(ctx, env.ORM, &plain))

	peek, err := store.PeekOAuthFlow(ctx, env.ORM, flow.StateHash, now)
	require.NoError(t, err)
	assert.Equal(t, "reg-1", peek.ClientRegistrationID)
	consumed, err := store.ConsumeOAuthFlow(ctx, env.ORM, flow.StateHash, now)
	require.NoError(t, err)
	assert.Equal(t, "reg-1", consumed.ClientRegistrationID, "the consume statement returns the column too")

	other, err := store.PeekOAuthFlow(ctx, env.ORM, plain.StateHash, now)
	require.NoError(t, err)
	assert.Empty(t, other.ClientRegistrationID)
	var isNull bool
	require.NoError(t, env.SQL.QueryRow(`SELECT client_registration_id IS NULL FROM oauth_flows WHERE state_hash = $1`,
		plain.StateHash).Scan(&isNull))
	assert.True(t, isNull, "a flow with no registration stores NULL")
}

func ptrUTC(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}
