// Copyright (c) 2026 Reliant Labs
package toolexec

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/reliant-labs/forge/pkg/observe/natsotel"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/observability"
	"github.com/reliant-labs/reliant/pkg/daemonwire"
)

// An open terminal outlives its daemon's gateway stream.
//
// A terminal's shell lives in the daemon, and its output reaches the browser
// through a subscription the gateway holds for ONE stream of that daemon. When
// the stream ended (a gateway rollout, a network drop, a daemon that replaced
// itself and kept its shells) the shell carried on and nobody was subscribed
// to it any more: the terminal went silent until the browser gave up and
// opened a new shell. The api-server, which holds the browser's connection,
// subscribes again on each new stream, with the same session id.
//
// Once per stream, exactly. A gateway that predates the acknowledged subscribe
// starts a second forwarder for a repeated one and every byte arrives twice.
// What tells streams apart is the daemon's attachment lease: the gateway
// writes a new attached_at for every stream it registers, before the stream's
// NATS subjects go live and before it announces the connect. Gateways in the
// field already do, so this needs nothing new from them.
//
// What wakes the resubscriber is the gateway's connected and disconnected
// events. They ride plain NATS and get lost, so it also looks for itself:
// often while the daemon is away, seldom otherwise.

// TerminalStreamChange is what happened to the daemon stream an open terminal
// is carried on. It is this process's own news to the terminal's consumer and
// never crosses NATS.
type TerminalStreamChange int

const (
	// TerminalStreamUnchanged: the event is output or the session's end.
	TerminalStreamUnchanged TerminalStreamChange = iota
	// TerminalStreamPaused: no gateway holds the daemon's stream. Input sent
	// now is lost. Not reported for a machine that is suspended, starting,
	// failed or gone: its shells are not coming back.
	TerminalStreamPaused
	// TerminalStreamResumed: the terminal is subscribed on a live stream
	// again. The daemon may still answer that it no longer has the session,
	// with an Error event.
	TerminalStreamResumed
)

// ResumableTerminalRouter is a DaemonRouter that keeps a terminal subscribed
// across its daemon's reconnects.
type ResumableTerminalRouter interface {
	// SubscribeResumableTerminalOutput is SubscribeTerminalOutput for as
	// long as the caller holds it: it subscribes again on every new stream
	// of the daemon, and reports TerminalStreamPaused and
	// TerminalStreamResumed on the returned channel. resumable is false when
	// the daemon's streams cannot be told apart, and then this is
	// SubscribeTerminalOutput and nothing more.
	SubscribeResumableTerminalOutput(ctx context.Context, userID, sessionID string) (events <-chan *TerminalOutputEvent, unsub func(), resumable bool, err error)
}

var _ ResumableTerminalRouter = (*NATSDaemonRouter)(nil)

// Variables so tests can shrink them.
var (
	// terminalAwayCheckInterval is how often an away daemon is looked for,
	// for the first DaemonReconnectGrace. The connected event is the usual
	// way back; this is for one that was lost.
	terminalAwayCheckInterval = reconnectProbeInterval
	// terminalIdleCheckInterval is how often a terminal checks that its
	// stream is still the one it subscribed on, and how often a daemon away
	// for longer than the grace is looked for.
	terminalIdleCheckInterval = 30 * time.Second
	// terminalStreamSettle is how long a stream nobody announced must be the
	// daemon's before a terminal is subscribed on it (follow).
	terminalStreamSettle = 5 * time.Second
	// terminalSubscribeAckTimeout is how long a resubscribe waits for the
	// gateway's acknowledgement. A gateway that predates it never answers.
	terminalSubscribeAckTimeout = time.Second
)

// terminalSubscribeAck is the gateway's answer to a terminal.subscribe that
// names a reply subject. A publisher that names none gets none.
type terminalSubscribeAck struct {
	// Error is why the session is not being forwarded; empty when it is.
	Error string `json:"error,omitempty"`
}

