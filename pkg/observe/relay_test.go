package observe

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/trace"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	resourcepb "go.opentelemetry.io/proto/otlp/resource/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
)

var (
	relayTraceA = trace.TraceID{0xa1, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
	relayTraceB = trace.TraceID{0xb2, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15}
)

// relaySpan is an OTLP span of trace tid with span id {n, ...}.
func relaySpan(tid trace.TraceID, n byte, name string) *tracepb.Span {
	sid := trace.SpanID{n, 1, 1, 1, 1, 1, 1, 1}
	return &tracepb.Span{TraceId: tid[:], SpanId: sid[:], Name: name}
}

// relayPayload encodes one ResourceSpans per group of spans, each claiming
// service.name=edge-claims.
func relayPayload(t *testing.T, groups ...[]*tracepb.Span) []byte {
	t.Helper()
	req := &coltracepb.ExportTraceServiceRequest{}
	for _, spans := range groups {
		req.ResourceSpans = append(req.ResourceSpans, &tracepb.ResourceSpans{
			Resource: &resourcepb.Resource{Attributes: []*commonpb.KeyValue{
				{Key: "service.name", Value: &commonpb.AnyValue{Value: &commonpb.AnyValue_StringValue{StringValue: "edge-claims"}}},
			}},
			ScopeSpans: []*tracepb.ScopeSpans{{Spans: spans}},
		})
	}
	b, err := proto.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func decodeTraces(t *testing.T, body []byte) *coltracepb.ExportTraceServiceRequest {
	t.Helper()
	var req coltracepb.ExportTraceServiceRequest
	if err := proto.Unmarshal(body, &req); err != nil {
		t.Fatalf("collector body is not an ExportTraceServiceRequest: %v", err)
	}
	return &req
}

// resourceValues lists every value of key on the resource, so a duplicate the
// edge smuggled in shows up.
func resourceValues(rs *tracepb.ResourceSpans, key string) []string {
	var out []string
	for _, kv := range rs.GetResource().GetAttributes() {
		if kv.GetKey() == key {
			out = append(out, kv.GetValue().GetStringValue())
		}
	}
	return out
}

func spanNames(req *coltracepb.ExportTraceServiceRequest) []string {
	var out []string
	for _, rs := range req.GetResourceSpans() {
		for _, ss := range rs.GetScopeSpans() {
			for _, s := range ss.GetSpans() {
				out = append(out, s.GetName())
			}
		}
	}
	return out
}

func newForwarder(t *testing.T) *TraceForwarder {
	t.Helper()
	f, err := NewTraceForwarder(context.Background(), Config{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Shutdown(context.Background()) })
	return f
}

// The whole path: an edge records a span continuing a sampled remote trace,
// its sink receives the payload, the server forwards it, and the collector
// receives the span under the identity the server stamped, with the server's
// OTLP headers.
func TestRelayRoundTripReachesTheCollectorAsTheServerSaysWho(t *testing.T) {
	clearOTelEnv(t)
	snapshotGlobals(t)
	rcv := newOTLPReceiver(t)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", rcv.URL)
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "authorization=server-key")
	ctx := context.Background()

	payloads := make(chan []byte, 8)
	tp, err := NewRelayTracerProvider(ctx, RelayTracerConfig{
		ServiceName: "edge-claims",
		Sink: func(_ context.Context, b []byte) error {
			payloads <- b
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tp.Shutdown(ctx) })

	parent := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: relayTraceA, SpanID: trace.SpanID{9, 9, 9, 9, 9, 9, 9, 9},
		TraceFlags: trace.FlagsSampled, Remote: true,
	})
	_, span := tp.Tracer("edge").Start(trace.ContextWithRemoteSpanContext(ctx, parent), "daemon.tool read")
	span.End()
	_, root := tp.Tracer("edge").Start(ctx, "edge root") // no sampled parent: never recorded
	root.End()
	if err := tp.ForceFlush(ctx); err != nil {
		t.Fatal(err)
	}
	if len(payloads) != 1 {
		t.Fatalf("sink received %d payloads, want 1", len(payloads))
	}
	payload := <-payloads
	if got := spanNames(decodeTraces(t, payload)); len(got) != 1 || got[0] != "daemon.tool read" {
		t.Fatalf("edge payload spans = %v, want only the continued span", got)
	}

	f := newForwarder(t)
	if !f.Enabled() {
		t.Fatal("forwarder disabled with an endpoint configured")
	}
	res, err := f.Forward(ctx, payload, RelayPolicy{
		AllowTrace:    func(id trace.TraceID) bool { return id == relayTraceA },
		ResourceAttrs: []attribute.KeyValue{attribute.String("service.name", "edge"), attribute.String("edge.id", "e-1")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res != (RelayResult{Accepted: 1}) {
		t.Fatalf("result = %+v, want 1 accepted", res)
	}

	got := rcv.requests("/v1/traces")
	if len(got) != 1 {
		t.Fatalf("collector received %d trace requests, want 1", len(got))
	}
	if got[0].Header.Get("Authorization") != "server-key" || got[0].ContentType != "application/x-protobuf" {
		t.Errorf("request headers = %v, want the server's OTLP headers and protobuf", got[0].Header)
	}
	req := decodeTraces(t, got[0].Body)
	rs := req.GetResourceSpans()[0]
	if v := resourceValues(rs, "service.name"); len(v) != 1 || v[0] != "edge" {
		t.Errorf("service.name = %v, want exactly [edge]: the server's identity overwrites the edge's", v)
	}
	if v := resourceValues(rs, "edge.id"); len(v) != 1 || v[0] != "e-1" {
		t.Errorf("edge.id = %v, want [e-1]", v)
	}
	s := rs.GetScopeSpans()[0].GetSpans()[0]
	if trace.TraceID(s.GetTraceId()) != relayTraceA || s.GetName() != "daemon.tool read" {
		t.Errorf("span = %s in trace %x, want daemon.tool read in %s", s.GetName(), s.GetTraceId(), relayTraceA)
	}
}

func TestRelayForwardKeepsOnlyAllowedTracesAndPrunesEmptyResources(t *testing.T) {
	clearOTelEnv(t)
	rcv := newOTLPReceiver(t)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", rcv.URL)

	invalid := &tracepb.Span{TraceId: make([]byte, 16), SpanId: []byte{1, 1, 1, 1, 1, 1, 1, 1}, Name: "zero trace"}
	short := &tracepb.Span{TraceId: relayTraceA[:8], SpanId: []byte{1}, Name: "short ids"}
	payload := relayPayload(t,
		[]*tracepb.Span{relaySpan(relayTraceA, 1, "a1"), relaySpan(relayTraceB, 2, "b1"), invalid, short},
		[]*tracepb.Span{relaySpan(relayTraceB, 3, "b2")},
	)

	res, err := newForwarder(t).Forward(context.Background(), payload, RelayPolicy{
		AllowTrace: func(id trace.TraceID) bool { return id == relayTraceA },
	})
	if err != nil {
		t.Fatal(err)
	}
	if res != (RelayResult{Accepted: 1, Dropped: 4}) {
		t.Fatalf("result = %+v, want 1 accepted, 4 dropped", res)
	}
	got := rcv.requests("/v1/traces")
	if len(got) != 1 {
		t.Fatalf("collector received %d requests, want 1", len(got))
	}
	req := decodeTraces(t, got[0].Body)
	if n := len(req.GetResourceSpans()); n != 1 {
		t.Errorf("%d resources forwarded, want 1: a resource left with no span is removed", n)
	}
	if names := spanNames(req); len(names) != 1 || names[0] != "a1" {
		t.Errorf("forwarded spans = %v, want [a1]", names)
	}
}

func TestRelayForwardTruncatesToMaxSpans(t *testing.T) {
	clearOTelEnv(t)
	rcv := newOTLPReceiver(t)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", rcv.URL)

	payload := relayPayload(t,
		[]*tracepb.Span{relaySpan(relayTraceA, 1, "s1"), relaySpan(relayTraceA, 2, "s2")},
		[]*tracepb.Span{relaySpan(relayTraceA, 3, "s3"), relaySpan(relayTraceA, 4, "s4"), relaySpan(relayTraceA, 5, "s5")},
	)
	res, err := newForwarder(t).Forward(context.Background(), payload, RelayPolicy{MaxSpans: 3})
	if err != nil {
		t.Fatal(err)
	}
	if res != (RelayResult{Accepted: 3, Dropped: 2}) {
		t.Fatalf("result = %+v, want 3 accepted, 2 dropped", res)
	}
	got := rcv.requests("/v1/traces")
	if len(got) != 1 {
		t.Fatalf("collector received %d requests, want 1", len(got))
	}
	if names := spanNames(decodeTraces(t, got[0].Body)); len(names) != 3 || names[2] != "s3" {
		t.Errorf("forwarded spans = %v, want the first three", names)
	}
}

func TestRelayForwardRefusesOversizeAndMalformedPayloadsWhole(t *testing.T) {
	clearOTelEnv(t)
	rcv := newOTLPReceiver(t)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", rcv.URL)
	f := newForwarder(t)
	payload := relayPayload(t, []*tracepb.Span{relaySpan(relayTraceA, 1, "s1")})

	res, err := f.Forward(context.Background(), payload, RelayPolicy{MaxPayloadBytes: len(payload) - 1})
	if !errors.Is(err, ErrRelayPayloadTooLarge) || res != (RelayResult{}) {
		t.Errorf("oversize: result %+v, err %v; want nothing and ErrRelayPayloadTooLarge", res, err)
	}
	res, err = f.Forward(context.Background(), []byte{0xff, 0xff, 0xff}, RelayPolicy{})
	if !errors.Is(err, ErrRelayPayloadMalformed) || res != (RelayResult{}) {
		t.Errorf("malformed: result %+v, err %v; want nothing and ErrRelayPayloadMalformed", res, err)
	}
	if n := len(rcv.requests("/v1/traces")); n != 0 {
		t.Errorf("collector received %d requests for refused payloads", n)
	}
	if _, err := f.Forward(context.Background(), payload, RelayPolicy{MaxPayloadBytes: len(payload)}); err != nil {
		t.Errorf("a payload exactly at the limit was refused: %v", err)
	}
}

// With trace export off the forwarder still validates and counts, and sends
// nothing: Forward is synchronous, so no request can still be in flight.
func TestRelayForwardWithExportOffSendsNothing(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"sdk disabled": {"OTEL_SDK_DISABLED": "true"},
		"traces none":  {"OTEL_TRACES_EXPORTER": "none"},
		"no endpoint":  {"OTEL_EXPORTER_OTLP_ENDPOINT": ""},
	} {
		t.Run(name, func(t *testing.T) {
			clearOTelEnv(t)
			rcv := newOTLPReceiver(t)
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", rcv.URL)
			for k, v := range env {
				t.Setenv(k, v)
			}
			f := newForwarder(t)
			if f.Enabled() {
				t.Fatal("Enabled() with trace export off")
			}
			payload := relayPayload(t, []*tracepb.Span{relaySpan(relayTraceA, 1, "s1"), relaySpan(relayTraceB, 2, "s2")})
			res, err := f.Forward(context.Background(), payload, RelayPolicy{
				AllowTrace: func(id trace.TraceID) bool { return id == relayTraceA },
			})
			if err != nil || res != (RelayResult{Accepted: 1, Dropped: 1}) {
				t.Errorf("result %+v, err %v; want 1 accepted, 1 dropped", res, err)
			}
			if n := len(rcv.requests("/v1/traces")); n != 0 {
				t.Errorf("collector received %d requests with export off", n)
			}
		})
	}
}

func TestRelayForwardAppliesTheHeadersFile(t *testing.T) {
	clearOTelEnv(t)
	rcv := newOTLPReceiver(t)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", rcv.URL)
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "authorization=env-key")
	path := filepath.Join(t.TempDir(), "otlp-headers")
	if err := os.WriteFile(path, []byte("x-tenant=t-0,authorization=file-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvOTLPHeadersFile, path)

	if _, err := newForwarder(t).Forward(context.Background(),
		relayPayload(t, []*tracepb.Span{relaySpan(relayTraceA, 1, "s1")}), RelayPolicy{}); err != nil {
		t.Fatal(err)
	}
	got := rcv.requests("/v1/traces")
	if len(got) != 1 {
		t.Fatalf("collector received %d requests, want 1", len(got))
	}
	if h := got[0].Header; h.Get("X-Tenant") != "t-0" || h.Get("Authorization") != "env-key" {
		t.Errorf("headers = %v, want x-tenant from the file and the env's authorization winning", h)
	}
}

func TestRelayForwardOverGRPC(t *testing.T) {
	clearOTelEnv(t)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sink := &traceSink{}
	srv := grpc.NewServer()
	coltracepb.RegisterTraceServiceServer(srv, sink)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://"+lis.Addr().String())
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "grpc")
	t.Setenv("OTEL_EXPORTER_OTLP_HEADERS", "authorization=grpc-key")

	res, err := newForwarder(t).Forward(context.Background(),
		relayPayload(t, []*tracepb.Span{relaySpan(relayTraceA, 1, "s1")}),
		RelayPolicy{ResourceAttrs: []attribute.KeyValue{attribute.String("service.name", "edge")}})
	if err != nil || res != (RelayResult{Accepted: 1}) {
		t.Fatalf("result %+v, err %v; want 1 accepted", res, err)
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.req) != 1 {
		t.Fatalf("grpc collector received %d requests, want 1", len(sink.req))
	}
	if v := sink.md[0].Get("authorization"); len(v) != 1 || v[0] != "grpc-key" {
		t.Errorf("grpc metadata authorization = %v, want [grpc-key]", v)
	}
	if v := resourceValues(sink.req[0].GetResourceSpans()[0], "service.name"); len(v) != 1 || v[0] != "edge" {
		t.Errorf("service.name = %v, want [edge]", v)
	}
}

func TestRelayForwardCountsSpansAndRejectedPayloads(t *testing.T) {
	clearOTelEnv(t)
	snapshotGlobals(t)
	reader := sdkmetric.NewManualReader()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	f := newForwarder(t) // export off: accepted spans are still counted

	ctx := context.Background()
	payload := relayPayload(t, []*tracepb.Span{relaySpan(relayTraceA, 1, "a"), relaySpan(relayTraceB, 2, "b"), relaySpan(relayTraceB, 3, "c")})
	if _, err := f.Forward(ctx, payload, RelayPolicy{AllowTrace: func(id trace.TraceID) bool { return id == relayTraceA }}); err != nil {
		t.Fatal(err)
	}
	_, _ = f.Forward(ctx, payload, RelayPolicy{MaxPayloadBytes: 1})
	_, _ = f.Forward(ctx, []byte{0xff}, RelayPolicy{})

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				for _, kv := range dp.Attributes.ToSlice() {
					got[m.Name+"/"+kv.Value.AsString()] += dp.Value
				}
			}
		}
	}
	want := map[string]int64{
		relaySpansMetric + "/accepted":     1,
		relaySpansMetric + "/dropped":      2,
		relayRejectedMetric + "/too_large": 1,
		relayRejectedMetric + "/malformed": 1,
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %d, want %d (all: %v)", k, got[k], v, got)
		}
	}
}

