// Copyright (c) 2025 Reliant Labs
package tools_daemon

// Spans a daemon relays over its stream (DaemonTraceSpans), forwarded to the
// collector this gateway exports to.
//
// No daemon holds a collector credential, so a daemon records its spans and
// sends them back on the stream it is already authenticated on
// (daemonruntime/trace_relay.go; on by default, its owner can turn it off).
// The gateway is the trust boundary:
//
//   - Only spans of a trace this gateway dispatched to THIS connection
//     recently are forwarded (dispatchedTraces): a daemon cannot write into a
//     trace it was never handed, nor invent one.
//   - Their resource identity is overwritten with what the gateway knows of
//     the connection (daemonRelayResource), so a daemon cannot claim to be
//     another service, daemon, machine type or org. A connection whose org
//     the gateway does not know relays nothing (relaysTraceSpans).
//
// None of it holds up the receive loop: a batch is queued for a small pool of
// forwarders, and dropped when it is over traceRelayMaxPayloadBytes or the
// queue is full, in slots or in bytes.

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	forgeobserve "github.com/reliant-labs/forge/pkg/observe"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/logging"
)

// TraceRelay forwards span batches a daemon relayed to the collector this
// process exports to, under policy. *forgeobserve.TraceForwarder implements it
// (observability.TraceForwarder).
type TraceRelay interface {
	// Enabled reports whether Forward sends anywhere: a gateway that exports
	// no traces tells its daemons not to relay (acceptsTraceSpans).
	Enabled() bool
	Forward(ctx context.Context, payload []byte, policy forgeobserve.RelayPolicy) (forgeobserve.RelayResult, error)
}

const (
	// daemonRelayServiceName is the service.name relayed spans are filed
	// under, whatever the daemon claimed.
	daemonRelayServiceName = "reliant-daemon"
	// attrOrgID names the org a relayed span's daemon belongs to.
	attrOrgID = "reliant.org.id"

	// dispatchedTraceWindow is how long a trace dispatched to a connection
	// stays accepted from it: at least this long, at most twice it
	// (dispatchedTraces rotates two generations). It covers the longest tool
	// call plus the daemon's batch delay.
	dispatchedTraceWindow = 30 * time.Minute
	// dispatchedTraceCap bounds one generation's traces per connection; a
	// full generation rotates early, forgetting the oldest.
	dispatchedTraceCap = 4096

	// traceRelayMaxPayloadBytes is the largest batch the gateway takes from a
	// daemon. relayDaemonSpans drops a larger one before it is queued, and the
	// forwarder is handed the same limit (RelayPolicy.MaxPayloadBytes) as its
	// own check. A daemon's batch of 256 spans carrying names, ids and timing
	// is a few tens of KiB.
	traceRelayMaxPayloadBytes = 1 << 20
	// traceRelayQueueSize bounds the batches waiting for a forwarder, across
	// every connection of this gateway; a batch that finds it full is dropped.
	traceRelayQueueSize = 256
	// traceRelayQueueMaxBytes bounds the bytes those batches hold: the daemon
	// stream has no message size limit, so the slot count alone does not bound
	// what the queue retains. A batch that would pass it is dropped.
	traceRelayQueueMaxBytes = 32 << 20
	// traceRelayWorkers is how many batches are forwarded at once.
	traceRelayWorkers = 2
	// traceRelayForwardTimeout bounds one forward to the collector.
	traceRelayForwardTimeout = 10 * time.Second
	// traceRelayDropLogInterval is how often dropped batches are reported.
	traceRelayDropLogInterval = time.Minute
)

// dispatchedTraces is the set of traces the gateway dispatched work under to
// one connection, in the last dispatchedTraceWindow or so: two generations,
// the older dropped whole when the newer is a window old (or full). The zero
// value is ready to use.
type dispatchedTraces struct {
	mu        sync.Mutex
	current   map[trace.TraceID]struct{}
	previous  map[trace.TraceID]struct{}
	rotatedAt time.Time
	// now is time.Now; tests replace it.
	now func() time.Time
}

