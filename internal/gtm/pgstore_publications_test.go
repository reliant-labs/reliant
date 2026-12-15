// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// gtm_publications over a migrated Postgres: the composite foreign keys come
// back as LinkErrors, the partial unique index lets an item be live (HELD or
// PUBLISHED) on a channel once, a PUBLISHED row must carry its record, and
// the record and release move only a row still HELD under its hash.
func TestPGStorePublications(t *testing.T) {
	testPublicationStore(t, NewStore(storetest.New(t).ORM))
}

// The fake store keeps the same rules, so PR-4's domain tests over it see
// what the database would do.
func TestFakeStorePublications(t *testing.T) {
	testPublicationStore(t, newFakeStore())
}

func testPublicationStore(t *testing.T, st Store) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	channel := func(org, key string) *store.GtmChannel {
		for _, d := range DefaultChannels() {
			if d.Key == key {
				row := seededChannelRow(org, d, now)
				require.NoError(t, st.CreateChannel(ctx, row))
				return row
			}
		}
		t.Fatalf("no default channel %q", key)
		return nil
	}
	item := func(org string) *store.GtmItem {
		row := &store.GtmItem{
			OrgID: org, Format: string(FormatShortPost), Title: "Post", BodyMd: "Hello",
			Status: string(ItemApproved), Revision: 1, CreatedAt: now, UpdatedAt: now,
		}
		require.NoError(t, st.CreateItem(ctx, row))
		return row
	}
	seq := 0
	pub := func(org, itemID, channelID, hash string) *store.GtmPublication {
		seq++
		return &store.GtmPublication{
			OrgID: org, ItemID: itemID, ChannelID: channelID, IntegrationKind: "linkedin",
			ConnectionID: "conn-1", ExternalAccountID: "urn:li:person:abc", ExternalAccountLabel: "Jane Doe",
			ItemRevision: 1, ApprovalHash: hash, Status: string(PublicationPublished), // HoldPublication writes HELD
			ApprovedBy: "user-1", Source: string(PublicationSourceDialog),
			HeldAt: now, CreatedAt: now.Add(time.Duration(seq) * time.Second), UpdatedAt: now,
		}
	}

	linkedinA, xA, linkedinB := channel(orgA, "linkedin"), channel(orgA, "x"), channel(orgB, "linkedin")
	itemA, itemB := item(orgA), item(orgB)

	t.Run("a link to another org's item or channel is a LinkError", func(t *testing.T) {
		var link *LinkError
		require.ErrorAs(t, st.HoldPublication(ctx, pub(orgA, itemB.ID, linkedinA.ID, "h")), &link)
		assert.Equal(t, "item_id", link.Field)
		require.ErrorAs(t, st.HoldPublication(ctx, pub(orgA, itemA.ID, linkedinB.ID, "h")), &link)
		assert.Equal(t, "channel_id", link.Field)
	})

	t.Run("an item is live on a channel once; a release frees it", func(t *testing.T) {
		first := pub(orgA, itemA.ID, linkedinA.ID, "h1")
		require.NoError(t, st.HoldPublication(ctx, first))
		require.NotEmpty(t, first.ID)
		assert.Equal(t, string(PublicationHeld), first.Status, "a hold is HELD whatever the row said")
		require.ErrorIs(t, st.HoldPublication(ctx, pub(orgA, itemA.ID, linkedinA.ID, "h2")), ErrRevisionConflict,
			"a second press of the same item to the same channel loses")

		live, err := st.LivePublication(ctx, orgA, itemA.ID, linkedinA.ID)
		require.NoError(t, err)
		assert.Equal(t, first.ID, live.ID)
		assert.Equal(t, string(PublicationHeld), live.Status)
		_, err = st.LivePublication(ctx, orgB, itemA.ID, linkedinA.ID)
		require.ErrorIs(t, err, ErrNotFound, "reads are org-scoped")

		rel := PublicationRelease{FailureCode: "RATE_LIMITED", At: now.Add(time.Minute)}
		require.ErrorIs(t, st.ReleasePublication(ctx, orgA, first.ID, "h2", rel), ErrRevisionConflict, "only by its hash")
		require.ErrorIs(t, st.ReleasePublication(ctx, orgB, first.ID, "h1", rel), ErrRevisionConflict, "only in its org")
		require.NoError(t, st.ReleasePublication(ctx, orgA, first.ID, "h1", rel))
		require.ErrorIs(t, st.ReleasePublication(ctx, orgA, first.ID, "h1", rel), ErrRevisionConflict, "only while HELD")
		_, err = st.LivePublication(ctx, orgA, itemA.ID, linkedinA.ID)
		require.ErrorIs(t, err, ErrNotFound)

		second := pub(orgA, itemA.ID, linkedinA.ID, "h2")
		require.NoError(t, st.HoldPublication(ctx, second), "a NOT_PUBLISHED attempt is not live")
		require.NoError(t, st.HoldPublication(ctx, pub(orgA, itemA.ID, xA.ID, "h3")), "another channel is another network")

		bad := PublicationRecord{PostURL: "https://www.linkedin.com/feed/update/urn:li:share:1/", At: now}
		var ve *ValidationError
		require.ErrorAs(t, st.RecordPublished(ctx, orgA, second.ID, "h2", bad), &ve, "a direct record needs the post id")
		assert.Equal(t, store.GtmPublicationConstraintPublishedHasRecord, ve.Field)
		bad = PublicationRecord{ExternalPostID: "urn:li:share:1", PostURL: "http://example.com/p", At: now}
		require.ErrorAs(t, st.RecordPublished(ctx, orgA, second.ID, "h2", bad), &ve, "the URL is https")
		assert.Equal(t, store.GtmPublicationConstraintPostURLCheck, ve.Field)

		at := now.Add(2 * time.Minute)
		rec := PublicationRecord{ExternalPostID: "urn:li:share:1", PostURL: "https://www.linkedin.com/feed/update/urn:li:share:1/", At: at}
		require.ErrorIs(t, st.RecordPublished(ctx, orgA, second.ID, "h1", rec), ErrRevisionConflict, "only by its hash")
		require.NoError(t, st.RecordPublished(ctx, orgA, second.ID, "h2", rec))
		require.ErrorIs(t, st.RecordPublished(ctx, orgA, second.ID, "h2", rec), ErrRevisionConflict, "a publish is recorded once")
		require.ErrorIs(t, st.HoldPublication(ctx, pub(orgA, itemA.ID, linkedinA.ID, "h4")), ErrRevisionConflict,
			"a PUBLISHED post is live: the item is never posted there twice")

		live, err = st.LivePublication(ctx, orgA, itemA.ID, linkedinA.ID)
		require.NoError(t, err)
		assert.Equal(t, second.ID, live.ID)
		assert.Equal(t, string(PublicationPublished), live.Status)
		assert.Equal(t, "urn:li:share:1", live.ExternalPostID)
		require.NotNil(t, live.PostURL)
		assert.Equal(t, rec.PostURL, *live.PostURL)
		require.NotNil(t, live.PublishedAt)
		assert.True(t, live.PublishedAt.Equal(at))
		assert.True(t, live.UpdatedAt.Equal(at), "stamped with the record's own time: %s", live.UpdatedAt)
		assert.Equal(t, string(PublicationSourceDialog), live.Source)
		assert.Empty(t, live.ResolvedBy)

		all, err := st.ListPublications(ctx, orgA, itemA.ID, 0)
		require.NoError(t, err)
		require.Len(t, all, 3)
		assert.Equal(t, string(PublicationHeld), all[0].Status, "newest first: the x hold")
		assert.Equal(t, second.ID, all[1].ID)
		assert.Equal(t, first.ID, all[2].ID)
		assert.Equal(t, string(PublicationNotPublished), all[2].Status)
		assert.Equal(t, "RATE_LIMITED", all[2].FailureCode)
		page, err := st.ListPublications(ctx, orgA, itemA.ID, 1)
		require.NoError(t, err)
		require.Len(t, page, 1)
		assert.Equal(t, all[0].ID, page[0].ID)
		none, err := st.ListPublications(ctx, orgB, itemA.ID, 0)
		require.NoError(t, err)
		assert.Empty(t, none, "lists are org-scoped")
	})

	t.Run("a person's settlement records PUBLISHED with no post id, as RESOLVED", func(t *testing.T) {
		held := pub(orgB, itemB.ID, linkedinB.ID, "hb")
		require.NoError(t, st.HoldPublication(ctx, held))
		rec := PublicationRecord{PostURL: "https://www.linkedin.com/feed/update/urn:li:share:2/", At: now, ResolvedBy: "user-2"}
		require.NoError(t, st.RecordPublished(ctx, orgB, held.ID, "hb", rec))
		live, err := st.LivePublication(ctx, orgB, itemB.ID, linkedinB.ID)
		require.NoError(t, err)
		assert.Equal(t, string(PublicationPublished), live.Status)
		assert.Equal(t, string(PublicationSourceResolved), live.Source)
		assert.Equal(t, "user-2", live.ResolvedBy)
		assert.Equal(t, "user-1", live.ApprovedBy, "the approver of record stays")
		assert.Empty(t, live.ExternalPostID)
	})

	t.Run("a COMPOSE record needs no connection and no post id; any other row needs its connection", func(t *testing.T) {
		xB := channel(orgB, "x")
		noConn := pub(orgB, itemB.ID, xB.ID, "hc0")
		noConn.ConnectionID = ""
		var ve *ValidationError
		require.ErrorAs(t, st.HoldPublication(ctx, noConn), &ve, "a DIALOG row names its connection")
		assert.Equal(t, store.GtmPublicationConstraintConnectionIDCheck, ve.Field)

		composed := pub(orgB, itemB.ID, xB.ID, "hc")
		composed.ConnectionID, composed.Source, composed.IntegrationKind = "", string(PublicationSourceCompose), NetworkX
		composed.ExternalAccountID, composed.ExternalAccountLabel = "", ""
		require.NoError(t, st.HoldPublication(ctx, composed))
		rec := PublicationRecord{PostURL: "https://x.com/me/status/1", At: now}
		require.NoError(t, st.RecordPublished(ctx, orgB, composed.ID, "hc", rec))
		live, err := st.LivePublication(ctx, orgB, itemB.ID, xB.ID)
		require.NoError(t, err)
		assert.Equal(t, string(PublicationPublished), live.Status)
		assert.Equal(t, string(PublicationSourceCompose), live.Source, "the record keeps its door")
		assert.Empty(t, live.ConnectionID)
		assert.Empty(t, live.ExternalPostID)
		assert.Empty(t, live.ResolvedBy)
	})
}
