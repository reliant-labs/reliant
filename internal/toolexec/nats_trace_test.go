// Copyright (c) 2025 Reliant Labs
package toolexec

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// installTestTracing records every span and installs the W3C propagator the
// server roles run with. It swaps globals, so its tests do not run in
// parallel.
func installTestTracing(t *testing.T) *tracetest.SpanRecorder {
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

// endedSpans is rec's ended spans named name.
func endedSpans(rec *tracetest.SpanRecorder, name string) []sdktrace.ReadOnlySpan {
	var out []sdktrace.ReadOnlySpan
	for _, s := range rec.Ended() {
		if s.Name() == name {
			out = append(out, s)
		}
	}
	return out
}

func traceIDIn(t *testing.T, header nats.Header) string {
	t.Helper()
	tp := header.Get("traceparent")
	require.NotEmpty(t, tp, "message carries a traceparent")
	return strings.Split(tp, "-")[1]
}

// A reply the gateway publishes carries its producer's trace context, on the
// single-message fast path and on every chunk of a chunked one, and the
// reassembled reply keeps it. From an untraced context nothing is added: the
// message is the header-less one an older gateway sends.
func TestPublishReplyCarriesTraceContext(t *testing.T) {
	installTestTracing(t)
	nc := startBridgeTestNATS(t)
	ctx, span := otel.Tracer("test").Start(context.Background(), "gateway reply")
	defer span.End()
	want := span.SpanContext().TraceID().String()

	for name, size := range map[string]int{"one message": 64, "chunked": 3 << 20} {
		t.Run(name, func(t *testing.T) {
			inbox, err := openReplyInbox(nc, nc.NewRespInbox())
			require.NoError(t, err)
			defer inbox.close()

			n, err := publishReply(ctx, nc, inbox.subject, []byte(strings.Repeat("x", size)))
			require.NoError(t, err)
			for i := 0; i < n; i++ {
				msg, err := inbox.sub.NextMsg(5 * time.Second)
				require.NoError(t, err)
				assert.Equal(t, want, traceIDIn(t, msg.Header), "message %d of %d", i+1, n)
			}

			_, err = publishReply(ctx, nc, inbox.subject, []byte(strings.Repeat("y", size)))
			require.NoError(t, err)
			msg, err := inbox.next(ctx, time.Now().Add(5*time.Second))
			require.NoError(t, err)
			assert.Len(t, msg.Data, size)
			assert.Equal(t, want, traceIDIn(t, msg.Header), "the reassembled reply keeps the producer's context")
		})
	}

	t.Run("untraced", func(t *testing.T) {
		inbox, err := openReplyInbox(nc, nc.NewRespInbox())
		require.NoError(t, err)
		defer inbox.close()
		_, err = publishReply(context.Background(), nc, inbox.subject, []byte("plain"))
		require.NoError(t, err)
		msg, err := inbox.sub.NextMsg(5 * time.Second)
		require.NoError(t, err)
		assert.Empty(t, msg.Header, "no headers: byte-identical to msg.Respond")
		assert.Equal(t, "plain", string(msg.Data))
	})
}

// A tool result redelivered by another gateway arrives in another trace than
// the dispatch waiting for it: the worker records one span in the dispatch's
// trace, linked to the publisher. A reply in the dispatch's own trace (the
// usual synchronous case) and a header-less reply (an older gateway) record
// nothing, and are read exactly as before.
func TestReplyInboxLinksAReplyFromAnotherTrace(t *testing.T) {
	rec := installTestTracing(t)
	nc := startBridgeTestNATS(t)
	tracer := otel.Tracer("test")

	dispatchCtx, dispatch := tracer.Start(context.Background(), "execute_tool view")
	defer dispatch.End()
	inbox, err := openReplyInbox(nc, toolResultSubject("u-1", "d-1", "req-1"))
	require.NoError(t, err)
	defer inbox.close()
	read := func() *nats.Msg {
		msg, err := inbox.next(dispatchCtx, time.Now().Add(5*time.Second))
		require.NoError(t, err)
		return msg
	}

	// Same trace: the gateway's handling of the request is the dispatch's child.
	sameCtx, same := tracer.Start(dispatchCtx, "nats.handle.tools.request.sync")
	_, err = publishReply(sameCtx, nc, inbox.subject, []byte(`{"request_id":"req-1"}`))
	require.NoError(t, err)
	same.End()
	read()
	assert.Empty(t, endedSpans(rec, "nats.receive reply"))

	// Header-less: an older gateway.
	require.NoError(t, nc.Publish(inbox.subject, []byte(`{"request_id":"req-1"}`)))
	resp, err := decodeToolReply(read())
	require.NoError(t, err)
	assert.Equal(t, "req-1", resp.RequestID)
	assert.Empty(t, endedSpans(rec, "nats.receive reply"))

	// Another trace: a redelivery's publish span.
	otherCtx, other := tracer.Start(context.Background(), "gateway.tool.result.publish", trace.WithNewRoot())
	_, err = publishReply(otherCtx, nc, inbox.subject, []byte(`{"request_id":"req-1"}`))
	require.NoError(t, err)
	other.End()
	read()

	got := endedSpans(rec, "nats.receive reply")
	require.Len(t, got, 1)
	assert.Equal(t, dispatch.SpanContext().TraceID(), got[0].SpanContext().TraceID(), "recorded in the dispatch's trace")
	assert.Equal(t, dispatch.SpanContext().SpanID(), got[0].Parent().SpanID())
	require.Len(t, got[0].Links(), 1)
	assert.Equal(t, other.SpanContext().SpanID(), got[0].Links()[0].SpanContext.SpanID(), "linked to the publisher")
}

// The receiver of an output stream records one span for the stream, under
// its own context and linked to the producer, when the first traced message
// arrives. A message without trace headers (an older gateway) records
// nothing, so the receiver keeps looking.
func TestRecordStreamOpened(t *testing.T) {
	rec := installTestTracing(t)
	tracer := otel.Tracer("test")
	subCtx, sub := tracer.Start(context.Background(), "terminal.session")
	defer sub.End()

	assert.False(t, recordStreamOpened(subCtx, &nats.Msg{Subject: "s", Data: []byte("x")}, "nats.receive daemon.terminal.output"))
	assert.Empty(t, rec.Ended())

	prodCtx, prod := tracer.Start(context.Background(), "nats.handle.daemon.terminal.subscribe", trace.WithNewRoot())
	msg := &nats.Msg{Subject: "s", Data: []byte("x")}
	injectTraceHeaders(prodCtx, msg)
	prod.End()
	assert.True(t, recordStreamOpened(subCtx, msg, "nats.receive daemon.terminal.output"))

	got := endedSpans(rec, "nats.receive daemon.terminal.output")
	require.Len(t, got, 1)
	assert.Equal(t, sub.SpanContext().SpanID(), got[0].Parent().SpanID(), "a child of the subscriber, never of the producer")
	require.Len(t, got[0].Links(), 1)
	assert.Equal(t, prod.SpanContext().SpanID(), got[0].Links()[0].SpanContext.SpanID())
}

// streamTraceMgr feeds a terminal output stream the test controls and records
// the context the bridge subscribed with.
type streamTraceMgr struct {
	recordingDaemonMgr
	out    chan *TerminalOutputEvent
	subCtx context.Context
}

func (m *streamTraceMgr) SendTerminalInputContext(context.Context, string, string, string, []byte) error {
	return nil
}
func (m *streamTraceMgr) SendTerminalResizeContext(context.Context, string, string, string, uint32, uint32) error {
	return nil
}
func (m *streamTraceMgr) SubscribeTerminalOutputContext(ctx context.Context, _, _, _ string) (<-chan *TerminalOutputEvent, func(), error) {
	m.subCtx = ctx
	return m.out, func() {}, nil
}
func (m *streamTraceMgr) SubscribeProcessOutputContext(context.Context, string, string, string, bool) (<-chan *ProcessOutputEvent, func(), error) {
	return nil, func() {}, nil
}

// The gateway's terminal output forwarder hands the daemon the subscribe's
// trace context and puts it on the first output message only: one link per
// session for the api to record, not a header on every keystroke echo.
func TestTerminalOutputForwarderTracesTheFirstMessageOnly(t *testing.T) {
	installTestTracing(t)
	nc := startBridgeTestNATS(t)
	mgr := &streamTraceMgr{out: make(chan *TerminalOutputEvent, 2)}
	bridge := NewNATSToolBridge(nc, nil, mgr)
	t.Cleanup(func() { _ = bridge.Close() })
	// Runs first: the stream ends, so the forwarder returns before Close
	// waits for it.
	t.Cleanup(func() { close(mgr.out) })

	const userID, daemonID, sessionID = "u-term", "d-term", "s-1"
	sub, err := nc.SubscribeSync(daemonSubject(terminalOutputSubject, userID, daemonID) + "." + sessionID)
	require.NoError(t, err)

	traceCtx, span := otel.Tracer("test").Start(context.Background(), "nats.handle.daemon.terminal.subscribe")
	span.End()
	require.NoError(t, bridge.startTerminalOutputForwarder(context.Background(), traceCtx, newTerminalForwarders(), userID, daemonID, sessionID))
	assert.Equal(t, span.SpanContext().SpanID(), trace.SpanContextFromContext(mgr.subCtx).SpanID(),
		"the daemon's subscribe carries the subscribe request's context")

	mgr.out <- &TerminalOutputEvent{SessionID: sessionID, Data: []byte("$ ")}
	mgr.out <- &TerminalOutputEvent{SessionID: sessionID, Data: []byte("ls")}
	first, err := sub.NextMsg(5 * time.Second)
	require.NoError(t, err)
	assert.Equal(t, span.SpanContext().TraceID().String(), traceIDIn(t, first.Header))
	second, err := sub.NextMsg(5 * time.Second)
	require.NoError(t, err)
	assert.Empty(t, second.Header, "later chunks are published bare")
	var evt TerminalOutputEvent
	require.NoError(t, json.Unmarshal(second.Data, &evt))
	assert.Equal(t, "ls", string(evt.Data))
}

// A queued command is delivered in a trace of its own, linked to the request
// that enqueued it (its context rides the JetStream message headers). One
// queued without headers — by an older enqueuer or by control-plane — is
// dispatched as before, unlinked.
func TestDrainPendingCommandsLinksTheEnqueue(t *testing.T) {
	rec := installTestTracing(t)
	enqCtx, enq := otel.Tracer("test").Start(context.Background(), "EnqueueDaemonCommand")
	enq.End()

	traced := makePendingMsg(t, "req-traced", "git.clone", json.RawMessage(`{}`), 5000)
	m := &nats.Msg{}
	injectTraceHeaders(enqCtx, m)
	traced.headers = m.Header
	plain := makePendingMsg(t, "req-plain", "git.clone", json.RawMessage(`{}`), 5000)

	mgr := &recordingDaemonMgr{}
	consumer := &stubConsumer{batches: []jetstream.MessageBatch{
		&stubMessageBatch{msgs: []jetstream.Msg{traced, plain}, err: jetstream.ErrMsgIteratorClosed},
	}}
	bridge := newTestBridge(&stubJetStream{stream: &stubStream{consumer: consumer}}, mgr)
	defer bridge.cancel()
	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	require.Len(t, mgr.commands, 2, "both delivered")
	got := endedSpans(rec, "nats.handle daemon.pending")
	require.Len(t, got, 2)
	links := map[string]int{}
	for _, s := range got {
		assert.False(t, s.Parent().IsValid(), "a delivery is a root, not the enqueuer's child")
		for _, a := range s.Attributes() {
			if a.Key == "reliant.daemon.command.request_id" {
				links[a.Value.AsString()] = len(s.Links())
				if a.Value.AsString() == "req-traced" {
					assert.Equal(t, enq.SpanContext().SpanID(), s.Links()[0].SpanContext.SpanID())
				}
			}
		}
	}
	assert.Equal(t, map[string]int{"req-traced": 1, "req-plain": 0}, links)
}

// The enqueue side's message: the envelope bytes unchanged, the enqueuer's
// trace context in headers, and none at all from an untraced context.
func TestInjectTraceHeadersAddsNothingWithoutATrace(t *testing.T) {
	installTestTracing(t)
	msg := &nats.Msg{Subject: "daemon.pending.d-1", Data: []byte(`{}`)}
	injectTraceHeaders(context.Background(), msg)
	assert.Nil(t, msg.Header)

	ctx, span := otel.Tracer("test").Start(context.Background(), "enqueue")
	defer span.End()
	msg.Header = nats.Header{chunkHeaderID: []string{"keep"}}
	injectTraceHeaders(ctx, msg)
	assert.Equal(t, "keep", msg.Header.Get(chunkHeaderID), "existing headers are kept")
	assert.Equal(t, span.SpanContext().TraceID().String(), traceIDIn(t, msg.Header))
}
