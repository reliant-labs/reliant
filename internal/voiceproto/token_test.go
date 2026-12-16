// Copyright (c) 2026 Reliant Labs

package voiceproto

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

// fakeGrant is Deepgram's /v1/auth/grant: it records the calls it received.
func fakeGrant(t *testing.T, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Token dg-secret" {
			http.Error(w, `{"err_code":"INVALID_AUTH"}`, http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		var req map[string]int
		_ = json.Unmarshal(body, &req)
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "jwt-for-browser", "expires_in": req["ttl_seconds"]})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTokenHandlerRefusesUnauthenticatedCaller(t *testing.T) {
	var calls atomic.Int32
	grantSrv := fakeGrant(t, &calls)
	h := NewTokenHandler(Config{APIKey: "dg-secret", GrantURL: grantSrv.URL}, func(*http.Request) (string, error) {
		return "", errors.New("no credential")
	}, nil)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, TokenPath, nil))

	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.NotContains(t, rec.Body.String(), "jwt-for-browser")
	require.NotContains(t, rec.Body.String(), "dg-secret")
	require.Zero(t, calls.Load(), "Deepgram must not be called for an unauthenticated caller")

	// A nil authenticator fails closed too.
	rec = httptest.NewRecorder()
	NewTokenHandler(Config{APIKey: "dg-secret", GrantURL: grantSrv.URL}, nil, nil).
		ServeHTTP(rec, httptest.NewRequest(http.MethodPost, TokenPath, nil))
	require.Equal(t, http.StatusUnauthorized, rec.Code)
	require.Zero(t, calls.Load())
}

func TestTokenHandlerMintsForSignedInUser(t *testing.T) {
	var calls atomic.Int32
	grantSrv := fakeGrant(t, &calls)
	cfg := Config{
		APIKey: "dg-secret", GrantURL: grantSrv.URL, TTLSeconds: 45, SpeakModel: DefaultSpeakModel,
		Think: Think{Provider: "open_ai", Model: "gpt-4o-mini", URL: "https://litellm.example/v1/chat/completions", Headers: map[string]string{"authorization": "Bearer lk"}},
	}
	h := NewTokenHandler(cfg, func(*http.Request) (string, error) { return "user-1", nil }, nil)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, TokenPath, nil))

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	var got TokenResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, "jwt-for-browser", got.AccessToken)
	require.Equal(t, 45, got.ExpiresIn)
	require.Equal(t, cfg.Think, got.Think)
	require.Equal(t, DefaultSpeakModel, got.SpeakModel)
	require.NotContains(t, rec.Body.String(), "dg-secret", "the API key never reaches the browser")
	require.EqualValues(t, 1, calls.Load())
}

func TestTokenHandlerOnlyPost(t *testing.T) {
	h := NewTokenHandler(Config{APIKey: "k"}, func(*http.Request) (string, error) { return "u", nil }, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, TokenPath, nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

func TestTokenHandlerGrantFailureIsBadGateway(t *testing.T) {
	var calls atomic.Int32
	grantSrv := fakeGrant(t, &calls)
	h := NewTokenHandler(Config{APIKey: "wrong", GrantURL: grantSrv.URL}, func(*http.Request) (string, error) { return "u", nil }, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, TokenPath, nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.NotContains(t, rec.Body.String(), "wrong")
}

func TestFromEnv(t *testing.T) {
	env := func(m map[string]string) func(string) (string, bool) {
		return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
	}

	_, enabled, err := FromEnv(env(map[string]string{EnvAPIKey: "k"}))
	require.NoError(t, err)
	require.False(t, enabled, "off unless RELIANT_VOICE_PROTO is set")

	_, enabled, err = FromEnv(env(map[string]string{EnvEnable: "1"}))
	require.Error(t, err, "enabled with no key is a misconfiguration")
	require.False(t, enabled)

	cfg, enabled, err := FromEnv(env(map[string]string{EnvEnable: "1", EnvAPIKey: "k"}))
	require.NoError(t, err)
	require.True(t, enabled)
	require.Equal(t, Think{Provider: DefaultThinkProvider, Model: DefaultThinkModel}, cfg.Think)
	require.Equal(t, DefaultSpeakModel, cfg.SpeakModel)

	cfg, _, err = FromEnv(env(map[string]string{
		EnvEnable: "true", EnvAPIKey: "k",
		EnvThinkProvide: "open_ai", EnvThinkModel: "voice-front", EnvThinkURL: "https://x.trycloudflare.com/v1/chat/completions",
		EnvThinkHeaders: `{"authorization":"Bearer sk-litellm"}`,
	}))
	require.NoError(t, err)
	require.Equal(t, Think{Provider: "open_ai", Model: "voice-front", URL: "https://x.trycloudflare.com/v1/chat/completions",
		Headers: map[string]string{"authorization": "Bearer sk-litellm"}}, cfg.Think)

	_, _, err = FromEnv(env(map[string]string{EnvEnable: "1", EnvAPIKey: "k", EnvThinkHeaders: "not json"}))
	require.Error(t, err)
}
