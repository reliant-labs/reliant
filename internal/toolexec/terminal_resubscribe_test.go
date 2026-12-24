// Copyright (c) 2026 Reliant Labs
package toolexec

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/pkg/daemonwire"
)

// These run the real router against a daemon whose gateway stream comes and
// goes, over an in-process NATS server. The gateway is the real bridge, or a
// stand-in for one that predates the acknowledged subscribe: it forwards once
// per subscribe it hears and answers none.

const terminalTestSession = "s1"

// terminalRecords is the registry: the daemon's row and its stream's lease.
type terminalRecords struct {
	fakeDaemonRecords
	mu    sync.Mutex
	lease time.Time
}

func (r *terminalRecords) ListAttachedDaemonIDsForUser(context.Context, string, time.Duration) ([]string, error) {
	return []string{reconnectDaemon}, nil
}

func (r *terminalRecords) ListFreshDaemonAttachmentsForUser(context.Context, string, time.Duration) ([]*db.DaemonAttachment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lease.IsZero() {
		return nil, nil
	}
	return []*db.DaemonAttachment{{DaemonID: reconnectDaemon, UserID: reconnectUser, AttachedAt: r.lease}}, nil
}

func (r *terminalRecords) setLease(at time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lease = at
}

// terminalStream is one stream of the daemon's, at one gateway replica.
type terminalStream struct {
	recordingDaemonMgr
	t          *testing.T
	nc         *nats.Conn
	legacy     bool
	bridge     *NATSToolBridge
	registered time.Time

	smu        sync.Mutex
	legacySubs []*nats.Subscription
	forwarders []chan *TerminalOutputEvent
	subscribes int
	updating   bool
}

// SubscribeTerminalOutput adds a subscriber, as the gateway's service does.
func (s *terminalStream) SubscribeTerminalOutput(string, string, string) (<-chan *TerminalOutputEvent, func(), error) {
	s.smu.Lock()
	defer s.smu.Unlock()
	s.subscribes++
	ch := make(chan *TerminalOutputEvent, 64)
	s.forwarders = append(s.forwarders, ch)
	return ch, func() {
		s.smu.Lock()
		defer s.smu.Unlock()
		for i, c := range s.forwarders {
			if c == ch {
				s.forwarders = append(s.forwarders[:i:i], s.forwarders[i+1:]...)
			}
		}
	}, nil
}

func (s *terminalStream) DaemonUpdatingUntil(string, string) (time.Time, bool) {
	s.smu.Lock()
	defer s.smu.Unlock()
	return time.Now().Add(time.Minute), s.updating
}

// emit is the daemon sending an event on this stream: every subscriber the
// gateway has gets it, and an event with none is lost.
func (s *terminalStream) emit(evt *TerminalOutputEvent) {
	s.smu.Lock()
	defer s.smu.Unlock()
	for _, ch := range s.forwarders {
		ch <- evt
	}
}

func (s *terminalStream) subscribeCount() int {
	s.smu.Lock()
	defer s.smu.Unlock()
	return s.subscribes
}

// goLive makes the stream's subjects live.
func (s *terminalStream) goLive() {
	if !s.legacy {
		s.bridge.OnDaemonConnected(reconnectUser, reconnectDaemon)
		require.NoError(s.t, s.nc.Flush())
		return
	}
	online, err := s.nc.Subscribe(daemonSubject(toolOnlineSubject, reconnectUser, reconnectDaemon), func(m *nats.Msg) {
		_ = m.Respond([]byte("true"))
	})
	require.NoError(s.t, err)
	out := daemonSubject(terminalOutputSubject, reconnectUser, reconnectDaemon) + "." + terminalTestSession
	sub, err := s.nc.Subscribe(daemonSubject(terminalSubscribeSubject, reconnectUser, reconnectDaemon)+".*", func(*nats.Msg) {
		ch, _, _ := s.SubscribeTerminalOutput("", "", "")
		go func() {
			for evt := range ch {
				data, _ := json.Marshal(evt)
				_ = s.nc.Publish(out, data)
			}
		}()
	})
	require.NoError(s.t, err)
	s.smu.Lock()
	s.legacySubs = []*nats.Subscription{online, sub}
	s.smu.Unlock()
	require.NoError(s.t, s.nc.Flush())
}

