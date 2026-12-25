// Copyright (c) 2025 Reliant Labs
package daemonruntime

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/telemetry"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// The daemon's span relay (trace_relay.go): what it records, what it never
// puts on a span, and when it sends nothing.

// gatewaySpan is the gateway's CLIENT span a request arrives under, as the
// trace_context it injects.
func gatewaySpan(t *testing.T, sampled bool) (trace.SpanContext, map[string]string) {
	t.Helper()
	flags := trace.TraceFlags(0)
	if sampled {
		flags = trace.FlagsSampled
	}
	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{0x4b, 0xf9, 0x2f, 0x35, 0x77, 0xb3, 0x4d, 0xa6, 0xa3, 0xce, 0x92, 0x9d, 0x0e, 0x0e, 0x47, 0x36},
		SpanID:     trace.SpanID{0x00, 0xf0, 0x67, 0xaa, 0x0b, 0xa9, 0x02, 0xb7},
		TraceFlags: flags,
		Remote:     true,
	})
	carrier := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(trace.ContextWithRemoteSpanContext(context.Background(), sc), carrier)
	return sc, carrier
}

// relayingClient is a daemon client whose spans go through a real relay onto
// its test session.
func relayingClient(t *testing.T) (*daemonClient, *gatewaySession, *traceRelay) {
	t.Helper()
	// The owner's own app config in the daemon's environment stays on the
	// machine.
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "deployment.environment.name=their-app,host.name=their-laptop")
	d := newTestDaemonClient("d-relay", "u-relay")
	s := useTestSession(d, 64)
	s.acceptsTraceSpans.Store(true)
	relay, err := startTraceRelay(context.Background(), d.relaySpans)
	require.NoError(t, err)
	t.Cleanup(relay.shutdown)
	d.spans = relay.provider
	return d, s, relay
}

// relayedSpans flushes relay and returns every span it queued on s, and the
// raw payloads they came in.
func relayedSpans(t *testing.T, s *gatewaySession, relay *traceRelay) ([]*tracepb.Span, [][]byte) {
	t.Helper()
	require.NoError(t, relay.provider.ForceFlush(context.Background()))
	var spans []*tracepb.Span
	var payloads [][]byte
	for {
		select {
		case msg := <-s.sendCh:
			ts := msg.GetTraceSpans()
			if ts == nil {
				continue
			}
			payloads = append(payloads, ts.GetOtlpTraces())
			var req coltracepb.ExportTraceServiceRequest
			require.NoError(t, proto.Unmarshal(ts.GetOtlpTraces(), &req))
			for _, rs := range req.GetResourceSpans() {
				for _, kv := range rs.GetResource().GetAttributes() {
					require.True(t, traceResourceKeys[kv.GetKey()] || kv.GetKey() == telemetry.AttrReleaseVersion,
						"resource attribute %q left the machine", kv.GetKey())
				}
				for _, ss := range rs.GetScopeSpans() {
					spans = append(spans, ss.GetSpans()...)
				}
			}
		default:
			return spans, payloads
		}
	}
}

func spanAttrKeys(span *tracepb.Span) []string {
	keys := make([]string, 0, len(span.GetAttributes()))
	for _, kv := range span.GetAttributes() {
		keys = append(keys, kv.GetKey())
	}
	return keys
}

// A tool call's span reaches the stream as a child of the gateway's span,
// carrying only allowlisted attributes: nothing of the tool's input, path or
// output.
func TestToolSpanIsRelayedUnderTheGatewaysSpanWithAllowlistedAttributesOnly(t *testing.T) {
	d, s, relay := relayingClient(t)
	parent, tc := gatewaySpan(t, true)
	const secret = "/home/someone/very-private/.env"

	d.executeTool(s, &reliantv1.ToolRequest{
		RequestId: "relay-1", ToolCallId: "call-1", ToolName: "no_such_tool", TimeoutMs: 1000,
		ContextJson: `{"project_path":"` + secret + `"}`, ToolInput: `{"command":"cat ` + secret + `"}`,
		TraceContext: tc,
	})
	require.Equal(t, "relay-1", sentToolResponse(t, s).RequestId)

	spans, payloads := relayedSpans(t, s, relay)
	require.Len(t, spans, 1)
	span := spans[0]
	require.Equal(t, "daemon.tool no_such_tool", span.GetName())
	require.Equal(t, tracepb.Span_SPAN_KIND_SERVER, span.GetKind())
	require.Equal(t, parent.TraceID().String(), trace.TraceID(span.GetTraceId()).String(), "continues the gateway's trace")
	require.Equal(t, parent.SpanID().String(), trace.SpanID(span.GetParentSpanId()).String(), "the gateway's span is its parent")
	require.Subset(t, traceSpanAttributeKeys, spanAttrKeys(span), "a relayed span carries only allowlisted attributes")
	require.Empty(t, span.GetEvents(), "no events: an exception event would carry a message")
	for _, p := range payloads {
		require.False(t, bytes.Contains(p, []byte("very-private")), "nothing the tool was given leaves the machine")
		require.False(t, bytes.Contains(p, []byte("their-laptop")), "nor the owner's OTEL_RESOURCE_ATTRIBUTES")
	}
}

