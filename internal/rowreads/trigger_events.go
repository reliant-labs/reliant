// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// The trigger_events ledger rows every firing path records and dedupes
// against. The trigger, dispatch, run-tool and status areas all name these in
// their store roles, so they ride with the by-id reads rather than in a role
// of their own. Each runs on the ctx it is given, so an event recorded inside
// a launch's transaction joins it. The store functions keep the guards the
// facade had: a nil event or an empty dedupe key is refused before any query.

// CreateTriggerEvent records one firing (store.InsertTriggerEventIfAbsent).
// The insert is ON CONFLICT (kind, dedupe_key) DO NOTHING, so created=false
// means a firing for that key already existed and nothing was written: that
// constraint is what makes "a chat starts exactly once" and "a retried
// scheduled fire cannot launch twice" database guarantees.
func (r Reads) CreateTriggerEvent(ctx context.Context, ev *core.TriggerEvent) (bool, error) {
	if r.triggerEvents == nil {
		return false, ErrNoDatabase
	}
	return r.triggerEvents.InsertTriggerEventIfAbsent(ctx, ev)
}

// GetTriggerEventByDedupe reads the firing recorded for (kind, dedupeKey), or
// core.ErrTriggerEventNotFound.
func (r Reads) GetTriggerEventByDedupe(ctx context.Context, kind core.TriggerEventKind, dedupeKey string) (*core.TriggerEvent, error) {
	if r.triggerEvents == nil {
		return nil, ErrNoDatabase
	}
	return r.triggerEvents.GetTriggerEventByDedupe(ctx, kind, dedupeKey)
}

// PriorTriggerFailures returns, for each triggerIDs[i], when its newest failed
// firing in [before[i]-window, before[i]) occurred, nil when none
// (store.PriorTriggerFailures).
func (r Reads) PriorTriggerFailures(ctx context.Context, userID string, triggerIDs []string, before []time.Time, window time.Duration) ([]*time.Time, error) {
	if r.triggerEvents == nil {
		return nil, ErrNoDatabase
	}
	return r.triggerEvents.PriorTriggerFailures(ctx, userID, triggerIDs, before, window)
}
