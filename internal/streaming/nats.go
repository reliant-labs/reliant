// Leaf utility package: the exported surface is concrete helpers over the
// stdlib or the OS, with no collaborator to fake and no second implementation.
// An interface here would have exactly one implementor and one caller shape,
// which is indirection without a seam.
//
//forge:lint-disable-next-line forge-exclude-contract-outbound-io: nats.go IS the JetStream-backed StreamingHub, an outbound I/O adapter behind the StreamingHub interface its consumers take
//forge:exclude-contract: NATS-backed streaming hub for chat events
package streaming

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reliant-labs/forge/pkg/observe/natsotel"
	"github.com/reliant-labs/forge/pkg/serverkit"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/natsutil"
	"github.com/reliant-labs/reliant/internal/observability"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const (
	natsStreamName = "STREAMING_DELTAS"
	natsSubjectPfx = "streaming.chat."

	// maxDeltaConsumers caps the stream's consumers: one per open chat stream,
	// each kept about 5 minutes after its chat closes. NATS 2.15 caps a stream
	// that declares no limit, or -1, at 1,000. 10,000 idle consumers took a
	// broker to 380 MiB, so this keeps them near half of that. Past it a new
	// subscription gets no live deltas; the chat still updates from the DB.
	maxDeltaConsumers = 5000

	// streamWait is how long NewNATSHub waits for the deltas stream in all. The
	// stream lives in one member's memory, so while that member restarts the
	// broker refuses it ("stream is offline"). The boot probes answer meanwhile,
	// so the wait holds back readiness and restarts nothing.
	streamWait = 2 * time.Minute
	// streamTry bounds one try.
	streamTry = 10 * time.Second
)

// NATSHub implements StreamingHub using NATS JetStream.
// It uses a memory-backed stream with short retention for ephemeral streaming deltas.
type NATSHub struct {
	nc *nats.Conn
	js jetstream.JetStream

	// Track subscribers for stats
	subscribers sync.Map // map[string]*sync.Map[uint64]*NATSSubscription
	nextID      atomic.Uint64

	// metrics
	publishCount   atomic.Uint64
	dropCount      atomic.Uint64
	coalesceCount  atomic.Uint64
	subscribeCount atomic.Uint64
}

// NATSSubscription represents a single subscription to chat events via NATS.
type NATSSubscription struct {
	id     uint64
	chatID string
	events chan StreamingDelta
	cancel context.CancelFunc // stops the consumer goroutine
	hub    *NATSHub
	once   sync.Once // guards deregister
}

// Events returns the channel to receive streaming deltas.
func (s *NATSSubscription) Events() <-chan StreamingDelta {
	return s.events
}

// Unsubscribe stops the subscription. It only signals cancellation; the
// consume loop (the sole sender) observes the cancel, unhooks itself, and
// closes the events channel. Keeping the close on the sender side means a
// blocking delivery can never race a close and panic.
func (s *NATSSubscription) Unsubscribe() {
	s.cancel()
}

// streamConfig is the declared shape of the deltas stream. It is used both at
// startup and by ensureStream on the subscribe path, so the two can never
// drift into describing different streams.
func streamConfig() jetstream.StreamConfig {
	return jetstream.StreamConfig{
		Name:     natsStreamName,
		Subjects: []string{natsSubjectPfx + "*"},
		Storage:  jetstream.MemoryStorage,
		MaxAge:   5 * time.Minute,
		MaxBytes: 128 * 1024 * 1024, // 128 MB cap

		MaxConsumers: maxDeltaConsumers,
	}
}

// NewNATSHub creates a new NATS JetStream streaming hub. It waits for the
// broker to serve the deltas stream, for streamWait at most or until ctx ends:
// a process that starts while NATS restarts would otherwise exit. Each failed
// try is logged at WARN with its error; the last one is in the error returned.
func NewNATSHub(ctx context.Context, ep natsutil.Endpoint) (*NATSHub, error) {
	return newNATSHub(ctx, ep, streamWait)
}

func newNATSHub(ctx context.Context, ep natsutil.Endpoint, wait time.Duration) (*NATSHub, error) {
	h := &NATSHub{}
	err := serverkit.RetryConnect(ctx, serverkit.ConnectPolicy{
		Name:           "streaming-deltas",
		Timeout:        wait,
		AttemptTimeout: streamTry,
		MaxBackoff:     5 * time.Second,
		LogEvery:       time.Nanosecond, // every failed try
		Logger:         slog.Default(),
	}, func(ctx context.Context) error {
		if h.nc == nil {
			nc, err := natsutil.Connect(ep)
			if err != nil {
				return err
			}
			js, err := jetstream.New(nc)
			if err != nil {
				nc.Close()
				return err
			}
			h.nc, h.js = nc, js
		}
		return h.ensureStream(ctx)
	})
	if err != nil {
		if h.nc != nil {
			h.nc.Close()
		}
		return nil, fmt.Errorf("stream %s: %w", natsStreamName, err)
	}
	return h, nil
}

