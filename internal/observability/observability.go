// Copyright (c) 2025 Reliant Labs
package observability

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	dto "github.com/prometheus/client_model/go"
	forgeobserve "github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/telemetry"
	"github.com/reliant-labs/reliant/internal/version"
)

// Config holds observability configuration.
type Config struct {
	// ServiceName is the canonical workload identity (for example,
	// "reliant-api-server"), not a collector-specific name.
	ServiceName string
	Environment string
	// Version is the binary's release stamp (buildVersion; "dev" when it has
	// none). It is the resource's service.version, which the environment may
	// override, and its reliant.release.version, which nothing overrides.
	Version    string
	InstanceID string

	// OTLPEndpoint is the vendor-neutral OTLP collector base URL. Reliant
	// does not infer a wire protocol from its port or scheme; the Forge
	// runtime owns protocol selection.
	OTLPEndpoint string
	// OTLPEnabled makes a missing endpoint a startup error, so a deployment
	// that means to export cannot silently become Prometheus-only. It does
	// not gate export on its own: the Forge runtime exports whenever the
	// standard OTEL_EXPORTER_OTLP_ENDPOINT is set (and OTEL_SDK_DISABLED is
	// not true), so a deployment keeps export off by leaving that unset.
	OTLPEnabled bool

	// PrometheusEnabled controls Reliant's existing custom Prometheus endpoint.
	PrometheusEnabled bool
}

// Settings is a server role's observability config (ObservabilityConfig):
// where it exports, whether it must, and the environment it files telemetry
// under.
type Settings struct {
	// Environment is the deployment environment; empty is "development".
	Environment       string
	OTLPEndpoint      string
	OTLPEnabled       bool
	PrometheusEnabled bool
}

// NewConfig is the Config of a process serving serviceName under s. Service
// identity is the owning binary's canonical name; the Forge runtime lets a set
// OTEL_SERVICE_NAME override it (forge derives that from the workload name).
func NewConfig(serviceName string, s Settings) Config {
	instanceID, err := os.Hostname()
	if err != nil || instanceID == "" {
		instanceID = "reliant-local"
	}
	environment := strings.TrimSpace(s.Environment)
	if environment == "" {
		environment = "development"
	}
	return Config{
		ServiceName:       serviceName,
		Environment:       environment,
		Version:           buildVersion(),
		InstanceID:        instanceID,
		OTLPEndpoint:      strings.TrimSpace(s.OTLPEndpoint),
		OTLPEnabled:       s.OTLPEnabled,
		PrometheusEnabled: s.PrometheusEnabled,
	}
}

func buildVersion() string {
	v := strings.TrimSpace(version.Get().Version)
	if v == "" || v == "unknown" {
		return "dev"
	}
	return v
}

var (
	metricsOnce       sync.Once
	prometheusEnabled atomic.Bool
)

func init() {
	prometheusEnabled.Store(true)
}

// Provider holds the initialized Forge observability runtime.
type Provider struct {
	config     Config
	shutdownFn func(ctx context.Context) error
}

