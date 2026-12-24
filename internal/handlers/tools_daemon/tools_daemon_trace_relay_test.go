// Copyright (c) 2025 Reliant Labs
package tools_daemon

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	forgeobserve "github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// The gateway's half of the daemon span relay (tools_daemon_trace_relay.go).

func sampledContext(traceID byte) context.Context {
	sc := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{traceID, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15},
		SpanID:     trace.SpanID{traceID, 9, 9, 9, 9, 9, 9, 9},
		TraceFlags: trace.FlagsSampled,
		Remote:     true,
	})
	return trace.ContextWithRemoteSpanContext(context.Background(), sc)
}

// daemonPayload is what a daemon relays: one span under each of ctxs, on a
// resource claiming to be someone else.
func daemonPayload(t *testing.T, ctxs ...context.Context) []byte {
	t.Helper()
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "reliant.daemon.id=someone-else,reliant.org.id=other-org")
	got := make(chan []byte, 1)
	tp, err := forgeobserve.NewRelayTracerProvider(context.Background(), forgeobserve.RelayTracerConfig{
		ServiceName: "api-server",
		Sink: func(_ context.Context, payload []byte) error {
			got <- payload
			return nil
		},
	})
	require.NoError(t, err)
	for _, ctx := range ctxs {
		_, span := tp.Tracer("test").Start(ctx, "daemon.tool bash", trace.WithSpanKind(trace.SpanKindServer))
		span.End()
	}
	require.NoError(t, tp.Shutdown(context.Background()))
	return testkit.Receive(t, "the daemon's batch", got)
}

