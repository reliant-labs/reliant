package controlplaneroutes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/secretexec"
)

type secretExecRedeemStore struct{ calls int }

func (*secretExecRedeemStore) CreateSecretExecTicket(context.Context, core.SecretExecTicket) (bool, error) {
	return false, nil
}
func (*secretExecRedeemStore) SecretExecTicketIssued(context.Context, string) (bool, error) {
	return false, nil
}
func (s *secretExecRedeemStore) RedeemSecretExecTicket(_ context.Context, id, refs, argv string) (*core.SecretExecTicket, error) {
	s.calls++
	return &core.SecretExecTicket{
		ID: id, ApprovalID: "approval", ChatID: "chat", ThreadID: "thread", OwnerUserID: "owner", DaemonID: "daemon",
		RefsSHA256: refs, ArgvSHA256: argv, ScriptSHA256: strings.Repeat("c", 64), RecipientPublicKey: strings.Repeat("A", 43) + "=",
		ExpiresAt: time.Now().UTC().Add(time.Minute),
	}, nil
}

func TestSecretExecRedeemAuthenticationAndWire(t *testing.T) {
	const secret = "internal-shared-test-key"
	token, err := auth.SignInternalServiceToken(secret)
	require.NoError(t, err)
	body := `{"ticket_id":"ticket","refs_sha256":"` + strings.Repeat("a", 64) + `","argv_sha256":"` + strings.Repeat("b", 64) + `"}`
	cases := []struct {
		name, method, token, body string
		status                    int
	}{
		{"missing", http.MethodPost, "", body, 401}, {"user", http.MethodPost, "ordinary-user-jwt", body, 401},
		{"method", http.MethodGet, token, body, 405}, {"unknown", http.MethodPost, token, `{"approver_user_id":"attacker"}`, 400},
		{"trailing", http.MethodPost, token, body + ` {}`, 400}, {"oversize", http.MethodPost, token, strings.Repeat("x", 5000), 400},
		{"bad-digest", http.MethodPost, token, `{"ticket_id":"ticket","refs_sha256":"bad","argv_sha256":"` + strings.Repeat("b", 64) + `"}`, 403},
		{"valid", http.MethodPost, token, body, 200},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			store := &secretExecRedeemStore{}
			h := NewSecretExecRedeemHandler(store, oneKey(t, secret))
			req := httptest.NewRequest(tt.method, secretexec.RedeemPath, strings.NewReader(tt.body))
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
			require.Equal(t, "application/json", w.Header().Get("Content-Type"))
			var out map[string]any
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
			require.ElementsMatch(t, []string{"approver_user_id", "approval_id", "chat_id", "thread_id", "daemon_id", "refs_sha256", "argv_sha256", "script_sha256", "recipient_public_key", "expires_at"}, mapKeys(out))
			require.Equal(t, "owner", out["approver_user_id"])
			require.Equal(t, "daemon", out["daemon_id"])
			_, err := time.Parse(time.RFC3339, out["expires_at"].(string))
			require.NoError(t, err)
			require.NotContains(t, w.Body.String(), "ticket\"", "the ticket id is not echoed")
			require.Equal(t, 1, store.calls)
		})
	}
	// A correct internal token never enables an unconfigured deployment.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, secretexec.RedeemPath, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	NewSecretExecRedeemHandler(&secretExecRedeemStore{}, oneKey(t, "")).ServeHTTP(w, req)
	require.Equal(t, 401, w.Code)
}

func mapKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
