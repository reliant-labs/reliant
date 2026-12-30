// Copyright (c) 2025 Reliant Labs

// Package authmetrics holds the authentication counters: the user audience's
// and the internal service's (internal_service.go). It is
// its own package, importing nothing of reliant's, so internal/auth can count
// what it verifies without importing internal/observability.
//
//forge:exclude-contract: a process-global OpenTelemetry instrument, as internal/catalogreads' is
package authmetrics

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// MetricName is the counter's name, the same in the env's telemetry
// (`forge obs metrics describe <env> reliant_auth_credentials_total`) and on a
// process's /metrics.
//
// It is an OpenTelemetry instrument, not a Prometheus collector: the deployed
// envs receive what forge's MeterProvider pushes over OTLP and scrape no
// reliant /metrics, so a Prometheus-only counter never reached prod telemetry.
// Forge's Prometheus reader still serves it on /metrics under this name.
const MetricName = "reliant_auth_credentials_total"

var (
	credentialsOnce sync.Once
	credentials     metric.Int64Counter
)

// CountCredential counts one authenticated call of the user audience by the
// Credential it was made with (internal/auth Credential.Label:
// supabase_session, oauth_client, access_token, shared_key, identity_token,
// browser_session), the validator that proved it (source: supabase,
// dev_signer, identity, shared_key, access_token) and the channel it arrived
// on (authorization, cookie, unknown). It is the evidence that Supabase
// traffic has stopped before its validator is removed (design-auth-swap §3).
// Every attribute value is one of those fixed names.
func CountCredential(ctx context.Context, credential, source, channel string) {
	credentialsOnce.Do(func() {
		var err error
		credentials, err = otel.GetMeterProvider().Meter("github.com/reliant-labs/reliant/internal/auth").
			Int64Counter(MetricName,
				metric.WithUnit("{call}"),
				metric.WithDescription("Authenticated user calls by credential kind, the validator that proved it (source) and the channel it arrived on."))
		// An instrument the SDK refuses still comes back usable (a no-op).
		otel.Handle(err)
	})
	credentials.Add(ctx, 1, metric.WithAttributes(
		attribute.String("credential", credential),
		attribute.String("source", source),
		attribute.String("channel", channel),
	))
}