// end ends the stream here.
func (s *terminalStream) end() {
	if !s.legacy {
		s.bridge.OnDaemonDisconnected(reconnectUser, reconnectDaemon)
	} else {
		s.smu.Lock()
		for _, sub := range s.legacySubs {
			_ = sub.Unsubscribe()
		}
		s.legacySubs = nil
		for _, ch := range s.forwarders {
			close(ch)
		}
		s.forwarders = nil
		s.smu.Unlock()
	}
	require.NoError(s.t, s.nc.Flush())
}

// terminalDaemon is the daemon, across its streams.
type terminalDaemon struct {
	t       *testing.T
	nc      *nats.Conn
	records *terminalRecords
	router  *NATSDaemonRouter
	legacy  bool
}

func newTerminalDaemon(t *testing.T, legacy bool) *terminalDaemon {
	t.Helper()
	nc := startBridgeTestNATS(t)
	records := &terminalRecords{fakeDaemonRecords: fakeDaemonRecords{daemons: []*db.Daemon{{ID: reconnectDaemon, UserID: reconnectUser}}}}
	return &terminalDaemon{t: t, nc: nc, records: records, legacy: legacy, router: NewNATSDaemonRouter(nc, WithDatabase(records))}
}

// register writes a new stream's lease, the first thing a gateway does.
func (d *terminalDaemon) register() *terminalStream {
	at := leaseClock()
	d.records.setLease(at)
	s := &terminalStream{t: d.t, nc: d.nc, legacy: d.legacy, registered: at.Add(time.Microsecond)}
	s.bridge = NewNATSToolBridge(d.nc, nil, s)
	d.t.Cleanup(func() { _ = s.bridge.Close() })
	return s
}

// leaseClock never repeats: two streams never share an attached_at.
var leaseClock = func() func() time.Time {
	var mu sync.Mutex
	last := time.Now().UTC().Truncate(time.Microsecond)
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		last = last.Add(time.Second)
		return last
	}
}()

// connect attaches a new stream in the order a gateway does: the lease, the
// subjects, the announcement.
func (d *terminalDaemon) connect() *terminalStream {
	s := d.register()
	s.goLive()
	d.announce(s, daemonwire.EventConnected)
	return s
}

func (d *terminalDaemon) announce(s *terminalStream, event daemonwire.EventType) {
	evt := daemonwire.Event{DaemonID: reconnectDaemon, UserID: reconnectUser, Type: event, At: time.Now().UTC()}
	if event == daemonwire.EventConnected {
		evt.RegisteredAt = &s.registered
	}
	data, err := json.Marshal(evt)
	require.NoError(d.t, err)
	require.NoError(d.t, d.nc.Publish(daemonwire.Subject(reconnectDaemon, event), data))
	require.NoError(d.t, d.nc.Flush())
}

func (d *terminalDaemon) drop(s *terminalStream) {
	s.end()
	d.announce(s, daemonwire.EventDisconnected)
}

// open opens the terminal and waits until s has its subscribe.
func (d *terminalDaemon) open(s *terminalStream) *terminalWatch {
	d.t.Helper()
	ch, unsub, resumable, err := d.router.SubscribeResumableTerminalOutput(
		WithDaemonSelector(context.Background(), &DaemonSelector{ID: reconnectDaemon}), reconnectUser, terminalTestSession)
	require.NoError(d.t, err)
	require.True(d.t, resumable)
	d.t.Cleanup(unsub)
	d.waitSubscribed(s)
	return &terminalWatch{t: d.t, ch: ch}
}

