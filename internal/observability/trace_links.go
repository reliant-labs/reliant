// Copyright (c) 2025 Reliant Labs
package observability

import (
	"context"

	"github.com/nats-io/nats.go"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// IDsOnlySpanContext reads the W3C traceparent in carrier and keeps its trace
// and span ids, nothing else: not the sampled flag, not tracestate, and never
// baggage (only the traceparent header is read). Invalid when carrier holds
// no valid traceparent.
//
// It is how a trace context from a peer we do not trust is read — a daemon,
// which runs on a user's machine. That peer's context is never adopted as a
// parent; it is only ever the target of a span link (trace.WithLinks), which
// is all ids are needed for. Dropping the rest is forge's TrustIDs rule
// (forge pkg/observe/trust_remote.go) applied to a message instead of an RPC:
// the peer cannot force or suppress our sampling, and nothing it claims in
// baggage or tracestate reaches a downstream hop.
func IDsOnlySpanContext(carrier propagation.TextMapCarrier) trace.SpanContext {
	if carrier == nil {
		return trace.SpanContext{}
	}
	remote := trace.SpanContextFromContext(propagation.TraceContext{}.Extract(context.Background(), carrier))
	if !remote.IsValid() {
		return trace.SpanContext{}
	}
	return trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: remote.TraceID(),
		SpanID:  remote.SpanID(),
		Remote:  true,
	})
}

// NATSHeaderCarrier reads and writes nats.Header as a
// propagation.TextMapCarrier. nats.Header is case-sensitive, so its own
// accessors are used rather than http.Header's canonicalizing ones.
type NATSHeaderCarrier nats.Header

func (c NATSHeaderCarrier) Get(key string) string { return nats.Header(c).Get(key) }
func (c NATSHeaderCarrier) Set(key, value string) { nats.Header(c).Set(key, value) }
func (c NATSHeaderCarrier) Keys() []string {
	keys := make([]string, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	return keys
}

// LinkFromNATSHeader is the span link to the producer of a NATS message, read
// ids-only from its headers (LinkFromCarrier). ok is false for a message with
// no trace headers.
func LinkFromNATSHeader(h nats.Header) (trace.Link, bool) {
	if len(h) == 0 {
		return trace.Link{}, false
	}
	return LinkFromCarrier(NATSHeaderCarrier(h))
}

// LinkFromCarrier is the span link to the context in carrier, read ids-only
// (IDsOnlySpanContext). ok is false when carrier holds none.
func LinkFromCarrier(carrier propagation.TextMapCarrier) (link trace.Link, ok bool) {
	sc := IDsOnlySpanContext(carrier)
	if !sc.IsValid() {
		return trace.Link{}, false
	}
	return trace.Link{SpanContext: sc}, true
}
