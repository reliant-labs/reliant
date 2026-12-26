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
	// already dealt with included: it moves only when something arrives.
	Newest time.Time
}

func (q ReviewQueue) add(o ReviewQueue) ReviewQueue {
	q.Count += o.Count
	if o.Newest.After(q.Newest) {
		q.Newest = o.Newest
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
// person takes over themselves preserves their queue's existing identity.
func (s *service) requeue(ctx context.Context, actor string, was, row *store.GtmItem) error {
	after := deref(row.ReviewerUserID)
	since, waits := s.waitsSince(row)
	before, waited := after, false
	if was != nil {
		var wasSince time.Time
		before = deref(was.ReviewerUserID)
		if wasSince, waited = s.waitsSince(was); waited {
			queues, err := s.store.ReviewQueues(ctx, row.OrgID, s.now(), 2*s.sendTimeout)
			if err != nil {
				return err
			}
			// Preserve legacy arrivals as they leave, without replacing a
			// self-takeover's recorded identity with its creation time.
			if ItemStatus(was.Status) == ItemReview {
				wasSince = queues[before].Newest
			}
			if after == actor && after != before {
				since = queues[after].Newest
			}
			if err := s.store.RecordArrival(ctx, row.OrgID, row.ID, before, wasSince); err != nil {
				return err
			}
		}
	}
	if waits == waited && (!waits || before == after) {
		return nil
	}
	if waits {
		if !waited || after != actor {
			since = s.now()
		}
		if err := s.store.RecordArrival(ctx, row.OrgID, row.ID, after, since); err != nil {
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
