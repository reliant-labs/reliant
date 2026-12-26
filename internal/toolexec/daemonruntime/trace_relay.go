// Copyright (c) 2025 Reliant Labs
package daemonruntime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	forgeobserve "github.com/reliant-labs/forge/pkg/observe"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/telemetry"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/version"
)

// The daemon's spans, and how they reach the collector.
//
// The gateway's `gateway.daemon.tool` / `gateway.daemon.command` CLIENT spans
// hand the daemon their trace context with every request (dispatchContext,
// commandDispatchContext). The daemon continues it with a SERVER span of its
// own around the work: `daemon.tool <name>`, `daemon.command <type>`.
//
// Every daemon — a workspace pod, a self-hosted machine, a laptop — records
// those spans and relays them back over the gateway stream it is already
// authenticated on (DaemonTraceSpans); no daemon holds a collector
// credential. The gateway forwards only spans of traces it dispatched to that
// stream and stamps their resource with the identity it knows
// (tools_daemon_trace_relay.go). The provider samples ParentBased(never): the
// daemon records only spans continuing a trace the platform sampled and
// dispatched to it, and never starts one of its own.
//
// Because these spans leave the user's machine, they carry names, ids,
// outcomes, bounded error codes and timing only — never a tool's input or
// output, a command line, a path, file contents, an environment value or an
// error message (traceSpanAttributeKeys is the whole set), and a batch's
// resource keeps only service.name and service.version, plus the binary's own
// reliant.release.version (scrubResource). For the same
// reason the relay provider is NOT installed globally: an instrumented client
// the work uses (an HTTP client's URL, say) records nothing on it.
//
// The relay is on unless the daemon's owner turns it off: `reliant daemon
// start --no-trace-relay` (RELIANT_DAEMON_NO_TRACE_RELAY), or the standard
// OTEL_SDK_DISABLED=true / OTEL_TRACES_EXPORTER=none. Off, the daemon falls
// back to propagation alone (observability.InstallPropagation): its spans are
// non-recording and only carry the gateway's trace id onto log lines.
//
// The gateway says, when it registers a stream, whether it forwards relayed
// spans at all (RegistrationAck.accepts_trace_spans); a stream whose gateway
// did not — one that predates the relay, or exports no traces — is sent none.
//
// The relay never holds up work. Spans are exported in batches off the tool's
// path, and a batch the current stream cannot take at once (no stream, or its
// queue is busy) is dropped, never retried.

const (
	// daemonTracerName is the instrumentation scope of the daemon's own spans.
	daemonTracerName = "github.com/reliant-labs/reliant/internal/toolexec/daemonruntime"
	// traceRelayServiceName is the service.name a relayed span is filed under.
	// The gateway overwrites it on the way to the collector; the daemon names
	// it too so the payload is complete on its own.
	traceRelayServiceName = "reliant-daemon"
	// traceRelayMaxPayload is the largest batch the daemon offers the gateway:
	// the gateway rejects anything larger whole (forge observe.RelayPolicy's
	// default), so a bigger one would only cost stream bandwidth.
	traceRelayMaxPayload = 1 << 20
	// traceRelayMaxBacklog is how full the stream's send queue may be before a
	// span batch is dropped instead of queued: spans must never crowd out the
	// replies, output and heartbeats that share it.
	traceRelayMaxBacklog = sessionSendBuffer / 4
	// traceRelayShutdownTimeout bounds the flush when the runtime stops.
	traceRelayShutdownTimeout = 3 * time.Second
	// traceRelayDropLogInterval is how often dropped batches are reported.
	traceRelayDropLogInterval = 5 * time.Minute
)