// terminalSubscribeRefusal reads an answer to a terminal.subscribe: why the
// session is not being forwarded, "" when it is. NATS itself answers a request
// nobody received, with an empty message and status 503.
func terminalSubscribeRefusal(reply *nats.Msg) string {
	if len(reply.Data) == 0 && reply.Header.Get("Status") == "503" {
		return nats.ErrNoResponders.Error()
	}
	var ack terminalSubscribeAck
	if err := json.Unmarshal(reply.Data, &ack); err != nil {
		return ""
	}
	return ack.Error
}

// SubscribeResumableTerminalOutput implements ResumableTerminalRouter.
func (r *NATSDaemonRouter) SubscribeResumableTerminalOutput(ctx context.Context, userID, sessionID string) (<-chan *TerminalOutputEvent, func(), bool, error) {
	daemonID, err := r.resolveTerminalDaemonID(ctx, userID)
	if err != nil {
		return nil, nil, false, err
	}
	t := &terminalResubscriber{
		r: r, userID: userID, daemonID: daemonID, sessionID: sessionID, openedAt: time.Now(),
		connected: make(chan time.Time, 1), dropped: make(chan struct{}, 1), opened: make(chan string, 1),
	}
	// Listening first, then the stream identified, then the subscribe: a
	// stream that changes at any point from here on is noticed.
	stopListening, reply := t.listen(ctx)
	t.stream = t.currentStream(ctx)
	queue, stop, err := r.openTerminalOutput(ctx, userID, daemonID, sessionID, reply)
	if err != nil {
		stopListening()
		return nil, nil, false, err
	}
	if t.stream.IsZero() {
		stopListening()
		return queue.C(), stop, false, nil
	}
	t.queue = queue

	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t.run(runCtx)
	}()
	var once sync.Once
	unsub := func() {
		once.Do(func() {
			cancel()
			stopListening()
			stop() // releases a send run is waiting on
			<-done
		})
	}
	return queue.C(), unsub, true, nil
}

// terminalResubscriber keeps one terminal subscribed. Its state belongs to
// run's goroutine.
type terminalResubscriber struct {
	r                           *NATSDaemonRouter
	userID, daemonID, sessionID string
	queue                       *TerminalOutputQueue

	// connected holds the newest stream a gateway announced, by its
	// registration time (zero from a gateway that does not send it); dropped
	// says one ended.
	connected chan time.Time
	dropped   chan struct{}
	// opened gets the answer to the subscribe the terminal opened with: why no
	// gateway took it, or "" from one that did. One that predates the
	// acknowledgement took it and never says so. Nil once the terminal has
	// subscribed again, when a late answer means nothing.
	opened chan string

	// stream identifies the stream the terminal is subscribed on: its
	// lease's attached_at. Zero while it is on none.
	stream time.Time
	// openAcked is set from a gateway acknowledging the opening subscribe
	// until the terminal has subscribed again. It may have been the stream
	// before this one that took it.
	openAcked bool
	openedAt  time.Time
	// unannounced is a newer stream a check found by itself, and since when;
	// see terminalStreamSettle.
	unannounced      time.Time
	unannouncedSince time.Time
	// checkSoon is set when the last check settled nothing.
	checkSoon bool
	// awaySince is when the daemon was found to have no stream; zero while
	// it has one.
	awaySince time.Time
}