func TestRelayResourceAttrsKeepTheirType(t *testing.T) {
	rss := []*tracepb.ResourceSpans{{}} // no resource at all: one is created
	overwriteResourceAttrs(rss, []attribute.KeyValue{
		attribute.Int64("n", 7),
		attribute.StringSlice("tags", []string{"a", "b"}),
		attribute.Bool("managed", true),
		attribute.Int64("n", 8), // the last value of a repeated key wins
	})
	attrs := rss[0].GetResource().GetAttributes()
	if len(attrs) != 3 {
		t.Fatalf("attributes = %v, want 3", attrs)
	}
	if attrs[0].GetKey() != "n" || attrs[0].GetValue().GetIntValue() != 8 {
		t.Errorf("n = %v, want int 8", attrs[0])
	}
	if vs := attrs[1].GetValue().GetArrayValue().GetValues(); len(vs) != 2 || vs[1].GetStringValue() != "b" {
		t.Errorf("tags = %v, want [a b]", attrs[1])
	}
	if !attrs[2].GetValue().GetBoolValue() {
		t.Errorf("managed = %v, want true", attrs[2])
	}
}

func TestRelaySinkErrorReachesTheSDKAndNilSinkIsRefused(t *testing.T) {
	if _, err := NewRelaySpanExporter(nil); err == nil {
		t.Error("NewRelaySpanExporter(nil) succeeded")
	}
	if _, err := NewRelayTracerProvider(context.Background(), RelayTracerConfig{}); err == nil {
		t.Error("NewRelayTracerProvider without a sink succeeded")
	}
	boom := errors.New("stream closed")
	exp, err := NewRelaySpanExporter(func(context.Context, []byte) error { return boom })
	if err != nil {
		t.Fatal(err)
	}
	if err := exp.ExportSpans(context.Background(), nil); err != nil {
		t.Errorf("an empty batch reached the sink: %v", err)
	}
	snapshotGlobals(t)
	payloads := 0
	tp, err := NewRelayTracerProvider(context.Background(), RelayTracerConfig{Sink: func(context.Context, []byte) error { payloads++; return boom }})
	if err != nil {
		t.Fatal(err)
	}
	parent := trace.NewSpanContext(trace.SpanContextConfig{TraceID: relayTraceA, SpanID: trace.SpanID{1}, TraceFlags: trace.FlagsSampled, Remote: true})
	_, span := tp.Tracer("edge").Start(trace.ContextWithRemoteSpanContext(context.Background(), parent), "op")
	span.End()
	if err := tp.ForceFlush(context.Background()); !errors.Is(err, boom) {
		t.Errorf("flush error = %v, want the sink's error", err)
	}
	_ = tp.Shutdown(context.Background())
	if payloads != 1 {
		t.Errorf("sink called %d times, want once (never retried)", payloads)
	}
}
