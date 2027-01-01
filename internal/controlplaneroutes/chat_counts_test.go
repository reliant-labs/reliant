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
	"github.com/reliant-labs/reliant/internal/store"
)

type chatCountStore struct {
	calls    int
	users    []string
	from, to time.Time
}

func (s *chatCountStore) CountChatsByUserAndOrigin(_ context.Context, userIDs []string, from, to time.Time) ([]store.ChatOriginCount, error) {
	s.calls++
	s.users, s.from, s.to = userIDs, from, to
	return []store.ChatOriginCount{{UserID: "u1", Origin: 1, Chats: 3}, {UserID: "u1", Origin: 2, Chats: 5}, {UserID: "u2", Origin: 0, Chats: 1}}, nil
}

// Only the internal service counts people's chats, for named people and a
// bounded range.
func TestChatCountsAuthenticationAndWire(t *testing.T) {
	const secret = "internal-shared-test-key"
	token, err := auth.SignInternalServiceToken(secret)
	require.NoError(t, err)
	body := `{"user_ids":["u1","u2"],"start_time":"2026-12-19T05:00:00Z","end_time":"2026-12-26T05:00:00Z"}`
	many := `{"user_ids":["u"` + strings.Repeat(`,"u"`, chatCountsMaxUsers) + `],"start_time":"2026-12-19T05:00:00Z","end_time":"2026-12-26T05:00:00Z"}`
	for _, tt := range []struct {
		name, method, token, body string
		status                    int
	}{
		{"missing", http.MethodPost, "", body, 401}, {"user", http.MethodPost, "ordinary-user-jwt", body, 401},
		{"method", http.MethodGet, token, body, 405}, {"unknown field", http.MethodPost, token, `{"user_ids":["u1"],"org_id":"x"}`, 400},
		{"nobody", http.MethodPost, token, `{"user_ids":[],"start_time":"2026-12-19T05:00:00Z","end_time":"2026-12-26T05:00:00Z"}`, 400},
		{"too many", http.MethodPost, token, many, 400},
		{"no range", http.MethodPost, token, `{"user_ids":["u1"]}`, 400},
		{"reversed", http.MethodPost, token, `{"user_ids":["u1"],"start_time":"2026-12-26T05:00:00Z","end_time":"2026-12-19T05:00:00Z"}`, 400},
		{"too long", http.MethodPost, token, `{"user_ids":["u1"],"start_time":"2020-01-01T00:00:00Z","end_time":"2026-12-19T05:00:00Z"}`, 400},
		{"trailing", http.MethodPost, token, body + ` {}`, 400},
		{"valid", http.MethodPost, token, body, 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := &chatCountStore{}
			req := httptest.NewRequest(tt.method, ChatCountsPath, strings.NewReader(tt.body))
			if tt.token != "" {
				req.Header.Set("Authorization", "Bearer "+tt.token)
			}
			w := httptest.NewRecorder()
			NewChatCountsHandler(store, oneKey(t, secret)).ServeHTTP(w, req)
			require.Equal(t, tt.status, w.Code, w.Body.String())
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			if tt.status != 200 {
				require.Zero(t, store.calls)
				return
			}
			require.Equal(t, []string{"u1", "u2"}, store.users)
			require.Equal(t, time.Date(2026, 12, 19, 5, 0, 0, 0, time.UTC), store.from)
			require.Equal(t, time.Date(2026, 12, 26, 5, 0, 0, 0, time.UTC), store.to)
			var out chatCountsResponse
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
			require.Equal(t, []chatCountsRow{{"u1", "user", 3}, {"u1", "automation", 5}, {"u2", "unknown", 1}}, out.Rows)
		})
	}
	// No secret configured: nothing is served, whatever is presented.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, ChatCountsPath, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	NewChatCountsHandler(&chatCountStore{}, oneKey(t, "")).ServeHTTP(w, req)
	require.Equal(t, 401, w.Code)
}
