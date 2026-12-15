package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/authn"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// An end-user session token's binding reaches the claims, Verified and the
// context (EndUserID, and the authz binding beside the org's); an app key and
// a person's token bind none.
func TestEndUserBindingReachesTheContext(t *testing.T) {
	p := &fat.Principal{TokenID: "t", OrgID: "acme", ActingUserID: "svc-1", Scopes: fat.SetOf(fat.ScopeRunsRead)}
	for name, tc := range map[string]struct {
		account AccessTokenAccount
		want    string
	}{
		"end-user session": {account: AccessTokenAccount{Principal: p, ServiceAccount: true, EndUserID: "eu-1"}, want: "eu-1"},
		"app key":          {account: AccessTokenAccount{Principal: p, ServiceAccount: true}},
		"a person's token": {account: AccessTokenAccount{Principal: p}},
	} {
		t.Run(name, func(t *testing.T) {
			claims, principal, err := ClaimsForAccessToken(context.Background(), accountStub{tc.account}, "rlat_x")
			if err != nil {
				t.Fatalf("ClaimsForAccessToken: %v", err)
			}
			v := VerifiedAccessToken(claims, principal, authn.ChannelAuthorization)
			got, ok := v.EndUserID()
			if got != tc.want || ok != (tc.want != "") {
				t.Fatalf("Verified.EndUserID = %q %v, want %q", got, ok, tc.want)
			}
			ctx := v.Bind(context.Background())
			if got, _ := EndUserID(ctx); got != tc.want {
				t.Fatalf("EndUserID(ctx) = %q, want %q", got, tc.want)
			}
			// The authz binding: the service account's chat of another end
			// user is refused only to the bound credential.
			other := &core.Chat{ID: "c", UserID: "svc-1", EndUserID: strPtr("eu-2")}
			if refused := !authz.CanOwnChat(authz.WithMembership(ctx, authz.NoOrgs{}), "svc-1", other); refused != (tc.want != "") {
				t.Fatalf("authz refused another end user's chat: %v, want %v", refused, tc.want != "")
			}
		})
	}
}

func strPtr(s string) *string { return &s }

// A binding on a token that does not act as a service account fails closed:
// an invalid credential, not a service account's nor a person's.
func TestEndUserBindingWithoutServiceAccountIsInvalid(t *testing.T) {
	p := &fat.Principal{TokenID: "t", OrgID: "acme", ActingUserID: "person-1", Scopes: fat.SetOf(fat.ScopeReliantAPI)}
	_, _, err := ClaimsForAccessToken(context.Background(),
		accountStub{AccessTokenAccount{Principal: p, EndUserID: "eu-1"}}, "rlat_x")
	if !errors.Is(err, ErrInvalidToken) || !IsCredentialRejection(err) {
		t.Fatalf("err = %v, want an invalid-token rejection", err)
	}
}

// Claims built by hand for a credential that is not a service account's
// access token never bind an end user.
func TestOnlyAServiceAccountTokenBindsAnEndUser(t *testing.T) {
	v := &Verified{Claims: &JWTClaims{Sub: "u", Credential: CredentialSession, EndUserID: "eu-1", ServiceAccount: true}}
	if _, ok := v.EndUserID(); ok {
		t.Fatal("a session bound an end user")
	}
	if _, ok := EndUserID(v.Bind(context.Background())); ok {
		t.Fatal("Bind bound an end user for a session")
	}
}

// The HTTP middleware has no route an end user may call: an end-user session
// token is refused 403 end_user_session_not_allowed.
func TestRequireAuthOrAccessTokenRefusesEndUserSessions(t *testing.T) {
	session := mustMint(t)
	in := tokenAccounts{session: {
		Principal:      &fat.Principal{TokenID: "s", ActingUserID: "svc-1", Scopes: fat.SetOf(fat.ScopeReliantAPI)},
		ServiceAccount: true, EndUserID: "eu-1",
	}}
	srv := httptest.NewServer(newAPIKeyMiddleware(t).RequireAuthOrAccessToken(in)(echoUserHandler(t)))
	defer srv.Close()
	if code, body := doGet(t, srv.URL, session); code != http.StatusForbidden || !strings.Contains(body, ReasonEndUserSessionNotAllowed) {
		t.Fatalf("end-user session: %d %q, want 403 %s", code, body, ReasonEndUserSessionNotAllowed)
	}
}
