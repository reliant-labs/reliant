// File: relay_forward.go — the trusted half of the span relay (relay.go).
//
// A server that receives relayed spans from an edge must treat them as
// untrusted input: the edge chooses every byte. Forward bounds what it decodes,
// keeps only the traces the server vouches for, stamps the resource with the
// identity the server knows, and sends the rest to the collector the server
// exports to, through the very client its own trace exporter uses.

package observe

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

// RelayPolicy decides what Forward accepts from one edge. The zero value
// applies the default limits and accepts every trace.
type RelayPolicy struct {
	// MaxPayloadBytes is the largest payload Forward decodes. Zero means
	// 1 MiB. A larger payload is rejected whole, before decoding.
	MaxPayloadBytes int
	// MaxSpans is the most spans one payload forwards. Zero means 2048. The
	// spans past it are dropped (counted).
	MaxSpans int
	// AllowTrace reports whether a span's trace may be accepted, e.g. because
	// the server dispatched work within it. Nil accepts every trace. Spans
	// failing it are dropped (counted), as are spans whose trace or span id is
	// not valid.
	AllowTrace func(traceID trace.TraceID) bool
	// ResourceAttrs OVERWRITE these keys on every ResourceSpans' resource, so
	// the edge cannot claim another identity (service.name, a daemon id). Keys
	// not listed keep the edge's value.
	ResourceAttrs []attribute.KeyValue
}

// Default limits of RelayPolicy.
const (
	defaultRelayMaxPayloadBytes = 1 << 20
	defaultRelayMaxSpans        = 2048
)

// RelayResult counts the spans of one Forward call: Accepted were forwarded
// (or would have been, with export off), Dropped were removed by the policy.
type RelayResult struct{ Accepted, Dropped int }

// The errors Forward refuses a whole payload with, for errors.Is.
var (
	ErrRelayPayloadTooLarge  = errors.New("observe: relayed span payload exceeds the size limit")
	ErrRelayPayloadMalformed = errors.New("observe: relayed span payload is not an OTLP ExportTraceServiceRequest")
)

// TraceForwarder forwards relayed spans to the OTLP collector this process
// exports to, with the configuration Setup's trace exporter uses: the endpoint
// (Config.OTLPEndpoint, OTEL_EXPORTER_OTLP_ENDPOINT, the TRACES variant), the
// protocol (http/protobuf by default, or grpc), the headers and
// OTEL_EXPORTER_OTLP_HEADERS_FILE, timeout and TLS. It is built from the same
// network client, so the two cannot drift.
//
// When trace export is off (no endpoint, OTEL_SDK_DISABLED=true or
// OTEL_TRACES_EXPORTER=none), Enabled is false and Forward validates and counts
// as usual but sends nothing.
//
// Every span it handles is counted on forge.observe.relay.spans by outcome
// (accepted, dropped, failed: the collector send failed), and every payload it
// refuses whole on forge.observe.relay.rejected_payloads by reason, through the
// global meter provider. A TraceForwarder is safe for concurrent use.
type TraceForwarder struct {
	client   otlptrace.Client // nil when trace export is off
	spans    metric.Int64Counter
	rejected metric.Int64Counter
	stopped  atomic.Bool
}

// NewTraceForwarder builds the forwarder for cfg, the same Config passed to
// Setup. With gRPC it creates the client connection (lazily dialled); call
// Shutdown to release it.
func NewTraceForwarder(ctx context.Context, cfg Config) (*TraceForwarder, error) {
	meter := otel.Meter(chainMeterScope)
	spans, _ := meter.Int64Counter(relaySpansMetric, declaredOpts[metric.Int64CounterOption](relaySpansMetric)...)
	rejected, _ := meter.Int64Counter(relayRejectedMetric, declaredOpts[metric.Int64CounterOption](relayRejectedMetric)...)
	f := &TraceForwarder{spans: spans, rejected: rejected}
	if !exportEnabled(signalTraces, cfg) {
		return f, nil
	}
	client, err := newTraceClient(cfg)
	if err != nil {
		return nil, fmt.Errorf("creating trace forwarder: %w", err)
	}
	if err := client.Start(ctx); err != nil {
		return nil, fmt.Errorf("starting trace forwarder: %w", err)
	}
	f.client = client
	return f, nil
}

