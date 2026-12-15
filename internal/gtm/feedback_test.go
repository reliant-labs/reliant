// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
)

func TestWordDistance(t *testing.T) {
	for _, tc := range []struct {
		name string
		a, b string
		d    int
		norm float64
	}{
		{"both empty", "", "", 0, 0},
		{"equal", "the quick fox", "the quick fox", 0, 0},
		{"white space is not a word", "the  quick\nfox", "the quick fox", 0, 0},
		{"from empty", "", "one two", 2, 1},
		{"to empty", "one two three", "", 3, 1},
		{"one word changed", "the quick fox", "the slow fox", 1, 1.0 / 3},
		{"one word added", "the fox", "the quick fox", 1, 1.0 / 3},
		{"one word dropped", "a b c d", "a c d", 1, 1.0 / 4},
		{"nothing in common", "a b", "c d", 2, 1},
		{"swap", "a b", "b a", 2, 1},
		{"unicode words", "café naïve 日本語", "café naive 日本語", 1, 1.0 / 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, norm := wordDistance(tc.a, tc.b)
			assert.Equal(t, tc.d, d)
			assert.InDelta(t, tc.norm, norm, 1e-9)
			// Symmetric.
			d2, norm2 := wordDistance(tc.b, tc.a)
			assert.Equal(t, d, d2)
			assert.InDelta(t, norm, norm2, 1e-9)
		})
	}
	t.Run("bounded by MaxFeedbackTextLen", func(t *testing.T) {
		long := strings.Repeat("w ", MaxFeedbackTextLen) // 2x the bound in runes
		d, norm := wordDistance(long, "")
		assert.Equal(t, MaxFeedbackTextLen/2, d, "only the first MaxFeedbackTextLen runes count")
		assert.InDelta(t, 1, norm, 1e-9)
		// A local edit far into a long text costs one word.
		a := strings.Repeat("x ", 4000) + "old " + strings.Repeat("y ", 4000)
		b := strings.Repeat("x ", 4000) + "new " + strings.Repeat("y ", 4000)
		d, norm = wordDistance(a, b)
		assert.Equal(t, 1, d)
		assert.InDelta(t, 1.0/8001, norm, 1e-9)
	})
}

func TestCutRunes(t *testing.T) {
	assert.Equal(t, "日本", cutRunes("日本語", 2))
	assert.Equal(t, "abc", cutRunes("abc", 5))
}

// agentPost is a SHORT_POST an agent drafts, in status.
func (f *fixture) agentPost(t *testing.T, body string, status ItemStatus) Item {
	t.Helper()
	it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatShortPost, Title: "Post", BodyMD: body, Status: status})
	require.NoError(t, err)
	return it
}

func (f *fixture) update(t *testing.T, a Actor, it Item, mut func(*UpdateItemInput)) Item {
	t.Helper()
	in := UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision}
	mut(&in)
	out, err := f.svc.UpdateItem(ctx(), a, in)
	require.NoError(t, err)
	return out
}

func withBody(s string) func(*UpdateItemInput) {
	return func(in *UpdateItemInput) { in.BodyMD = &s }
}

func withStatus(s ItemStatus) func(*UpdateItemInput) {
	return func(in *UpdateItemInput) { in.Status = &s }
}

func kindsOf(rows []*store.GtmDraftFeedback) []DraftFeedbackKind {
	out := make([]DraftFeedbackKind, 0, len(rows))
	for _, r := range rows {
		out = append(out, DraftFeedbackKind(r.Kind))
	}
	return out
}

