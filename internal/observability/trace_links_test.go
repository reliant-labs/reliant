// Copyright (c) 2025 Reliant Labs
package observability

import (
	"testing"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/propagation"
)

// A context from an untrusted peer (a daemon) keeps its trace and span ids
// and nothing else: its sampled flag cannot force our sampling, and its
// tracestate and baggage never reach another hop.
func TestIDsOnlySpanContextDropsSampledFlagTracestateAndBaggage(t *testing.T) {
	carrier := propagation.MapCarrier{
		"traceparent": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"tracestate":  "vendor=chosen-by-the-daemon",
		"baggage":     "tenant=someone-else",
	}
	sc := IDsOnlySpanContext(carrier)
	require.True(t, sc.IsValid())
	assert.Equal(t, "4bf92f3577b34da6a3ce929d0e0e4736", sc.TraceID().String())
	assert.Equal(t, "00f067aa0ba902b7", sc.SpanID().String())
	assert.False(t, sc.IsSampled(), "the peer's sampled flag is not adopted")
	assert.Equal(t, 0, sc.TraceState().Len(), "the peer's tracestate is not adopted")
	assert.True(t, sc.IsRemote())

	link, ok := LinkFromCarrier(carrier)
	require.True(t, ok)
	assert.Equal(t, sc, link.SpanContext)
	assert.Empty(t, link.Attributes)
}

// No traceparent, or a malformed one, is no context at all.
func TestIDsOnlySpanContextWithoutATraceparent(t *testing.T) {
	assert.False(t, IDsOnlySpanContext(nil).IsValid())
	assert.False(t, IDsOnlySpanContext(propagation.MapCarrier{"baggage": "a=b"}).IsValid())
	assert.False(t, IDsOnlySpanContext(propagation.MapCarrier{"traceparent": "garbage"}).IsValid())
	_, ok := LinkFromCarrier(propagation.MapCarrier{})
	assert.False(t, ok)
}

// NATS headers are case-sensitive: the lowercase W3C key natsotel writes is
// found as written.
func TestLinkFromNATSHeader(t *testing.T) {
	h := nats.Header{}
	h.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
	link, ok := LinkFromNATSHeader(h)
	require.True(t, ok)
	assert.Equal(t, "00f067aa0ba902b7", link.SpanContext.SpanID().String())

	_, ok = LinkFromNATSHeader(nil)
	assert.False(t, ok, "a message from an older publisher has no headers")
}