func (t *dispatchedTraces) clock() time.Time {
	if t.now != nil {
		return t.now()
	}
	return time.Now()
}

// rotateLocked starts a new generation when the current one is a window old
// or full.
func (t *dispatchedTraces) rotateLocked(now time.Time) {
	if t.current == nil {
		t.current = make(map[trace.TraceID]struct{})
		t.rotatedAt = now
		return
	}
	if now.Sub(t.rotatedAt) < dispatchedTraceWindow && len(t.current) < dispatchedTraceCap {
		return
	}
	if now.Sub(t.rotatedAt) >= 2*dispatchedTraceWindow {
		// Idle past both generations: nothing in either is still accepted.
		t.previous = nil
	} else {
		t.previous = t.current
	}
	t.current = make(map[trace.TraceID]struct{})
	t.rotatedAt = now
}

// note records that work under id was dispatched to the connection.
func (t *dispatchedTraces) note(id trace.TraceID) {
	if !id.IsValid() {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rotateLocked(t.clock())
	t.current[id] = struct{}{}
}

// has reports whether work under id was dispatched to the connection recently.
func (t *dispatchedTraces) has(id trace.TraceID) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.current == nil {
		return false
	}
	t.rotateLocked(t.clock())
	if _, ok := t.current[id]; ok {
		return true
	}
	_, ok := t.previous[id]
	return ok
}

// dispatchTraceContext is traceContextOf for work sent to conn: the trace
// context the daemon continues, with its trace recorded as one conn may relay
// spans of. Only a sampled trace is recorded: the daemon records nothing under
// any other.
func dispatchTraceContext(ctx context.Context, conn *daemonConnection) map[string]string {
	if sc := trace.SpanContextFromContext(ctx); sc.IsSampled() {
		conn.dispatched.note(sc.TraceID())
	}
	return traceContextOf(ctx)
}

// relaysTraceSpans reports whether the gateway forwards spans conn relays.
// It needs the org the machine belongs to: every relayed span is filed under
// it, and the daemon's own claim is never trusted, so a connection whose org
// is not known (machineOrgAtConnect returned "") relays nothing.
func relaysTraceSpans(conn *daemonConnection) bool {
	return conn.orgID != ""
}

// daemonRelayResource is the resource identity stamped on every span conn
// relays, overwriting whatever the daemon put there. Only a connection
// relaysTraceSpans admits gets here, so the org is always the gateway's.
func daemonRelayResource(conn *daemonConnection) []attribute.KeyValue {
	daemonType := "unknown"
	if t := normalizeRegisteredDaemonType(conn.daemonType); t != nil {
		daemonType = *t
	}
	return []attribute.KeyValue{
		attribute.String("service.name", daemonRelayServiceName),
		attribute.String(attrDaemonID, conn.daemonID),
		attribute.String(attrDaemonType, daemonType),
		attribute.String(attrOrgID, conn.orgID),
	}
}

// traceRelayJob is one batch waiting for a forwarder.
type traceRelayJob struct {
	payload  []byte
	policy   forgeobserve.RelayPolicy
	daemonID string
}

// traceRelayQueue is the gateway's bounded pool of span forwarders, started on
// the first batch.
type traceRelayQueue struct {
	relay   TraceRelay
	once    sync.Once
	jobs    chan traceRelayJob
	dropped atomic.Int64
	// queuedBytes is the payload bytes of the batches in jobs, held to
	// traceRelayQueueMaxBytes.
	queuedBytes atomic.Int64
	// lastDropLog is when dropped batches were last reported (unix nanos).
	lastDropLog atomic.Int64
}

func newTraceRelayQueue(relay TraceRelay) *traceRelayQueue {
	if relay == nil {
		return nil
	}
	return &traceRelayQueue{relay: relay, jobs: make(chan traceRelayJob, traceRelayQueueSize)}
}