// What a tool returns never reaches its span: not its output, its metadata,
// its error message nor a free-form error code, whichever way it ended.
func TestToolSpanCarriesNothingTheToolReturned(t *testing.T) {
	const secret = "very-private"
	for name, result := range map[string]*toolexec.ExecutionResult{
		"ok":         {Success: true, Content: "contents of /home/" + secret, Metadata: `{"path":"/home/` + secret + `"}`},
		"tool error": {IsError: true, ErrorMessage: "open /home/" + secret + ": denied", ErrorCode: "denied: /home/" + secret},
		"background": {Success: true, Backgrounded: true, Content: secret},
		"no result":  nil,
	} {
		t.Run(name, func(t *testing.T) {
			d, s, relay := relayingClient(t)
			_, tc := gatewaySpan(t, true)
			_, span := d.startToolSpan(dispatchContext(&reliantv1.ToolRequest{TraceContext: tc}),
				&reliantv1.ToolRequest{RequestId: "r-1", ToolName: "read"})
			endToolSpan(span, result)

			spans, payloads := relayedSpans(t, s, relay)
			require.Len(t, spans, 1)
			require.Subset(t, traceSpanAttributeKeys, spanAttrKeys(spans[0]))
			require.Empty(t, spans[0].GetEvents())
			for _, p := range payloads {
				require.False(t, bytes.Contains(p, []byte(secret)), "what the tool returned left the machine")
			}
		})
	}
}

// A failed command fails its span without its message, which may name a path.
func TestCommandSpanRecordsFailureWithoutItsMessage(t *testing.T) {
	d, s, relay := relayingClient(t)
	_, tc := gatewaySpan(t, true)

	d.handleDaemonCommand(s, &reliantv1.DaemonCommandRequest{
		RequestId: "cmd-1", CommandType: "no.such_command", Payload: []byte(`{"path":"/home/someone/very-private"}`),
		TraceContext: tc,
	})

	spans, payloads := relayedSpans(t, s, relay)
	require.Len(t, spans, 1)
	span := spans[0]
	require.Equal(t, "daemon.command no.such_command", span.GetName())
	require.Equal(t, tracepb.Status_STATUS_CODE_ERROR, span.GetStatus().GetCode())
	require.Equal(t, "command failed", span.GetStatus().GetMessage())
	require.Subset(t, traceSpanAttributeKeys, spanAttrKeys(span))
	require.Empty(t, span.GetEvents())
	for _, p := range payloads {
		require.False(t, bytes.Contains(p, []byte("very-private")))
	}
}

// The daemon starts no trace of its own: a request whose trace the platform
// did not sample, or that carries none, records nothing.
func TestRelayRecordsOnlyUnderASampledDispatch(t *testing.T) {
	d, s, relay := relayingClient(t)
	_, unsampled := gatewaySpan(t, false)

	d.executeTool(s, &reliantv1.ToolRequest{RequestId: "u-1", ToolName: "no_such_tool", ContextJson: `{}`, TraceContext: unsampled})
	sentToolResponse(t, s)
	d.executeTool(s, &reliantv1.ToolRequest{RequestId: "u-2", ToolName: "no_such_tool", ContextJson: `{}`})
	sentToolResponse(t, s)

	spans, _ := relayedSpans(t, s, relay)
	require.Empty(t, spans)
}

// A daemon whose relay is off records on the global (no-op) provider: the
// stream carries the tool's result and no spans.
func TestDaemonWithRelayOffSendsNoSpans(t *testing.T) {
	d := newTestDaemonClient("d-off", "u-off")
	s := useTestSession(d, 16)
	_, tc := gatewaySpan(t, true)

	d.executeTool(s, &reliantv1.ToolRequest{RequestId: "off-1", ToolName: "no_such_tool", ContextJson: `{}`, TraceContext: tc})
	require.Equal(t, "off-1", sentToolResponse(t, s).RequestId)
	for {
		select {
		case msg := <-s.sendCh:
			require.Nil(t, msg.GetTraceSpans(), "a daemon with the relay off sends no spans")
		default:
			return
		}
	}
}