// listen subscribes to the gateway's connected and disconnected events for the
// daemon, and to the answer to the opening subscribe on reply. An event that
// cannot be heard costs promptness only (run's timer).
func (t *terminalResubscriber) listen(ctx context.Context) (stop func(), reply string) {
	var subs []*nats.Subscription
	hear := func(event daemonwire.EventType, handle nats.MsgHandler) {
		sub, err := t.r.nc.Subscribe(daemonwire.Subject(t.daemonID, event), handle)
		if err != nil {
			logging.WarnContext(ctx, "[NATSDaemonRouter] cannot hear a terminal's daemon reconnect; checking on a timer only",
				"daemon_id", t.daemonID, "event", event, "error", err)
			return
		}
		subs = append(subs, sub)
	}
	hear(daemonwire.EventConnected, func(msg *nats.Msg) {
		var registered time.Time
		if evt, err := daemonwire.UnmarshalEvent(msg.Data); err == nil && evt.RegisteredAt != nil {
			registered = *evt.RegisteredAt
		}
		// The newest replaces one not handled yet. This callback is the only
		// sender, so the second send cannot block.
		select {
		case <-t.connected:
		default:
		}
		t.connected <- registered
	})
	hear(daemonwire.EventDisconnected, func(*nats.Msg) {
		select {
		case t.dropped <- struct{}{}:
		default:
		}
	})
	inbox, opened := t.r.nc.NewInbox(), t.opened
	sub, err := t.r.nc.Subscribe(inbox, func(msg *nats.Msg) {
		select {
		case opened <- terminalSubscribeRefusal(msg):
		default: // the first answer is the one
		}
	})
	if err != nil {
		logging.WarnContext(ctx, "[NATSDaemonRouter] cannot hear whether a terminal's subscribe was taken",
			"daemon_id", t.daemonID, "session_id", t.sessionID, "error", err)
	} else {
		subs, reply = append(subs, sub), inbox
	}
	return func() {
		for _, sub := range subs {
			_ = sub.Unsubscribe()
		}
	}, reply
}

func (t *terminalResubscriber) run(ctx context.Context) {
	timer := time.NewTimer(t.nextCheck())
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case refusal := <-t.opened:
			t.openAnswered(ctx, refusal)
		case registered := <-t.connected:
			// NATS sends the answer first; the two reach here on goroutines
			// of their own.
			select {
			case refusal := <-t.opened:
				t.openAnswered(ctx, refusal)
			default:
			}
			t.checkSoon = false
			t.announced(ctx, registered)
		case <-t.dropped:
			t.check(ctx)
		case <-timer.C:
			t.check(ctx)
		}
		timer.Reset(t.nextCheck())
	}
}

func (t *terminalResubscriber) away() bool { return !t.awaySince.IsZero() }

func (t *terminalResubscriber) nextCheck() time.Duration {
	if t.checkSoon || t.away() && time.Since(t.awaySince) < DaemonReconnectGrace {
		return terminalAwayCheckInterval
	}
	return terminalIdleCheckInterval
}

// check asks whether a gateway holds a stream of the daemon's. A disconnected
// event alone does not say none does: a daemon moved off a draining replica
// has its new stream before its old one ends.
func (t *terminalResubscriber) check(ctx context.Context) {
	t.checkSoon = false
	probeCtx, cancel := context.WithTimeout(ctx, reconnectProbeTimeout)
	defer cancel()
	_, err := t.r.nc.RequestWithContext(probeCtx, daemonSubject(toolOnlineSubject, t.userID, t.daemonID), nil)
	switch {
	case ctx.Err() != nil:
	case err == nil:
		// Any answer: a daemon draining for a restart is not "online" for
		// tool calls, but its terminals still flow.
		t.answered(ctx)
	case errors.Is(err, nats.ErrNoResponders):
		t.pause(ctx)
	default:
		t.checkSoon = true // slow is not gone
	}
}

// openAnswered handles the answer to the subscribe the terminal opened with.
// One nobody took leaves the terminal on no stream: it opened between a
// stream's lease and its subjects, or as a stream ended. The next stream
// announced, or found by a check, is then a new one like any other.
func (t *terminalResubscriber) openAnswered(ctx context.Context, refusal string) {
	if refusal == "" {
		t.openAcked = true
		return
	}
	logging.InfoContext(ctx, "[NATSDaemonRouter] No gateway took a terminal's subscribe; subscribing again once its daemon's stream is live",
		"daemon_id", t.daemonID, "session_id", t.sessionID, "reason", refusal)
	t.stream = time.Time{}
	t.checkSoon = true
}

