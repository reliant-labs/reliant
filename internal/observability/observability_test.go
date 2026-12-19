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
	"go.opentelemetry.io/otel/propagation"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/reliant/internal/telemetry"
)

func TestInitDisabledModePreservesPrometheusEndpoint(t *testing.T) {
	provider, err := Init(Config{
		ServiceName:       "reliant-api-server",
		Environment:       "development",
		Version:           "test",
		InstanceID:        "test-instance",
		PrometheusEnabled: true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, provider.Shutdown()) })

	recorder := httptest.NewRecorder()
	MetricsHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	require.Equal(t, http.StatusOK, recorder.Code)
	require.Contains(t, recorder.Body.String(), "go_gc_duration_seconds")
}

func TestInitDisabledPrometheusEndpointReturnsNotFound(t *testing.T) {
	provider, err := Init(Config{ServiceName: "reliant-api-server", PrometheusEnabled: false})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, provider.Shutdown()) })

	recorder := httptest.NewRecorder()
	MetricsHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	require.Equal(t, http.StatusNotFound, recorder.Code)
}

func TestInitRejectsEnabledRuntimeWithoutCollector(t *testing.T) {
	_, err := Init(Config{ServiceName: "reliant-api-server", OTLPEnabled: true})
	require.ErrorContains(t, err, "OTEL_EXPORTER_OTLP_ENDPOINT is empty")
}

func TestValidateOTLPEndpointAcceptsAnyPort(t *testing.T) {
	for _, endpoint := range []string{
		"http://127.0.0.1:4317",
		"http://127.0.0.1:4318",
		"https://otlp.example.com",
		"https://otlp.example.com:443",
		"otel-collector:4318",
		"http://otel-collector:9999/",
	} {
		require.NoError(t, validateOTLPEndpoint(endpoint), endpoint)
	}
}

func TestValidateOTLPEndpointRejectsMalformed(t *testing.T) {
	require.ErrorContains(t, validateOTLPEndpoint("grpc://collector:4317"), "http or https scheme")
	require.ErrorContains(t, validateOTLPEndpoint("http://collector:4318/v1/traces"), "/v1/traces")
	require.ErrorContains(t, validateOTLPEndpoint("http://collector:4318/v1/metrics/"), "/v1/metrics")
}

func TestInitInstallsPropagatorWhenExportDisabled(t *testing.T) {
	previous := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	t.Cleanup(func() { otel.SetTextMapPropagator(previous) })

	provider, err := Init(Config{ServiceName: "reliant-api-server", PrometheusEnabled: true})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, provider.Shutdown()) })

	require.ElementsMatch(t, []string{"traceparent", "tracestate", "baggage"}, otel.GetTextMapPropagator().Fields())
}

func TestMetricsHandlerIncludesOTelInstrumentationMetrics(t *testing.T) {
	provider, err := Init(Config{ServiceName: "reliant-api-server", PrometheusEnabled: true})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, provider.Shutdown()) })

	counter, err := otel.Meter("reliant.test").Int64Counter("reliant_test_otel_bridge")
	require.NoError(t, err)
	counter.Add(context.Background(), 1)

	recorder := httptest.NewRecorder()
	MetricsHandler().ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	require.Equal(t, http.StatusOK, recorder.Code)
	body := recorder.Body.String()
	require.Contains(t, body, "reliant_test_otel_bridge")
	require.Contains(t, body, "go_gc_duration_seconds")
}

func TestInitEnabledModeAcceptsGRPCCollectorEndpoint(t *testing.T) {
	provider, err := Init(Config{
		ServiceName:       "reliant-api-server",
		Environment:       "test",
		Version:           "test-version",
		InstanceID:        "test-instance",
		OTLPEnabled:       true,
		OTLPEndpoint:      "http://127.0.0.1:4317",
		PrometheusEnabled: true,
	})
	require.NoError(t, err)
	require.NotNil(t, provider)
	t.Cleanup(func() { _ = provider.Shutdown() })
}