// ensureStream recreates the deltas stream if it has gone missing.
//
// The stream is MemoryStorage, so it does not survive a NATS restart — and
// nothing else recreates it, because it was only ever created in NewNATSHub at
// process start. A NATS restart underneath a running api-server therefore left
// every OrderedConsumer call failing with "stream not found" forever. That is
// not a quiet degradation: the subscribe failure ends the StreamUserUpdates
// RPC, the client reconnects, resubscribes, fails again, and the resulting
// reconnect loop ran at ~20 cycles/second with a full chat refetch per cycle.
//
// Recreating on demand is safe and cheap: CreateOrUpdateStream is idempotent,
// and we only pay the round-trip when the consumer could not be created.
// Losing the buffered deltas is acceptable — the stream is a 5-minute
// ephemeral buffer, and durable state is replayed from the DB by the snapshot
// and since_seq catch-up.
func (h *NATSHub) ensureStream(ctx context.Context) error {
	_, err := h.js.CreateOrUpdateStream(ctx, streamConfig())
	return err
}

// Publish broadcasts a streaming delta to all subscribers of a chat via NATS.
// Non-blocking — if publish fails, the event is logged and dropped.
func (h *NATSHub) Publish(ctx context.Context, chatID string, delta StreamingDelta) {
	h.publishCount.Add(1)

	data, err := json.Marshal(delta)
	if err != nil {
		h.dropCount.Add(1)
		observability.StreamingErrorsTotal.WithLabelValues("marshal").Inc()
		logging.WarnContext(ctx, "[NATSHub] Failed to marshal delta",
			"chatID", chatID[:min(8, len(chatID))],
			"error", err)
		return
	}

	subject := natsSubjectPfx + chatID
	msg := natsotel.NewMsg(ctx, subject, data)
	// PublishMsgAsync is non-blocking; we intentionally ignore the ack future.
	if _, err := h.js.PublishMsgAsync(msg); err != nil {
		h.dropCount.Add(1)
		observability.NATSErrorsTotal.WithLabelValues("streaming.chat", "publish").Inc()
		logging.WarnContext(ctx, "[NATSHub] Failed to publish delta",
			"chatID", chatID[:min(8, len(chatID))],
			"error", err)
		return
	}
	observability.NATSPublishTotal.WithLabelValues("streaming.chat").Inc()
}

// PublishEvent is a convenience method that extracts chatID from a ChatEvent.
func (h *NATSHub) PublishEvent(ctx context.Context, event ChatEvent) {
	h.Publish(ctx, event.ChatID, event.Delta)
}

// Subscribe creates a new subscription for events from a specific chat.
// The subscription is automatically cleaned up when ctx is cancelled.
func (h *NATSHub) Subscribe(ctx context.Context, chatID string) Subscription {
	id := h.nextID.Add(1)
	h.subscribeCount.Add(1)

	subCtx, subCancel := context.WithCancel(ctx)

	sub := &NATSSubscription{
		id:     id,
		chatID: chatID,
		events: make(chan StreamingDelta, subscriberBufferSize),
		cancel: subCancel,
		hub:    h,
	}

	// Register in subscriber map
	chatSubs, _ := h.subscribers.LoadOrStore(chatID, &sync.Map{})
	chatSubs.(*sync.Map).Store(id, sub)

	logging.DebugContext(ctx, "[NATSHub] New subscriber",
		"chatID", chatID[:min(8, len(chatID))],
		"subscriberID", id)

	// Start consumer goroutine
	go h.consumeLoop(subCtx, sub)

	return sub
}

// deliver sends a delta to the subscriber, blocking until the consumer accepts
// it or the subscription is torn down. This is the backpressure path: a slow
// consumer slows the reader (JetStream buffers upstream) instead of losing
// events. Returns false if ctx was cancelled, signalling the caller to exit.
func (h *NATSHub) deliver(ctx context.Context, sub *NATSSubscription, delta StreamingDelta) bool {
	select {
	case sub.events <- delta:
		return true
	case <-ctx.Done():
		return false
	}
}