func (d *terminalDaemon) waitSubscribed(s *terminalStream) {
	d.t.Helper()
	require.Eventually(d.t, func() bool { return s.subscribeCount() > 0 }, 10*time.Second, time.Millisecond, "the terminal was never subscribed on this stream")
}

// terminalWatch is the browser's connection reading the terminal.
type terminalWatch struct {
	t   *testing.T
	ch  <-chan *TerminalOutputEvent
	out strings.Builder
}

func (w *terminalWatch) next() *TerminalOutputEvent {
	w.t.Helper()
	select {
	case evt, ok := <-w.ch:
		require.True(w.t, ok, "the terminal's output ended")
		w.out.Write(evt.Data)
		return evt
	case <-time.After(10 * time.Second):
		w.t.Fatal("nothing arrived on the terminal")
		return nil
	}
}

func (w *terminalWatch) expectChange(want TerminalStreamChange) {
	w.t.Helper()
	require.Equal(w.t, want, w.next().Stream)
}

// readTo reads until output ends in marker.
func (w *terminalWatch) readTo(marker string) string {
	w.t.Helper()
	for !strings.HasSuffix(w.out.String(), marker) {
		w.next()
	}
	return w.out.String()
}

func setForTest[T any](t *testing.T, v *T, to T) {
	t.Helper()
	prev := *v
	*v = to
	t.Cleanup(func() { *v = prev })
}

func eachGateway(t *testing.T, run func(t *testing.T, legacy bool)) {
	t.Run("gateway", func(t *testing.T) { run(t, false) })
	t.Run("gateway without the acknowledged subscribe", func(t *testing.T) {
		setForTest(t, &terminalSubscribeAckTimeout, 20*time.Millisecond)
		run(t, true)
	})
}

// The terminal is subscribed once on every stream, and output after each
// reconnect arrives once and in order.
func TestResumableTerminal_SubscribedOncePerStream(t *testing.T) {
	eachGateway(t, func(t *testing.T, legacy bool) {
		d := newTerminalDaemon(t, legacy)
		stream := d.connect()
		w := d.open(stream)
		stream.emit(&TerminalOutputEvent{SessionID: terminalTestSession, Data: []byte("0a")})
		stream.emit(&TerminalOutputEvent{SessionID: terminalTestSession, Data: []byte("0b;")})
		want := "0a0b;"
		require.Equal(t, want, w.readTo(";"))

		for _, n := range []string{"1", "2", "3"} {
			d.drop(stream)
			w.expectChange(TerminalStreamPaused)
			stream = d.connect()
			w.expectChange(TerminalStreamResumed)
			// The old replica noticing late, and any check after it, must
			// not subscribe again.
			d.announce(stream, daemonwire.EventDisconnected)
			stream.emit(&TerminalOutputEvent{SessionID: terminalTestSession, Data: []byte(n + "a")})
			stream.emit(&TerminalOutputEvent{SessionID: terminalTestSession, Data: []byte(n + "b;")})
			want += n + "a" + n + "b;"
			require.Equal(t, want, w.readTo(n+"b;"))
			require.Equal(t, 1, stream.subscribeCount())
		}
	})
}

// A gateway rollout: the daemon registers on the next replica before the
// draining one ends its stream. The terminal moves without a pause.
func TestResumableTerminal_HandoverSubscribesOnceWithoutAPause(t *testing.T) {
	eachGateway(t, func(t *testing.T, legacy bool) {
		d := newTerminalDaemon(t, legacy)
		old := d.connect()
		w := d.open(old)

		next := d.register()
		old.end() // the draining replica stops taking requests
		next.goLive()
		d.announce(next, daemonwire.EventConnected)
		w.expectChange(TerminalStreamResumed)
		d.announce(old, daemonwire.EventDisconnected)

		next.emit(&TerminalOutputEvent{SessionID: terminalTestSession, Data: []byte("after;")})
		require.Equal(t, "after;", w.readTo(";"))
		require.Equal(t, 1, next.subscribeCount())
	})
}

