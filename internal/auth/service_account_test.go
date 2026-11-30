package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/authn"
)

// accountStub names the account, as every production introspector does.
type accountStub struct{ account AccessTokenAccount }

func (a accountStub) Introspect(context.Context, string) (*fat.Principal, error) {
	return a.account.Principal, nil
}

func (a accountStub) IntrospectAccount(context.Context, string) (AccessTokenAccount, error) {
	return a.account, nil
}

// ClaimsForAccessToken carries the authority's service-account answer to the
// claims, and Bind to the context; an introspector that names no account
// names no service account.
func TestClaimsForAccessTokenCarriesServiceAccount(t *testing.T) {
	p := &fat.Principal{TokenID: "t", ActingUserID: "svc-1", Scopes: fat.SetOf(fat.ScopeRunsStart)}
	for name, tc := range map[string]struct {
		in   AccessTokenIntrospector
		want bool
	}{
		"service account":          {in: accountStub{AccessTokenAccount{Principal: p, ServiceAccount: true}}, want: true},
		"a person's token":         {in: accountStub{AccessTokenAccount{Principal: p}}},
		"principal-only authority": {in: fixedIntrospector{p}},
	} {
		t.Run(name, func(t *testing.T) {
			claims, principal, err := ClaimsForAccessToken(context.Background(), tc.in, "rlat_x")
			if err != nil {
				t.Fatalf("ClaimsForAccessToken: %v", err)
			}
			if claims.ServiceAccount != tc.want {
				t.Fatalf("claims.ServiceAccount = %v, want %v", claims.ServiceAccount, tc.want)
			}
			v := VerifiedAccessToken(claims, principal, authn.ChannelAuthorization)
			if v.IsServiceAccount() != tc.want || IsServiceAccount(v.Bind(context.Background())) != tc.want {
				t.Fatalf("Verified/Bind lost the service account (want %v)", tc.want)
			}
		})
	}
}

// A non-token credential never binds as a service account, whatever its
// claims say.
func TestOnlyAnAccessTokenBindsAsAServiceAccount(t *testing.T) {
	v := &Verified{Claims: &JWTClaims{Sub: "u", Credential: CredentialSession, ServiceAccount: true}}
	if v.IsServiceAccount() || IsServiceAccount(v.Bind(context.Background())) {
		t.Fatal("a session bound as a service account")
	}
}

// The HTTP middleware has no allowlisted route: a service account is refused
// 403 person_required, a person's token with the same scopes is admitted.
func TestRequireAuthOrAccessTokenRefusesServiceAccounts(t *testing.T) {
	sa, person := mustMint(t), mustMint(t)
	p := func(user string) *fat.Principal {
		return &fat.Principal{TokenID: user, ActingUserID: user, Scopes: fat.SetOf(fat.ScopeReliantAPI)}
	}
	in := tokenAccounts{
		sa:     {Principal: p("svc-1"), ServiceAccount: true},
		person: {Principal: p("person-1")},
	}
	srv := httptest.NewServer(newAPIKeyMiddleware(t).RequireAuthOrAccessToken(in)(echoUserHandler(t)))
	defer srv.Close()

	if code, body := doGet(t, srv.URL, sa); code != http.StatusForbidden || !strings.Contains(body, ReasonPersonRequired) {
		t.Fatalf("service account: %d %q, want 403 person_required", code, body)
	}
	if code, body := doGet(t, srv.URL, person); code != http.StatusOK || body != "person-1 machine=true" {
		t.Fatalf("person: %d %q", code, body)
	}
}

type tokenAccounts map[string]AccessTokenAccount

func (m tokenAccounts) Introspect(ctx context.Context, token string) (*fat.Principal, error) {
	a, err := m.IntrospectAccount(ctx, token)
	return a.Principal, err
}

func (m tokenAccounts) IntrospectAccount(_ context.Context, token string) (AccessTokenAccount, error) {
	if a, ok := m[token]; ok {
		return a, nil
	}
	return AccessTokenAccount{}, ErrAccessTokenInactive
}
