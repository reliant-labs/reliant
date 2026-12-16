// Copyright (c) 2025 Reliant Labs
package reliant

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/llm"
)

// A run's gateway calls carry its attribution as a signed assertion
// (auth.RunAttributionHeader), which control-plane verifies with the shared
// secret before it stamps the call's charge with the run.

const attributionTestSecret = "reliant-driver-attribution-secret-0123"

// headerGateway answers every request with reply (failing the first
// failFirst requests with a 503) and records each request's
// run-attribution header.
func headerGateway(t *testing.T, reply gwReply, failFirst int) (*httptest.Server, func() []string) {
	t.Helper()
	var (
		mu   sync.Mutex
		seen []string
		n    atomic.Int32
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get(auth.RunAttributionHeader))
		mu.Unlock()
		if int(n.Add(1)) <= failFirst {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = fmt.Fprint(w, `{"error":{"message":"busy","type":"server_error"}}`)
			return
		}
		if reply.stream {
			w.Header().Set("Content-Type", "text/event-stream")
		} else {
			w.Header().Set("Content-Type", "application/json")
		}
		_, _ = fmt.Fprint(w, reply.body)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), seen...)
	}
}

// callGateway makes one call through c with ctx, streaming or not.
func callGateway(t *testing.T, ctx context.Context, c *ReliantClient, stream bool) {
	t.Helper()
	if stream {
		for ev := range c.StreamResponse(ctx, nil, nil, nil) {
			require.NotEqual(t, llm.EventError, ev.Type, "stream failed: %v", ev.Error)
		}
		return
	}
	_, err := c.SendMessages(ctx, nil, nil, nil)
	require.NoError(t, err)
}

func verifyAttribution(t *testing.T, tok string) jwt.MapClaims {
	t.Helper()
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(tok, claims, func(*jwt.Token) (any, error) { return []byte(attributionTestSecret), nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithSubject(auth.RunAttributionSubject), jwt.WithExpirationRequired())
	require.NoError(t, err, "the assertion must verify with the shared secret")
	return claims
}

func TestGatewayCallCarriesSignedRunAttribution(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream=%v", stream), func(t *testing.T) {
			llm.SetRunAttributionSecretForTest(t, attributionTestSecret)
			reply := gwReply{body: gwChatJSON}
			if stream {
				reply = gwReply{body: gwStreamBody, stream: true}
			}
			// The first request fails and is retried: each attempt carries its own.
			srv, seen := headerGateway(t, reply, 1)
			ctx := llm.WithRunAttribution(context.Background(), auth.RunAttributionClaims{
				OrgID: "org-1", RunID: "run-1", EndUserID: "eu-1", EngineAppID: "app-1",
			})

			callGateway(t, ctx, newGatewayTestClient(srv), stream)

			headers := seen()
			require.Len(t, headers, 2)
			for _, h := range headers {
				require.NotEmpty(t, h, "every attempt carries the assertion")
				claims := verifyAttribution(t, h)
				assert.Equal(t, "org-1", claims["org_id"])
				assert.Equal(t, "run-1", claims["run_id"])
				assert.Equal(t, "eu-1", claims["end_user_id"])
				assert.Equal(t, "app-1", claims["engine_app_id"])
				iat, exp := int64(claims["iat"].(float64)), int64(claims["exp"].(float64))
				assert.Equal(t, int64((5 * time.Minute).Seconds()), exp-iat)
			}
		})
	}
}

func TestGatewayCallWithoutRunAttribution(t *testing.T) {
	attributed := llm.WithRunAttribution(context.Background(), auth.RunAttributionClaims{OrgID: "org-1", RunID: "run-1"})
	cases := map[string]struct {
		ctx    context.Context
		secret string
	}{
		"no attribution on ctx": {ctx: context.Background(), secret: attributionTestSecret},
		"no secret configured":  {ctx: attributed, secret: ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			llm.SetRunAttributionSecretForTest(t, tc.secret)
			srv, seen := headerGateway(t, gwReply{body: gwChatJSON}, 0)
			callGateway(t, tc.ctx, newGatewayTestClient(srv), false)
			assert.Equal(t, []string{""}, seen(), "no header, and the call still succeeds")
		})
	}
}