func TestTraceRelayOff(t *testing.T) {
	env := func(vars map[string]string) func(string) string {
		return func(k string) string { return vars[k] }
	}
	for name, tc := range map[string]struct {
		optOut bool
		env    map[string]string
		off    bool
	}{
		"on by default":                   {},
		"owner opted out":                 {optOut: true, off: true},
		"OTEL_SDK_DISABLED=true":          {env: map[string]string{"OTEL_SDK_DISABLED": "TRUE"}, off: true},
		"OTEL_SDK_DISABLED=false":         {env: map[string]string{"OTEL_SDK_DISABLED": "false"}},
		"OTEL_TRACES_EXPORTER=none":       {env: map[string]string{"OTEL_TRACES_EXPORTER": " none "}, off: true},
		"OTEL_TRACES_EXPORTER=otlp":       {env: map[string]string{"OTEL_TRACES_EXPORTER": "otlp"}},
		"opt-out wins over an exporter":   {optOut: true, env: map[string]string{"OTEL_TRACES_EXPORTER": "otlp"}, off: true},
		"only the traces exporter counts": {env: map[string]string{"OTEL_METRICS_EXPORTER": "none"}},
	} {
		t.Run(name, func(t *testing.T) {
			off, reason := TraceRelayOff(tc.optOut, env(tc.env))
			require.Equal(t, tc.off, off)
			require.Equal(t, tc.off, reason != "", "a relay that is off says why")
		})
	}
}

// A batch never waits for the stream: with no stream, one whose gateway did
// not ask for spans, or one whose queue is busy with the daemon's real
// traffic, it is dropped at once.
func TestRelaySpansNeverWaitsForTheStream(t *testing.T) {
	d := newTestDaemonClient("d-busy", "u-busy")
	msg := &reliantv1.DaemonMessage{Message: &reliantv1.DaemonMessage_TraceSpans{TraceSpans: &reliantv1.DaemonTraceSpans{OtlpTraces: []byte{1}}}}

	require.ErrorIs(t, d.relaySpans(msg), errSessionEnded, "no stream: dropped")

	s := useTestSession(d, sessionSendBuffer)
	require.ErrorIs(t, d.relaySpans(msg), errTraceRelayUnwanted, "a gateway that did not ask for spans gets none")
	s.acceptsTraceSpans.Store(true)
	for range traceRelayMaxBacklog {
		s.sendCh <- &reliantv1.DaemonMessage{}
	}
	require.ErrorIs(t, d.relaySpans(msg), errTraceRelayBusy, "a busy stream's replies come first")

	<-s.sendCh
	require.NoError(t, d.relaySpans(msg))
}

// A relayed batch's resource names the daemon's release from its binary's
// stamp, whatever OTEL_RESOURCE_ATTRIBUTES on the machine said for the same
// key; an unstamped daemon names none.
func TestScrubResourceStampsTheBinarysRelease(t *testing.T) {
	str := func(k, v string) *commonpb.KeyValue {
		return &commonpb.KeyValue{Key: k, Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v}}}
	}
	payload, err := proto.Marshal(&coltracepb.ExportTraceServiceRequest{ResourceSpans: []*tracepb.ResourceSpans{{
		Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{
			str("service.name", "reliant-daemon"),
			str("service.version", "v1.42.3"),
			str(telemetry.AttrReleaseVersion, "claimed-by-env"),
			str("host.name", "their-laptop"),
		}},
	}}})
	require.NoError(t, err)

	resourceOf := func(release []*commonpb.KeyValue) map[string]string {
		t.Helper()
		out, err := scrubResource(payload, release)
		require.NoError(t, err)
		var req coltracepb.ExportTraceServiceRequest
		require.NoError(t, proto.Unmarshal(out, &req))
		got := map[string]string{}
		for _, kv := range req.GetResourceSpans()[0].GetResource().GetAttributes() {
			_, dup := got[kv.GetKey()]
			require.False(t, dup, "%s appears once", kv.GetKey())
			got[kv.GetKey()] = kv.GetValue().GetStringValue()
		}
		return got
	}

	release := []*commonpb.KeyValue{str(telemetry.AttrReleaseVersion, "v1.42.3")}
	require.Equal(t, map[string]string{
		"service.name": "reliant-daemon", "service.version": "v1.42.3", telemetry.AttrReleaseVersion: "v1.42.3",
	}, resourceOf(release))
	require.Equal(t, map[string]string{
		"service.name": "reliant-daemon", "service.version": "v1.42.3",
	}, resourceOf(nil), "an unstamped daemon claims no release, and the environment's claim is dropped")
}

func TestBoundedCode(t *testing.T) {
	require.Equal(t, "CANCELLED", boundedCode("CANCELLED"))
	require.Equal(t, "recovery.finalizing", boundedCode("recovery.finalizing"))
	require.Empty(t, boundedCode("open /home/someone/x: no such file"))
	require.Empty(t, boundedCode(string(bytes.Repeat([]byte("A"), maxErrorCodeLen+1))))
}
