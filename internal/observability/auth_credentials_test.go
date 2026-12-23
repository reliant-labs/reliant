// Copyright (c) 2025 Reliant Labs
package observability

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	colmetricpb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/reliant/internal/auth/authmetrics"
)

// reliant_auth_credentials_total is how the Supabase cutover tells when
// Supabase sessions stop arriving (dev-docs/forge-identity-cutover.md). A
// deployed env receives only what the process pushes over OTLP, and nothing
// scrapes a reliant /metrics there, so the counter must leave through the OTLP
// metric exporter under the name the cutover queries, and keep its name on
// /metrics. The test swaps the global meter provider, so it does not run in
// parallel.
func TestAuthCredentialsCounterIsExportedOverOTLPAndServedOnMetrics(t *testing.T) {
	exported := make(chan []string, 16)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/metrics" {
			body, err := io.ReadAll(r.Body)
			if err == nil && r.Header.Get("Content-Encoding") == "gzip" {
				var zr *gzip.Reader
				if zr, err = gzip.NewReader(bytes.NewReader(body)); err == nil {
					body, err = io.ReadAll(zr)
				}
			}
			var req colmetricpb.ExportMetricsServiceRequest
			if err == nil && proto.Unmarshal(body, &req) == nil {
				var names []string
				for _, rm := range req.GetResourceMetrics() {
					for _, sm := range rm.GetScopeMetrics() {
						for _, m := range sm.GetMetrics() {
							if m.GetName() != authmetrics.CredentialsMetric {
								continue
							}
							for _, dp := range m.GetSum().GetDataPoints() {
								attrs := []string{}
								for _, kv := range dp.GetAttributes() {
									attrs = append(attrs, kv.GetKey()+"="+kv.GetValue().GetStringValue())
								}
								names = append(names, m.GetName()+"{"+strings.Join(attrs, ",")+"}")
							}
						}
					}
				}
				exported <- names
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(collector.Close)
	t.Setenv("OTEL_TRACES_EXPORTER", "none")
	t.Setenv("OTEL_LOGS_EXPORTER", "none")
	t.Setenv("OTEL_PROFILES_EXPORTER", "none")
	t.Setenv("FORGE_OBSERVE_RESOURCE_METRICS", "off")
	prev := otel.GetMeterProvider()
	t.Cleanup(func() { otel.SetMeterProvider(prev) })

	provider, err := Init(Config{
		ServiceName:       "reliant-api-server",
		OTLPEnabled:       true,
		OTLPEndpoint:      collector.URL,
		PrometheusEnabled: true,
	})
	require.NoError(t, err)

	authmetrics.CountCredential(context.Background(), "supabase_session", "supabase", "authorization")

	recorder := httptest.NewRecorder()
	MetricsHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	require.Equal(t, http.StatusOK, recorder.Code)
	body := recorder.Body.String()
	require.Contains(t, body, "reliant_auth_credentials_total{", "served on /metrics under the same name")
	require.NotContains(t, body, "reliant_auth_credentials_total_total")

	require.NoError(t, provider.Shutdown(), "Shutdown flushes the metric to the collector")
	var seen []string
	for len(exported) > 0 {
		seen = append(seen, <-exported...)
	}
	require.NotEmpty(t, seen, "the counter reached the OTLP collector")
	require.Contains(t, seen[0], "reliant_auth_credentials_total{")
	for _, attr := range []string{"credential=supabase_session", "source=supabase", "channel=authorization"} {
		require.Contains(t, seen[0], attr)
	}
}
