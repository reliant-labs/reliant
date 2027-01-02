// Copyright (c) 2026 Reliant Labs

package connections

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	"golang.org/x/time/rate"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// A use the resolver refuses before there is a credential writes a "denied"
// row for whoever may read the connection's history:
//
//   - not_granted: the connection takes grants and none allows this use;
//   - outside_org: a member of an organization named its connection in a use
//     outside that organization.
//
// Nothing else is written. An id of no connection, of someone else's personal
// one, or of an organization the caller is not a live member of would show one
// person another they have nothing to do with.
//
// The refusal never waits for its row and never changes with it: the row is
// written in the background, within limits, and lost when they are reached.

const (
	// refusalsPerMinute is how many refusals of one person are looked at in a
	// minute, in this process.
	refusalsPerMinute = 20
	// maxRefusalsInFlight bounds the background writes, and so what a slow
	// database can pile up.
	maxRefusalsInFlight = 16
	// maxRefusalCallers bounds the per-person limits kept.
	maxRefusalCallers = 10_000
)

// refusalStore is what recording a refusal reads and writes.
type refusalStore interface {
	eventLog
	GetLiveConnection(ctx context.Context, id string) (*core.Connection, error)
}

// refusals records refused uses. The zero value is not usable; newRefusals is.
type refusals struct {
	store refusalStore
	slots chan struct{}
	now   func() time.Time
	// writing is the writes under way, for a test that must see them done.
	writing sync.WaitGroup

	mu      sync.Mutex
	callers map[string]*rate.Limiter
}

func newRefusals(store refusalStore) *refusals {
	return &refusals{
		store: store, slots: make(chan struct{}, maxRefusalsInFlight), now: time.Now,
		callers: map[string]*rate.Limiter{},
	}
}

// notGranted records that conn's grant gate refused use, by someone who may
// otherwise use conn.
func (r *refusals) notGranted(ctx context.Context, a actor, conn *core.Connection, use core.ConnectionEvent) {
	use.UserID, use.ChatID = a.userID, a.chatID
	r.record(ctx, a.userID, func(ctx context.Context) {
		auditDenied(ctx, r.store, conn.ID, use, "", core.ConnectionReasonNotGranted)
	})
}

// notFound looks at a use that named id and found no connection: it is recorded
// only when id is a connection of an organization the caller is a live member
// of. Its run, chat and trigger are not that organization's and stay out.
func (r *refusals) notFound(ctx context.Context, a actor, id string, use core.ConnectionEvent) {
	r.record(ctx, a.userID, func(ctx context.Context) {
		conn, err := r.store.GetLiveConnection(ctx, id)
		if err != nil {
			if !isNotFound(err) {
				slog.WarnContext(ctx, "refused use of a connection not recorded", "connection_id", id, "error", err)
			}
			return
		}
		owner := conn.Owner()
		if owner.Kind != core.ConnectionOwnerOrg || owner.ID == a.orgID {
			return
		}
		// Asked first: authz notes a refusal of a bound credential on the
		// request, whose answer must not change with this.
		if bound, ok := authz.CredentialOrg(ctx); ok && bound != owner.ID {
			return
		}
		if authz.OrgMemberDenial(ctx, a.userID, owner.ID) != nil {
			return
		}
		by := use.Actor
		if strings.HasPrefix(by, ActorTrigger("")) {
			by = strings.TrimSuffix(ActorTrigger(""), ":")
		}
		auditDenied(ctx, r.store, conn.ID, core.ConnectionEvent{UserID: a.userID, Actor: by}, "", core.ConnectionReasonOutsideOrg)
	})
}

// record runs write in the background unless userID is over the limit or too
// many are under way; then it is dropped and counted.
func (r *refusals) record(ctx context.Context, userID string, write func(ctx context.Context)) {
	if !r.allow(userID) {
		droppedRefusals().Add(ctx, 1)
		return
	}
	select {
	case r.slots <- struct{}{}:
	default:
		droppedRefusals().Add(ctx, 1)
		return
	}
	// Not the caller's transaction, nor its deadline; who it is and the
	// membership it asks stay.
	ctx = orm.Detached(context.WithoutCancel(ctx))
	r.writing.Go(func() {
		defer func() { <-r.slots }()
		ctx, cancel := context.WithTimeout(ctx, auditInsertTimeout)
		defer cancel()
		write(ctx)
	})
}

func (r *refusals) allow(userID string) bool {
	now := r.now()
	r.mu.Lock()
	defer r.mu.Unlock()
	limit, ok := r.callers[userID]
	if !ok {
		if len(r.callers) >= maxRefusalCallers {
			// Whoever has their whole allowance again loses nothing by it.
			for id, l := range r.callers {
				if l.TokensAt(now) >= refusalsPerMinute {
					delete(r.callers, id)
				}
			}
			if len(r.callers) >= maxRefusalCallers {
				return false
			}
		}
		limit = rate.NewLimiter(rate.Every(time.Minute/refusalsPerMinute), refusalsPerMinute)
		r.callers[userID] = limit
	}
	return limit.AllowN(now, 1)
}

var (
	droppedRefusalsOnce sync.Once
	droppedRefusalsCtr  metric.Int64Counter
)

// droppedRefusals is the connections.refusal_dropped counter: refused uses that
// were not looked at, so the history may lack them. Built like unpinnedUses.
func droppedRefusals() metric.Int64Counter {
	droppedRefusalsOnce.Do(func() {
		var err error
		droppedRefusalsCtr, err = otel.GetMeterProvider().Meter("github.com/reliant-labs/reliant/internal/connections").
			Int64Counter("connections.refusal_dropped",
				metric.WithUnit("{use}"),
				metric.WithDescription("Refused uses of a connection left out of its history because a limit was reached."))
		otel.Handle(err)
	})
	return droppedRefusalsCtr
}