// announced handles a gateway saying it registered a stream of the daemon's,
// which it does once the stream's subjects are live.
func (t *terminalResubscriber) announced(ctx context.Context, registered time.Time) {
	stream := t.currentStream(ctx)
	// A stream's lease is written before it registers, so a lease from after
	// that belongs to a newer stream, not live yet. Subscribing now would
	// reach the announced one and take the newer for done; its own
	// announcement is coming.
	superseded := !registered.IsZero() && stream.After(registered)
	// Announced only now, the stream read as the terminal opened may not have
	// been live yet, and the one before it took the subscribe. Asking again is
	// harmless to a gateway that acknowledges; one that does not would send
	// everything twice if it was this stream after all.
	subscribed := stream.Equal(t.stream) && !t.openAcked
	if stream.IsZero() || superseded || subscribed {
		t.checkSoon = true
		return
	}
	t.follow(ctx, stream)
}

// answered handles a check that found a gateway holding a stream of the
// daemon's, which may be one whose announcement was lost.
func (t *terminalResubscriber) answered(ctx context.Context) {
	stream := t.currentStream(ctx)
	switch {
	case stream.IsZero():
		// A stream nobody can identify is left alone until it can be:
		// subscribing on a guess is how a terminal is subscribed twice.
		t.checkSoon = t.away()
	case stream.Equal(t.stream):
		t.unannounced = time.Time{}
		// Once, in case its announcement was lost: see announced.
		if t.openAcked && time.Since(t.openedAt) >= terminalStreamSettle && t.resubscribe(ctx) {
			t.opened, t.openAcked = nil, false
		}
		if t.away() {
			t.resumed(ctx) // the gateway was unreachable, its stream intact
		}
	case !stream.Equal(t.unannounced):
		// Its lease is there, its subjects may not be: what answered can
		// be the stream before it. The announcement normally ends the
		// wait; without one, time does.
		t.unannounced, t.unannouncedSince = stream, time.Now()
		t.checkSoon = true
	case time.Since(t.unannouncedSince) < terminalStreamSettle:
		t.checkSoon = true
	default:
		t.follow(ctx, stream)
	}
}

// follow subscribes the terminal on stream, a live one it is not on yet.
func (t *terminalResubscriber) follow(ctx context.Context, stream time.Time) {
	if !t.resubscribe(ctx) {
		t.pause(ctx)
		return
	}
	t.stream, t.unannounced = stream, time.Time{}
	t.opened, t.openAcked = nil, false
	logging.InfoContext(ctx, "[NATSDaemonRouter] Terminal subscribed again on its daemon's new stream",
		"user_id", t.userID, "daemon_id", t.daemonID, "session_id", t.sessionID, "stream", stream)
	t.resumed(ctx)
}

// resubscribe asks the gateway to forward the session's output, and reports
// whether a gateway took the request. NATS says so when nobody did, whatever
// the gateway's age; silence is one that predates the acknowledgement.
func (t *terminalResubscriber) resubscribe(ctx context.Context) bool {
	payload, err := terminalSubscribePayload(t.sessionID)
	if err != nil {
		return false
	}
	subject := daemonSubject(terminalSubscribeSubject, t.userID, t.daemonID) + "." + t.sessionID
	ackCtx, cancel := context.WithTimeout(ctx, terminalSubscribeAckTimeout)
	defer cancel()
	reply, err := t.r.nc.RequestMsgWithContext(ackCtx, natsotel.NewMsg(ctx, subject, payload))
	switch {
	case ctx.Err() != nil, errors.Is(err, nats.ErrNoResponders):
		return false
	case errors.Is(err, context.DeadlineExceeded):
	case err != nil:
		observability.NATSErrorsTotal.WithLabelValues("daemon.terminal.subscribe", "publish").Inc()
		return false
	default:
		if refusal := terminalSubscribeRefusal(reply); refusal != "" {
			logging.InfoContext(ctx, "[NATSDaemonRouter] Gateway could not take a terminal's resubscribe",
				"daemon_id", t.daemonID, "session_id", t.sessionID, "error", refusal)
			return false
		}
	}
	observability.NATSPublishTotal.WithLabelValues("daemon.terminal.subscribe").Inc()
	return true
}

