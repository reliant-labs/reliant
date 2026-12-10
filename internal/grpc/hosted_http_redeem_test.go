package grpc

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/hosteduse"
	"github.com/stretchr/testify/require"
)

type redeemStore struct{ calls int }

func (*redeemStore) GetRunDefinitionProvenance(context.Context, string) (*core.RunDefinitionProvenance, error) {
	return &core.RunDefinitionProvenance{}, nil
}
func (*redeemStore) CreateHostedHTTPActionTicket(context.Context, core.HostedHTTPActionTicket) (bool, error) {
	return false, nil
}
func (s *redeemStore) RedeemHostedHTTPActionTicket(_ context.Context, id, grant, digest string) (*core.HostedHTTPActionTicket, error) {
	s.calls++
	return &core.HostedHTTPActionTicket{ID: id, GrantID: grant, RequestSHA256: digest, OwnerUserID: "owner", ProjectID: "project", WorkflowID: "runtime-per-fire", WorkflowName: "trader-bot", NodeID: "fixed-node", ExpiresAt: time.Now().UTC().Add(time.Minute)}, nil
}

func TestHostedRedeemAuthenticationAndWire(t *testing.T) {
	const secret = "internal-shared-test-key"
	token, err := auth.SignInternalServiceToken(secret)
	require.NoError(t, err)
	body := `{"ticket_id":"ticket","grant_id":"grant","request_sha256":"` + strings.Repeat("a", 64) + `"}`
	cases := []struct {
		name, method, token, body string
		status                    int
	}{
		{"missing", http.MethodPost, "", body, 401}, {"user", http.MethodPost, "ordinary-user-jwt", body, 401},
		{"method", http.MethodGet, token, body, 405}, {"unknown", http.MethodPost, token, `{"owner_user_id":"attacker"}`, 400},
		{"trailing", http.MethodPost, token, body + ` {}`, 400}, {"oversize", http.MethodPost, token, strings.Repeat("x", 5000), 400},
		{"bad-digest", http.MethodPost, token, `{"ticket_id":"ticket","grant_id":"grant","request_sha256":"bad"}`, 403},
		{"valid", http.MethodPost, token, body, 200},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			store := &redeemStore{}
			h := NewHostedHTTPRedeemHandler(store, secret)
			req := httptest.NewRequest(tt.method, "/internal/hosted-http/redeem", strings.NewReader(tt.body))
			if tt.token != "" {
				req.Header.Set("Authorization", "Bearer "+tt.token)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			require.Equal(t, tt.status, w.Code)
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			if tt.status != 200 {
				require.Zero(t, store.calls)
				return
			}
			var out hosteduse.Metadata
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
			require.Equal(t, "owner", out.OwnerUserID)
			require.Equal(t, "runtime-per-fire", out.RunID)
			require.Equal(t, "runtime-per-fire", out.WorkflowID)
			require.NotContains(t, w.Body.String(), "request_sha256")
			require.Equal(t, 1, store.calls)
		})
	}
	// A correct internal token never enables an unconfigured deployment.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/internal/hosted-http/redeem", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	NewHostedHTTPRedeemHandler(&redeemStore{}, "").ServeHTTP(w, req)
	require.Equal(t, 401, w.Code)
}

func TestHostedRedeemJWTClaimRestrictions(t *testing.T) {
	now := time.Now()
	for _, kind := range []string{"wrong-key", "wrong-role", "wrong-subject", "wrong-issuer", "wrong-audience", "no-exp", "expired", "future", "long-lived", "hs512"} {
		t.Run(kind, func(t *testing.T) {
			claims := jwt.MapClaims{"sub": auth.InternalServiceSubject, "role": auth.InternalServiceRole, "iss": "control-plane", "aud": "authenticated", "iat": now.Unix(), "exp": now.Add(time.Minute).Unix()}
			key := "secret"
			alg := jwt.SigningMethodHS256
			switch kind {
			case "wrong-key":
				key = "other"
			case "wrong-role":
				claims["role"] = "user"
			case "wrong-subject":
				claims["sub"] = "user"
			case "wrong-issuer":
				claims["iss"] = "other"
			case "wrong-audience":
				claims["aud"] = "other"
			case "no-exp":
				delete(claims, "exp")
			case "expired":
				claims["exp"] = now.Add(-time.Minute).Unix()
			case "future":
				claims["iat"] = now.Add(time.Minute).Unix()
			case "long-lived":
				claims["exp"] = now.Add(time.Hour).Unix()
			case "hs512":
				alg = jwt.SigningMethodHS512
			}
			token, err := jwt.NewWithClaims(alg, claims).SignedString([]byte(key))
			require.NoError(t, err)
			require.False(t, validHostedRedeemBearer("Bearer "+token, "secret"))
		})
	}
}

