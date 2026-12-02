package tokenauthority

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
)

func sessionReq(subject string, scopes ...fat.Scope) EndUserSessionRequest {
	return EndUserSessionRequest{SubjectTokenID: subject, OrgID: "acme", EndUserID: "eu-1", Scopes: scopes}
}

func requireRefusal(t *testing.T, err error, code connect.Code, reason string) {
	t.Helper()
	require.Error(t, err)
	require.Equal(t, code, svcerr.Code(err), "%v", err)
	got, _ := svcerr.ReasonOf(err)
	require.Equal(t, reason, got, "%v", err)
}

// Memory mints end-user session tokens by control-plane's rules: only a live,
// unbound service-account key of the org; a subset of the session scopes,
// runs:read only when the key holds it; 1s to 1h. The token introspects as
// the service account bound to the end user.
func TestMemoryExchangeEndUserSessionToken(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	key, err := MintMemoryServiceAccountKey(m, "acme", "svc-1", fat.ScopeRunsStart, fat.ScopeRunsRead)
	require.NoError(t, err)

	s, err := m.ExchangeEndUserSessionToken(ctx, sessionReq(key.TokenID, fat.ScopeRunsRead, fat.ScopeApprovalsDecide))
	require.NoError(t, err)
	require.Equal(t, "eu-1", s.EndUserID)
	require.WithinDuration(t, time.Now().Add(time.Hour), s.ExpiresAt, time.Minute, "unset ttl is 1h")
	a, err := m.IntrospectAccount(ctx, s.Plaintext)
	require.NoError(t, err)
	require.True(t, a.ServiceAccount)
	require.Equal(t, "eu-1", a.EndUserID)
	require.Equal(t, "acme", a.Principal.OrgID)
	require.Equal(t, "svc-1", a.Principal.ActingUserID)
	require.ElementsMatch(t, []string{"runs:read", "approvals:decide"}, a.Principal.Scopes.Strings())

	// The app key itself is a service account's, with no binding.
	a, err = m.IntrospectAccount(ctx, key.Plaintext)
	require.NoError(t, err)
	require.True(t, a.ServiceAccount)
	require.Empty(t, a.EndUserID)

	t.Run("a session token cannot mint", func(t *testing.T) {
		_, err := m.ExchangeEndUserSessionToken(ctx, sessionReq(s.TokenID, fat.ScopeRunsRead))
		requireRefusal(t, err, connect.CodePermissionDenied, accesstokenclient.ReasonSessionTokenCannotMint)
	})
	t.Run("a person's token cannot mint", func(t *testing.T) {
		person, err := m.MintForUser(ctx, MintRequest{UserID: "acme", Name: "cli", Scopes: []fat.Scope{fat.ScopeReliantAPI}})
		require.NoError(t, err)
		_, err = m.ExchangeEndUserSessionToken(ctx, sessionReq(person.TokenID, fat.ScopeRunsRead))
		requireRefusal(t, err, connect.CodePermissionDenied, accesstokenclient.ReasonServiceAccountRequired)
	})
	t.Run("another org", func(t *testing.T) {
		req := sessionReq(key.TokenID, fat.ScopeRunsRead)
		req.OrgID = "globex"
		_, err := m.ExchangeEndUserSessionToken(ctx, req)
		requireRefusal(t, err, connect.CodePermissionDenied, accesstokenclient.ReasonOrgMismatch)
	})
	t.Run("an unknown key", func(t *testing.T) {
		_, err := m.ExchangeEndUserSessionToken(ctx, sessionReq("nope", fat.ScopeRunsRead))
		requireRefusal(t, err, connect.CodePermissionDenied, accesstokenclient.ReasonSubjectInactive)
	})
	t.Run("never broader than the session scopes or the key", func(t *testing.T) {
		for name, scopes := range map[string][]fat.Scope{
			"none":                   nil,
			"runs:start":             {fat.ScopeRunsStart},
			"reliant:api":            {fat.ScopeReliantAPI},
			"token:write":            {fat.ScopeTokenWrite},
			"session plus a widener": {fat.ScopeRunsRead, fat.ScopeRunsControl},
		} {
			_, err := m.ExchangeEndUserSessionToken(ctx, sessionReq(key.TokenID, scopes...))
			require.Equal(t, connect.CodeInvalidArgument, svcerr.Code(err), "%s: %v", name, err)
		}
		narrow, err := MintMemoryServiceAccountKey(m, "acme", "svc-1", fat.ScopeRunsStart)
		require.NoError(t, err)
		_, err = m.ExchangeEndUserSessionToken(ctx, sessionReq(narrow.TokenID, fat.ScopeRunsRead))
		requireRefusal(t, err, connect.CodeInvalidArgument, "")
		// approvals:decide is the end user's, granted by the exchange
		// whatever the key holds (D4).
		_, err = m.ExchangeEndUserSessionToken(ctx, sessionReq(narrow.TokenID, fat.ScopeApprovalsDecide))
		require.NoError(t, err)
	})
	t.Run("ttl bounds", func(t *testing.T) {
		for _, ttl := range []time.Duration{time.Millisecond, time.Hour + time.Second} {
			req := sessionReq(key.TokenID, fat.ScopeRunsRead)
			req.TTL = ttl
			_, err := m.ExchangeEndUserSessionToken(ctx, req)
			requireRefusal(t, err, connect.CodeInvalidArgument, "")
		}
	})
}