// The events ride plain NATS. With both lost, the terminal still moves to the
// new stream, once.
func TestResumableTerminal_FindsANewStreamNobodyAnnounced(t *testing.T) {
	eachGateway(t, func(t *testing.T, legacy bool) {
		setForTest(t, &terminalIdleCheckInterval, 20*time.Millisecond)
		setForTest(t, &terminalAwayCheckInterval, 20*time.Millisecond)
		setForTest(t, &terminalStreamSettle, 60*time.Millisecond)
		d := newTerminalDaemon(t, legacy)
		stream := d.connect()
		w := d.open(stream)
		stream.end()
		stream = d.register()
		stream.goLive()
		for w.next().Stream != TerminalStreamResumed {
		}
		stream.emit(&TerminalOutputEvent{SessionID: terminalTestSession, Data: []byte("found;")})
		require.Equal(t, "found;", w.readTo(";"))
		// Many more checks run before this arrives; none subscribes again.
		require.Never(t, func() bool { return stream.subscribeCount() != 1 }, 200*time.Millisecond, 10*time.Millisecond)
	})
}

// A daemon that redials twice in a row: the first stream's announcement finds
// the second one's lease, whose subjects are not live. Subscribing then would
// reach the first and leave the terminal silent on the second.
func TestResumableTerminal_FollowsTheNewestOfTwoStreams(t *testing.T) {
	d := newTerminalDaemon(t, false)
	first := d.connect()
	w := d.open(first)
	d.drop(first)
	w.expectChange(TerminalStreamPaused)

	second := d.register()
	second.goLive()
	third := d.register()
	d.announce(second, daemonwire.EventConnected)
	require.Never(t, func() bool { return second.subscribeCount() != 0 }, 150*time.Millisecond, 5*time.Millisecond)
	second.end()
	third.goLive()
	d.announce(third, daemonwire.EventConnected)

	w.expectChange(TerminalStreamResumed)
	d.waitSubscribed(third)
	third.emit(&TerminalOutputEvent{SessionID: terminalTestSession, Data: []byte("third;")})
	require.Equal(t, "third;", w.readTo(";"))
}

// openEarly opens the terminal on a stream that is not live: its subscribe
// reaches nobody.
func (d *terminalDaemon) openEarly() *terminalWatch {
	d.t.Helper()
	ch, unsub, resumable, err := d.router.SubscribeResumableTerminalOutput(
		WithDaemonSelector(context.Background(), &DaemonSelector{ID: reconnectDaemon}), reconnectUser, terminalTestSession)
	require.NoError(d.t, err)
	require.True(d.t, resumable)
	d.t.Cleanup(unsub)
	require.NoError(d.t, d.nc.Flush())
	return &terminalWatch{t: d.t, ch: ch}
}

// A terminal opened between a new stream's lease and its subjects subscribes
// into nothing; the stream's announcement repairs it.
func TestResumableTerminal_OpenedWhileTheStreamRegisters(t *testing.T) {
	eachGateway(t, func(t *testing.T, legacy bool) {
		d := newTerminalDaemon(t, legacy)
		stream := d.register()
		w := d.openEarly()
		stream.goLive()
		d.announce(stream, daemonwire.EventConnected)
		d.waitSubscribed(stream)
		stream.emit(&TerminalOutputEvent{SessionID: terminalTestSession, Data: []byte("prompt;")})
		require.Equal(t, "prompt;", w.readTo(";"))
		require.Equal(t, 1, stream.subscribeCount())
	})
}

