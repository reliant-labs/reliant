package controlplaneroutes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
)

type voiceReplies struct{ got []handlers.VoiceReplyRequest }

func (v *voiceReplies) Reply(_ context.Context, req handlers.VoiceReplyRequest, emit func(handlers.VoiceReplyEvent)) {
	v.got = append(v.got, req)
	emit(handlers.VoiceReplyEvent{Type: "text", Text: "Hi."})
	emit(handlers.VoiceReplyEvent{Type: "done"})
}

// members: u1 is in org-a; asking about org-down fails.
type voiceMembers struct{}

func (voiceMembers) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	if orgID == "org-down" {
		return false, true, errors.New("control plane down")
	}
	return userID == "u1" && orgID == "org-a", true, nil
}

// Only the internal service has a reply made, and only for a member of the org
// the call bills.
func TestVoiceReplyAuthenticationAndWire(t *testing.T) {
	const secret = "internal-shared-test-key"
	token, err := auth.SignInternalServiceToken(secret)
	require.NoError(t, err)
	body := func(user, org string) string {
		return `{"user_id":"` + user + `","org_id":"` + org + `","session_id":"s","reply_id":"r","messages":[{"role":"user","content":"hi"}],"newer_field":1}`
	}
	for _, tt := range []struct {
		name, method, token, body string
		status                    int
	}{
		{"no credential", http.MethodPost, "", body("u1", "org-a"), 401},
		{"a user's credential", http.MethodPost, "ordinary-user-jwt", body("u1", "org-a"), 401},
		{"method", http.MethodGet, token, body("u1", "org-a"), 405},
		{"no messages", http.MethodPost, token, `{"user_id":"u1","org_id":"org-a","session_id":"s","reply_id":"r"}`, 400},
		{"trailing", http.MethodPost, token, body("u1", "org-a") + `{}`, 400},
		{"not a member", http.MethodPost, token, body("u2", "org-a"), 403},
		{"another org", http.MethodPost, token, body("u1", "org-b"), 403},
		{"membership unknown", http.MethodPost, token, body("u1", "org-down"), 503},
		{"member", http.MethodPost, token, body("u1", "org-a"), 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			replies := &voiceReplies{}
			req := httptest.NewRequest(tt.method, VoiceReplyPath, strings.NewReader(tt.body))
			if tt.token != "" {
				req.Header.Set("Authorization", "Bearer "+tt.token)
			}
			w := httptest.NewRecorder()
			NewVoiceReplyHandler(replies, voiceMembers{}, oneKey(t, secret)).ServeHTTP(w, req)
			require.Equal(t, tt.status, w.Code, w.Body.String())
			if tt.status != 200 {
				require.Empty(t, replies.got)
				return
			}
			require.Equal(t, "u1", replies.got[0].UserID)
			events := json.NewDecoder(w.Body)
			for _, want := range []string{"text", "done"} {
				var ev handlers.VoiceReplyEvent
				require.NoError(t, events.Decode(&ev))
				require.Equal(t, want, ev.Type)
			}
		})
	}
}