// offer queues job without waiting, and reports whether it was taken: not
// when its payload is over traceRelayMaxPayloadBytes, when the queue's bytes
// would pass traceRelayQueueMaxBytes, or when every slot is taken.
func (q *traceRelayQueue) offer(job traceRelayJob) bool {
	size := int64(len(job.payload))
	if size > traceRelayMaxPayloadBytes {
		q.noteDropped(job.daemonID, "batch over the size limit")
		return false
	}
	if q.queuedBytes.Add(size) > traceRelayQueueMaxBytes {
		q.queuedBytes.Add(-size)
		q.noteDropped(job.daemonID, "queue byte budget spent")
		return false
	}
	q.once.Do(func() {
		for range traceRelayWorkers {
			go q.run()
		}
	})
	select {
	case q.jobs <- job:
		return true
	default:
		q.queuedBytes.Add(-size)
		q.noteDropped(job.daemonID, "queue full")
		return false
	}
}

// run forwards queued batches for the life of the process.
func (q *traceRelayQueue) run() {
	for job := range q.jobs {
		q.queuedBytes.Add(-int64(len(job.payload)))
		q.forward(job)
	}
}

func (q *traceRelayQueue) forward(job traceRelayJob) {
	defer func() {
		if r := recover(); r != nil {
			logging.Error(LOG_PREFIX_TOOLS_DAEMON+" Panic forwarding relayed daemon spans", "panic", r, "daemonID", job.daemonID)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), traceRelayForwardTimeout)
	defer cancel()
	res, err := q.relay.Forward(ctx, job.payload, job.policy)
	if err != nil {
		logging.Debug(LOG_PREFIX_TOOLS_DAEMON+" Relayed daemon spans not forwarded",
			"daemonID", job.daemonID, "accepted", res.Accepted, "dropped", res.Dropped, "error", err)
	}
}

// noteDropped counts a batch the gateway did not queue and reports the count,
// with the latest reason, at most once a traceRelayDropLogInterval.
func (q *traceRelayQueue) noteDropped(daemonID, reason string) {
	n := q.dropped.Add(1)
	now := time.Now().UnixNano()
	last := q.lastDropLog.Load()
	if now-last < int64(traceRelayDropLogInterval) || !q.lastDropLog.CompareAndSwap(last, now) {
		return
	}
	logging.Warn(LOG_PREFIX_TOOLS_DAEMON+" Dropping relayed daemon span batches",
		"reason", reason, "dropped_total", n, "daemonID", daemonID)
}

// acceptsTraceSpans is what the gateway tells a registering daemon
// (RegistrationAck.accepts_trace_spans): whether it forwards the spans conn
// relays anywhere. A daemon relays none on a stream whose gateway did not say
// so.
func (s *Service) acceptsTraceSpans(conn *daemonConnection) bool {
	return s.traceRelay != nil && s.traceRelay.relay.Enabled() && relaysTraceSpans(conn)
}

// relayDaemonSpans hands one relayed batch to the forwarders, from the receive
// loop: it never waits. On a gateway with nowhere to forward, or from a
// connection relaysTraceSpans refuses, it is dropped.
func (s *Service) relayDaemonSpans(conn *daemonConnection, spans *reliantv1.DaemonTraceSpans) {
	if s.traceRelay == nil || len(spans.GetOtlpTraces()) == 0 {
		return
	}
	if !relaysTraceSpans(conn) {
		s.traceRelay.noteDropped(conn.daemonID, "connection has no known org")
		return
	}
	s.traceRelay.offer(traceRelayJob{
		payload: spans.GetOtlpTraces(),
		policy: forgeobserve.RelayPolicy{
			MaxPayloadBytes: traceRelayMaxPayloadBytes,
			AllowTrace:      conn.dispatched.has,
			ResourceAttrs:   daemonRelayResource(conn),
		},
		daemonID: conn.daemonID,
	})
}
