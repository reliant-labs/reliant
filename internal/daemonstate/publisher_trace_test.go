// Copyright (c) 2025 Reliant Labs

package daemonstate

import (
	"context"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/reliant-labs/reliant/pkg/daemonwire"
)

// A state event carries the trace context of the work that caused it, for a
// consumer to link to. From an untraced context it carries no headers at
// all: the message an older gateway publishes.
func TestPublisher_EventsCarryTraceContext(t *testing.T) {
	prev := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(prev) })

	nc := startTestNATS(t)
	sub, err := nc.SubscribeSync(daemonwire.SubjectWildcard)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	if err := nc.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	ctx, span := sdktrace.NewTracerProvider().Tracer("test").Start(context.Background(), "gateway.daemon.tool shell")
	defer span.End()
	p := NewPublisher(nc)
	p.Activity(ctx, "d-trace", "u-1", "cloud", "tool call shell")
	p.Connected(context.Background(), "d-plain", "u-1", "cloud", daemonwire.Build{})

	traced, err := sub.NextMsg(2 * time.Second)
	if err != nil {
		t.Fatalf("activity event: %v", err)
	}
	if tp := traced.Header.Get("traceparent"); !strings.Contains(tp, span.SpanContext().TraceID().String()) {
		t.Errorf("activity event traceparent %q does not carry the tool call's trace", tp)
	}
	plain, err := sub.NextMsg(2 * time.Second)
	if err != nil {
		t.Fatalf("connected event: %v", err)
	}
	if len(plain.Header) != 0 {
		t.Errorf("an untraced event must carry no headers, got %v", plain.Header)
	}
}