// consumeLoop reads messages from a NATS ordered consumer and forwards them to the subscription channel.
func (h *NATSHub) consumeLoop(ctx context.Context, sub *NATSSubscription) {
	// The consume loop is the sole sender on sub.events, so it owns the close:
	// deregister (idempotent) unhooks the subscriber and stops the consumer,
	// then — because the loop has returned and no send is in flight — we close
	// the channel exactly once. External Unsubscribe only signals via cancel;
	// it never closes, so a blocking deliver can't race a close and panic.
	defer func() {
		h.deregister(sub)
		close(sub.events)
	}()

	consumerCfg := jetstream.OrderedConsumerConfig{
		FilterSubjects: []string{natsSubjectPfx + sub.chatID},
	}
	consumer, err := h.js.OrderedConsumer(ctx, natsStreamName, consumerCfg)
	// A missing stream means NATS restarted under us and wiped this
	// memory-backed stream. Recreate it and retry once rather than failing the
	// subscribe — a failed subscribe ends the caller's stream RPC and drives a
	// client reconnect loop that never heals on its own.
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		observability.StreamingErrorsTotal.WithLabelValues("stream_missing").Inc()
		logging.WarnContext(ctx, "[NATSHub] Deltas stream missing — recreating",
			"chatID", sub.chatID[:min(8, len(sub.chatID))],
			"stream", natsStreamName)
		if ensureErr := h.ensureStream(ctx); ensureErr != nil {
			observability.StreamingErrorsTotal.WithLabelValues("stream_recreate").Inc()
			logging.WarnContext(ctx, "[NATSHub] Failed to recreate deltas stream",
				"chatID", sub.chatID[:min(8, len(sub.chatID))],
				"error", ensureErr)
			return
		}
		consumer, err = h.js.OrderedConsumer(ctx, natsStreamName, consumerCfg)
	}
	if err != nil {
		observability.StreamingErrorsTotal.WithLabelValues("consumer_create").Inc()
		logging.WarnContext(ctx, "[NATSHub] Failed to create ordered consumer",
			"chatID", sub.chatID[:min(8, len(sub.chatID))],
			"error", err)
		return
	}

	iter, err := consumer.Messages()
	if err != nil {
		observability.StreamingErrorsTotal.WithLabelValues("iterator_start").Inc()
		logging.WarnContext(ctx, "[NATSHub] Failed to start message iterator",
			"chatID", sub.chatID[:min(8, len(sub.chatID))],
			"error", err)
		return
	}
	defer iter.Stop()

	// Watch for context cancellation to unblock iter.Next()
	go func() {
		<-ctx.Done()
		iter.Stop()
	}()

	// pending holds a coalesced run of content-text deltas that could not be
	// delivered immediately because the consumer's channel was full. We only
	// ever carry when the channel is full — i.e. the consumer is behind, not
	// idle — so a merged chunk is always flushed by the next delta or by the
	// structural delta (content_block_stop / message_stop) that ends every
	// message. Structural deltas are never carried or dropped: losing one
	// corrupts the rendered message (orphaned tool calls, stuck placeholders).
	var pending *StreamingDelta

	// One span per producer stream this subscriber receives, not one per
	// delta: a span per token was 94% of the API server's spans and said
	// nothing a count does not.
	delivery := &deliverySpan{chatID: sub.chatID}
	defer delivery.end()

	for {
		// Opportunistically flush a carried chunk the moment the consumer has
		// room, without blocking the reader.
		if pending != nil {
			select {
			case sub.events <- *pending:
				pending = nil
			default:
			}
		}

		msg, err := iter.Next()
		if err != nil {
			// Iterator stopped (context cancelled or connection closed) — exit cleanly
			return
		}

		observability.NATSReceiveTotal.WithLabelValues("streaming.chat").Inc()

		var delta StreamingDelta
		if err := json.Unmarshal(msg.Data(), &delta); err != nil {
			observability.StreamingErrorsTotal.WithLabelValues("unmarshal").Inc()
			logging.WarnContext(ctx, "[NATSHub] Failed to unmarshal delta",
				"chatID", sub.chatID[:min(8, len(sub.chatID))],
				"error", err)
			continue
		}
		delivery.observe(ctx, msg.Headers(), delta)

		// Fast path: consumer keeping up — hand the delta off without blocking.
		// Only taken when nothing is carried, so ordering is preserved.
		if pending == nil {
			select {
			case sub.events <- delta:
				continue
			default:
			}
		}

		if delta.coalescible() {
			// Merge into the carried chunk when they target the same block; the
			// consumer catches up with one larger send instead of a backlog.
			if pending != nil && pending.canCoalesceWith(delta) {
				merged := pending.coalesce(delta)
				pending = &merged
				h.coalesceCount.Add(1)
				observability.StreamingErrorsTotal.WithLabelValues("coalesced").Inc()
				continue
			}
			// A carried chunk for a different block/thread must land before this
			// one — flush it (blocking) to preserve order, then carry the new one.
			if pending != nil {
				if !h.deliver(ctx, sub, *pending) {
					return
				}
			}
			d := delta
			pending = &d
			continue
		}

		// Structural delta: flush any carried text first (order), then deliver
		// this one. Both block so nothing is lost — the reader slows and
		// JetStream buffers upstream instead of dropping events.
		if pending != nil {
			if !h.deliver(ctx, sub, *pending) {
				return
			}
			pending = nil
		}
		if !h.deliver(ctx, sub, delta) {
			return
		}
	}
}

