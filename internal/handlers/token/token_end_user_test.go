// Copyright (c) 2026 Reliant Labs
package token

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
)

// A Reliant Engine end-user session token can never be exchanged for a
// broader token, nor fetch a git token: the two TokenService rpcs that read
// their own bearer (auth_required: false) refuse it, every scope asked
// included. (Every other TokenService rpc is refused it by the API's
// end-user allowlist: interceptors.TestEndUserSessionReachesOnlyItsAllowlist.)
func TestEndUserSessionTokenCannotBeExchanged(t *testing.T) {
	ctx := context.Background()
	authority := tokenauthority.NewMemory()
	key, err := tokenauthority.MintMemoryServiceAccountKey(authority, "acme", "svc-1", fat.ScopeRunsStart, fat.ScopeRunsRead)
	if err != nil {
		t.Fatal(err)
	}
	session, err := authority.ExchangeEndUserSessionToken(ctx, tokenauthority.EndUserSessionRequest{
		SubjectTokenID: key.TokenID, OrgID: "acme", EndUserID: "eu-1",
		Scopes: []fat.Scope{fat.ScopeRunsRead, fat.ScopeApprovalsDecide, fat.ScopeQuestionsAnswer},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc := newTokenService(t, authority, TokenControlPlane{Issuer: testControlPlane})

	for _, scopes := range [][]string{nil, {"deploy:read"}, {"reliant:api"}, {"runs:read"}} {
		_, err := svc.ExchangeToken(ctx, exchangeReq(session.Plaintext, &reliantv1.ExchangeTokenRequest{
			Audience: testControlPlane, Scopes: scopes,
		}))
		if code := svcerr.Code(err); code != connect.CodePermissionDenied {
			t.Fatalf("ExchangeToken(%v) with an end-user session = %v (%v), want PermissionDenied", scopes, code, err)
		}
	}
	if _, err := svc.GetGitToken(ctx, gitReq(session.Plaintext, "")); svcerr.Code(err) != connect.CodePermissionDenied {
		t.Fatalf("GetGitToken with an end-user session = %v, want PermissionDenied", err)
	}
	// Nor the app key it came from.
	if _, err := svc.ExchangeToken(ctx, exchangeReq(key.Plaintext, &reliantv1.ExchangeTokenRequest{
		Audience: testControlPlane,
	})); svcerr.Code(err) != connect.CodePermissionDenied {
		t.Fatalf("ExchangeToken with the app key = %v, want PermissionDenied", err)
	}
}
