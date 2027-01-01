// Copyright (c) 2025 Reliant Labs
package terminal

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/reliant-labs/reliant/internal/auth"
)

// The tokens of these tests. Both end in "token-value", which the assertions
// on telemetry and log lines look for.
const (
	goodToken    = "good-token-value"
	expiredToken = "expired-token-value"
)

// lockedBuffer is a log sink a connection's goroutines may still write to
// while the test reads it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// oneTokenValidator accepts exactly goodToken.
type oneTokenValidator struct{}

func (oneTokenValidator) ValidateToken(token string) (*auth.JWTClaims, error) {
	switch token {
	case goodToken:
		return &auth.JWTClaims{Sub: terminalTestUserID}, nil
	case expiredToken:
		return nil, auth.ErrExpiredToken
	}
	return nil, errors.New("not the token")
}

// A browser sends its token as the subprotocol after "bearer". The handshake
// answers "bearer", which a browser requires once it has offered any, and
// never the token. The token parameter still works for clients released
// before that, and the subprotocol decides when a request carries both. Each
// connection is counted by the form it used, and the token itself is in no
// span, metric or log line.
//
// Not parallel: it reads the process's default logger.
func TestTerminalWSTakesTheTokenFromTheSubprotocol(t *testing.T) {
	for name, tc := range map[string]struct {
		query      string
		protocols  []string
		want       int
		selected   string
		credential string
	}{
		"subprotocol":                     {"", []string{"bearer", goodToken}, http.StatusSwitchingProtocols, "bearer", credentialSubprotocol},
		"token parameter":                 {goodToken, nil, http.StatusSwitchingProtocols, "", credentialQuery},
		"both":                            {goodToken, []string{"bearer", goodToken}, http.StatusSwitchingProtocols, "bearer", credentialSubprotocol},
		"both, the subprotocol's refused": {goodToken, []string{"bearer", "another"}, http.StatusUnauthorized, "", ""},
		"both, the parameter's refused":   {"another", []string{"bearer", goodToken}, http.StatusSwitchingProtocols, "bearer", credentialSubprotocol},
		"neither":                         {"", nil, http.StatusUnauthorized, "", ""},
		"expired in the subprotocol":      {"", []string{"bearer", expiredToken}, http.StatusUnauthorized, "", ""},
		"expired in the parameter":        {expiredToken, nil, http.StatusUnauthorized, "", ""},
		"bearer with no token after it":   {"", []string{"bearer"}, http.StatusUnauthorized, "", ""},
		"a token without bearer in front": {"", []string{goodToken}, http.StatusUnauthorized, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			var logs lockedBuffer
			before := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
			t.Cleanup(func() { slog.SetDefault(before) })

			h := &terminalTelemetryHarness{spans: tracetest.NewSpanRecorder(), reader: sdkmetric.NewManualReader()}
			router := &terminalCreateRouter{createResponse: []byte(`{"success":true,"session_id":"daemon-session-1","pid":42}`)}
			srv := httptest.NewServer(TerminalWSHandler(router, oneTokenValidator{}, withTerminalTelemetry(terminalTelemetryProviders{
				tracer:     sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(h.spans)),
				meter:      sdkmetric.NewMeterProvider(sdkmetric.WithReader(h.reader)),
				propagator: propagation.TraceContext{},
			})))
			t.Cleanup(srv.Close)

			url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/?workingDir=/tmp"
			if tc.query != "" {
				url += "&token=" + tc.query
			}
			dialer := websocket.Dialer{Subprotocols: tc.protocols}
			conn, resp, err := dialer.Dial(url, nil)
			require.NotNil(t, resp, "the handshake failed without an HTTP answer: %v", err)
			_ = resp.Body.Close()
			require.Equal(t, tc.want, resp.StatusCode)
			require.Equal(t, tc.selected, resp.Header.Get("Sec-WebSocket-Protocol"))

			opened := tc.want == http.StatusSwitchingProtocols
			if opened {
				require.Equal(t, "init", readFirstJSON(t, conn)["type"])
				_ = conn.Close()
				for _, kv := range h.span(t).Attributes() {
					require.NotContains(t, kv.Value.Emit(), "token-value", "span attribute %s", kv.Key)
				}
			}
			rm := h.metrics(t)
			for _, c := range []string{credentialSubprotocol, credentialQuery, credentialCookie} {
				want := int64(0)
				if c == tc.credential {
					want = 1
				}
				require.Equal(t, want, int64Sum(t, rm, "reliant.terminal.sessions.started", attribute.String("credential", c)), "connections by %s", c)
			}
			if !opened {
				require.Equal(t, int64(1), int64Sum(t, rm, "reliant.terminal.sessions.rejected", outcome(outcomeUnauthenticated)))
			}
			require.NotContains(t, fmt.Sprintf("%+v", rm), "token-value")
			// The span has ended, or the refusal was read: the handler's lines are written.
			if opened || strings.HasPrefix(name, "expired") {
				require.NotEmpty(t, logs.String(), "a judged token logs a line, or the next check proves nothing")
			}
			require.NotContains(t, logs.String(), "token-value")
		})
	}
}

// A connection authenticated by the session cookie is counted as one.
func TestTerminalWSCountsACookieConnection(t *testing.T) {
	h := newTerminalTelemetryHarness(t, newTerminalCommandRouter(),
		WithSessionCookie(func(*http.Request) (string, error) { return terminalTestUserID, nil }))
	conn, _, err := websocket.DefaultDialer.Dial(h.url+"?workingDir=/tmp", http.Header{"Cookie": {auth.SecureSessionCookieName + "=fs_good"}})
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.Equal(t, "init", readFirstJSON(t, conn)["type"])
	require.Equal(t, int64(1), int64Sum(t, h.metrics(t), "reliant.terminal.sessions.started", attribute.String("credential", credentialCookie)))
}