// The same with the announcement lost: a check repairs it, once, whether or
// not one found nobody there and paused the terminal first.
func TestResumableTerminal_OpenedWhileTheStreamRegistersUnannounced(t *testing.T) {
	for name, pausedFirst := range map[string]bool{"live at once": false, "paused first": true} {
		t.Run(name, func(t *testing.T) {
			eachGateway(t, func(t *testing.T, legacy bool) {
				setForTest(t, &terminalIdleCheckInterval, 20*time.Millisecond)
				setForTest(t, &terminalAwayCheckInterval, 20*time.Millisecond)
				setForTest(t, &terminalStreamSettle, 60*time.Millisecond)
				d := newTerminalDaemon(t, legacy)
				stream := d.register()
				w := d.openEarly()
				if pausedFirst {
					w.expectChange(TerminalStreamPaused)
				}
				stream.goLive()
				d.waitSubscribed(stream)
				stream.emit(&TerminalOutputEvent{SessionID: terminalTestSession, Data: []byte("prompt;")})
				require.Equal(t, "prompt;", w.readTo(";"))
				require.Never(t, func() bool { return stream.subscribeCount() != 1 }, 200*time.Millisecond, 10*time.Millisecond)
			})
		})
	}
}

// The opening subscribe can also be taken by the stream before the one the
// lease already names. A check finds that too with the announcement lost.
func TestResumableTerminal_OpenedOnTheStreamBefore(t *testing.T) {
	setForTest(t, &terminalIdleCheckInterval, 20*time.Millisecond)
	// Longer than the streams take to change over below, on a busy machine too.
	setForTest(t, &terminalStreamSettle, time.Second)
	d := newTerminalDaemon(t, false)
	before := d.connect()
	stream := d.register()
	w := d.open(before)
	stream.goLive()
	before.end()
	d.waitSubscribed(stream)
	stream.emit(&TerminalOutputEvent{SessionID: terminalTestSession, Data: []byte("prompt;")})
	require.Equal(t, "prompt;", w.readTo(";"))
	require.Never(t, func() bool { return stream.subscribeCount() != 1 }, 200*time.Millisecond, 10*time.Millisecond)
}

// A terminal opened between a stream's subjects and its announcement is
// subscribed already. The announcement must not subscribe it again: a gateway
// that predates the acknowledgement would send everything twice.
func TestResumableTerminal_OpenedJustBeforeTheAnnouncement(t *testing.T) {
	eachGateway(t, func(t *testing.T, legacy bool) {
		d := newTerminalDaemon(t, legacy)
		stream := d.register()
		stream.goLive()
		w := d.open(stream)
		d.announce(stream, daemonwire.EventConnected)
		require.Never(t, func() bool { return stream.subscribeCount() != 1 }, 200*time.Millisecond, 10*time.Millisecond)
		stream.emit(&TerminalOutputEvent{SessionID: terminalTestSession, Data: []byte("a")})
		stream.emit(&TerminalOutputEvent{SessionID: terminalTestSession, Data: []byte("b;")})
		require.Equal(t, "ab;", w.readTo(";"))
	})
}

// A daemon without the session says so with an ERROR event; it reaches the
// terminal's reader after the resume.
func TestResumableTerminal_SessionGoneErrorArrives(t *testing.T) {
	d := newTerminalDaemon(t, false)
	stream := d.connect()
	w := d.open(stream)
	d.drop(stream)
	w.expectChange(TerminalStreamPaused)
	stream = d.connect()
	d.waitSubscribed(stream)
	stream.emit(&TerminalOutputEvent{SessionID: terminalTestSession, Error: "session not found: s1"})
	for evt := w.next(); ; evt = w.next() {
		if evt.Error != "" {
			require.Equal(t, "session not found: s1", evt.Error)
			return
		}
		require.Equal(t, TerminalStreamResumed, evt.Stream)
	}
}