// collector is an OTLP/HTTP trace receiver.
func collector(t *testing.T) chan *coltracepb.ExportTraceServiceRequest {
	t.Helper()
	received := make(chan *coltracepb.ExportTraceServiceRequest, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req coltracepb.ExportTraceServiceRequest
		if err := proto.Unmarshal(body, &req); err == nil {
			received <- &req
		}
		w.Header().Set("Content-Type", "application/x-protobuf")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", srv.URL)
	t.Setenv("OTEL_EXPORTER_OTLP_PROTOCOL", "http/protobuf")
	return received
}

// relayService builds a Service holding only its span relay, as newService
// would from Deps{TraceRelay: relay}: the relay's methods read nothing else.
func relayService(relay TraceRelay) *Service {
	return &Service{traceRelay: newTraceRelayQueue(relay)}
}

// A daemon's spans of a trace the gateway dispatched to it reach the
// collector, filed under the identity the gateway knows; spans of a trace it
// never dispatched there are dropped.
func TestRelayedSpansOfADispatchedTraceAreForwardedAsTheGatewaySaysWho(t *testing.T) {
	received := collector(t)
	fwd, err := forgeobserve.NewTraceForwarder(context.Background(), forgeobserve.Config{ServiceName: "daemon-gateway"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = fwd.Shutdown(context.Background()) })
	require.True(t, fwd.Enabled())

	s := relayService(fwd)
	conn := &daemonConnection{daemonID: "daemon-1", daemonType: "local", orgID: "org-1"}
	require.True(t, s.acceptsTraceSpans(conn), "a gateway that exports traces asks its daemons for spans")

	dispatched, unknown := sampledContext(0xa1), sampledContext(0xb2)
	dispatchTraceContext(dispatched, conn)

	s.relayDaemonSpans(conn, &reliantv1.DaemonTraceSpans{OtlpTraces: daemonPayload(t, dispatched, unknown)})

	req := testkit.Receive(t, "the forwarded batch", received)
	require.Len(t, req.GetResourceSpans(), 1)
	rs := req.GetResourceSpans()[0]
	attrs := map[string]string{}
	for _, kv := range rs.GetResource().GetAttributes() {
		attrs[kv.GetKey()] = kv.GetValue().GetStringValue()
	}
	require.Equal(t, "reliant-daemon", attrs["service.name"])
	require.Equal(t, "daemon-1", attrs[attrDaemonID], "the daemon cannot claim another daemon's id")
	require.Equal(t, "self_hosted", attrs[attrDaemonType])
	require.Equal(t, "org-1", attrs[attrOrgID], "nor another org")

	var traceIDs []string
	for _, ss := range rs.GetScopeSpans() {
		for _, sp := range ss.GetSpans() {
			traceIDs = append(traceIDs, trace.TraceID(sp.GetTraceId()).String())
		}
	}
	require.Equal(t, []string{trace.SpanContextFromContext(dispatched).TraceID().String()}, traceIDs,
		"only the dispatched trace's span is forwarded")
}

// A batch whose every span is of a trace never dispatched on the connection
// sends nothing.
func TestRelayedSpansOfAnUnknownTraceAreDropped(t *testing.T) {
	received := collector(t)
	fwd, err := forgeobserve.NewTraceForwarder(context.Background(), forgeobserve.Config{ServiceName: "daemon-gateway"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = fwd.Shutdown(context.Background()) })

	s := relayService(fwd)
	conn := &daemonConnection{daemonID: "daemon-1", daemonType: "managed", orgID: "org-1"}
	other := &daemonConnection{daemonID: "daemon-2", daemonType: "managed", orgID: "org-1"}
	elsewhere := sampledContext(0xc3)
	dispatchTraceContext(elsewhere, other) // dispatched, but to another daemon

	res, err := fwd.Forward(context.Background(), daemonPayload(t, elsewhere, sampledContext(0xd4)),
		forgeobserve.RelayPolicy{AllowTrace: conn.dispatched.has, ResourceAttrs: daemonRelayResource(conn)})
	require.NoError(t, err)
	require.Equal(t, 0, res.Accepted)
	require.Equal(t, 2, res.Dropped)

	s.relayDaemonSpans(conn, &reliantv1.DaemonTraceSpans{OtlpTraces: daemonPayload(t, elsewhere)})
	select {
	case req := <-received:
		t.Fatalf("a span of a trace never dispatched to the daemon was forwarded: %v", req)
	case <-time.After(200 * time.Millisecond):
	}
}

// blockingRelay forwards nothing until released.
type blockingRelay struct {
	entered chan struct{}
	release chan struct{}
}

func (b *blockingRelay) Enabled() bool { return true }

func (b *blockingRelay) Forward(ctx context.Context, _ []byte, _ forgeobserve.RelayPolicy) (forgeobserve.RelayResult, error) {
	select {
	case b.entered <- struct{}{}:
	default:
	}
	<-b.release
	return forgeobserve.RelayResult{}, nil
}

// The receive loop never waits on the collector: with every forwarder busy
// and the queue full, a batch is dropped at once.
func TestRelayDaemonSpansNeverBlocksTheReceiveLoop(t *testing.T) {
	relay := &blockingRelay{entered: make(chan struct{}, traceRelayWorkers), release: make(chan struct{})}
	t.Cleanup(func() { close(relay.release) })
	s := relayService(relay)
	conn := &daemonConnection{daemonID: "daemon-1", orgID: "org-1"}
	batch := &reliantv1.DaemonTraceSpans{OtlpTraces: []byte{1}}

	for range traceRelayWorkers {
		s.relayDaemonSpans(conn, batch)
	}
	for range traceRelayWorkers {
		testkit.Receive(t, "a forwarder busy", relay.entered)
	}
	for range traceRelayQueueSize {
		require.True(t, s.traceRelay.offer(traceRelayJob{payload: []byte{1}}))
	}
	done := make(chan struct{})
	go func() {
		s.relayDaemonSpans(conn, batch)
		close(done)
	}()
	testkit.Receive(t, "the overflowing batch returns at once", done)
	require.EqualValues(t, 1, s.traceRelay.dropped.Load())
}

// Without a forwarder the gateway takes relayed spans and drops them.
func TestRelayDaemonSpansWithoutAForwarderDropsThem(t *testing.T) {
	s := relayService(nil)
	require.Nil(t, s.traceRelay)
	conn := &daemonConnection{daemonID: "d", orgID: "org-1"}
	require.False(t, s.acceptsTraceSpans(conn), "a gateway with nowhere to forward asks its daemons for none")
	s.relayDaemonSpans(conn, &reliantv1.DaemonTraceSpans{OtlpTraces: []byte{1}})
}

func TestDispatchedTracesExpireAndStayBounded(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	var d dispatchedTraces
	d.now = func() time.Time { return now }
	id := func(n int) trace.TraceID { return trace.TraceID{byte(n >> 8), byte(n), 1} }

	require.False(t, d.has(id(1)), "nothing dispatched yet")
	d.note(trace.TraceID{})
	require.False(t, d.has(trace.TraceID{}), "an invalid trace id is never recorded")

	d.note(id(1))
	require.True(t, d.has(id(1)))
	now = now.Add(dispatchedTraceWindow)
	require.True(t, d.has(id(1)), "kept for at least a window")
	now = now.Add(dispatchedTraceWindow)
	require.False(t, d.has(id(1)), "forgotten within two")

	d.note(id(2))
	now = now.Add(5 * dispatchedTraceWindow)
	require.False(t, d.has(id(2)), "an idle connection forgets everything")

	for n := range dispatchedTraceCap + 1 {
		d.note(id(n + 10))
	}
	require.True(t, d.has(id(dispatchedTraceCap+10)), "the newest is kept")
	require.LessOrEqual(t, len(d.current)+len(d.previous), 2*dispatchedTraceCap, "two bounded generations at most")
}

// Only a sampled dispatch is recorded: the daemon records nothing under any
// other trace.
func TestDispatchTraceContextRecordsOnlySampledTraces(t *testing.T) {
	conn := &daemonConnection{daemonID: "d"}
	unsampled := trace.ContextWithRemoteSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{9, 9}, SpanID: trace.SpanID{9}, Remote: true,
	}))
	dispatchTraceContext(unsampled, conn)
	require.False(t, conn.dispatched.has(trace.TraceID{9, 9}))
	dispatchTraceContext(sampledContext(0x11), conn)
	require.True(t, conn.dispatched.has(trace.SpanContextFromContext(sampledContext(0x11)).TraceID()))
}

