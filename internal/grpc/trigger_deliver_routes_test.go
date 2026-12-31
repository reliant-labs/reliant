// Copyright (c) 2025 Reliant Labs
package grpc

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/controlplaneroutes"
	"github.com/reliant-labs/reliant/internal/integrations/webhook"
)

// The API must omit the internal delivery route when construction supplies no
// handler, and mount it (without a public-auth fallback) when explicitly enabled.
func TestAPITriggerDeliverRouteMounting(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "default-off", true: "enabled"}[enabled], func(t *testing.T) {
			var deliver http.Handler
			if enabled {
				keys, err := auth.NewInternalServiceKeys("trigger-route-test-secret", "")
				require.NoError(t, err)
				deliver = controlplaneroutes.NewTriggerDeliverHandler(nil, map[string]string{"contact": "trigger-contact"}, keys)
			}
			routes, err := NewAPIHTTPRoutes(APIHTTPRoutesDeps{
				Auth:           testUserAuth(t),
				Repo:           drainTestRoutesStore{},
				Placement:      drainTestPlacement{},
				Router:         testRouter{},
				OAuth:          connections.NewOAuthHTTP(nil),
				Inbound:        webhook.NewInbound(nil, nil, nil, nil, ""),
				Grants:         testGrants{},
				Tokens:         drainTestAuthority{},
				TriggerDeliver: deliver,
			})
			require.NoError(t, err)
			mux := http.NewServeMux()
			routes.Register(mux)
			req := httptest.NewRequest(http.MethodPost, "/internal/triggers/deliver/contact", strings.NewReader(`{}`))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			want := http.StatusNotFound
			if enabled {
				want = http.StatusUnauthorized
			}
			require.Equal(t, want, rec.Code, rec.Body.String())
		})
	}
}
