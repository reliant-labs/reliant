// Copyright (c) 2026 Reliant Labs

// Package voiceproto is the server half of the DEV-ONLY voice front-agent
// prototype (frontends/web/src/components/VoiceProto): one plain-HTTP route
// that mints a short-lived Deepgram token for a signed-in user, so the
// browser can open the Deepgram Voice Agent WebSocket without ever seeing the
// API key.
//
// It is not an RPC and not a public surface. It is mounted only when the API
// server's environment has RELIANT_VOICE_PROTO=1 and DEEPGRAM_API_KEY set
// (FromEnv); no deployed environment sets either. The README the owner tests
// from is VOICE_PROTO_README.md in the assistant briefing directory.
package voiceproto

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/observe"
)

// TokenPath is where the token route is mounted on the API listener (and
// proxied by the web dev server, frontends/web/vite.config.ts).
const TokenPath = "/api/dev/voice-proto/token" //nolint:gosec // G101: a URL path, not a credential

// DefaultGrantURL is Deepgram's token-grant endpoint
// (developers.deepgram.com/reference/auth/tokens/grant): a JWT with
// usage::write for the voice APIs, 30 s TTL unless ttl_seconds says otherwise.
// The token only has to be valid when the WebSocket opens.
const DefaultGrantURL = "https://api.deepgram.com/v1/auth/grant"

// defaultTTLSeconds covers opening the agent socket and the partial-transcript
// sidecar socket, plus one reconnect.
const defaultTTLSeconds = 60

// Think is the LLM the voice agent thinks with: Deepgram's agent.think block.
// With no URL Deepgram runs a model it manages; with a URL (and optional
// headers) it calls that endpoint instead — any OpenAI-Chat-Completions
// compatible server for provider "open_ai", e.g. a LiteLLM gateway reachable
// from the internet.
type Think struct {
	Provider string            `json:"provider"`
	Model    string            `json:"model"`
	URL      string            `json:"url,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"`
}

// Config is the route's configuration. FromEnv reads it.
type Config struct {
	// APIKey is the Deepgram API key (Member or higher). Never leaves the server.
	APIKey string
	// GrantURL overrides DefaultGrantURL (tests).
	GrantURL string
	// TTLSeconds is the minted token's lifetime.
	TTLSeconds int
	// Think is handed to the browser, which puts it in the Settings message.
	Think Think
	// SpeakModel is the Deepgram TTS voice (Aura-2 by default).
	SpeakModel string
}

// Environment variables FromEnv reads (names, not credentials: G101 below). All of them are dev-only knobs of this
// prototype, deliberately not typed config (proto/reliant/config/v1): adding
// them there would make a throwaway prototype a public config surface.
//
//nolint:gosec // G101: environment variable names, not credentials.
const (
	EnvEnable       = "RELIANT_VOICE_PROTO"
	EnvAPIKey       = "DEEPGRAM_API_KEY"
	EnvThinkProvide = "VOICE_PROTO_THINK_PROVIDER"
	EnvThinkModel   = "VOICE_PROTO_THINK_MODEL"
	EnvThinkURL     = "VOICE_PROTO_THINK_URL"
	EnvThinkHeaders = "VOICE_PROTO_THINK_HEADERS"
	EnvSpeakModel   = "VOICE_PROTO_SPEAK_MODEL"
	EnvTTLSeconds   = "VOICE_PROTO_TOKEN_TTL_SECONDS"
)

// Defaults: a Deepgram-managed Haiku (provider "anthropic", Standard tier)
// and an Aura-2 voice.
const (
	DefaultThinkProvider = "anthropic"
	DefaultThinkModel    = "claude-haiku-4-5"
	DefaultSpeakModel    = "aura-2-thalia-en"
)

