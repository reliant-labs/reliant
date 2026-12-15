// Copyright (c) 2025 Reliant Labs
package tools_daemon

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

const daemonEchoTraceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

func installGatewayTestTracing(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	prevTP, prevProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})
	return rec
}

// What a daemon sends back is untrusted: the gateway takes its trace and span
// ids as a link and nothing else — not its sampled flag, tracestate or
// baggage. A daemon that predates the field sends nothing and gets no link.
func TestDaemonTraceLinkTakesIDsOnly(t *testing.T) {
	link, ok := daemonTraceLink(map[string]string{
		"traceparent": daemonEchoTraceparent,
		"tracestate":  "vendor=daemon",
		"baggage":     "org=someone-else",
	})
	require.True(t, ok)
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", link.SpanContext.TraceID().String())
	assert.Equal(t, "00f067aa0ba902b7", link.SpanContext.SpanID().String())
	assert.False(t, link.SpanContext.IsSampled(), "the daemon's sampled flag is dropped")
	assert.Equal(t, 0, link.SpanContext.TraceState().Len(), "the daemon's tracestate is dropped")

	_, ok = daemonTraceLink(nil)
	assert.False(t, ok)
}

// A redelivered tool result is published under a new root span (never a child
// of what the daemon claims), linked to the dispatch the daemon echoed, and
// sampled by our own decision: the daemon's sampled flag is not consulted.
func TestToolResultPublishSpanIsALinkedRoot(t *testing.T) {
	rec := installGatewayTestTracing(t)
	conn := &daemonConnection{userID: "u-1", daemonID: "d-1"}

	// The daemon claims "not sampled"; our provider samples everything.
	unsampled := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00"
	ctx, span := startToolResultPublishSpan(context.Background(), conn,
		&reliantv1.ToolResponse{RequestId: "req-1", TraceContext: map[string]string{"traceparent": unsampled}})
	assert.Equal(t, span.SpanContext(), trace.SpanContextFromContext(ctx))
	span.End()

	got := rec.Ended()
	require.Len(t, got, 1)
	assert.Equal(t, "gateway.tool.result.publish", got[0].Name())
	assert.False(t, got[0].Parent().IsValid(), "a root, not the daemon's child")
	assert.NotEqual(t, "4bf92f3577b34da6a3ce929d0e0e4736", got[0].SpanContext().TraceID().String())
	assert.True(t, got[0].SpanContext().IsSampled(), "sampled by the gateway's own decision")
	require.Len(t, got[0].Links(), 1)
	assert.Equal(t, "00f067aa0ba902b7", got[0].Links()[0].SpanContext.SpanID().String())

	// From a daemon that predates the echo: a root with no link.
	_, span = startToolResultPublishSpan(context.Background(), conn, &reliantv1.ToolResponse{RequestId: "req-2"})
	span.End()
	require.Len(t, rec.Ended(), 2)
	assert.Empty(t, rec.Ended()[1].Links())
}

// A command response echoing the gateway span's own context adds nothing; one
// echoing another context is linked.
func TestLinkDaemonCommandEcho(t *testing.T) {
	rec := installGatewayTestTracing(t)
	ctx, span := otel.Tracer("test").Start(context.Background(), "gateway.daemon.command fs.read")
	linkDaemonCommandEcho(span, &reliantv1.DaemonCommandResponse{TraceContext: traceContextOf(ctx)})
	linkDaemonCommandEcho(span, &reliantv1.DaemonCommandResponse{})
	span.End()
	require.Empty(t, rec.Ended()[0].Links())

	_, span = otel.Tracer("test").Start(context.Background(), "gateway.daemon.command fs.read")
	linkDaemonCommandEcho(span, &reliantv1.DaemonCommandResponse{TraceContext: map[string]string{"traceparent": daemonEchoTraceparent}})
	span.End()
	require.Len(t, rec.Ended()[1].Links(), 1)
}

// Terminal input, resize and output subscribes carry the forwarding span's
// trace context to the daemon; the context-free methods an older bridge
// calls send the message as before, with none.
func TestStreamedTerminalMessagesCarryTraceContext(t *testing.T) {
	installGatewayTestTracing(t)
	svc, conn := newTerminalTestService(t)
	ctx, span := otel.Tracer("test").Start(context.Background(), "nats.handle.daemon.terminal.input")
	defer span.End()
	want := span.SpanContext().TraceID().String()

	require.NoError(t, svc.SendTerminalInputContext(ctx, "user-1", "daemon-1", "s1", []byte("ls\n")))
	assert.Contains(t, (<-conn.sendCh).GetTerminalInput().GetTraceContext()["traceparent"], want)

	require.NoError(t, svc.SendTerminalResizeContext(ctx, "user-1", "daemon-1", "s1", 80, 24))
	assert.Contains(t, (<-conn.sendCh).GetTerminalResize().GetTraceContext()["traceparent"], want)

	_, unsub, err := svc.SubscribeTerminalOutputContext(ctx, "user-1", "daemon-1", "s1")
	require.NoError(t, err)
	defer unsub()
	assert.Contains(t, (<-conn.sendCh).GetTerminalOutputSubscribe().GetTraceContext()["traceparent"], want)

	require.NoError(t, svc.SendTerminalInput("user-1", "daemon-1", "s1", []byte("ls\n")))
	plain := (<-conn.sendCh).GetTerminalInput()
	assert.Equal(t, []byte("ls\n"), plain.GetData())
	assert.Empty(t, plain.GetTraceContext())
}