// Span attribute keys. They match the gateway's (tools_daemon_trace.go), so one
// query reads both halves of a call.
const (
	attrToolName      = "reliant.daemon.tool.name"
	attrRequestID     = "reliant.daemon.command.request_id"
	attrCommandType   = "reliant.daemon.command.type"
	attrOutcome       = "reliant.daemon.command.outcome"
	attrErrorCode     = "reliant.daemon.command.error_code"
	attrToolCallID    = "reliant.daemon.tool.call_id"
	attrTimeoutMs     = "reliant.daemon.command.timeout_ms"
	outcomeOK         = "ok"
	outcomeToolError  = "tool_error"
	outcomeBackground = "backgrounded"
	outcomeFailed     = "error"
	outcomeNoResult   = "no_result"
	outcomeCancelled  = "cancelled"
)

// traceSpanAttributeKeys is every attribute key the daemon puts on a span it
// relays. Each is a name, an id, an outcome, a bounded code or a duration:
// these spans leave the user's machine, so nothing a tool read or wrote, no
// command line, path, environment value or error message is ever one of them.
var traceSpanAttributeKeys = []string{
	attrToolName, attrRequestID, attrToolCallID, attrCommandType,
	attrTimeoutMs, attrOutcome, attrErrorCode,
}

// maxErrorCodeLen bounds an error code on a span: codes are short constants
// ("CANCELLED"), and a longer one is not a code.
const maxErrorCodeLen = 64

// boundedCode is code when it reads as a code — short, and only letters,
// digits and _ . : - — else "" (left off the span).
func boundedCode(code string) string {
	if len(code) > maxErrorCodeLen {
		return ""
	}
	for _, c := range code {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == '_', c == '.', c == ':', c == '-':
		default:
			return ""
		}
	}
	return code
}

var (
	errTraceRelayBusy     = errors.New("gateway stream is busy; span batch dropped")
	errTraceRelayUnwanted = errors.New("this gateway does not forward relayed spans; span batch dropped")
	errTraceRelayTooLarge = errors.New("span batch exceeds the relay's payload limit; dropped")
)

// traceRelay is the daemon's span pipeline: the tracer provider its spans are
// recorded on, and the count of batches it had to drop.
type traceRelay struct {
	provider *sdktrace.TracerProvider
	dropped  atomic.Int64
	// lastDropLog is when dropped batches were last reported (unix nanos).
	lastDropLog atomic.Int64
}

// TraceRelayOff reports whether this daemon's span relay is turned off, and by
// what: its owner's opt-out (DaemonConfig no_trace_relay), or the standard
// OpenTelemetry switches OTEL_SDK_DISABLED=true and OTEL_TRACES_EXPORTER=none
// read through getenv. reason is "" when the relay is on.
func TraceRelayOff(optOut bool, getenv func(string) string) (off bool, reason string) {
	switch {
	case optOut:
		return true, "--no-trace-relay (RELIANT_DAEMON_NO_TRACE_RELAY)"
	case strings.EqualFold(strings.TrimSpace(getenv("OTEL_SDK_DISABLED")), "true"):
		return true, "OTEL_SDK_DISABLED=true"
	case strings.EqualFold(strings.TrimSpace(getenv("OTEL_TRACES_EXPORTER")), "none"):
		return true, "OTEL_TRACES_EXPORTER=none"
	}
	return false, ""
}

// startTraceRelay builds the span relay, whose batches go out on whatever
// stream send queues them. The caller has already decided the relay is on
// (TraceRelayOff). It is not installed globally (see above).
func startTraceRelay(ctx context.Context, send func(*reliantv1.DaemonMessage) error) (*traceRelay, error) {
	r := &traceRelay{}
	provider, err := forgeobserve.NewRelayTracerProvider(ctx, forgeobserve.RelayTracerConfig{
		ServiceName:    traceRelayServiceName,
		ServiceVersion: version.Get().Version,
		// No instance id: the machine's hostname is not the platform's to
		// know, and the gateway stamps the daemon's id on every span.
		Sink: func(_ context.Context, payload []byte) error {
			return r.relay(payload, send)
		},
	})
	if err != nil {
		return nil, fmt.Errorf("build the span relay: %w", err)
	}
	r.provider = provider
	return r, nil
}

