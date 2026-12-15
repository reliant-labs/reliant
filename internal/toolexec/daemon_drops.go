// Copyright (c) 2026 Reliant Labs
package toolexec

import (
	"sync"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/natsutil"
	"github.com/reliant-labs/reliant/pkg/daemonwire"
)

// streamDropSubject matches every daemon's disconnected event: a gateway
// replica publishes one each time a daemon's stream ends there.
var streamDropSubject = daemonwire.SubjectPrefix + "*." + string(daemonwire.EventDisconnected)

// maxTrackedDrops bounds the drops remembered at once. Each is kept only for
// DaemonReconnectGrace, so this is far above what a fleet produces in that
// window; past it the oldest is forgotten, which only means a call for that
// daemon counts its grace from when it was last heard, as before.
const maxTrackedDrops = 10_000

// streamDrops remembers when a gateway last dropped each daemon's stream, so a
// call that finds the daemon away waits DaemonReconnectGrace from the DROP,
// not only from when the daemon was last heard (rideOutDisconnect).
//
// The two differ by the time it takes to notice a silent stream. A daemon
// frozen by a machine out of memory sends nothing; the gateway reaps its
// stream only after staleConnectionThreshold (90s) of silence, on a sweep
// every 60s, so 91-139s after it was last heard. Counted from last heard, the
// grace had always run out by then, and every call made in the seconds
// before the daemon redialed failed at once with "no daemon connected"
// (prod 2026-12-11: calls at 05:30:35 failed, the daemon was back at 05:30:59).
//
// Best effort, and it degrades to exactly the behaviour before it: the events
// ride plain NATS and get lost, a process that started after the drop never
// heard it, a broker that has not granted the subscription yet refuses it
// (natsutil.SubscribeWithRecovery keeps asking), and a gateway that never
// publishes one leaves nothing to read. In each case droppedAt is zero and the
// grace counts from last heard.
type streamDrops struct {
	mu    sync.Mutex
	at    map[string]time.Time // daemon id -> when its stream was dropped
	now   func() time.Time
	order []string // insertion order, for the size bound
	sub   *natsutil.Subscription
}

func newStreamDrops() *streamDrops {
	return &streamDrops{at: make(map[string]time.Time), now: time.Now}
}

// start subscribes on nc. A failure leaves the tracker empty, which is the
// behaviour without it.
func (d *streamDrops) start(nc *nats.Conn) {
	if nc == nil {
		return
	}
	sub, err := natsutil.SubscribeWithRecovery(nc, streamDropSubject, d.handle)
	if err != nil {
		logging.Warn("[DaemonRouter] cannot hear daemon stream drops; a call waits for a dropped daemon from when it was last heard",
			"subject", streamDropSubject, "error", err)
		return
	}
	d.mu.Lock()
	d.sub = sub
	d.mu.Unlock()
}

func (d *streamDrops) stop() {
	d.mu.Lock()
	sub := d.sub
	d.sub = nil
	d.mu.Unlock()
	sub.Stop()
}

func (d *streamDrops) handle(msg *nats.Msg) {
	evt, err := daemonwire.UnmarshalEvent(msg.Data)
	if err != nil || evt.Type != daemonwire.EventDisconnected {
		return
	}
	d.record(evt.DaemonID, evt.At)
}

// record notes that daemonID's stream was dropped at at. A time ahead of this
// clock (the gateway's runs ahead) counts as now, so skew can never stretch a
// wait past DaemonReconnectGrace from when the drop was heard.
func (d *streamDrops) record(daemonID string, at time.Time) {
	now := d.now()
	if at.After(now) {
		at = now
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.pruneLocked(now)
	if prev, ok := d.at[daemonID]; ok {
		if at.After(prev) {
			d.at[daemonID] = at
		}
		return
	}
	if len(d.order) >= maxTrackedDrops {
		delete(d.at, d.order[0])
		d.order = d.order[1:]
	}
	d.at[daemonID] = at
	d.order = append(d.order, daemonID)
}

// droppedAt is when a gateway last dropped daemonID's stream, within the last
// DaemonReconnectGrace; zero when no such drop was heard.
func (d *streamDrops) droppedAt(daemonID string) time.Time {
	if d == nil {
		return time.Time{}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	at, ok := d.at[daemonID]
	if !ok || d.now().Sub(at) > DaemonReconnectGrace {
		return time.Time{}
	}
	return at
}

// pruneLocked forgets drops older than DaemonReconnectGrace: they can no
// longer move a deadline. It walks order (first insertion first) and stops at
// the first entry still fresh: a daemon dropped again keeps its place, so an
// older entry behind it may outlive the grace for a while. That costs memory
// only, within maxTrackedDrops; droppedAt checks the age itself.
func (d *streamDrops) pruneLocked(now time.Time) {
	i := 0
	for ; i < len(d.order); i++ {
		id := d.order[i]
		if now.Sub(d.at[id]) <= DaemonReconnectGrace {
			break
		}
		delete(d.at, id)
	}
	d.order = d.order[i:]
}