const (
	relaySpansMetric    = "forge.observe.relay.spans"
	relayRejectedMetric = "forge.observe.relay.rejected_payloads"
)

// Enabled reports whether Forward sends to a collector.
func (f *TraceForwarder) Enabled() bool { return f.client != nil }

// Forward validates one relayed payload (an ExportTraceServiceRequest,
// protobuf-encoded, as a RelaySink receives it) against p and sends what
// passes to the collector, synchronously: the call takes as long as the
// upload, retries included, bounded by ctx and the exporter timeout.
//
// In order: a payload over MaxPayloadBytes, or one that does not decode, is
// refused whole with ErrRelayPayloadTooLarge or ErrRelayPayloadMalformed; spans
// with an invalid id or a trace AllowTrace refuses are dropped; spans past
// MaxSpans are dropped; scopes and resources left empty are removed;
// ResourceAttrs overwrite the resource's keys. A payload left with no span is
// not sent. When the send fails, the error is returned and Accepted is 0.
func (f *TraceForwarder) Forward(ctx context.Context, payload []byte, p RelayPolicy) (RelayResult, error) {
	maxBytes := p.MaxPayloadBytes
	if maxBytes <= 0 {
		maxBytes = defaultRelayMaxPayloadBytes
	}
	if len(payload) > maxBytes {
		f.reject(ctx, "too_large")
		return RelayResult{}, fmt.Errorf("%w: %d bytes, limit %d", ErrRelayPayloadTooLarge, len(payload), maxBytes)
	}
	var req coltracepb.ExportTraceServiceRequest
	if err := proto.Unmarshal(payload, &req); err != nil {
		f.reject(ctx, "malformed")
		return RelayResult{}, fmt.Errorf("%w: %w", ErrRelayPayloadMalformed, err)
	}

	res := filterRelaySpans(&req, p)
	overwriteResourceAttrs(req.ResourceSpans, p.ResourceAttrs)
	f.count(ctx, "dropped", res.Dropped)
	if res.Accepted == 0 || f.client == nil {
		f.count(ctx, "accepted", res.Accepted)
		return res, nil
	}
	if f.stopped.Load() {
		f.count(ctx, "failed", res.Accepted)
		return RelayResult{Dropped: res.Dropped}, errors.New("observe: trace forwarder is shut down")
	}
	if err := f.client.UploadTraces(ctx, req.ResourceSpans); err != nil {
		f.count(ctx, "failed", res.Accepted)
		return RelayResult{Dropped: res.Dropped}, fmt.Errorf("forward relayed spans: %w", err)
	}
	f.count(ctx, "accepted", res.Accepted)
	return res, nil
}

// Shutdown stops the network client; Forward fails afterwards. It is safe to
// call more than once.
func (f *TraceForwarder) Shutdown(ctx context.Context) error {
	if f.client == nil || !f.stopped.CompareAndSwap(false, true) {
		return nil
	}
	return f.client.Stop(ctx)
}

func (f *TraceForwarder) count(ctx context.Context, outcome string, n int) {
	if n > 0 {
		f.spans.Add(ctx, int64(n), metric.WithAttributes(attribute.String("outcome", outcome)))
	}
}

func (f *TraceForwarder) reject(ctx context.Context, reason string) {
	f.rejected.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}