// A gateway whose trace export is off asks its daemons for no spans.
func TestGatewayWithTraceExportOffAcceptsNoSpans(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT", "")
	fwd, err := forgeobserve.NewTraceForwarder(context.Background(), forgeobserve.Config{ServiceName: "daemon-gateway"})
	require.NoError(t, err)
	require.False(t, fwd.Enabled())
	require.False(t, relayService(fwd).acceptsTraceSpans(&daemonConnection{daemonID: "d", orgID: "org-1"}))
}

// busyRelay is a service whose every forwarder is held inside Forward, so
// whatever is queued after it stays queued.
func busyRelay(t *testing.T) *Service {
	t.Helper()
	relay := &blockingRelay{entered: make(chan struct{}, traceRelayWorkers), release: make(chan struct{})}
	t.Cleanup(func() { close(relay.release) })
	s := relayService(relay)
	for range traceRelayWorkers {
		require.True(t, s.traceRelay.offer(traceRelayJob{payload: []byte{1}}))
	}
	for range traceRelayWorkers {
		testkit.Receive(t, "a forwarder busy", relay.entered)
	}
	return s
}

// A batch over the size limit is dropped before it is queued, so a daemon
// cannot park large payloads in the gateway's memory while the forwarders
// are busy; a batch at the limit is queued.
func TestOversizeRelayedBatchNeverEntersTheQueue(t *testing.T) {
	s := busyRelay(t)
	conn := &daemonConnection{daemonID: "daemon-1", orgID: "org-1"}

	s.relayDaemonSpans(conn, &reliantv1.DaemonTraceSpans{OtlpTraces: make([]byte, traceRelayMaxPayloadBytes+1)})
	require.Empty(t, s.traceRelay.jobs, "the oversize batch was queued")
	require.EqualValues(t, 0, s.traceRelay.queuedBytes.Load())
	require.EqualValues(t, 1, s.traceRelay.dropped.Load())

	s.relayDaemonSpans(conn, &reliantv1.DaemonTraceSpans{OtlpTraces: make([]byte, traceRelayMaxPayloadBytes)})
	require.Len(t, s.traceRelay.jobs, 1, "a batch at the limit is queued")
	require.EqualValues(t, traceRelayMaxPayloadBytes, s.traceRelay.queuedBytes.Load())
	job := <-s.traceRelay.jobs
	require.Equal(t, traceRelayMaxPayloadBytes, job.policy.MaxPayloadBytes, "the forwarder checks the same limit")
}

// The queue holds at most traceRelayQueueMaxBytes, whatever its slot count.
func TestRelayQueueHoldsABoundedNumberOfBytes(t *testing.T) {
	s := busyRelay(t)
	payload := make([]byte, traceRelayMaxPayloadBytes)
	fits := traceRelayQueueMaxBytes / traceRelayMaxPayloadBytes
	require.Less(t, fits, traceRelayQueueSize, "the byte budget, not the slots, is what binds here")
	for range fits {
		require.True(t, s.traceRelay.offer(traceRelayJob{payload: payload}))
	}
	require.False(t, s.traceRelay.offer(traceRelayJob{payload: payload}), "a batch past the byte budget is dropped")
	require.EqualValues(t, traceRelayQueueMaxBytes, s.traceRelay.queuedBytes.Load())
	require.False(t, s.traceRelay.offer(traceRelayJob{payload: []byte{1}}), "the budget is spent, even for a small batch")
}

// A connection whose org the gateway does not know relays nothing: the org
// on a relayed span is always the gateway's, never the daemon's claim.
func TestRelayFromAConnectionWithNoKnownOrgIsDropped(t *testing.T) {
	received := collector(t)
	fwd, err := forgeobserve.NewTraceForwarder(context.Background(), forgeobserve.Config{ServiceName: "daemon-gateway"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = fwd.Shutdown(context.Background()) })

	s := relayService(fwd)
	conn := &daemonConnection{daemonID: "daemon-1", daemonType: "managed"} // orgID unknown
	require.False(t, s.acceptsTraceSpans(conn), "a daemon with no known org is asked for no spans")

	dispatched := sampledContext(0xe5)
	dispatchTraceContext(dispatched, conn)
	// The payload's resource claims reliant.org.id=other-org (daemonPayload).
	s.relayDaemonSpans(conn, &reliantv1.DaemonTraceSpans{OtlpTraces: daemonPayload(t, dispatched)})
	select {
	case req := <-received:
		t.Fatalf("a span from a connection with no known org was forwarded: %v", req)
	case <-time.After(200 * time.Millisecond):
	}
	require.EqualValues(t, 1, s.traceRelay.dropped.Load())
}
