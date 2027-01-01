package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/session"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/signedin"
	"github.com/stretchr/testify/require"
)

func TestSessionNativeHandoffBearer(t *testing.T) {
	b := handoffBroker(t, true)
	ctx := context.Background()
	jwt := "e30." + base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"alice","email":"alice@example.com","name":"Alice"}`)) + ".sig"
	create := func(meta session.Meta, expiry time.Time) string {
		t.Helper()
		issued, err := b.sessions.Create(ctx, session.Tokens{AccessToken: jwt, Expiry: expiry}, meta)
		require.NoError(t, err)
		return issued.ID
	}
	future := time.Now().Add(time.Hour)
	native := create(session.Meta{Subject: "alice", Channel: session.ChannelHandoff, Approver: "handle"}, future)
	browser := create(session.Meta{Subject: "alice"}, future)
	webHandoff := create(session.Meta{Subject: "alice", Channel: session.ChannelHandoff}, future)
	mismatch := create(session.Meta{Subject: "bob", Channel: session.ChannelHandoff, Approver: "handle"}, future)
	expired := create(session.Meta{Subject: "alice", Channel: session.ChannelHandoff, Approver: "handle"}, time.Now().Add(-time.Hour))
	revoked := create(session.Meta{Subject: "alice", Channel: session.ChannelHandoff, Approver: "handle"}, future)
	_, _, err := b.sessions.Revoke(ctx, revoked)
	require.NoError(t, err)
	seen := 0
	b.accounts = func(context.Context, string) (*controlplane.Account, error) {
		return &controlplane.Account{ID: "account", ExternalID: "alice"}, nil
	}
	b.sessionSeen = func(context.Context, string, string, signedin.AccountFunc) { seen++ }
	for _, tc := range []struct {
		name, bearer, cookie string
		authenticated        bool
		subject              string
		observed             int
	}{
		{"native", native, "", true, "alice", 0},
		{"browser bearer", browser, "", false, "", 0},
		{"web handoff bearer", webHandoff, "", false, "", 0},
		{"subject mismatch", mismatch, "", false, "", 0},
		{"expired", expired, "", false, "", 0},
		{"revoked", revoked, "", false, "", 0},
		{"invalid", "fs_invalid", "", false, "", 0},
		{"raw token", jwt, "", false, "", 0},
		{"cookie takes precedence", native, browser, true, "alice", 1},
		{"invalid cookie takes precedence", native, "invalid", false, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seen = 0
			req := httptest.NewRequest(http.MethodGet, "/auth/session", nil)
			req.Header.Set("Authorization", "Bearer "+tc.bearer)
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: b.sessionCookie(), Value: tc.cookie})
			}
			rec := httptest.NewRecorder()
			b.handleSession(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var got identity
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			require.Equal(t, tc.authenticated, got.Authenticated)
			require.Equal(t, tc.subject, got.Subject)
			require.Equal(t, tc.observed, seen)
			if tc.authenticated {
				require.Equal(t, "account", got.Account.ID)
			}
			if tc.cookie == "" {
				require.Empty(t, rec.Result().Cookies())
			}
		})
	}
}
