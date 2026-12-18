// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// failFeedback is a Store whose feedback writes fail.
type failFeedback struct{ Store }

var errFeedbackWrite = errors.New("feedback write failed")

func (failFeedback) CreateDraftFeedback(context.Context, *store.GtmDraftFeedback) error {
	return errFeedbackWrite
}

// Learning capture over a migrated Postgres: an agent's draft is kept on
// the item; a person's edit and approval write feedback rows in the item's
// transaction (a failed one rolls the item back); the table's CHECKs hold;
// feedback links only rows of its own org; and deleting the item deletes
// its feedback.
func TestPGStoreFeedback(t *testing.T) {
	env := storetest.New(t)
	st := NewStore(env.ORM)
	ctx := context.Background()
	svc := New(Deps{Store: st, Gate: allowGate(orgA, orgB)})
	personB := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}

	feedbackOf := func(t *testing.T, itemID string) []*store.GtmDraftFeedback {
		t.Helper()
		rows, err := store.ListGtmDraftFeedback(ctx, env.ORM,
			orm.WhereEq(store.GtmDraftFeedbackFieldItemID, itemID),
			orm.WithOrderBy(store.GtmDraftFeedbackFieldCreatedAt, orm.Asc))
		require.NoError(t, err)
		return rows
	}

	t.Run("an agent's draft, a person's edit and approval", func(t *testing.T) {
		it, err := svc.CreateItem(ctx, agent, CreateItemInput{Format: FormatShortPost, Title: "Post", BodyMD: "the quick brown fox", Status: ItemReview})
		require.NoError(t, err)
		row, err := st.GetItem(ctx, orgA, it.ID)
		require.NoError(t, err)
		assert.Equal(t, "the quick brown fox", row.AgentBodyMd)
		require.NotNil(t, row.AgentSavedAt)

		body, approved := "the slow brown fox", ItemApproved
		_, err = svc.UpdateItem(ctx, person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, BodyMD: &body, Status: &approved})
		require.NoError(t, err)
		rows := feedbackOf(t, it.ID)
		require.Len(t, rows, 2)
		kinds := []string{rows[0].Kind, rows[1].Kind}
		assert.ElementsMatch(t, []string{string(FeedbackEdit), string(FeedbackApprovedAfterEdit)}, kinds)
		for _, r := range rows {
			assert.Equal(t, orgA, r.OrgID)
			assert.Equal(t, "the quick brown fox", r.BeforeMd)
			assert.Equal(t, "the slow brown fox", r.AfterMd)
			assert.EqualValues(t, 1, r.Distance)
			assert.InDelta(t, 0.25, r.DistanceNorm, 1e-6)
			assert.Equal(t, person.UserID, r.CreatedBy)
		}
	})

	t.Run("a failed feedback write rolls the item back", func(t *testing.T) {
		failing := New(Deps{Store: failFeedback{st}, Gate: allowGate(orgA)})
		it, err := failing.CreateItem(ctx, agent, CreateItemInput{Format: FormatShortPost, Title: "Post", BodyMD: "draft"})
		require.NoError(t, err)
		body := "edited"
		_, err = failing.UpdateItem(ctx, person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, BodyMD: &body})
		require.ErrorIs(t, err, errFeedbackWrite)
		row, err := st.GetItem(ctx, orgA, it.ID)
		require.NoError(t, err)
		assert.Equal(t, it.Revision, row.Revision)
		assert.Equal(t, "draft", row.BodyMd)
	})

	// A row a test writes straight to the store.
	itA, err := svc.CreateItem(ctx, agent, CreateItemInput{Format: FormatShortPost, Title: "A", BodyMD: "a"})
	require.NoError(t, err)
	itB, err := svc.CreateItem(ctx, personB, CreateItemInput{Format: FormatShortPost, Title: "B", BodyMD: "b"})
	require.NoError(t, err)
	stratB, err := svc.CreateStrategy(ctx, personB, CreateStrategyInput{Name: "Grow"})
	require.NoError(t, err)
	campaignB, err := svc.CreateCampaign(ctx, personB, CreateCampaignInput{Name: "B's", StrategyID: stratB.ID})
	require.NoError(t, err)
	seq := 0
	fb := func(mut func(*store.GtmDraftFeedback)) *store.GtmDraftFeedback {
		seq++
		r := &store.GtmDraftFeedback{
			ID: "fb-" + string(rune('a'+seq)), OrgID: orgA, ItemID: itA.ID, Format: string(FormatShortPost),
			Kind: string(FeedbackEdit), BeforeMd: "a", AfterMd: "b", Distance: 1, DistanceNorm: 1,
			CreatedBy: person.UserID, CreatedAt: time.Now().UTC(),
		}
		if mut != nil {
			mut(r)
		}
		return r
	}

	t.Run("links only rows of its own org", func(t *testing.T) {
		var le *LinkError
		err := st.CreateDraftFeedback(ctx, fb(func(r *store.GtmDraftFeedback) { r.ItemID = itB.ID }))
		require.ErrorAs(t, err, &le)
		assert.Equal(t, "item_id", le.Field)
		err = st.CreateDraftFeedback(ctx, fb(func(r *store.GtmDraftFeedback) { r.CampaignID = &campaignB.ID }))
		require.ErrorAs(t, err, &le)
		assert.Equal(t, "campaign_id", le.Field)
		missing := "no-such-channel"
		err = st.CreateDraftFeedback(ctx, fb(func(r *store.GtmDraftFeedback) { r.ChannelID = &missing }))
		require.ErrorAs(t, err, &le)
		assert.Equal(t, "channel_id", le.Field)
		err = st.CreateDraftFeedback(ctx, fb(func(r *store.GtmDraftFeedback) { r.AngleID = &missing }))
		require.ErrorAs(t, err, &le)
		assert.Equal(t, "angle_id", le.Field)
	})

	t.Run("the table's CHECKs", func(t *testing.T) {
		long := strings.Repeat("x", MaxFeedbackTextLen+1)
		for name, mut := range map[string]func(*store.GtmDraftFeedback){
			"gtm_draft_feedback_as_is_is_zero": func(r *store.GtmDraftFeedback) { r.Kind = string(FeedbackApprovedAsIs) },
			"kind":                             func(r *store.GtmDraftFeedback) { r.Kind = "GTM_DRAFT_FEEDBACK_KIND_UNSPECIFIED" },
			"format":                           func(r *store.GtmDraftFeedback) { r.Format = "BLOG" },
			"gtm_draft_feedback_before_md_len": func(r *store.GtmDraftFeedback) { r.BeforeMd = long },
			"gtm_draft_feedback_after_md_len":  func(r *store.GtmDraftFeedback) { r.AfterMd = long },
			"gtm_draft_feedback_reason_len":    func(r *store.GtmDraftFeedback) { r.Reason = long[:MaxFeedbackReasonLen+1] },
			"distance_norm":                    func(r *store.GtmDraftFeedback) { r.DistanceNorm = 1.5 },
			"distance":                         func(r *store.GtmDraftFeedback) { r.Distance = -1 },
			"created_by":                       func(r *store.GtmDraftFeedback) { r.CreatedBy = "" },
		} {
			t.Run(name, func(t *testing.T) {
				var ve *ValidationError
				require.ErrorAs(t, st.CreateDraftFeedback(ctx, fb(mut)), &ve)
			})
		}
		require.NoError(t, st.CreateDraftFeedback(ctx, fb(func(r *store.GtmDraftFeedback) {
			r.Kind, r.Distance, r.DistanceNorm, r.AfterMd = string(FeedbackApprovedAsIs), 0, 0, "a"
		})))
	})

	t.Run("the reasons a brief reads: newest first, with a reason, in the campaign", func(t *testing.T) {
		stratA, err := svc.CreateStrategy(ctx, person, CreateStrategyInput{Name: "Grow"})
		require.NoError(t, err)
		campA, err := svc.CreateCampaign(ctx, person, CreateCampaignInput{Name: "A's", StrategyID: stratA.ID})
		require.NoError(t, err)
		base := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
		for i, r := range []struct {
			reason   string
			campaign *string
		}{{"older", &campA.ID}, {"", &campA.ID}, {"newer", &campA.ID}, {"no campaign", nil}} {
			require.NoError(t, st.CreateDraftFeedback(ctx, fb(func(f *store.GtmDraftFeedback) {
				f.Kind, f.Reason, f.CampaignID, f.CreatedAt = string(FeedbackReject), r.reason, r.campaign, base.Add(time.Duration(i)*time.Minute)
			})))
		}
		rows, err := st.ListDraftFeedbackReasons(ctx, orgA, campA.ID, 10)
		require.NoError(t, err)
		require.Len(t, rows, 2)
		assert.Equal(t, []string{"newer", "older"}, []string{rows[0].Reason, rows[1].Reason})
		rows, err = st.ListDraftFeedbackReasons(ctx, orgA, "", 2)
		require.NoError(t, err)
		assert.Equal(t, []string{"no campaign", "newer"}, []string{rows[0].Reason, rows[1].Reason}, "the org's, at most limit")
		rows, err = st.ListDraftFeedbackReasons(ctx, orgB, "", 10)
		require.NoError(t, err)
		assert.Empty(t, rows, "another org's are never read")
	})

	t.Run("deleting the item deletes its feedback", func(t *testing.T) {
		require.NotEmpty(t, feedbackOf(t, itA.ID))
		_, err := env.ORM.Bun().NewDelete().Model((*store.GtmItem)(nil)).Where("id = ?", itA.ID).Exec(ctx)
		require.NoError(t, err)
		assert.Empty(t, feedbackOf(t, itA.ID))
	})
}
