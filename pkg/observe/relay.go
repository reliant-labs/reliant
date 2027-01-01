// File: relay.go — the edge half of the span relay.
//
// Some processes must record spans but may not hold a collector credential: a
// daemon in a user's workspace, a mobile relay, anything outside the trust
// boundary. They export through a relay instead: the edge encodes each batch as
// an OTLP ExportTraceServiceRequest and hands the bytes to a RelaySink, which
// ships them over a channel the edge already has to a trusted server (an
// authenticated stream, an RPC). The server validates them and forwards them to
// its own collector with TraceForwarder (relay_forward.go). No OTLP endpoint,
// header or token ever reaches the edge.

package observe

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/exporters/otlp/otlptrace"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

// RelaySink receives one OTLP ExportTraceServiceRequest, protobuf-encoded. It
// is called from the span processor's export goroutine, so it should hand the
// bytes off without blocking for long (enqueue, or drop when the channel is
// full or gone): the batch processor waits for it before exporting the next
// batch.
type RelaySink func(ctx context.Context, payload []byte) error

// NewRelaySpanExporter is an sdktrace.SpanExporter that encodes each batch as
// an OTLP ExportTraceServiceRequest (protobuf) and hands it to sink. A sink
// error is returned to the SDK, which drops the batch: it is never retried.
//
// The spans are encoded by the official OTLP trace exporter (otlptrace), with
// sink in place of its network client, so the payload is byte for byte what
// otlptracehttp would POST from Setup, without compression. The exporter reads
// no OTEL_* variable.
func NewRelaySpanExporter(sink RelaySink) (sdktrace.SpanExporter, error) {
	if sink == nil {
		return nil, errors.New("observe: relay span exporter needs a sink")
	}
	// relayClient.Start does nothing, so the context is never consulted.
	exp, err := otlptrace.New(context.Background(), relayClient{sink: sink})
	if err != nil {
		return nil, err
	}
	return NewRedactSpanExporter(exp), nil
}

// relayClient is an otlptrace.Client whose upload is a call to the sink.
type relayClient struct{ sink RelaySink }

func (relayClient) Start(context.Context) error { return nil }

func (relayClient) Stop(context.Context) error { return nil }

func (c relayClient) UploadTraces(ctx context.Context, spans []*tracepb.ResourceSpans) error {
	payload, err := proto.Marshal(&coltracepb.ExportTraceServiceRequest{ResourceSpans: spans})
	if err != nil {
		return fmt.Errorf("encode relayed spans: %w", err)
	}
	return c.sink(ctx, payload)
}

// Batch defaults of NewRelayTracerProvider. A batch is one sink call, so it is
// kept well under RelayPolicy's default span and size limits.
const (
	defaultRelayBatchSize    = 256
	defaultRelayBatchTimeout = 2 * time.Second
)

// RelayTracerConfig configures NewRelayTracerProvider.
type RelayTracerConfig struct {
	// ServiceName, ServiceVersion and InstanceID build the resource exactly as
	// Config's fields of the same names do for Setup (OTEL_SERVICE_NAME and
	// OTEL_RESOURCE_ATTRIBUTES included). The trusted side decides which of
	// them it believes: RelayPolicy.ResourceAttrs overwrites any of them.
	ServiceName, ServiceVersion, InstanceID string

	// Sink receives every encoded batch. Required.
	Sink RelaySink

	// MaxExportBatchSize is the most spans one sink call carries. Zero means
	// 256.
	MaxExportBatchSize int
	// BatchTimeout is the longest a recorded span waits before its batch is
	// handed to the sink. Zero means 2s.
	BatchTimeout time.Duration
}

// NewRelayTracerProvider returns a TracerProvider for an edge that exports
// only through the relay: the resource Setup would build, a batch span
// processor over NewRelaySpanExporter(cfg.Sink), and the sampler
// ParentBased(NeverSample). The edge therefore records only the spans that
// continue a trace someone upstream sampled: it never starts a trace of its
// own, and an unsampled parent stays unsampled. It reads no OTLP variable and
// exports nothing else, so OTEL_SDK_DISABLED does not apply; decide whether to
// relay at all before calling it.
//
// It also installs the W3C TraceContext+Baggage propagator globally, like
// Setup, so the trace context the trusted side sends can be extracted. It does
// NOT install the provider globally: the caller decides (otel.SetTracerProvider).
// The provider's Shutdown flushes the last batch through the sink.
func NewRelayTracerProvider(ctx context.Context, cfg RelayTracerConfig) (*sdktrace.TracerProvider, error) {
	exp, err := NewRelaySpanExporter(cfg.Sink)
	if err != nil {
		return nil, err
	}
	res, err := resourceFromConfig(ctx, Config{
		ServiceName:    cfg.ServiceName,
		ServiceVersion: cfg.ServiceVersion,
		InstanceID:     cfg.InstanceID,
	})
	if err != nil {
		return nil, fmt.Errorf("creating otel resource: %w", err)
	}
	batch, timeout := cfg.MaxExportBatchSize, cfg.BatchTimeout
	if batch <= 0 {
		batch = defaultRelayBatchSize
	}
	if timeout <= 0 {
		timeout = defaultRelayBatchTimeout
	}
	installPropagator()
	return sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exp,
			sdktrace.WithMaxExportBatchSize(batch),
			sdktrace.WithBatchTimeout(timeout)),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.NeverSample())),
	), nil
}