// A session token expires, and dies with its key: revoked, expired or gone.
func TestMemoryEndUserSessionTokenLifetime(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	m := NewMemory()
	m.now = func() time.Time { return now }
	key, err := MintMemoryServiceAccountKey(m, "acme", "svc-1", fat.ScopeRunsRead)
	require.NoError(t, err)
	req := sessionReq(key.TokenID, fat.ScopeRunsRead)
	req.TTL = time.Minute
	s, err := m.ExchangeEndUserSessionToken(ctx, req)
	require.NoError(t, err)
	_, err = m.Introspect(ctx, s.Plaintext)
	require.NoError(t, err)

	now = now.Add(time.Minute)
	_, err = m.Introspect(ctx, s.Plaintext)
	require.ErrorIs(t, err, ErrInactive, "an expired session token is not live")

	now = now.Add(-time.Minute)
	s2, err := m.ExchangeEndUserSessionToken(ctx, sessionReq(key.TokenID, fat.ScopeRunsRead))
	require.NoError(t, err)
	require.NoError(t, m.RevokeForUser(ctx, "svc-1", key.TokenID))
	_, err = m.Introspect(ctx, s2.Plaintext)
	require.ErrorIs(t, err, ErrInactive, "a session token dies with its revoked key")
	_, err = m.ExchangeEndUserSessionToken(ctx, sessionReq(key.TokenID, fat.ScopeRunsRead))
	requireRefusal(t, err, connect.CodePermissionDenied, accesstokenclient.ReasonSubjectInactive)
}

// RevokeEndUserTokens revokes exactly that end user's session tokens in that
// org, and is idempotent.
func TestMemoryRevokeEndUserTokens(t *testing.T) {
	ctx := context.Background()
	m := NewMemory()
	key, err := MintMemoryServiceAccountKey(m, "acme", "svc-1", fat.ScopeRunsRead)
	require.NoError(t, err)
	mine, err := m.ExchangeEndUserSessionToken(ctx, sessionReq(key.TokenID, fat.ScopeRunsRead))
	require.NoError(t, err)
	other := sessionReq(key.TokenID, fat.ScopeRunsRead)
	other.EndUserID = "eu-2"
	theirs, err := m.ExchangeEndUserSessionToken(ctx, other)
	require.NoError(t, err)

	n, err := m.RevokeEndUserTokens(ctx, "globex", "eu-1")
	require.NoError(t, err)
	require.Zero(t, n, "another org's end user of the same id is untouched")
	n, err = m.RevokeEndUserTokens(ctx, "acme", "eu-1")
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	n, err = m.RevokeEndUserTokens(ctx, "acme", "eu-1")
	require.NoError(t, err)
	require.Zero(t, n)

	_, err = m.Introspect(ctx, mine.Plaintext)
	require.ErrorIs(t, err, ErrInactive)
	_, err = m.Introspect(ctx, theirs.Plaintext)
	require.NoError(t, err)
	_, err = m.Introspect(ctx, key.Plaintext)
	require.NoError(t, err, "the app key lives on")
}

// The self-hosted store has no service accounts: FailedPrecondition, never a
// credential rejection.
func TestLocalStoreHasNoEndUserSessions(t *testing.T) {
	s := &LocalStore{}
	_, err := s.ExchangeEndUserSessionToken(context.Background(), sessionReq("k", fat.ScopeRunsRead))
	require.Equal(t, connect.CodeFailedPrecondition, svcerr.Code(err))
	_, err = s.RevokeEndUserTokens(context.Background(), "acme", "eu-1")
	require.True(t, errors.Is(err, ErrEndUserTokensSelfHosted))
}