// provenanceStore redeems a secret-resolve ticket (no grant) for a run whose
// root recorded the given source.
type provenanceStore struct {
	redeemStore
	prov    *core.RunDefinitionProvenance
	provErr error
}

func (s *provenanceStore) GetRunDefinitionProvenance(context.Context, string) (*core.RunDefinitionProvenance, error) {
	return s.prov, s.provErr
}

func redeemSecretTicket(t *testing.T, store hosteduse.Store) (int, map[string]any) {
	t.Helper()
	const secret = "internal-shared-test-key"
	token, err := auth.SignInternalServiceToken(secret)
	require.NoError(t, err)
	body := `{"ticket_id":"ticket","request_sha256":"` + strings.Repeat("a", 64) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/internal/hosted-http/redeem", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	NewHostedHTTPRedeemHandler(store, secret).ServeHTTP(w, req)
	var out map[string]any
	if w.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
	}
	return w.Code, out
}

// The redeemed identity of a secret-resolve ticket names the run's definition
// in the field names the control plane reads, from the run's own record.
func TestHostedRedeemOfASecretTicketCarriesTheRunsRootIdentity(t *testing.T) {
	digest := "wfc1:" + strings.Repeat("ab", 32)
	code, got := redeemSecretTicket(t, &provenanceStore{prov: &core.RunDefinitionProvenance{
		Recorded: true, Ref: "trader-bot", Source: "project", ShadowKnown: true, Path: ".reliant/workflows/trader-bot.yaml", ClosureDigest: digest,
	}})
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "project", got["root_source"])
	require.Equal(t, ".reliant/workflows/trader-bot.yaml", got["root_ref"])
	require.Equal(t, ".reliant/workflows/trader-bot.yaml", got["root_path"])
	require.Equal(t, digest, got["closure_digest"])
	require.Equal(t, false, got["shadowed"])
	require.Equal(t, false, got["children_shadowed"])
	require.Equal(t, "owner", got["owner_user_id"])

	code, got = redeemSecretTicket(t, &provenanceStore{prov: &core.RunDefinitionProvenance{
		Recorded: true, Source: "user", ShadowKnown: true, DraftID: "d-1", ShadowedChildren: true,
	}})
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "account", got["root_source"])
	require.Equal(t, "d-1", got["root_ref"])
	require.Equal(t, true, got["shadowed"])
	require.Equal(t, true, got["children_shadowed"])
	require.NotContains(t, got, "closure_digest", "a run with no digest sends none")
}

// A run with no recorded source is refused (the ticket is not redeemed into an
// identity the controller could match an entry against), and so is one whose
// record cannot be read.
func TestHostedRedeemOfASecretTicketFailsClosedWithoutASource(t *testing.T) {
	for name, store := range map[string]*provenanceStore{
		"NULL source":               {prov: &core.RunDefinitionProvenance{}},
		"recorded before the marks": {prov: &core.RunDefinitionProvenance{Recorded: true, Source: "user"}},
		"unreadable":                {provErr: context.DeadlineExceeded},
	} {
		t.Run(name, func(t *testing.T) {
			code, got := redeemSecretTicket(t, store)
			require.NotEqual(t, http.StatusOK, code)
			require.Nil(t, got)
		})
	}
}