func (t *terminalResubscriber) pause(ctx context.Context) {
	if t.away() || ctx.Err() != nil {
		return
	}
	t.awaySince = time.Now()
	if !t.shellMayReturn(ctx) {
		return
	}
	t.send(ctx, TerminalStreamPaused)
}

func (t *terminalResubscriber) resumed(ctx context.Context) {
	t.awaySince = time.Time{}
	t.send(ctx, TerminalStreamResumed)
}

// send puts a change in the terminal's queue beside its output, which has a
// goroutine of its own: the queue keeps each one's order, and nothing here
// depends on theirs relative to each other.
func (t *terminalResubscriber) send(ctx context.Context, change TerminalStreamChange) {
	if err := t.queue.Send(&TerminalOutputEvent{SessionID: t.sessionID, Stream: change}); errors.Is(err, ErrTerminalOutputOverflow) {
		t.r.terminalOutputOverflowed(ctx, nil, "api", t.userID, t.sessionID, "timeout", terminalOutputSendTimeout)
	}
}

// shellMayReturn reports whether the machine can come back with the shell it
// had: not one that is suspended, starting, failed or deleted. It reads the
// lifecycle alone, because the lease of the stream that just ended is released
// only after the drop is announced.
func (t *terminalResubscriber) shellMayReturn(ctx context.Context) bool {
	daemons, err := t.r.db.ListDaemonsByUserID(ctx, t.userID)
	if err != nil {
		return true
	}
	for _, d := range daemons {
		if d.ID != t.daemonID {
			continue
		}
		failed := d.LifecyclePhase != nil && daemonwire.LifecyclePhase(*d.LifecyclePhase) == daemonwire.LifecyclePhaseFailed
		return !failed && daemonRecordStateOf(d, false) == recordUnconfirmed
	}
	return false
}

// currentStream identifies the daemon's stream by its lease; zero when there
// is no lease or it cannot be read.
func (t *terminalResubscriber) currentStream(ctx context.Context) time.Time {
	leases, ok := t.r.db.(attachmentReader)
	if !ok {
		return time.Time{}
	}
	fresh, err := leases.ListFreshDaemonAttachmentsForUser(ctx, t.userID, daemonStaleThreshold)
	if err != nil {
		if ctx.Err() == nil {
			logging.WarnContext(ctx, "[NATSDaemonRouter] cannot read which stream a terminal's daemon is on",
				"daemon_id", t.daemonID, "error", err)
		}
		return time.Time{}
	}
	for _, lease := range fresh {
		if lease.DaemonID == t.daemonID {
			return lease.AttachedAt
		}
	}
	return time.Time{}
}

// terminalSubscribePayload is the body of a terminal.subscribe.
func terminalSubscribePayload(sessionID string) ([]byte, error) {
	return json.Marshal(struct {
		SessionID string `json:"session_id"`
	}{SessionID: sessionID})
}

// terminalForwarders is the sessions one daemon stream is forwarding.
//
// One forwarder per session is all any number of subscribers need: they all
// listen on the session's one output subject, and NATS delivers what the
// forwarder publishes to each. A second forwarder publishes every chunk there
// a second time, to all of them.
type terminalForwarders struct {
	mu       sync.Mutex
	sessions map[string]struct{}
}

func newTerminalForwarders() *terminalForwarders {
	return &terminalForwarders{sessions: make(map[string]struct{})}
}

// claim reserves sessionID's forwarder, reporting false when it has one.
func (f *terminalForwarders) claim(sessionID string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.sessions[sessionID]; ok {
		return false
	}
	f.sessions[sessionID] = struct{}{}
	return true
}

func (f *terminalForwarders) release(sessionID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.sessions, sessionID)
}