// FromEnv reads Config from lookup (os.LookupEnv in the server). enabled is
// false — and the route must not be mounted — unless RELIANT_VOICE_PROTO is
// "1" or "true" and DEEPGRAM_API_KEY is set. A malformed
// VOICE_PROTO_THINK_HEADERS is an error rather than silently dropped headers.
func FromEnv(lookup func(string) (string, bool)) (cfg Config, enabled bool, err error) {
	get := func(k string) string {
		v, _ := lookup(k)
		return strings.TrimSpace(v)
	}
	switch strings.ToLower(get(EnvEnable)) {
	case "1", "true":
	default:
		return Config{}, false, nil
	}
	cfg = Config{
		APIKey:     get(EnvAPIKey),
		GrantURL:   DefaultGrantURL,
		TTLSeconds: defaultTTLSeconds,
		Think: Think{
			Provider: firstNonEmpty(get(EnvThinkProvide), DefaultThinkProvider),
			Model:    firstNonEmpty(get(EnvThinkModel), DefaultThinkModel),
			URL:      get(EnvThinkURL),
		},
		SpeakModel: firstNonEmpty(get(EnvSpeakModel), DefaultSpeakModel),
	}
	if cfg.APIKey == "" {
		return Config{}, false, fmt.Errorf("voiceproto: %s=1 but %s is empty", EnvEnable, EnvAPIKey)
	}
	if raw := get(EnvThinkHeaders); raw != "" {
		if err := json.Unmarshal([]byte(raw), &cfg.Think.Headers); err != nil {
			return Config{}, false, fmt.Errorf("voiceproto: %s is not a JSON object of strings: %w", EnvThinkHeaders, err)
		}
	}
	if raw := get(EnvTTLSeconds); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 5 || n > 3600 {
			return Config{}, false, fmt.Errorf("voiceproto: %s must be 5..3600 seconds", EnvTTLSeconds)
		}
		cfg.TTLSeconds = n
	}
	return cfg, true, nil
}

// HandlerFromProcessEnv is the route as the API server mounts it, or nil when
// the prototype is off. A misconfiguration is logged and leaves it off: a dev
// knob never stops the server from starting.
func HandlerFromProcessEnv(authenticate Authenticator) http.Handler {
	cfg, enabled, err := FromEnv(os.LookupEnv) //nolint:forbidigo // dev-only voice prototype knobs, deliberately not typed config (see package doc)
	if err != nil {
		slog.Warn("voice prototype token route not mounted", "error", err)
		return nil
	}
	if !enabled {
		return nil
	}
	slog.Info("voice prototype token route mounted (dev only)", "path", TokenPath,
		"think_provider", cfg.Think.Provider, "think_model", cfg.Think.Model, "think_custom_endpoint", cfg.Think.URL != "")
	return NewTokenHandler(cfg, authenticate, nil)
}

// Authenticator returns the signed-in caller's user id, or an error
// (interceptors.AuthInterceptor.AuthenticateHTTP: bearer header, session
// cookie, or a `token` query parameter).
type Authenticator func(*http.Request) (string, error)

// TokenResponse is what the browser receives.
type TokenResponse struct {
	AccessToken string `json:"access_token"`
	ExpiresIn   int    `json:"expires_in"`
	Think       Think  `json:"think"`
	SpeakModel  string `json:"speak_model"`
}

// NewTokenHandler answers POST TokenPath: 401 to an unauthenticated caller
// (Deepgram is never called), else a fresh grant. client nil is a 10 s
// default client.
func NewTokenHandler(cfg Config, authenticate Authenticator, client *http.Client) http.Handler {
	if client == nil {
		client = observe.NewHTTPClient(observe.HTTPClientOptions{Timeout: 10 * time.Second})
	}
	if cfg.GrantURL == "" {
		cfg.GrantURL = DefaultGrantURL
	}
	if cfg.TTLSeconds <= 0 {
		cfg.TTLSeconds = defaultTTLSeconds
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if authenticate == nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		userID, err := authenticate(r)
		if err != nil || userID == "" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		token, expiresIn, err := grant(r.Context(), client, cfg)
		if err != nil {
			slog.WarnContext(r.Context(), "voice prototype: deepgram grant failed", "user_id", userID, "error", err)
			http.Error(w, "could not mint a Deepgram token", http.StatusBadGateway)
			return
		}
		slog.InfoContext(r.Context(), "voice prototype: minted deepgram token", "user_id", userID, "expires_in", expiresIn)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(TokenResponse{
			AccessToken: token,
			ExpiresIn:   expiresIn,
			Think:       cfg.Think,
			SpeakModel:  cfg.SpeakModel,
		})
	})
}

// grant calls Deepgram's token-grant endpoint.
func grant(ctx context.Context, client *http.Client, cfg Config) (string, int, error) {
	body, err := json.Marshal(map[string]int{"ttl_seconds": cfg.TTLSeconds})
	if err != nil {
		return "", 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.GrantURL, bytes.NewReader(body))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Authorization", "Token "+cfg.APIKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", 0, err
	}
	if resp.StatusCode != http.StatusOK {
		// Deepgram's error body names the problem (bad key, wrong role); it
		// never echoes the key.
		return "", 0, fmt.Errorf("grant answered %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		AccessToken string  `json:"access_token"`
		ExpiresIn   float64 `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", 0, fmt.Errorf("grant response: %w", err)
	}
	if out.AccessToken == "" {
		return "", 0, errors.New("grant response has no access_token")
	}
	expires := int(out.ExpiresIn)
	if expires <= 0 {
		expires = cfg.TTLSeconds
	}
	return out.AccessToken, expires, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
