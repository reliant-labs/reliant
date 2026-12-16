// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"

	"github.com/reliant-labs/reliant/internal/store"
)

// RecordItemPublication records a post a person made on its network's own
// compose page: the item dialog opened that page with the approved text
// prefilled, they pressed Post there, and pasted the post's URL back. Nothing
// is posted from here.
//
// In one transaction it writes a COMPOSE publication, PUBLISHED at once (a
// hold and its record: the one-live-row index refuses a second publication
// of the item to the channel), and moves the item APPROVED or SCHEDULED →
// PUBLISHED with published_url = the post URL, as a person's manual
// PUBLISHED does, so every reader of PUBLISHED and published_url works
// unchanged.
func (s *service) RecordItemPublication(ctx context.Context, actor Actor, in RecordItemPublicationInput) (Item, Publication, error) {
	if err := s.admit(ctx, actor); err != nil {
		return Item{}, Publication{}, err
	}
	if !actor.Person() {
		return Item{}, Publication{}, personOnly("record where a post was published")
	}
	checks := []error{checkID("item_id", in.ItemID), checkID("channel_id", in.ChannelID)}
	if in.ExpectedRevision != nil {
		checks = append(checks, checkRevision(*in.ExpectedRevision))
	}
	if err := firstErr(checks...); err != nil {
		return Item{}, Publication{}, err
	}
	var (
		out Item
		pub Publication
	)
	err := s.store.InTx(ctx, func(ctx context.Context) error {
		row, err := s.store.GetItem(ctx, actor.OrgID, in.ItemID)
		if err != nil {
			return s.notFound(ctx, err, "item", in.ItemID)
		}
		format, cur := ItemFormat(row.Format), ItemStatus(row.Status)
		if format != FormatShortPost && format != FormatLongPost {
			return invalid("id", "only a short or long post is published on a network's compose page")
		}
		if cur != ItemApproved && cur != ItemScheduled {
			return &TransitionError{From: cur, To: ItemPublished, Reason: "only an approved post is published"}
		}
		if in.ExpectedRevision != nil && row.Revision != *in.ExpectedRevision {
			return conflict(row.ID, *in.ExpectedRevision, row.Revision)
		}
		if deref(row.ChannelID) != in.ChannelID {
			return ErrChannelMoved
		}
		if err := refuseUnfinished(row.ID, row.Title, row.EmailSubject, row.BodyMd, "record the publication"); err != nil {
			return err
		}
		ch, err := s.store.GetChannel(ctx, actor.OrgID, in.ChannelID)
		if err != nil {
			return s.notFound(ctx, err, "channel", in.ChannelID)
		}
		network := ComposeNetworkOf(ch.Key)
		if network == "" {
			return invalid("channel_id", "the channel is not a network with a compose page (linkedin, x, bluesky, reddit, hacker-news)")
		}
		if err := checkPostURL(network, in.PostURL); err != nil {
			return err
		}
		switch _, err := s.store.LivePublication(ctx, actor.OrgID, row.ID, ch.ID); {
		case err == nil:
			return ErrPublicationLive
		case !errors.Is(err, ErrNotFound):
			return err
		}
		now := s.now()
		p := &store.GtmPublication{
			OrgID:           actor.OrgID,
			ItemID:          row.ID,
			ChannelID:       ch.ID,
			IntegrationKind: network,
			ItemRevision:    row.Revision,
			ApprovalHash:    composeHash(row.ID, row.Revision, network, row.Title, row.BodyMd),
			ApprovedBy:      actor.UserID,
			Source:          string(PublicationSourceCompose),
			HeldAt:          now,
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		if err := s.store.HoldPublication(ctx, p); err != nil {
			if errors.Is(err, ErrRevisionConflict) {
				// Another record of it landed since the read.
				return ErrPublicationLive
			}
			return err
		}
		if err := s.store.RecordPublished(ctx, actor.OrgID, p.ID, p.ApprovalHash, PublicationRecord{PostURL: in.PostURL, At: now}); err != nil {
			return err
		}
		expected := row.Revision
		row.Status, row.PublishedURL = string(ItemPublished), &in.PostURL
		if out, err = s.writeItem(ctx, actor.OrgID, row, expected); err != nil {
			return err
		}
		latest, err := s.latestPublication(ctx, actor.OrgID, row.ID)
		if err != nil {
			return err
		}
		if latest == nil || latest.ID != p.ID {
			return errors.New("gtm: the recorded publication is not the item's newest")
		}
		out.LatestPublication, pub = latest, *latest
		return nil
	})
	if err != nil {
		return Item{}, Publication{}, err
	}
	return out, pub, nil
}

// latestPublication is the item's newest publication; nil for none.
func (s *service) latestPublication(ctx context.Context, orgID, itemID string) (*Publication, error) {
	rows, err := s.store.ListPublications(ctx, orgID, itemID, 1)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	p := publicationFromRow(rows[0])
	return &p, nil
}
