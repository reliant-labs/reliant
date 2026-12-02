// Copyright (c) 2026 Reliant Labs

package app

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The api listener serves reliant.engine.v1 as REST beside Connect
// (vanguard, REST: true): its /engine/v1 URLs reach the auth chain, which
// refuses an anonymous caller, rather than finding no route. A REST route set
// that failed to build over the whole user route set would answer 404 here.
func TestAPIServesEngineRESTBehindAuth(t *testing.T) {
	baseURL := serveUserRoutes(t, testUserRoutes(t, apiMountOptions(false)))
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/engine/v1/runs"},
		{http.MethodGet, "/engine/v1/runs/run-1"},
		{http.MethodPost, "/engine/v1/runs"},
		{http.MethodPost, "/engine/v1/runs/run-1:cancel"},
		{http.MethodGet, "/engine/v1/runs/run-1/events"},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			var body io.Reader
			if tc.method == http.MethodPost {
				body = strings.NewReader("{}")
			}
			req, err := http.NewRequest(tc.method, baseURL+tc.path, body)
			require.NoError(t, err)
			if tc.method == http.MethodPost {
				req.Header.Set("Content-Type", "application/json")
			}
			resp, err := h2c().Do(req)
			require.NoError(t, err)
			got, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			require.Equal(t, http.StatusUnauthorized, resp.StatusCode, "%s", got)
		})
	}
	// Connect is untouched by the REST layer.
	resp, err := h2c().Get(baseURL + "/no/such/route")
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
}
