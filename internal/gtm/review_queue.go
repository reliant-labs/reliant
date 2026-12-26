// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// ReviewQueue is the items waiting for one person's review: those in REVIEW,
// and the emails whose send is in doubt.
type ReviewQueue struct {
	Count int
	// Newest is when the newest arrival came (gtm_review_arrivals), one
	// already dealt with included: it moves only when something arrives. For
	// someone to whom nothing ever did, it is their first takeover.
	Newest time.Time
	// taken is when they first took an item over themselves.
	taken time.Time
}

func (q ReviewQueue) add(o ReviewQueue) ReviewQueue {
	q.Count += o.Count
	if o.Newest.After(q.Newest) {
		q.Newest = o.Newest
	}
	if q.taken.IsZero() || (!o.taken.IsZero() && o.taken.Before(q.taken)) {
		q.taken = o.taken
	}
	return q
}

// InboxUpdates tells a person's open apps to read something again.
// chatupdates.Service satisfies it.
type InboxUpdates interface {
	EmitUserRefetch(ctx context.Context, userID string, refetchType core.RefetchType, opts core.RefetchOpts) error
}

// GetReviewQueue implements Service. A reviewer whose membership cannot be
// checked fails it: without their items the newest arrival could be an older
// one, which would read as something new.
func (s *service) GetReviewQueue(ctx context.Context, actor Actor, unowned bool) (ReviewQueue, error) {
	if err := s.admit(ctx, actor); err != nil {
		return ReviewQueue{}, err
	}
	byReviewer, err := s.store.ReviewQueues(ctx, actor.OrgID, s.now(), 2*s.sendTimeout)
	if err != nil {
		return ReviewQueue{}, err
	}
	var out ReviewQueue
	for id, q := range byReviewer {
		if !isActor(actor, id) {
			if !unowned {
				continue
			}
			if id != "" {
				live, err := s.liveMember(ctx, actor, id)
				if err != nil {
					return ReviewQueue{}, err
				}
				if live {
					continue
				}
			}
		}
		out = out.add(q)
	}
	if out.Newest.IsZero() {
		out.Newest = out.taken
	}
	out.taken = time.Time{}
	return out, nil
}

// waitsSince is when row started waiting on its reviewer at the latest, as
// far as the row itself tells; false when it does not wait.
func (s *service) waitsSince(row *store.GtmItem) (time.Time, bool) {
	switch {
	case ItemStatus(row.Status) == ItemReview:
		return row.CreatedAt, true
	case held(row) && !row.UpdatedAt.After(s.inDoubtBefore()):
		return s.inDoubtSince(row), true
	}
	return time.Time{}, false
}

// inDoubtSince is when a held row's send came, or will come, to be in doubt.
func (s *service) inDoubtSince(row *store.GtmItem) time.Time {
	return row.UpdatedAt.Add(2 * s.sendTimeout)
}

// requeue records, in the transaction of a write that turns was (nil for a
// new item) into row, whose queue row leaves and enters, and tells them once
// it commits. actor is who writes ("" for nobody in particular): an item a
// person takes over themselves is no arrival.
func (s *service) requeue(ctx context.Context, actor string, was, row *store.GtmItem) error {
	after := deref(row.ReviewerUserID)
	_, waits := s.waitsSince(row)
	before, waited := after, false
	if was != nil {
		var wasSince time.Time
		before = deref(was.ReviewerUserID)
		if wasSince, waited = s.waitsSince(was); waited {
			// Noted as it leaves too: an item from before the table, and a
			// send that came to be in doubt with no write.
			if err := s.store.RecordArrival(ctx, row.OrgID, row.ID, before, wasSince); err != nil {
				return err
			}
		}
	}
	if waits == waited && (!waits || before == after) {
		return nil
	}
	if waits {
		record := s.store.RecordArrival
		if waited && after == actor {
			record = s.store.RecordTakeover
		}
		if err := record(ctx, row.OrgID, row.ID, after, s.now()); err != nil {
			return err
		}
	}
	if waited {
		s.tellReviewer(ctx, row.ID, before)
	}
	if waits && (!waited || after != before) {
		s.tellReviewer(ctx, row.ID, after)
	}
	return nil
}

// tellReviewer announces that reviewer's queue changed. An item with none
// waits on the org's owners and admins, whom this service cannot list: they
// see it at their next read.
func (s *service) tellReviewer(ctx context.Context, itemID, reviewer string) {
	if s.inbox != nil && reviewer != "" {
		chatupdates.AnnounceInbox(ctx, s.inbox, reviewer, "gtm_review", itemID)
	}
}
