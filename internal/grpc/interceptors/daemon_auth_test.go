package interceptors

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
)

// mintDaemonToken mints an `rlat_` in authority acting as userID with scopes,
// optionally bound to a resource.
func mintDaemonToken(t *testing.T, authority *tokenauthority.Memory, userID string, res *fat.Resource, scopes ...fat.Scope) string {
	t.Helper()
	m, err := authority.MintForUser(context.Background(), tokenauthority.MintRequest{
		UserID: userID, Name: "daemon", Scopes: scopes, Resource: res,
	})
	require.NoError(t, err)
	return m.Plaintext
}

func bearer(token string) func(string) string {
	return func(key string) string {
		if key == "Authorization" {
			return "Bearer " + token
		}
		return ""
	}
}

func TestNewDaemonAuthInterceptorValidation(t *testing.T) {
	_, err := NewDaemonAuthInterceptor(nil)
	require.Error(t, err)

	interceptor, err := NewDaemonAuthInterceptor(tokenauthority.NewMemory())
	require.NoError(t, err)
	require.NotNil(t, interceptor)
}

func TestDaemonAuthInterceptorBoundToken(t *testing.T) {
	authority := tokenauthority.NewMemory()
	token := mintDaemonToken(t, authority, "user-123",
		&fat.Resource{Kind: fat.ResourceDaemon, ID: "daemon-42"}, fat.ScopeDaemonConnect)
	interceptor, err := NewDaemonAuthInterceptor(authority)
	require.NoError(t, err)

	ctx, err := interceptor.authenticate(context.Background(), bearer(token))
	require.NoError(t, err)
	userID, ok := auth.GetUserIDFromContext(ctx)
	require.True(t, ok)
	require.Equal(t, "user-123", userID)
	require.Equal(t, "daemon-42", auth.GetDaemonIDFromContext(ctx))
}

func TestDaemonAuthInterceptorUnboundToken(t *testing.T) {
	authority := tokenauthority.NewMemory()
	token := mintDaemonToken(t, authority, "user-123", nil, fat.ScopeDaemonConnect)
	interceptor, err := NewDaemonAuthInterceptor(authority)
	require.NoError(t, err)

	ctx, err := interceptor.authenticate(context.Background(), bearer(token))
	require.NoError(t, err)
	userID, _ := auth.GetUserIDFromContext(ctx)
	require.Equal(t, "user-123", userID)
	// An unbound token names no daemon.
	require.Equal(t, "", auth.GetDaemonIDFromContext(ctx))
	// It names the org it acts in (the memory authority's org is the user's
	// own): the connected event records a self-paired machine there.
	require.Equal(t, "user-123", auth.GetCredentialOrgFromContext(ctx))
}