func TestItemFeedback(t *testing.T) {
	t.Run("an agent's save snapshots its draft", func(t *testing.T) {
		f := newFixture(t)
		it := f.agentPost(t, "the quick fox", ItemDraft)
		row := f.store.items[it.ID]
		assert.Equal(t, "the quick fox", row.AgentBodyMd)
		require.NotNil(t, row.AgentSavedAt)
		assert.Equal(t, t0, *row.AgentSavedAt)
		assert.Zero(t, row.StyleVersion)
		assert.Empty(t, f.store.feedback)

		f.advance(1)
		f.update(t, agent, it, withBody("the lazy fox"))
		row = f.store.items[it.ID]
		assert.Equal(t, "the lazy fox", row.AgentBodyMd, "an agent's edit is its new draft")
		assert.Equal(t, t0.Add(1), *row.AgentSavedAt)
		assert.Empty(t, f.store.feedback, "an agent's edit teaches nothing")
	})
	t.Run("a person's item has no snapshot and no feedback", func(t *testing.T) {
		f := newFixture(t)
		it, err := f.svc.CreateItem(ctx(), person, CreateItemInput{Format: FormatShortPost, Title: "Post", BodyMD: "mine"})
		require.NoError(t, err)
		assert.Nil(t, f.store.items[it.ID].AgentSavedAt)
		it = f.update(t, person, it, withBody("mine, edited"))
		f.update(t, person, it, withStatus(ItemApproved))
		assert.Empty(t, f.store.feedback)
	})
	t.Run("a person's edits are measured from the agent's draft", func(t *testing.T) {
		f := newFixture(t)
		it := f.agentPost(t, "the quick brown fox", ItemDraft)
		it = f.update(t, person, it, withBody("the slow brown fox"))
		it = f.update(t, person, it, withBody("the slow red fox"))
		rows := f.store.feedbackOf(it.ID)
		require.Len(t, rows, 2)
		for _, r := range rows {
			assert.Equal(t, string(FeedbackEdit), r.Kind)
			assert.Equal(t, "the quick brown fox", r.BeforeMd)
			assert.Equal(t, orgA, r.OrgID)
			assert.Equal(t, person.UserID, r.CreatedBy)
			assert.Equal(t, string(FormatShortPost), r.Format)
		}
		assert.Equal(t, "the slow brown fox", rows[0].AfterMd)
		assert.EqualValues(t, 1, rows[0].Distance)
		assert.InDelta(t, 0.25, rows[0].DistanceNorm, 1e-9)
		assert.Equal(t, "the slow red fox", rows[1].AfterMd)
		assert.EqualValues(t, 2, rows[1].Distance, "the second edit is two words from the agent's draft")
		assert.Equal(t, "the quick brown fox", f.store.items[it.ID].AgentBodyMd, "a person's edit leaves the snapshot")
	})
	t.Run("approve as is", func(t *testing.T) {
		f := newFixture(t)
		it := f.agentPost(t, "ship it", ItemReview)
		f.update(t, person, it, withStatus(ItemApproved))
		rows := f.store.feedbackOf(it.ID)
		require.Len(t, rows, 1)
		assert.Equal(t, string(FeedbackApprovedAsIs), rows[0].Kind)
		assert.Zero(t, rows[0].Distance)
		assert.Equal(t, "ship it", rows[0].AfterMd)
	})
	t.Run("approve after edit, in one save and after an earlier one", func(t *testing.T) {
		f := newFixture(t)
		it := f.agentPost(t, "ship it now", ItemReview)
		f.update(t, person, it, func(in *UpdateItemInput) {
			withBody("ship it today")(in)
			withStatus(ItemApproved)(in)
		})
		assert.Equal(t, []DraftFeedbackKind{FeedbackEdit, FeedbackApprovedAfterEdit}, kindsOf(f.store.feedbackOf(it.ID)))

		it = f.agentPost(t, "ship it now", ItemReview)
		it = f.update(t, person, it, withBody("ship it today"))
		f.update(t, person, it, withStatus(ItemApproved))
		rows := f.store.feedbackOf(it.ID)
		assert.Equal(t, []DraftFeedbackKind{FeedbackEdit, FeedbackApprovedAfterEdit}, kindsOf(rows))
		assert.EqualValues(t, 1, rows[1].Distance)
	})
	t.Run("an edit of an approved item and its re-approval", func(t *testing.T) {
		f := newFixture(t)
		it := f.agentPost(t, "ship it", ItemReview)
		it = f.update(t, person, it, withStatus(ItemApproved))
		f.update(t, person, it, func(in *UpdateItemInput) {
			withBody("ship it now")(in)
			withStatus(ItemApproved)(in)
		})
		assert.Equal(t, []DraftFeedbackKind{FeedbackApprovedAsIs, FeedbackEdit, FeedbackApprovedAfterEdit}, kindsOf(f.store.feedbackOf(it.ID)))
	})
	t.Run("reject, with the person's reason", func(t *testing.T) {
		f := newFixture(t)
		it := f.agentPost(t, "buy now", ItemReview)
		f.update(t, person, it, func(in *UpdateItemInput) {
			withStatus(ItemDraft)(in)
			reason := "too pushy"
			in.FeedbackReason = &reason
		})
		rows := f.store.feedbackOf(it.ID)
		require.Len(t, rows, 1)
		assert.Equal(t, string(FeedbackReject), rows[0].Kind)
		assert.Equal(t, "too pushy", rows[0].Reason)
		assert.Equal(t, "buy now", rows[0].BeforeMd)
		assert.Empty(t, rows[0].AfterMd)
		assert.Zero(t, rows[0].Distance)
	})
	t.Run("an email's subject is part of the draft", func(t *testing.T) {
		f := newFixture(t)
		it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatEmail, Title: "Mail", BodyMD: "Hello", EmailTo: []string{"a@example.com"}, EmailSubject: "News"})
		require.NoError(t, err)
		assert.Equal(t, "News", f.store.items[it.ID].AgentSubject)
		f.update(t, person, it, func(in *UpdateItemInput) {
			s := "Updates"
			in.EmailSubject = &s
		})
		rows := f.store.feedbackOf(it.ID)
		require.Len(t, rows, 1)
		assert.Equal(t, "News\n\nHello", rows[0].BeforeMd)
		assert.Equal(t, "Updates\n\nHello", rows[0].AfterMd)
		assert.EqualValues(t, 1, rows[0].Distance)
	})
	t.Run("a reason is a person's", func(t *testing.T) {
		f := newFixture(t)
		it := f.agentPost(t, "draft", ItemDraft)
		reason := "because"
		_, err := f.svc.UpdateItem(ctx(), agent, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, FeedbackReason: &reason})
		var po *PersonOnlyError
		require.ErrorAs(t, err, &po)
		assert.Equal(t, it.Revision, f.store.items[it.ID].Revision)
	})
	t.Run("a reason too long is refused", func(t *testing.T) {
		f := newFixture(t)
		it := f.agentPost(t, "draft", ItemReview)
		reason := strings.Repeat("r", MaxFeedbackReasonLen+1)
		_, err := f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, FeedbackReason: &reason})
		var ve *ValidationError
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, "feedback_reason", ve.Field)
	})
	t.Run("an auto-approval is no person's act", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.svc.CreateAutoRule(ctx(), person, CreateAutoRuleInput{Kind: AutoRuleItemApprove,
			Settings: AutoRuleSettings{Name: "Posts", Enabled: true, AllCampaigns: true, Formats: []ItemFormat{FormatShortPost}}})
		require.NoError(t, err)
		it := f.agentPost(t, "auto", ItemReview)
		require.Equal(t, ItemApproved, it.Status)
		assert.Empty(t, f.store.feedback)
		// A person's edit drops it to REVIEW and the rule approves it again:
		// the edit is the person's, the approval is not.
		it = f.update(t, person, it, withBody("auto, edited"))
		require.Equal(t, ItemApproved, it.Status)
		assert.Equal(t, []DraftFeedbackKind{FeedbackEdit}, kindsOf(f.store.feedbackOf(it.ID)))
	})
}