func TestNewConfigCurrentProductionRolloutDisabled(t *testing.T) {
	cfg := NewConfig("reliant-api-server", Settings{Environment: "production", PrometheusEnabled: true})
	require.Equal(t, "production", cfg.Environment)
	require.False(t, cfg.OTLPEnabled)
	require.Empty(t, cfg.OTLPEndpoint)
	require.NoError(t, func() error { _, err := Init(cfg); return err }())
}

func TestNewConfigProductionEnabledWithoutCollectorFails(t *testing.T) {
	cfg := NewConfig("reliant-api-server", Settings{Environment: "production", OTLPEnabled: true})
	require.True(t, cfg.OTLPEnabled)
	_, err := Init(cfg)
	require.ErrorContains(t, err, "OTEL_EXPORTER_OTLP_ENDPOINT is empty")
}

func TestNewConfigEnvironmentDefault(t *testing.T) {
	cfg := NewConfig("reliant-api-server", Settings{})
	require.Equal(t, "development", cfg.Environment)
	require.NotEmpty(t, strings.TrimSpace(cfg.InstanceID))
	require.Equal(t, "staging", NewConfig("reliant-api-server", Settings{Environment: " staging "}).Environment)
}

// The resource Init exports under names the binary's own release
// (reliant.release.version) beside service.version, and the platform's
// OTEL_RESOURCE_ATTRIBUTES cannot override it: on Reliant Cloud the render sets
// service.version to control-plane's train, which is right there and wrong as
// the reliant release. The test sets the environment and swaps the global
// tracer provider, so it does not run in parallel.
func TestInitStampsTheBinarysReleaseOverTheEnvironment(t *testing.T) {
	for _, stamp := range []string{"v1.42.3", "dev", "unknown", "", " dev "} {
		t.Run(stamp, func(t *testing.T) {
			testInitReleaseResource(t, stamp)
		})
	}
}

func testInitReleaseResource(t *testing.T, stamp string) {
	t.Helper()
	resources := make(chan map[string]string, 16)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/traces" {
			body, err := io.ReadAll(r.Body)
			if err == nil && r.Header.Get("Content-Encoding") == "gzip" {
				var zr *gzip.Reader
				if zr, err = gzip.NewReader(bytes.NewReader(body)); err == nil {
					body, err = io.ReadAll(zr)
				}
			}
			var req coltracepb.ExportTraceServiceRequest
			if err == nil && proto.Unmarshal(body, &req) == nil {
				for _, rs := range req.GetResourceSpans() {
					attrs := map[string]string{}
					for _, kv := range rs.GetResource().GetAttributes() {
						attrs[kv.GetKey()] = kv.GetValue().GetStringValue()
					}
					resources <- attrs
				}
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(collector.Close)
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "reliant.release.version=first-claim,service.version=v1.60.0-rc.7, reliant.release.version =claimed-by-env,custom.attribute=retained")
	t.Setenv("OTEL_PROFILES_EXPORTER", "none")
	t.Setenv("FORGE_OBSERVE_RESOURCE_METRICS", "off")
	prev := otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	provider, err := Init(Config{
		ServiceName:  "reliant-api-server",
		Version:      stamp,
		OTLPEnabled:  true,
		OTLPEndpoint: collector.URL,
	})
	require.NoError(t, err)
	_, span := otel.Tracer("test").Start(context.Background(), "probe")
	span.End()
	require.NoError(t, provider.Shutdown(), "Shutdown flushes the span to the collector")

	require.NotEmpty(t, resources, "the span reached the collector")
	attrs := <-resources
	if stamp == "v1.42.3" {
		require.Equal(t, stamp, attrs[telemetry.AttrReleaseVersion], "the binary's release, not the environment's claim")
	} else {
		require.NotContains(t, attrs, telemetry.AttrReleaseVersion, "an unstamped binary claims no release")
	}
	require.Equal(t, "v1.60.0-rc.7", attrs["service.version"], "service.version stays the platform's")
	require.Equal(t, "retained", attrs["custom.attribute"], "unowned environment attributes survive")
}
