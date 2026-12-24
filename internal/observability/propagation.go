// Copyright (c) 2025 Reliant Labs
package observability

import (
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

// InstallPropagation installs the W3C trace-context + baggage propagator
// globally, the one forge's observe.Setup installs in the server roles, and
// nothing else: no tracer provider, no exporter.
//
// Every daemon calls it: it continues the trace context the gateway hands it
// with each tool request, so its log lines carry the dispatching request's
// trace_id. Without a propagator the global one is a no-op and that context is
// dropped.
//
// It is the whole tracing setup of a daemon whose span relay is off
// (`reliant daemon start --no-trace-relay`, OTEL_SDK_DISABLED=true or
// OTEL_TRACES_EXPORTER=none): such a daemon records and sends no spans. With
// the relay on (the default), the daemon also records a span around each tool
// call and command the platform dispatches — names, ids, outcomes and timing,
// never inputs, outputs or paths — and sends it to the gateway over its
// stream; it holds no OTLP credential, and the gateway forwards only spans of
// traces it dispatched (internal/toolexec/daemonruntime/trace_relay.go).
func InstallPropagation() {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
}
