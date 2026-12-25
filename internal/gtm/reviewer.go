// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/reliant-labs/reliant/internal/store"
)

// An item's reviewer is the member of the org who is to look at it
// (gtm_items.reviewer_user_id, NULL for none). One who has left the org
// counts as none, wherever the reviewer is read.

const maxReviewerIDLen = 200

// newReviewer is who reviews a new item: the one the caller names, else for
// an email the default, else no one. It reads memberships, so it runs before
// the create's transaction.
func (s *service) newReviewer(ctx context.Context, actor Actor, in CreateItemInput) (string, error) {
	switch {
	case in.ReviewerUserID != nil:
		return *in.ReviewerUserID, s.checkReviewer(ctx, actor, *in.ReviewerUserID)
	case !in.Format.EmailType():
		return "", nil
	}
	if in.FollowUpOfItemID != "" {
		parent, err := s.store.GetItem(ctx, actor.OrgID, in.FollowUpOfItemID)
		switch {
		case err == nil:
			id, err := s.followUpReviewer(ctx, actor, parent)
			if err != nil || id != "" {
				return id, err
			}
		case !errors.Is(err, ErrNotFound): // applyFollowUp refuses a bad link
			return "", err
		}
	}
	// The gate admits live members only (admit), so the caller is one.
	return actor.UserID, nil
}

// followUpReviewer is who a follow-up takes from its first email: who sent
// it (the thread is in their mailbox), else its reviewer, whichever is still
// a member; "" for neither.
func (s *service) followUpReviewer(ctx context.Context, actor Actor, parent *store.GtmItem) (string, error) {
	var ids []string
	if ItemStatus(parent.Status) == ItemSent {
		ids = append(ids, parent.SentBy)
	}
	for _, id := range append(ids, deref(parent.ReviewerUserID)) {
		if id == "" {
			continue
		}
		live, err := s.liveMember(ctx, actor, id)
		if err != nil {
			return "", err
		}
		if live {
			return id, nil
		}
	}
	return "", nil
}

// checkReviewer is a reviewer an item may be given: a live member of the
// org, or "" for none.
func (s *service) checkReviewer(ctx context.Context, actor Actor, id string) error {
	if id == "" {
		return nil
	}
	if err := checkLen("reviewer_user_id", id, 1, maxReviewerIDLen); err != nil {
		return err
	}
	live, err := s.liveMember(ctx, actor, id)
	if err != nil {
		return err
	}
	if !live {
		return invalid("reviewer_user_id", "not a member of this organization")
	}
	return nil
}

// liveMember reports whether id is a live member of the actor's org. An
// answer that cannot be had is an error, never a no.
func (s *service) liveMember(ctx context.Context, actor Actor, id string) (bool, error) {
	if id == actor.UserID {
		return true, nil // admitted by the gate
	}
	if s.members == nil {
		return false, ErrMembersUnavailable
	}
	live, err := s.members.IsLive(ctx, id, actor.OrgID)
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrMembersUnavailable, err)
	}
	return live, nil
}

// othersReviewing is the org's reviewers whose items are not the actor's to
// review: every live member but the actor. An item is the actor's when its
// reviewer is not one of these: their own, one with no reviewer, or one
// whose reviewer has left.
func (s *service) othersReviewing(ctx context.Context, actor Actor) ([]string, error) {
	ids, err := s.store.ListReviewers(ctx, actor.OrgID)
	if err != nil {
		return nil, err
	}
	others := []string{}
	for _, id := range ids {
		if id == actor.UserID {
			continue
		}
		live, err := s.liveMember(ctx, actor, id)
		if err != nil {
			return nil, err
		}
		if live {
			others = append(others, id)
		}
	}
	slices.Sort(others)
	return others, nil
}