// traceResourceKeys is every resource attribute a relayed batch keeps. The
// provider builds its resource from the process environment as well
// (OTEL_RESOURCE_ATTRIBUTES, which on a person's machine may describe their
// own app), and none of that is the platform's to receive.
var traceResourceKeys = map[string]bool{"service.name": true, "service.version": true}

// traceReleaseResource is the daemon's own release (reliant.release.version,
// from its binary's stamp) as scrubResource stamps it on every relayed
// resource: nil for an unstamped build.
func traceReleaseResource() []*commonpb.KeyValue {
	var out []*commonpb.KeyValue
	for _, kv := range telemetry.ReleaseResourceAttributes(version.Get().Version) {
		out = append(out, &commonpb.KeyValue{
			Key:   string(kv.Key),
			Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: kv.Value.AsString()}},
		})
	}
	return out
}

// scrubResource keeps only traceResourceKeys on every resource in payload, an
// encoded ExportTraceServiceRequest, and adds release (traceReleaseResource):
// the daemon's release is its binary's to say, never the environment's.
func scrubResource(payload []byte, release []*commonpb.KeyValue) ([]byte, error) {
	var req coltracepb.ExportTraceServiceRequest
	if err := proto.Unmarshal(payload, &req); err != nil {
		return nil, err
	}
	for _, rs := range req.GetResourceSpans() {
		res := rs.GetResource()
		if res == nil {
			continue
		}
		kept := res.Attributes[:0]
		for _, kv := range res.GetAttributes() {
			if traceResourceKeys[kv.GetKey()] {
				kept = append(kept, kv)
			}
		}
		res.Attributes = append(kept, release...)
	}
	return proto.Marshal(&req)
}

// relay offers one encoded batch to the stream, dropping it when the stream
// cannot take it at once.
func (r *traceRelay) relay(payload []byte, send func(*reliantv1.DaemonMessage) error) error {
	payload, err := scrubResource(payload, traceReleaseResource())
	switch {
	case err != nil:
		err = fmt.Errorf("re-encode span batch: %w", err)
	case len(payload) > traceRelayMaxPayload:
		err = errTraceRelayTooLarge
	default:
		err = send(&reliantv1.DaemonMessage{Message: &reliantv1.DaemonMessage_TraceSpans{
			TraceSpans: &reliantv1.DaemonTraceSpans{OtlpTraces: payload},
		}})
	}
	if err != nil {
		r.noteDropped(err)
	}
	return err
}

// noteDropped counts a dropped batch and reports the count now and then: a
// relay that drops quietly forever looks exactly like one with nothing to send.
func (r *traceRelay) noteDropped(err error) {
	n := r.dropped.Add(1)
	now := time.Now().UnixNano()
	last := r.lastDropLog.Load()
	if now-last < int64(traceRelayDropLogInterval) || !r.lastDropLog.CompareAndSwap(last, now) {
		return
	}
	logging.Debug(logPrefix+" Dropped span batches the gateway stream could not take",
		"dropped_total", n, "last_error", err)
}

// shutdown flushes what is buffered onto the stream, if one is still open, and
// stops the relay.
func (r *traceRelay) shutdown() {
	if r == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), traceRelayShutdownTimeout)
	defer cancel()
	if err := r.provider.Shutdown(ctx); err != nil {
		logging.Debug(logPrefix+" Span relay shutdown", "error", err)
	}
}

// relaySpans queues one span batch on the daemon's current stream without
// waiting: it fails at once when there is no stream, its gateway did not ask
// for spans (RegistrationAck.accepts_trace_spans), or its queue is busier than
// traceRelayMaxBacklog.
func (d *daemonClient) relaySpans(msg *reliantv1.DaemonMessage) error {
	s := d.session.Load()
	if s != nil && !s.acceptsTraceSpans.Load() {
		return errTraceRelayUnwanted
	}
	if s.backlog() >= traceRelayMaxBacklog {
		return errTraceRelayBusy
	}
	return s.trySend(msg)
}