// filterRelaySpans applies p's trace filter and span limit to req in place and
// prunes the scopes and resources left empty.
func filterRelaySpans(req *coltracepb.ExportTraceServiceRequest, p RelayPolicy) RelayResult {
	maxSpans := p.MaxSpans
	if maxSpans <= 0 {
		maxSpans = defaultRelayMaxSpans
	}
	var res RelayResult
	keep := func(s *tracepb.Span) bool {
		var tid trace.TraceID
		var sid trace.SpanID
		if len(s.GetTraceId()) != len(tid) || len(s.GetSpanId()) != len(sid) {
			return false
		}
		copy(tid[:], s.GetTraceId())
		copy(sid[:], s.GetSpanId())
		if !tid.IsValid() || !sid.IsValid() {
			return false
		}
		return p.AllowTrace == nil || p.AllowTrace(tid)
	}

	resources := req.ResourceSpans[:0]
	for _, rs := range req.ResourceSpans {
		scopes := rs.GetScopeSpans()[:0]
		for _, ss := range rs.GetScopeSpans() {
			spans := ss.GetSpans()[:0]
			for _, s := range ss.GetSpans() {
				if res.Accepted < maxSpans && keep(s) {
					spans = append(spans, s)
					res.Accepted++
				} else {
					res.Dropped++
				}
			}
			if len(spans) > 0 {
				ss.Spans = spans
				scopes = append(scopes, ss)
			}
		}
		if len(scopes) > 0 {
			rs.ScopeSpans = scopes
			resources = append(resources, rs)
		}
	}
	req.ResourceSpans = resources
	return res
}

// overwriteResourceAttrs replaces (or adds) every key of attrs on every
// resource of rss, removing any duplicate of the key the edge sent.
func overwriteResourceAttrs(rss []*tracepb.ResourceSpans, attrs []attribute.KeyValue) {
	if len(attrs) == 0 {
		return
	}
	set := make(map[string]*commonpb.KeyValue, len(attrs))
	order := make([]string, 0, len(attrs))
	for _, kv := range attrs {
		k := string(kv.Key)
		if _, dup := set[k]; !dup {
			order = append(order, k)
		}
		set[k] = &commonpb.KeyValue{Key: k, Value: otlpAnyValue(kv.Value)}
	}
	for _, rs := range rss {
		if rs.Resource == nil {
			rs.Resource = &resourcepb.Resource{}
		}
		kept := rs.Resource.Attributes[:0]
		for _, kv := range rs.Resource.Attributes {
			if _, over := set[kv.GetKey()]; !over {
				kept = append(kept, kv)
			}
		}
		for _, k := range order {
			kept = append(kept, proto.Clone(set[k]).(*commonpb.KeyValue))
		}
		rs.Resource.Attributes = kept
	}
}

// otlpAnyValue encodes an attribute value as OTLP does.
func otlpAnyValue(v attribute.Value) *commonpb.AnyValue {
	switch v.Type() {
	case attribute.BOOL:
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_BoolValue{BoolValue: v.AsBool()}}
	case attribute.INT64:
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_IntValue{IntValue: v.AsInt64()}}
	case attribute.FLOAT64:
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_DoubleValue{DoubleValue: v.AsFloat64()}}
	case attribute.STRING:
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: v.AsString()}}
	case attribute.BYTESLICE:
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_BytesValue{BytesValue: v.AsByteSlice()}}
	case attribute.BOOLSLICE:
		return otlpArray(v.AsBoolSlice(), attribute.BoolValue)
	case attribute.INT64SLICE:
		return otlpArray(v.AsInt64Slice(), attribute.Int64Value)
	case attribute.FLOAT64SLICE:
		return otlpArray(v.AsFloat64Slice(), attribute.Float64Value)
	case attribute.STRINGSLICE:
		return otlpArray(v.AsStringSlice(), attribute.StringValue)
	case attribute.SLICE:
		return otlpArray(v.AsSlice(), func(e attribute.Value) attribute.Value { return e })
	case attribute.MAP:
		kvs := v.AsMap()
		out := make([]*commonpb.KeyValue, 0, len(kvs))
		for _, kv := range kvs {
			out = append(out, &commonpb.KeyValue{Key: string(kv.Key), Value: otlpAnyValue(kv.Value)})
		}
		return &commonpb.AnyValue{Value: &commonpb.AnyValue_KvlistValue{KvlistValue: &commonpb.KeyValueList{Values: out}}}
	default:
		return &commonpb.AnyValue{}
	}
}

func otlpArray[T any](vs []T, wrap func(T) attribute.Value) *commonpb.AnyValue {
	out := make([]*commonpb.AnyValue, 0, len(vs))
	for _, e := range vs {
		out = append(out, otlpAnyValue(wrap(e)))
	}
	return &commonpb.AnyValue{Value: &commonpb.AnyValue_ArrayValue{ArrayValue: &commonpb.ArrayValue{Values: out}}}
}