// Init initializes the application Prometheus registry and Forge's OTel runtime.
// It validates configuration without probing the collector, so a temporary
// collector outage never prevents a process from serving traffic.
func Init(cfg Config) (*Provider, error) {
	if strings.TrimSpace(cfg.ServiceName) == "" {
		return nil, fmt.Errorf("observability service name is required")
	}
	if cfg.OTLPEnabled {
		if strings.TrimSpace(cfg.OTLPEndpoint) == "" {
			return nil, fmt.Errorf("observability is enabled but OTEL_EXPORTER_OTLP_ENDPOINT is empty")
		}
		if err := validateOTLPEndpoint(cfg.OTLPEndpoint); err != nil {
			return nil, err
		}
	}

	// This identity belongs only to the binary, even when it has no stamp.
	// Forge merges environment attributes before code-owned attributes; merely
	// omitting the latter would preserve an environment claim on a dev build.
	// Sanitize once at startup, also for resources the trace relay creates later.
	if raw, ok := os.LookupEnv("OTEL_RESOURCE_ATTRIBUTES"); ok { //nolint:forbidigo // Sanitize the OTel SDK's ambient resource input, not application configuration.
		parts := strings.Split(raw, ",")
		kept := make([]string, 0, len(parts))
		for _, part := range parts {
			key, _, _ := strings.Cut(part, "=")
			if strings.TrimSpace(key) != telemetry.AttrReleaseVersion {
				kept = append(kept, part)
			}
		}
		if len(kept) != len(parts) {
			if err := os.Setenv("OTEL_RESOURCE_ATTRIBUTES", strings.Join(kept, ",")); err != nil {
				return nil, fmt.Errorf("remove environment release identity: %w", err)
			}
		}
	}

	metricsOnce.Do(initMetrics)
	prometheusEnabled.Store(cfg.PrometheusEnabled)
	logging.SetDeadEndErrorCounter(DeadEndErrorsTotal)

	endpoint := ""
	if cfg.OTLPEnabled {
		endpoint = cfg.OTLPEndpoint
	}
	forgeCfg := forgeobserve.Config{
		ServiceName:    cfg.ServiceName,
		ServiceVersion: cfg.Version,
		OTLPEndpoint:   endpoint,
		InstanceID:     cfg.InstanceID,
		// The binary's own release, beside service.version: the platform's
		// OTEL_RESOURCE_ATTRIBUTES sets service.version (control-plane's
		// train on Reliant Cloud) and cannot override this one.
		ResourceAttributes: telemetry.ReleaseResourceAttributes(cfg.Version),
	}
	shutdown, _, err := forgeobserve.Setup(context.Background(), forgeCfg)
	if err != nil {
		return nil, fmt.Errorf("setup Forge observability: %w", err)
	}
	setTraceRelayConfig(forgeCfg)
	return &Provider{config: cfg, shutdownFn: shutdown}, nil
}

// Shutdown flushes and closes all observability providers.
func (p *Provider) Shutdown() error {
	if p == nil || p.shutdownFn == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return errors.Join(p.shutdownFn(ctx), shutdownTraceForwarder(ctx))
}

// MetricsHandler returns the application Prometheus endpoint when enabled. It
// serves Reliant's custom registry plus the OTel instrumentation metrics
// (otelhttp, otelconnect) that Forge's Prometheus reader writes to the default
// registry.
func MetricsHandler() http.Handler {
	if !prometheusEnabled.Load() {
		return http.NotFoundHandler()
	}
	return promhttp.HandlerFor(metricsGatherer, promhttp.HandlerOpts{EnableOpenMetrics: true})
}

var metricsGatherer = prometheus.Gatherers{Registry, prometheus.GathererFunc(gatherOTelMetrics)}

// gatherOTelMetrics returns the default registry's families minus the Go and
// process collectors, which Registry already exposes; serving both would emit
// duplicate series and fail the scrape.
func gatherOTelMetrics() ([]*dto.MetricFamily, error) {
	families, err := prometheus.DefaultGatherer.Gather()
	kept := families[:0]
	for _, mf := range families {
		name := mf.GetName()
		if strings.HasPrefix(name, "go_") || strings.HasPrefix(name, "process_") {
			continue
		}
		kept = append(kept, mf)
	}
	return kept, err
}

// validateOTLPEndpoint checks that the endpoint is a parseable http(s) base URL
// (or bare host:port) without a signal-specific /v1/<signal> path. It never
// infers a protocol from the port: 4318, 443 and custom ports are all valid.
func validateOTLPEndpoint(endpoint string) error {
	trimmed := strings.TrimSpace(endpoint)
	parseTarget := trimmed
	if !strings.Contains(parseTarget, "://") {
		parseTarget = "http://" + parseTarget
	}
	parsed, err := url.Parse(parseTarget)
	if err != nil {
		return fmt.Errorf("invalid OTEL_EXPORTER_OTLP_ENDPOINT %q: %w", endpoint, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("OTEL_EXPORTER_OTLP_ENDPOINT %q must use an http or https scheme", endpoint)
	}
	if parsed.Host == "" {
		return fmt.Errorf("OTEL_EXPORTER_OTLP_ENDPOINT %q has no host", endpoint)
	}
	for _, signal := range []string{"traces", "metrics", "logs"} {
		if strings.HasSuffix(strings.TrimRight(parsed.Path, "/"), "/v1/"+signal) {
			return fmt.Errorf("OTEL_EXPORTER_OTLP_ENDPOINT %q must be a base URL, not a /v1/%s signal path", endpoint, signal)
		}
	}
	return nil
}

// Registry is the global Prometheus registry used for all application metrics.
var Registry = prometheus.NewRegistry()
