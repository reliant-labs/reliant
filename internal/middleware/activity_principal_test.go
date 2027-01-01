// Copyright (c) 2025 Reliant Labs
package middleware

import (
	"context"
	"testing"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/activity"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
)

func TestPrincipalReadsReliantsAuthContext(t *testing.T) {
	ctx := auth.WithUser(context.Background(), "user-1", "user", "ada@example.com")
	assert.Equal(t, activity.User("user-1", "ada@example.com"), Principal{}.Actor(ctx))
	assert.Equal(t, "user-1", Principal{}.Scope(ctx), "the scope is the user: reliant has no orgs")

	noEmail := auth.WithUser(context.Background(), "user-2", "user", "")
	assert.Equal(t, activity.User("user-2", "user-2"), Principal{}.Actor(noEmail))

	assert.Equal(t, activity.System("anonymous"), Principal{}.Actor(context.Background()))
	assert.Empty(t, Principal{}.Scope(context.Background()))
}

// A Reliant Engine end user's session token acts for the app's service
// account: its events are the end user's, via the app ("end user U via app
// A"), scoped to the app as every event of its runs is.
func TestPrincipalNamesAnEndUserViaTheApp(t *testing.T) {
	authority := tokenauthority.NewMemory()
	key, err := tokenauthority.MintMemoryServiceAccountKey(authority, "acme", "svc-acme", fat.ScopeRunsRead)
	require.NoError(t, err)
	s, err := authority.ExchangeEndUserSessionToken(context.Background(), tokenauthority.EndUserSessionRequest{
		SubjectTokenID: key.TokenID, OrgID: "acme", EndUserID: "eu-1", Scopes: []fat.Scope{fat.ScopeApprovalsDecide},
	})
	require.NoError(t, err)
	claims, p, err := auth.ClaimsForAccessToken(context.Background(), authority, s.Plaintext)
	require.NoError(t, err)
	ctx := auth.VerifiedAccessToken(claims, p, authn.ChannelAuthorization).Bind(context.Background())

	assert.Equal(t, activity.User("end_user:eu-1", "end user eu-1 via app svc-acme"), Principal{}.Actor(ctx))
	assert.Equal(t, "svc-acme", Principal{}.Scope(ctx))
}