// A machine that is suspended or failed does not bring its shells back, so
// the terminal is not said to be paused.
func TestResumableTerminal_NoPauseForAMachineThatWillNotReturn(t *testing.T) {
	suspended, failed := string(daemonwire.LifecyclePhaseSuspended), string(daemonwire.LifecyclePhaseFailed)
	for name, daemons := range map[string][]*db.Daemon{
		"suspended": {{ID: reconnectDaemon, UserID: reconnectUser, LifecyclePhase: &suspended}},
		"failed":    {{ID: reconnectDaemon, UserID: reconnectUser, LifecyclePhase: &failed}},
	} {
		t.Run(name, func(t *testing.T) {
			d := newTerminalDaemon(t, false)
			d.records.daemons = daemons
			stream := d.connect()
			w := d.open(stream)
			d.drop(stream)
			// The next change is the wake, with no pause before it.
			require.Never(t, func() bool { return len(w.ch) > 0 }, 150*time.Millisecond, 10*time.Millisecond)
			d.connect()
			w.expectChange(TerminalStreamResumed)
		})
	}
}

// A daemon draining for an update refuses tool calls, but its terminals work.
func TestResumableTerminal_NotPausedWhileTheDaemonDrains(t *testing.T) {
	d := newTerminalDaemon(t, false)
	stream := d.connect()
	stream.smu.Lock()
	stream.updating = true
	stream.smu.Unlock()
	w := d.open(stream)
	d.announce(stream, daemonwire.EventDisconnected) // an older stream's
	require.Never(t, func() bool { return len(w.ch) > 0 }, 150*time.Millisecond, 10*time.Millisecond)
}

// Without a lease the streams cannot be told apart, so the terminal does not
// claim to resume.
func TestResumableTerminal_NotResumableWithoutALease(t *testing.T) {
	d := newTerminalDaemon(t, false)
	stream := d.connect()
	d.records.setLease(time.Time{})
	_, unsub, resumable, err := d.router.SubscribeResumableTerminalOutput(
		WithDaemonSelector(context.Background(), &DaemonSelector{ID: reconnectDaemon}), reconnectUser, terminalTestSession)
	require.NoError(t, err)
	defer unsub()
	require.False(t, resumable)
	d.waitSubscribed(stream) // and works as before
}

// Repeated subscribes for one session on one stream leave one forwarder, and
// two readers of the session each get everything once.
func TestBridgeTerminalSubscribe_IdempotentForEveryReader(t *testing.T) {
	d := newTerminalDaemon(t, false)
	stream := d.connect()
	ctx := WithDaemonSelector(context.Background(), &DaemonSelector{ID: reconnectDaemon})
	read := func() *terminalWatch {
		ch, unsub, err := d.router.SubscribeTerminalOutput(ctx, reconnectUser, terminalTestSession)
		require.NoError(t, err)
		t.Cleanup(unsub)
		return &terminalWatch{t: t, ch: ch}
	}
	a, b := read(), read()
	// Answered once handled, so both subscribes before it were too.
	reply, err := d.nc.Request(daemonSubject(terminalSubscribeSubject, reconnectUser, reconnectDaemon)+"."+terminalTestSession, nil, 5*time.Second)
	require.NoError(t, err)
	require.JSONEq(t, `{}`, string(reply.Data))
	require.Equal(t, 1, stream.subscribeCount())

	stream.emit(&TerminalOutputEvent{SessionID: terminalTestSession, Data: []byte("x")})
	stream.emit(&TerminalOutputEvent{SessionID: terminalTestSession, Data: []byte("y;")})
	require.Equal(t, "xy;", a.readTo(";"))
	require.Equal(t, "xy;", b.readTo(";"))

	// The session's end ends its forwarder, so a later subscribe is a new one.
	stream.emit(&TerminalOutputEvent{SessionID: terminalTestSession, Error: "boom"})
	require.Equal(t, "boom", a.next().Error)
	require.Eventually(t, func() bool {
		_, err := d.nc.Request(daemonSubject(terminalSubscribeSubject, reconnectUser, reconnectDaemon)+"."+terminalTestSession, nil, 5*time.Second)
		return err == nil && stream.subscribeCount() == 2
	}, 10*time.Second, 5*time.Millisecond)
}
