// Copyright (c) 2025 Reliant Labs
package grpc

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/publichealth"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
)

// The daemon listener — the one the public gateway host reaches — answers
// DaemonListenerHealthPath without a daemon credential, with nothing but the
// verdict, and still refuses everything else it does not serve.
func TestDaemonListenerServesPublicHealth(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		health     http.Handler
		wantStatus int
		wantBody   string
	}{
		{
			name:       "ready",
			health:     publichealth.New(publichealth.Config{Name: "daemon-gateway", Check: func(context.Context) error { return nil }}),
			wantStatus: http.StatusOK,
			wantBody:   `{"status":"ok"}` + "\n",
		},
		{
			name: "not ready",
			health: publichealth.New(publichealth.Config{Name: "daemon-gateway", Check: func(context.Context) error {
				return errors.New("nats: dial tcp 10.12.0.7:4222: connection refused")
			}}),
			wantStatus: http.StatusServiceUnavailable,
			wantBody:   `{"status":"unavailable"}` + "\n",
		},
		{
			name:       "no health handler",
			wantStatus: http.StatusServiceUnavailable,
			wantBody:   `{"status":"unavailable"}` + "\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path, handler := reliantv1connect.NewToolsDaemonServiceHandler(reliantv1connect.UnimplementedToolsDaemonServiceHandler{})
			l, err := NewDaemonListener(DaemonListenerDeps{
				BindAddress: "127.0.0.1",
				Chain:       newTestDaemonChain(t, tokenauthority.NewMemory()),
				Routes:      mountOne(path, handler, reliantv1connect.ToolsDaemonServiceName),
				Health:      tt.health,
			})
			require.NoError(t, err)
			base := serveDaemonListener(t, l)

			status, body := httpGet(t, base+DaemonListenerHealthPath)
			require.Equal(t, tt.wantStatus, status)
			require.Equal(t, tt.wantBody, body)

			// Only that path: the rest of the listener is unchanged.
			status, _ = httpGet(t, base+"/health")
			require.Equal(t, http.StatusNotFound, status)
		})
	}
}

func httpGet(t *testing.T, url string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}
