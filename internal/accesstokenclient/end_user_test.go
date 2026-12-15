package accesstokenclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/auth"
)

// The Introspect JSON wire pins endUserId (control-plane's
// IntrospectResponse.end_user_id, field 15): an end-user session token's
// binding, carried with its service account. A binding on a token that is no
// service account's is a shape control-plane never sends: not live.
func TestIntrospectAccount_DecodesEndUserID(t *testing.T) {
	for name, tc := range map[string]struct {
		extra       string
		wantEndUser string
		inactive    bool
	}{
		"end-user session token":          {extra: `,"serviceAccount":true,"endUserId":"eu-1"`, wantEndUser: "eu-1"},
		"app key: no binding":             {extra: `,"serviceAccount":true`},
		"empty binding is none":           {extra: `,"serviceAccount":true,"endUserId":""`},
		"older control plane":             {extra: ``},
		"binding without service account": {extra: `,"endUserId":"eu-1"`, inactive: true},
	} {
		t.Run(name, func(t *testing.T) {
			srv := fakeCP(t, func(string, map[string]any) (int, string) {
				return 200, `{"active":true,"tokenId":"tok-1","orgId":"acme","actingUserId":"svc-1","scopes":["runs:read"]` + tc.extra + `}`
			})
			defer srv.Close()

			a, err := New(Deps{BaseURL: srv.URL, Sign: sign}).IntrospectAccount(context.Background(), liveToken)
			if tc.inactive {
				if !errors.Is(err, ErrInactive) {
					t.Fatalf("IntrospectAccount = %+v, %v; want ErrInactive", a, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("IntrospectAccount: %v", err)
			}
			if a.EndUserID != tc.wantEndUser {
				t.Fatalf("EndUserID = %q, want %q", a.EndUserID, tc.wantEndUser)
			}
		})
	}
}

// The cache keeps the binding with the account.
func TestCachedIntrospector_CarriesEndUserID(t *testing.T) {
	inner := &accountIntrospector{account: auth.AccessTokenAccount{
		Principal: &fat.Principal{TokenID: "t", ActingUserID: "svc-1"}, ServiceAccount: true, EndUserID: "eu-1",
	}}
	c := NewCachedIntrospector(inner)
	for i := 0; i < 2; i++ {
		if a, err := c.IntrospectAccount(context.Background(), liveToken); err != nil || a.EndUserID != "eu-1" {
			t.Fatalf("call %d: %+v %v", i, a, err)
		}
	}
	if inner.calls != 1 {
		t.Fatalf("inner called %d times, want 1", inner.calls)
	}
}

// ExchangeEndUserSessionToken speaks the fixed wire: the request's protojson
// names (ttl as a Duration string), and the response's.
func TestExchangeEndUserSessionToken_Wire(t *testing.T) {
	var got map[string]any
	srv := fakeCP(t, func(method string, body map[string]any) (int, string) {
		if method != "ExchangeEndUserSessionToken" {
			t.Fatalf("method %s", method)
		}
		got = body
		return 200, `{"tokenId":"tok-s","secret":"` + liveToken + `","displayPrefix":"rlat_A1b2",` +
			`"expiresAt":"2030-01-01T01:00:00Z","scopes":["runs:read","approvals:decide"],"endUserId":"eu-1"}`
	})
	defer srv.Close()

	s, err := New(Deps{BaseURL: srv.URL, Sign: sign}).ExchangeEndUserSessionToken(context.Background(), EndUserSessionRequest{
		SubjectTokenID: "tok-app", OrgID: "acme", EndUserID: "eu-1",
		Scopes: []fat.Scope{fat.ScopeRunsRead, fat.ScopeApprovalsDecide}, TTL: 90 * time.Minute / 2,
	})
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	want := map[string]any{"subjectTokenId": "tok-app", "orgId": "acme", "endUserId": "eu-1",
		"scopes": []any{"runs:read", "approvals:decide"}, "ttl": "2700s"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("request body = %v, want %v", got, want)
	}
	if s.TokenID != "tok-s" || s.Plaintext != liveToken || s.DisplayPrefix != "rlat_A1b2" || s.EndUserID != "eu-1" ||
		!s.ExpiresAt.Equal(time.Date(2030, 1, 1, 1, 0, 0, 0, time.UTC)) || len(s.Scopes) != 2 {
		t.Fatalf("session = %+v", s)
	}

	// No ttl: the field is left out (control-plane's default, 1h).
	if _, err := New(Deps{BaseURL: srv.URL, Sign: sign}).ExchangeEndUserSessionToken(context.Background(), EndUserSessionRequest{
		SubjectTokenID: "tok-app", OrgID: "acme", EndUserID: "eu-1", Scopes: []fat.Scope{fat.ScopeRunsRead},
	}); err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if _, ok := got["ttl"]; ok {
		t.Fatalf("an unset ttl was sent: %v", got)
	}
}

// A token bound to anyone but the end user asked for never reaches the
// caller, nor does one with no expiry.
func TestExchangeEndUserSessionToken_RefusesAWrongAnswer(t *testing.T) {
	for name, out := range map[string]string{
		"another end user": `{"tokenId":"t","secret":"` + liveToken + `","expiresAt":"2030-01-01T00:00:00Z","endUserId":"eu-2"}`,
		"no expiry":        `{"tokenId":"t","secret":"` + liveToken + `","endUserId":"eu-1"}`,
		"malformed secret": `{"tokenId":"t","secret":"nope","expiresAt":"2030-01-01T00:00:00Z","endUserId":"eu-1"}`,
	} {
		t.Run(name, func(t *testing.T) {
			srv := fakeCP(t, func(string, map[string]any) (int, string) { return 200, out })
			defer srv.Close()
			s, err := New(Deps{BaseURL: srv.URL, Sign: sign}).ExchangeEndUserSessionToken(context.Background(),
				EndUserSessionRequest{SubjectTokenID: "a", OrgID: "acme", EndUserID: "eu-1", Scopes: []fat.Scope{fat.ScopeRunsRead}})
			if err == nil || s.Plaintext != "" {
				t.Fatalf("got %+v, %v; want a refusal", s, err)
			}
		})
	}
}

// An older control plane (Unimplemented, or the 404 of an unknown procedure)
// is FailedPrecondition, never a credential rejection; control-plane's
// refusals keep their code and reason.
func TestEndUserRPCErrors(t *testing.T) {
	cases := map[string]struct {
		status     int
		body       string
		reason     string
		wantCode   connect.Code
		wantReason string
	}{
		"unimplemented":    {status: 501, body: `{"code":"unimplemented","message":"no"}`, wantCode: connect.CodeFailedPrecondition},
		"404":              {status: 404, body: `404 page not found`, wantCode: connect.CodeFailedPrecondition},
		"subject inactive": {status: 403, body: `{"code":"permission_denied","message":"x"}`, reason: ReasonSubjectInactive, wantCode: connect.CodePermissionDenied, wantReason: ReasonSubjectInactive},
		"session cannot mint": {status: 403, body: `{"code":"permission_denied","message":"x"}`, reason: ReasonSessionTokenCannotMint,
			wantCode: connect.CodePermissionDenied, wantReason: ReasonSessionTokenCannotMint},
		"bad scope": {status: 400, body: `{"code":"invalid_argument","message":"x"}`, wantCode: connect.CodeInvalidArgument},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv := fakeCPWithReason(t, tc.status, tc.body, tc.reason)
			defer srv.Close()
			c := New(Deps{BaseURL: srv.URL, Sign: sign})
			_, err := c.ExchangeEndUserSessionToken(context.Background(),
				EndUserSessionRequest{SubjectTokenID: "a", OrgID: "acme", EndUserID: "eu-1", Scopes: []fat.Scope{fat.ScopeRunsRead}})
			_, revokeErr := c.RevokeEndUserTokens(context.Background(), "acme", "eu-1")
			for _, e := range []error{err, revokeErr} {
				if got := svcerr.Code(e); got != tc.wantCode {
					t.Fatalf("code = %v (%v), want %v", got, e, tc.wantCode)
				}
				if auth.IsCredentialRejection(e) {
					t.Fatalf("%v is a credential rejection", e)
				}
				if tc.wantCode == connect.CodeFailedPrecondition && !errors.Is(e, ErrEndUserTokensUnsupported) {
					t.Fatalf("%v is not ErrEndUserTokensUnsupported", e)
				}
				if reason, _ := svcerr.ReasonOf(e); reason != tc.wantReason {
					t.Fatalf("reason = %q, want %q", reason, tc.wantReason)
				}
			}
		})
	}
}

// RevokeEndUserTokens sends the org and the end user and reads the int64
// count protojson writes as a string.
func TestRevokeEndUserTokens_Wire(t *testing.T) {
	var got map[string]any
	srv := fakeCP(t, func(method string, body map[string]any) (int, string) {
		if method != "RevokeEndUserTokens" {
			t.Fatalf("method %s", method)
		}
		got = body
		return 200, `{"revokedCount":"3"}`
	})
	defer srv.Close()
	n, err := New(Deps{BaseURL: srv.URL, Sign: sign}).RevokeEndUserTokens(context.Background(), "acme", "eu-1")
	if err != nil || n != 3 {
		t.Fatalf("Revoke = %d, %v", n, err)
	}
	if want := map[string]any{"orgId": "acme", "endUserId": "eu-1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("body = %v, want %v", got, want)
	}
}

// fakeCPWithReason answers every call with status and body, and the svcerr
// reason header control-plane sets on a refusal.
func fakeCPWithReason(t *testing.T, status int, body, reason string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if reason != "" {
			w.Header().Set("x-forge-error-reason", reason)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}