func TestDaemonAuthInterceptorRejectsWrongScope(t *testing.T) {
	authority := tokenauthority.NewMemory()
	apiToken := mintDaemonToken(t, authority, "user-123", nil, fat.ScopeReliantAPI)
	interceptor, err := NewDaemonAuthInterceptor(authority)
	require.NoError(t, err)

	_, err = interceptor.authenticate(context.Background(), bearer(apiToken))
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

// principalIntrospector returns a fixed principal (and account email) for any
// token — for shapes the grant rules refuse to mint, which the interceptor
// must still refuse, and for an authority that names an email, which neither
// self-hosted store does.
type principalIntrospector struct {
	p          *fat.Principal
	email      string
	machineOrg string
}

func (s principalIntrospector) IntrospectAccount(context.Context, string) (auth.AccessTokenAccount, error) {
	return auth.AccessTokenAccount{Principal: s.p, Email: s.email, MachineOrgID: s.machineOrg}, nil
}

// The org of the machine a bound token is bound to, when the authority names
// it, rides the context: the gateway records it as the machine's org. An
// authority that names none leaves it unset.
func TestDaemonAuthInterceptorCarriesTheMachinesOrg(t *testing.T) {
	principal := &fat.Principal{TokenID: "t", OrgID: "acme", ActingUserID: "user-123", Scopes: fat.SetOf(fat.ScopeDaemonConnect),
		Resource: &fat.Resource{Kind: fat.ResourceDaemon, ID: "daemon-42"}}
	minted, err := fat.Mint()
	require.NoError(t, err)

	for _, org := range []string{"globex", ""} {
		interceptor, err := NewDaemonAuthInterceptor(principalIntrospector{p: principal, machineOrg: org})
		require.NoError(t, err)
		ctx, err := interceptor.authenticate(context.Background(), bearer(minted.Plaintext))
		require.NoError(t, err)
		require.Equal(t, org, auth.GetDaemonOrgIDFromContext(ctx))
		require.Equal(t, "daemon-42", auth.GetDaemonIDFromContext(ctx))
	}
}

// The account's email, when the authority names one, rides the context so the
// gateway can tell the daemon which account it connected as (WhoAmI,
// RegistrationAck). An authority that names none leaves it unset.
func TestDaemonAuthInterceptorCarriesTheAccountEmail(t *testing.T) {
	principal := &fat.Principal{TokenID: "t", ActingUserID: "user-123", Scopes: fat.SetOf(fat.ScopeDaemonConnect)}
	minted, err := fat.Mint()
	require.NoError(t, err)

	interceptor, err := NewDaemonAuthInterceptor(principalIntrospector{p: principal, email: "alice@example.com"})
	require.NoError(t, err)
	ctx, err := interceptor.authenticate(context.Background(), bearer(minted.Plaintext))
	require.NoError(t, err)
	email, _ := auth.GetUserEmailFromContext(ctx)
	require.Equal(t, "alice@example.com", email)

	interceptor, err = NewDaemonAuthInterceptor(principalIntrospector{p: principal})
	require.NoError(t, err)
	ctx, err = interceptor.authenticate(context.Background(), bearer(minted.Plaintext))
	require.NoError(t, err)
	email, _ = auth.GetUserEmailFromContext(ctx)
	require.Empty(t, email)
}

// forge/pkg/accesstoken refuses to mint daemon:connect bound to a non-daemon
// resource, so this principal cannot come from either store today. The
// interceptor still refuses it (defense in depth against a future authority).
func TestDaemonAuthInterceptorRejectsNonDaemonBinding(t *testing.T) {
	interceptor, err := NewDaemonAuthInterceptor(principalIntrospector{p: &fat.Principal{
		TokenID: "t", ActingUserID: "user-123", Scopes: fat.SetOf(fat.ScopeDaemonConnect),
		Resource: &fat.Resource{Kind: fat.ResourceConnector, ID: "c1"},
	}})
	require.NoError(t, err)
	minted, err := fat.Mint()
	require.NoError(t, err)

	_, err = interceptor.authenticate(context.Background(), bearer(minted.Plaintext))
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestDaemonAuthInterceptorRejectsTokenWithoutActingUser(t *testing.T) {
	interceptor, err := NewDaemonAuthInterceptor(principalIntrospector{p: &fat.Principal{
		TokenID: "t", OrgID: "org-1", Scopes: fat.SetOf(fat.ScopeDaemonConnect),
	}})
	require.NoError(t, err)
	minted, err := fat.Mint()
	require.NoError(t, err)

	_, err = interceptor.authenticate(context.Background(), bearer(minted.Plaintext))
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestDaemonAuthInterceptorRevokedIsUnauthenticated(t *testing.T) {
	authority := tokenauthority.NewMemory()
	m, err := authority.MintForUser(context.Background(), tokenauthority.MintRequest{
		UserID: "user-123", Name: "daemon", Scopes: []fat.Scope{fat.ScopeDaemonConnect},
	})
	require.NoError(t, err)
	interceptor, err := NewDaemonAuthInterceptor(authority)
	require.NoError(t, err)

	_, err = interceptor.authenticate(context.Background(), bearer(m.Plaintext))
	require.NoError(t, err)
	require.NoError(t, authority.RevokeForUser(context.Background(), "user-123", m.TokenID))

	// Uncached: the very next connect is refused.
	_, err = interceptor.authenticate(context.Background(), bearer(m.Plaintext))
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestDaemonAuthInterceptorUnknownTokenIsUnauthenticated(t *testing.T) {
	interceptor, err := NewDaemonAuthInterceptor(tokenauthority.NewMemory())
	require.NoError(t, err)
	minted, err := fat.Mint()
	require.NoError(t, err)

	_, err = interceptor.authenticate(context.Background(), bearer(minted.Plaintext))
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

// An unreachable authority is our outage, not a bad credential: the daemon
// must retry rather than discard its token.
func TestDaemonAuthInterceptorOutageIsUnavailable(t *testing.T) {
	authority := tokenauthority.NewMemory()
	token := mintDaemonToken(t, authority, "user-123", nil, fat.ScopeDaemonConnect)
	tokenauthority.SetMemoryUnavailable(authority, true)
	interceptor, err := NewDaemonAuthInterceptor(authority)
	require.NoError(t, err)

	_, err = interceptor.authenticate(context.Background(), bearer(token))
	require.Equal(t, connect.CodeUnavailable, connect.CodeOf(err))
	assertOutageWithheld(t, err, "daemon credential verification unavailable")
}

// refusingAuthority answers every introspection with err.
type refusingAuthority struct{ err error }

func (r refusingAuthority) IntrospectAccount(context.Context, string) (auth.AccessTokenAccount, error) {
	return auth.AccessTokenAccount{}, r.err
}

// The authority answered, and refused for a reason the user must act on. The
// daemon still keeps its token (Unavailable, the same text), but the refusal is
// counted as the user's: a machine that redials is not this server failing. An
// authority that failed, or refused our own request, stays a server fault.
func TestDaemonAuthInterceptorCountsAUsersRefusalAsTheUsers(t *testing.T) {
	minted, err := fat.Mint()
	require.NoError(t, err)
	for name, tc := range map[string]struct {
		err  error
		want svcerr.Class
	}{
		"refused with a reason": {&accesstokenclient.RPCError{Code: "permission_denied", Reason: "org_suspended"}, svcerr.ClassUser},
		"a state with a reason": {&accesstokenclient.RPCError{Code: "failed_precondition", Reason: "org_suspended"}, svcerr.ClassUser},
		"our request refused":   {&accesstokenclient.RPCError{Code: "permission_denied"}, svcerr.ClassServer},
		"our calls limited":     {&accesstokenclient.RPCError{Code: "resource_exhausted"}, svcerr.ClassServer},
		"authority failed":      {&accesstokenclient.RPCError{Code: "internal"}, svcerr.ClassServer},
		"unreachable":           {errors.New("connection refused"), svcerr.ClassServer},
	} {
		t.Run(name, func(t *testing.T) {
			interceptor, err := NewDaemonAuthInterceptor(refusingAuthority{tc.err})
			require.NoError(t, err)
			_, err = interceptor.authenticate(context.Background(), bearer(minted.Plaintext))
			var ce *connect.Error
			require.ErrorAs(t, err, &ce)
			require.Equal(t, connect.CodeUnavailable, ce.Code())
			require.Equal(t, "daemon credential verification unavailable", ce.Message())
			require.Equal(t, tc.want, svcerr.Classify(err))
			require.ErrorIs(t, svcerr.Cause(err), tc.err)
		})
	}
}

// assertOutageWithheld pins what an outage tells the caller: the fixed text,
// and none of the dependency's own error, which stays server-side as the
// cause the "rpc failed" record logs.
func assertOutageWithheld(t *testing.T, err error, want string) {
	t.Helper()
	var ce *connect.Error
	require.ErrorAs(t, err, &ce)
	require.Equal(t, want, ce.Message())
	require.NotContains(t, ce.Message(), tokenauthority.ErrMemoryUnavailable.Error())
	require.ErrorIs(t, svcerr.Cause(err), tokenauthority.ErrMemoryUnavailable)
}

func TestDaemonAuthInterceptorRejectsRetiredPAT(t *testing.T) {
	interceptor, err := NewDaemonAuthInterceptor(tokenauthority.NewMemory())
	require.NoError(t, err)
	_, err = interceptor.authenticate(context.Background(), bearer("rlnt_pat_AbCdEfGhIjKlMnOpQrStUvWxYz123456"))
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestDaemonAuthInterceptorRejectsMissingHeader(t *testing.T) {
	interceptor, err := NewDaemonAuthInterceptor(tokenauthority.NewMemory())
	require.NoError(t, err)
	_, err = interceptor.authenticate(context.Background(), func(string) string { return "" })
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

func TestDaemonAuthInterceptorRejectsInvalidHeader(t *testing.T) {
	interceptor, err := NewDaemonAuthInterceptor(tokenauthority.NewMemory())
	require.NoError(t, err)
	_, err = interceptor.authenticate(context.Background(), func(key string) string {
		if key == "Authorization" {
			return "some-token-without-bearer"
		}
		return ""
	})
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}
