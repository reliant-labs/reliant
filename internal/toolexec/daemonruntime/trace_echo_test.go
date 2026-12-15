// Copyright (c) 2025 Reliant Labs
package daemonruntime

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/observability"
)

const testTraceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

// The daemon hands back only what it was handed, and only the traceparent:
// never tracestate or baggage, and nothing at all for a request that carried
// none (an older gateway's), so the response stays the old shape.
func TestEchoTraceContextIsTheTraceparentAlone(t *testing.T) {
	got := echoTraceContext(map[string]string{
		"traceparent": testTraceparent,
		"tracestate":  "vendor=x",
		"baggage":     "user=alice",
	})
	assert.Equal(t, map[string]string{"traceparent": testTraceparent}, got)
	assert.Nil(t, echoTraceContext(nil))
	assert.Nil(t, echoTraceContext(map[string]string{"baggage": "user=alice"}))
}

// A tool result names the dispatch it answers, and is held that way: the copy
// a later stream gets is the same message.
func TestSendToolResultForEchoesTheRequestsTraceparent(t *testing.T) {
	d := newTestDaemonClient("d-echo", "u-echo")
	s := useTestSession(d, 16)

	req := &reliantv1.ToolRequest{RequestId: "req-echo", TraceContext: map[string]string{
		"traceparent": testTraceparent, "baggage": "user=alice",
	}}
	d.results.start(req.RequestId)
	d.sendToolResultFor(s, req, finished("out"))

	resp := sentToolResponse(t, s)
	require.Equal(t, "req-echo", resp.GetRequestId())
	assert.Equal(t, map[string]string{"traceparent": testTraceparent}, resp.GetTraceContext())

	// Untraced request: no trace_context on the wire, as before the field.
	d.results.start("req-plain")
	d.sendToolResultFor(s, &reliantv1.ToolRequest{RequestId: "req-plain"}, finished("out"))
	assert.Empty(t, sentToolResponse(t, s).GetTraceContext())
}

// A streamed message continues the gateway's trace in the daemon's logs; one
// from a gateway that predates the field is a bare context.
func TestStreamContextContinuesTheGatewaysTrace(t *testing.T) {
	prev := otel.GetTextMapPropagator()
	observability.InstallPropagation()
	t.Cleanup(func() { otel.SetTextMapPropagator(prev) })

	sc := trace.SpanContextFromContext(streamContext(map[string]string{"traceparent": testTraceparent}))
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", sc.TraceID().String())
	assert.False(t, trace.SpanContextFromContext(streamContext(nil)).IsValid())
}
