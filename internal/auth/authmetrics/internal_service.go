// Copyright (c) 2026 Reliant Labs

package authmetrics

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// InternalServiceVerificationsName counts the internal-service calls a server
// verified, by which configured value matched (key: current or secondary) and
// what for (use: internal_http). Both series are reported from 0, so a
// secondary series that stays flat is told apart from one not reported.
const InternalServiceVerificationsName = "reliant.internal_service.verifications"

// InternalServiceVerifications is that counter.
type InternalServiceVerifications struct{ counter metric.Int64Counter }

// NewInternalServiceVerifications is the counter on the installed meter
// provider, with both series started.
func NewInternalServiceVerifications() InternalServiceVerifications {
	counter, err := otel.GetMeterProvider().Meter("github.com/reliant-labs/reliant/internal/auth").
		Int64Counter(InternalServiceVerificationsName,
			metric.WithUnit("{verification}"),
			metric.WithDescription("Signatures verified with the internal-service secret, by which configured value matched (key) and what was verified (use)"))
	// An instrument the SDK refuses still comes back usable (a no-op).
	otel.Handle(err)
	v := InternalServiceVerifications{counter: counter}
	v.add(context.Background(), "current", 0)
	v.add(context.Background(), "secondary", 0)
	return v
}

// Count counts one verified call.
func (v InternalServiceVerifications) Count(ctx context.Context, secondary bool) {
	key := "current"
	if secondary {
		key = "secondary"
	}
	v.add(ctx, key, 1)
}

func (v InternalServiceVerifications) add(ctx context.Context, key string, n int64) {
	v.counter.Add(ctx, n, metric.WithAttributes(
		attribute.String("key", key),
		attribute.String("use", "internal_http"),
	))
}