// deregister unhooks a subscriber from the hub and stops its consumer. It does
// NOT close sub.events — the consume loop owns that, closing after it returns
// so no send can be in flight. Idempotent: safe to call from both the loop's
// teardown and (defensively) elsewhere.
func (h *NATSHub) deregister(sub *NATSSubscription) {
	sub.once.Do(func() {
		// Cancel the consumer goroutine context
		sub.cancel()

		// Remove from subscriber map
		if chatSubs, ok := h.subscribers.Load(sub.chatID); ok {
			chatSubs.(*sync.Map).Delete(sub.id)

			// Clean up empty chat maps
			isEmpty := true
			chatSubs.(*sync.Map).Range(func(_, _ interface{}) bool {
				isEmpty = false
				return false
			})
			if isEmpty {
				h.subscribers.Delete(sub.chatID)
			}
		}

		logging.Debug("[NATSHub] Subscriber unsubscribed",
			"chatID", sub.chatID[:min(8, len(sub.chatID))],
			"subscriberID", sub.id)
	})
}

// SubscriberCount returns the number of active subscribers for a chat.
func (h *NATSHub) SubscriberCount(chatID string) int {
	chatSubs, ok := h.subscribers.Load(chatID)
	if !ok {
		return 0
	}

	count := 0
	chatSubs.(*sync.Map).Range(func(_, _ interface{}) bool {
		count++
		return true
	})
	return count
}

// TotalSubscriberCount returns the total number of active subscribers.
func (h *NATSHub) TotalSubscriberCount() int {
	total := 0
	h.subscribers.Range(func(_, value interface{}) bool {
		value.(*sync.Map).Range(func(_, _ interface{}) bool {
			total++
			return true
		})
		return true
	})
	return total
}

// Stats returns current hub statistics.
func (h *NATSHub) Stats() HubStats {
	activeChats := 0
	h.subscribers.Range(func(_, _ interface{}) bool {
		activeChats++
		return true
	})

	return HubStats{
		TotalPublished:   h.publishCount.Load(),
		TotalDropped:     h.dropCount.Load(),
		TotalCoalesced:   h.coalesceCount.Load(),
		TotalSubscribers: h.subscribeCount.Load(),
		ActiveChats:      activeChats,
	}
}

// IsConnected reports whether the underlying NATS connection is connected.
func (h *NATSHub) IsConnected() bool { return h.nc.IsConnected() }

// Close shuts down the hub, draining the NATS connection gracefully.
func (h *NATSHub) Close() error {
	return h.nc.Drain()
}

// deliverySpan is the span for one producer stream — one LLM response — as a
// subscriber receives it: a child of the producer's span (the trace context
// every delta carries in its NATS headers), lasting from the first delta to
// the last, with the number of deltas delivered. A stream ends at its
// message_stop, when deltas start arriving from another producer span, or
// when the subscription ends.
type deliverySpan struct {
	chatID   string
	producer trace.SpanContext
	span     trace.Span
	deltas   int
}

func (d *deliverySpan) observe(ctx context.Context, headers nats.Header, delta StreamingDelta) {
	parent := natsotel.Extract(ctx, headers)
	sc := trace.SpanContextFromContext(parent)
	if !sc.IsValid() {
		// A delta with no producer trace has nothing to be a child of; a
		// root span per stream would be a one-span trace of its own.
		d.end()
		return
	}
	if d.span == nil || !sc.Equal(d.producer) {
		d.end()
		// Resolved per stream, not cached in a package var: a tracer taken
		// from the global provider before it is installed stays a no-op once
		// the provider has been replaced.
		_, d.span = otel.Tracer("reliant.nats").Start(parent, "nats.consume.streaming",
			trace.WithSpanKind(trace.SpanKindConsumer),
			trace.WithAttributes(
				attribute.String("messaging.system", "nats"),
				attribute.String("messaging.destination.name", natsSubjectPfx+"*"),
				attribute.String("chat_id", d.chatID),
			))
		d.producer = sc
	}
	d.deltas++
	if delta.DeltaType == DeltaTypeMessageStop || delta.DeltaType == DeltaTypeStreamCancelled {
		d.end()
	}
}

func (d *deliverySpan) end() {
	if d.span == nil {
		return
	}
	d.span.SetAttributes(attribute.Int("streaming.deltas", d.deltas))
	d.span.End()
	d.span, d.producer, d.deltas = nil, trace.SpanContext{}, 0
}
