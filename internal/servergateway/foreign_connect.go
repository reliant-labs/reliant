// Copyright (c) 2026 Reliant Labs

package servergateway

import (
	"sync"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/natsutil"
	"github.com/reliant-labs/reliant/pkg/daemonwire"
)

const foreignConnectLogPrefix = "[ForeignConnect]"

// foreignConnectSubject matches every daemon's connected event.
var foreignConnectSubject = daemonwire.SubjectPrefix + "*." + string(daemonwire.EventConnected)

// staleStreamDropper ends the stream this replica holds for a daemon that
// registered a newer one elsewhere. Satisfied by *tools_daemon.Service.
type staleStreamDropper interface {
	DropStreamSupersededElsewhere(daemonID, userID string, at time.Time) bool
}

// ForeignConnectSubscriber closes, on this replica, the stream of a daemon
// that has registered a newer stream on another replica.
//
// A daemon whose stream went quiet redials, and the load balancer usually
// lands it on a different replica, while the old replica still holds the
// dead stream until its silent-inbound sweep. Both replicas subscribe the
// daemon's request subjects meanwhile, so each request is delivered to both
// and the old one parks it on a stream nobody reads (see
// tools_daemon.Service.DropStreamSupersededElsewhere). Every replica already
// announces each connect (daemonwire.EventConnected), so hearing another
// replica's connect is how this one learns its stream is stale, seconds after
// the reconnect instead of a sweep later.
//
// A plain fan-out subscription: every replica must hear every connect. Its
// own connects are skipped by their Replica. Older publishers without a stream
// registration time cannot establish ordering and are ignored conservatively;
// the silent-inbound sweep still cleans up their abandoned streams.
type ForeignConnectSubscriber struct {
	target  staleStreamDropper
	replica string
	opts    []natsutil.SubscribeOption

	mu  sync.Mutex
	sub *natsutil.Subscription
}

// NewForeignConnectSubscriber returns an unstarted subscriber that drops
// stale streams through target. replica is this process's own id on the
// events it publishes (daemonstate.Publisher.Replica); events carrying it are
// ignored.
func NewForeignConnectSubscriber(target staleStreamDropper, replica string, opts ...natsutil.SubscribeOption) *ForeignConnectSubscriber {
	return &ForeignConnectSubscriber{target: target, replica: replica, opts: opts}
}

// Start subscribes on nc, re-subscribing until the server accepts it.
func (s *ForeignConnectSubscriber) Start(nc *nats.Conn) error {
	sub, err := natsutil.SubscribeWithRecovery(nc, foreignConnectSubject, s.handle, s.opts...)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.sub = sub
	s.mu.Unlock()
	return nil
}

func (s *ForeignConnectSubscriber) handle(msg *nats.Msg) {
	evt, err := daemonwire.UnmarshalEvent(msg.Data)
	if err != nil {
		logging.Debug(foreignConnectLogPrefix+" dropping malformed connected event", "subject", msg.Subject, "error", err)
		return
	}
	if evt.Type != daemonwire.EventConnected || (s.replica != "" && evt.Replica == s.replica) {
		return
	}
	if evt.RegisteredAt == nil || evt.RegisteredAt.IsZero() {
		return
	}
	if s.target.DropStreamSupersededElsewhere(evt.DaemonID, evt.UserID, *evt.RegisteredAt) {
		logging.Info(foreignConnectLogPrefix+" closed a stale daemon stream: the daemon connected to another replica",
			"daemonId", evt.DaemonID, "otherReplica", evt.Replica)
	}
}

// Stop unsubscribes. Safe to call more than once, and before Start.
func (s *ForeignConnectSubscriber) Stop() {
	s.mu.Lock()
	sub := s.sub
	s.sub = nil
	s.mu.Unlock()
	sub.Stop()
}
