package accesstokenclient

import (
	"context"
	"testing"
	"time"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"

	"github.com/reliant-labs/reliant/internal/auth"
)

// IntrospectAccount reads serviceAccount (control-plane's
// IntrospectResponse.service_account, field 14) from the same response: true
// only when the control plane says so, and false from one that predates it.
func TestIntrospectAccount_DecodesServiceAccount(t *testing.T) {
	for name, tc := range map[string]struct {
		extra string
		want  bool
	}{
		"service account":     {extra: `,"serviceAccount":true`, want: true},
		"a person, named":     {extra: `,"serviceAccount":false`, want: false},
		"older control plane": {extra: ``, want: false},
		"null is not a yes":   {extra: `,"serviceAccount":null`, want: false},
	} {
		t.Run(name, func(t *testing.T) {
			srv := fakeCP(t, func(string, map[string]any) (int, string) {
				return 200, `{"active":true,"tokenId":"tok-1","orgId":"acme","actingUserId":"svc-1","scopes":["runs:start"]` + tc.extra + `}`
			})
			defer srv.Close()

<<<<<<< HEAD
			a, err := New(Deps{BaseURL: srv.URL, Sign: sign}).IntrospectAccount(context.Background(), liveToken)
=======
			a, err := New(Deps{BaseURL: srv.URL, Sign: sign, HTTPClient: srv.Client()}).IntrospectAccount(context.Background(), liveToken)
>>>>>>> origin/main
			if err != nil {
				t.Fatalf("IntrospectAccount: %v", err)
			}
			if a.ServiceAccount != tc.want || a.Principal == nil || a.Principal.ActingUserID != "svc-1" {
				t.Fatalf("got service account %v principal %+v, want %v / svc-1", a.ServiceAccount, a.Principal, tc.want)
			}
		})
	}
}

// accountIntrospector is an inner that names the account, as *Client does.
type accountIntrospector struct {
	calls   int
	account auth.AccessTokenAccount
}

func (a *accountIntrospector) Introspect(ctx context.Context, token string) (*fat.Principal, error) {
	acc, err := a.IntrospectAccount(ctx, token)
	return acc.Principal, err
}

func (a *accountIntrospector) IntrospectAccount(context.Context, string) (auth.AccessTokenAccount, error) {
	a.calls++
	return a.account, nil
}

// The cache keeps the whole account: a cached answer still says the token is
// a service account's, through Introspect and IntrospectAccount alike, with
// one round trip for both.
func TestCachedIntrospector_CarriesServiceAccount(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	inner := &accountIntrospector{account: auth.AccessTokenAccount{
		Principal: &fat.Principal{TokenID: "t", ActingUserID: "svc-1"}, ServiceAccount: true,
	}}
	c := NewCachedIntrospector(inner)
	c.now = func() time.Time { return now }

	for i := 0; i < 3; i++ {
		a, err := c.IntrospectAccount(context.Background(), liveToken)
		if err != nil || !a.ServiceAccount || a.Principal.ActingUserID != "svc-1" {
			t.Fatalf("call %d: account %+v err %v, want the service account", i, a, err)
		}
		if p, err := c.Introspect(context.Background(), liveToken); err != nil || p.TokenID != "t" {
			t.Fatalf("call %d: Introspect %+v err %v", i, p, err)
		}
	}
	if inner.calls != 1 {
		t.Fatalf("inner called %d times within TTL, want 1", inner.calls)
	}

	// The account becomes a person's (or the key is reissued); once the TTL
	// lapses the cache answers what the authority now says.
	inner.account.ServiceAccount = false
	now = now.Add(CacheTTL)
	if a, err := c.IntrospectAccount(context.Background(), liveToken); err != nil || a.ServiceAccount {
		t.Fatalf("after CacheTTL: account %+v err %v, want a person's", a, err)
	}
}