// tracer is what the daemon's spans start on: the relay's provider, else the
// global one (no-op: a daemon whose relay is off records nothing).
func (d *daemonClient) tracer() trace.Tracer {
	if d.spans != nil {
		return d.spans.Tracer(daemonTracerName)
	}
	return otel.Tracer(daemonTracerName)
}

// startToolSpan opens the daemon's SERVER span for executing req, as a child
// of the gateway's `gateway.daemon.tool` span carried in ctx.
func (d *daemonClient) startToolSpan(ctx context.Context, req *reliantv1.ToolRequest) (context.Context, trace.Span) {
	attrs := []attribute.KeyValue{
		attribute.String(attrToolName, req.GetToolName()),
		attribute.String(attrRequestID, req.GetRequestId()),
	}
	if id := req.GetToolCallId(); id != "" && id != req.GetRequestId() {
		attrs = append(attrs, attribute.String(attrToolCallID, id))
	}
	if req.GetTimeoutMs() > 0 {
		attrs = append(attrs, attribute.Int64(attrTimeoutMs, int64(req.GetTimeoutMs())))
	}
	return d.tracer().Start(ctx, "daemon.tool "+req.GetToolName(),
		trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(attrs...))
}

// endToolSpan records how a tool execution ended and ends span. As on the
// gateway's span, a tool reporting an error is the tool's outcome, an
// attribute; the span is marked failed only when the daemon produced no
// result at all.
func endToolSpan(span trace.Span, result *toolexec.ExecutionResult) {
	defer span.End()
	switch {
	case result == nil:
		span.SetAttributes(attribute.String(attrOutcome, outcomeNoResult))
		span.SetStatus(codes.Error, "no result")
	case result.Backgrounded:
		span.SetAttributes(attribute.String(attrOutcome, outcomeBackground))
	case result.ErrorCode == "CANCELLED":
		span.SetAttributes(attribute.String(attrOutcome, outcomeCancelled))
	case result.IsError || !result.Success:
		span.SetAttributes(attribute.String(attrOutcome, outcomeToolError))
		if code := boundedCode(result.ErrorCode); code != "" {
			span.SetAttributes(attribute.String(attrErrorCode, code))
		}
	default:
		span.SetAttributes(attribute.String(attrOutcome, outcomeOK))
	}
}

// startCommandSpan opens the daemon's SERVER span for handling req, as a child
// of the gateway's `gateway.daemon.command` span carried in ctx.
func (d *daemonClient) startCommandSpan(ctx context.Context, req *reliantv1.DaemonCommandRequest) (context.Context, trace.Span) {
	attrs := []attribute.KeyValue{
		attribute.String(attrCommandType, req.GetCommandType()),
		attribute.String(attrRequestID, req.GetRequestId()),
	}
	if req.GetTimeoutMs() > 0 {
		attrs = append(attrs, attribute.Int64(attrTimeoutMs, int64(req.GetTimeoutMs())))
	}
	return d.tracer().Start(ctx, "daemon.command "+req.GetCommandType(),
		trace.WithSpanKind(trace.SpanKindServer),
		trace.WithAttributes(attrs...))
}

// endCommandSpan records how a command ended and ends span. A command that
// failed fails its span, as the gateway's does for an unsuccessful response —
// without its message, which may name paths or echo input; the gateway's span
// and the daemon's log line carry that.
func endCommandSpan(span trace.Span, err error) {
	defer span.End()
	if err != nil {
		span.SetAttributes(attribute.String(attrOutcome, outcomeFailed))
		span.SetStatus(codes.Error, "command failed")
		return
	}
	span.SetAttributes(attribute.String(attrOutcome, outcomeOK))
}
