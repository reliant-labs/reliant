// Copyright (c) 2026 Reliant Labs
package inbox

import (
	"context"
	"errors"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/orgs"
)

// inboxGtmReviewPrefix keys an org's GTM item by the org and the newest
// arrival in the person's queue (gtm.ReviewQueue.Newest): something new is a
// new item, and fewer waiting is the same one.
const inboxGtmReviewPrefix = "gtm_review:"

// gtmReviewTimeout bounds the section: it asks the control plane about each
// org, and the rest of the Inbox does not wait longer for it.
const gtmReviewTimeout = 3 * time.Second

// gtmReviewItems is one item per org whose GTM work waits on the caller: what
// they review and, for the org's owners and admins, what nobody does. A
// caller whose role cannot be told is treated as neither.
//
// It needs no session, so a background read lists the same items. Without one
// an org is found by the caller's projects, their reviews and their default
// org: an owner with none of these in an org is not told there.
func (s *Service) gtmReviewItems(ctx context.Context, userID string) ([]*reliantv1.InboxItem, error) {
	if s.deps.GtmOrgs == nil || s.deps.GtmReviews == nil || s.deps.Orgs == nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, gtmReviewTimeout)
	defer cancel()
	bound, _ := authz.CredentialOrg(ctx)
	if bound != "" {
		// A fork, so asking about another org is not recorded as the
		// caller having named it.
		ctx = authz.WithCredentialOrg(ctx, bound)
	}
	var known []string
	if org, err := s.deps.Orgs.DefaultOrg(ctx, userID); err == nil && org != "" {
		known = append(known, org)
	}
	if jwt := callerJWT(ctx); jwt != "" {
		// Not knowing them leaves the orgs found without a session.
		mine, err := s.memberOrgs(ctx, userID, jwt)
		if err != nil {
			logging.DebugContext(ctx, "Failed to list the caller's orgs for GTM inbox items", "error", err)
		}
		for _, o := range mine {
			known = append(known, o.ID)
		}
	}
	orgIDs, err := s.deps.GtmOrgs.ListGtmReviewOrgIDs(ctx, userID, known)
	if err != nil {
		return nil, err
	}
	var items []*reliantv1.InboxItem
	for _, orgID := range orgIDs {
		if bound != "" && orgID != bound {
			continue
		}
		role, ok, err := s.deps.Orgs.Role(ctx, userID, orgID)
		admin := err == nil && ok && (role == orgs.RoleOwner || role == orgs.RoleAdmin)
		// The service lets in live members of an org with GTM only.
		q, err := s.deps.GtmReviews.GetReviewQueue(ctx, gtm.Actor{UserID: userID, OrgID: orgID, Kind: gtm.ActorPerson}, admin)
		if err != nil {
			if !errors.Is(err, gtm.ErrNotFound) {
				logging.WarnContext(ctx, "Failed to count the GTM work waiting on the caller for inbox", "org_id", orgID, "error", err)
			}
			continue
		}
		if q.Count > 0 {
			items = append(items, gtmReviewItem(orgID, q))
		}
	}
	return items, nil
}

func gtmReviewItem(orgID string, q gtm.ReviewQueue) *reliantv1.InboxItem {
	newest := q.Newest.UTC()
	return &reliantv1.InboxItem{
		Kind:         reliantv1.InboxItemKind_INBOX_ITEM_KIND_GTM_REVIEW,
		ItemId:       inboxGtmReviewPrefix + orgID + "@" + newest.Format("20060102T150405.000000"),
		WaitingSince: newest.Format(time.RFC3339Nano),
		Payload:      &reliantv1.InboxItem_GtmReview{GtmReview: &reliantv1.InboxGtmReview{OrgId: orgID, Count: int32(q.Count)}},
	}
}
