// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
)

func TestOutcomeKey(t *testing.T) {
	for _, tc := range []struct{ title, angle, wantAngle, wantVariant, wantKind string }{
		{"Acme: own-infra / finding-first", "", "own-infra", "finding-first", "teardown"},
		{"Acme: none / question-first", "", "none", "question-first", "teardown"},
		{"Acme: own-infra / rebuild deployed / claim link expires 2027-01-01T00:00:00Z", "", "own-infra", "deployed", "rebuild"},
		{"Acme: own-infra / rebuild tried", "", "own-infra", "tried", "rebuild"},
		{"Acme: own-infra / finding-first", "stored-angle", "stored-angle", "finding-first", "teardown"},
		{"Intro to Ann", "", "none", "", "other"},
		{"Intro to Ann", "evals", "evals", "", "other"},
	} {
		a, v, k := outcomeKey(tc.title, tc.angle)
		assert.Equal(t, []string{tc.wantAngle, tc.wantVariant, tc.wantKind}, []string{a, v, k}, tc.title)
	}
}

// What has worked is computed from the org's records: each contact's first
// sent email counts once, per angle, variant and kind, with its status in
// the campaign; a group under MinOutcomeGroup says too few to tell; a
// reason is a person's, never an agent's; feedback reasons come too; and
// another campaign's sends stay out of a campaign's brief.
func TestDraftingBriefOutcomes(t *testing.T) {
	ctx := context.Background()
	st := newFakeStore()
	svc := New(Deps{Store: st, Gate: allowGate(orgA)})
	strategy, err := svc.CreateStrategy(ctx, person, CreateStrategyInput{Name: "Grow"})
	require.NoError(t, err)
	camp, err := svc.CreateCampaign(ctx, person, CreateCampaignInput{Name: "Live", StrategyID: strategy.ID, Status: CampaignActive})
	require.NoError(t, err)
	other, err := svc.CreateCampaign(ctx, person, CreateCampaignInput{Name: "Other", StrategyID: strategy.ID, Status: CampaignActive})
	require.NoError(t, err)

	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	n := 0
	sent := func(campaignID, contact, title string, status ProspectStatus, reason string, byKind ActorKindName) {
		n++
		cid, ct := campaignID, contact
		id := fmt.Sprintf("it%02d", n)
		st.items[id] = &store.GtmItem{ID: id, OrgID: orgA, CampaignID: &cid, ContactID: &ct, Format: string(FormatColdOutreach),
			Title: title, Status: string(ItemSent), CreatedAt: now, UpdatedAt: now}
		st.pr().links[linkKey(orgA, campaignID, contact)] = &store.GtmCampaignContact{OrgID: orgA, CampaignID: campaignID, ContactID: contact,
			Status: string(status), StatusReason: reason, StatusChangedByKind: string(byKind), StatusChangedAt: now.Add(time.Duration(n) * time.Minute)}
	}
	// Six finding-first teardowns under own-infra: two replied (one a
	// meeting), one not a fit.
	sent(camp.ID, "c1", "A: own-infra / finding-first", ProspectReplied, "Asked for the fix as a PR.", ActorKindNamePerson)
	sent(camp.ID, "c2", "B: own-infra / finding-first", ProspectMeeting, "Booked a call.", ActorKindNamePerson)
	sent(camp.ID, "c3", "C: own-infra / finding-first", ProspectNotAFit, "Not hiring for this.", ActorKindNamePerson)
	sent(camp.ID, "c4", "D: own-infra / finding-first", ProspectSent, "", ActorKindNameAgent)
	sent(camp.ID, "c5", "E: own-infra / finding-first", ProspectSent, "", ActorKindNameAgent)
	sent(camp.ID, "c6", "F: own-infra / finding-first", ProspectReplied, "agent says they replied", ActorKindNameAgent)
	// A second email to c1 (a person's) is the same contact.
	c1 := "c1"
	st.items["again"] = &store.GtmItem{ID: "again", OrgID: orgA, CampaignID: &camp.ID, ContactID: &c1, Format: string(FormatEmail),
		Title: "Re: the fix", Status: string(ItemSent), CreatedAt: now.Add(time.Hour), UpdatedAt: now.Add(time.Hour)}
	// Two question-first: too few to tell.
	sent(camp.ID, "c7", "G: evals / question-first", ProspectSent, "", ActorKindNameAgent)
	sent(camp.ID, "c8", "H: evals / question-first", ProspectSent, "", ActorKindNameAgent)
	// Another campaign's send.
	sent(other.ID, "x1", "X: evals / question-first", ProspectMeeting, "Other campaign.", ActorKindNamePerson)
	// A follow-up and a draft are not first sends.
	fu := "it01"
	cid, ct := camp.ID, "c9"
	st.items["fu"] = &store.GtmItem{ID: "fu", OrgID: orgA, CampaignID: &cid, ContactID: &ct, Format: string(FormatEmail), Title: "Following up",
		Status: string(ItemSent), FollowUpOfItemID: &fu, CreatedAt: now, UpdatedAt: now}
	st.items["dr"] = &store.GtmItem{ID: "dr", OrgID: orgA, CampaignID: &cid, ContactID: &ct, Format: string(FormatEmail), Title: "Draft",
		Status: string(ItemReview), CreatedAt: now, UpdatedAt: now}
	st.feedback = append(st.feedback,
		&store.GtmDraftFeedback{ID: "f1", OrgID: orgA, ItemID: "it01", CampaignID: &cid, Kind: string(FeedbackReject), Reason: "Too long, lead with the finding.", CreatedAt: now},
		&store.GtmDraftFeedback{ID: "f2", OrgID: orgA, ItemID: "it01", CampaignID: &cid, Kind: string(FeedbackEdit), CreatedAt: now})

	b, err := svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{CampaignID: camp.ID})
	require.NoError(t, err)
	o := b.Outcomes
	require.NotNil(t, o)
	assert.Equal(t, OutcomeScopeCampaign, o.Scope)
	assert.Equal(t, 8, o.Contacts, "each contact's first send once; the other campaign, the follow-up and the draft left out")
	group := func(dim, key string) OutcomeGroup {
		for _, g := range o.Groups {
			if g.Dimension == dim && g.Key == key {
				return g
			}
		}
		t.Fatalf("no group %s %s in %+v", dim, key, o.Groups)
		return OutcomeGroup{}
	}
	assert.Equal(t, OutcomeGroup{Dimension: OutcomeByAngle, Key: "own-infra", Sent: 6, Replied: 3, Meeting: 1, NotAFit: 1}, group(OutcomeByAngle, "own-infra"))
	assert.Equal(t, OutcomeGroup{Dimension: OutcomeByVariant, Key: "finding-first", Sent: 6, Replied: 3, Meeting: 1, NotAFit: 1}, group(OutcomeByVariant, "finding-first"))
	assert.Equal(t, OutcomeGroup{Dimension: OutcomeByAngle, Key: "evals", TooFew: true}, group(OutcomeByAngle, "evals"), "2 contacts: too few to tell, no counts")
	assert.Equal(t, OutcomeGroup{Dimension: OutcomeByKind, Key: "teardown", Sent: 8, Replied: 3, Meeting: 1, NotAFit: 1}, group(OutcomeByKind, "teardown"))
	assert.Equal(t, []OutcomeReason{
		{Source: "not_a_fit", Text: "Not hiring for this."},
		{Source: "meeting", Text: "Booked a call."},
		{Source: "replied", Text: "Asked for the fix as a PR."},
		{Source: "feedback", Text: "Too long, lead with the finding."},
	}, o.Reasons, "people's reasons, newest first; an agent's is left out")
	assert.Equal(t, channelsElsewhere, o.ChannelsNote, "the drafting brief does not read attribution")

	org, err := svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{})
	require.NoError(t, err)
	assert.Equal(t, OutcomeScopeOrg, org.Outcomes.Scope)
	assert.Equal(t, 9, org.Outcomes.Contacts, "the whole org")

	// The campaign brief adds the channels; with no analytics it says so.
	cb, err := svc.GetCampaignBrief(ctx, agent, GetCampaignBriefInput{CampaignID: camp.ID})
	require.NoError(t, err)
	require.NotNil(t, cb.Brief.Outcomes)
	assert.Empty(t, cb.Brief.Outcomes.Channels)
	assert.NotEqual(t, channelsElsewhere, cb.Brief.Outcomes.ChannelsNote)
}

// Reasons from contacts and from draft feedback are merged newest first
// before the cap: a fresh rejection is never pushed out by old status
// reasons.
func TestOutcomeReasonsMergeNewestFirst(t *testing.T) {
	ctx := context.Background()
	st := newFakeStore()
	svc := New(Deps{Store: st, Gate: allowGate(orgA)})
	strategy, err := svc.CreateStrategy(ctx, person, CreateStrategyInput{Name: "Grow"})
	require.NoError(t, err)
	camp, err := svc.CreateCampaign(ctx, person, CreateCampaignInput{Name: "Live", StrategyID: strategy.ID, Status: CampaignActive})
	require.NoError(t, err)
	old := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	for i := range maxOutcomeReasons + 3 {
		contact, id := fmt.Sprintf("c%02d", i), fmt.Sprintf("it%02d", i)
		st.items[id] = &store.GtmItem{ID: id, OrgID: orgA, CampaignID: &camp.ID, ContactID: &contact, Format: string(FormatColdOutreach),
			Title: "A: none / finding-first", Status: string(ItemSent), CreatedAt: old, UpdatedAt: old}
		st.pr().links[linkKey(orgA, camp.ID, contact)] = &store.GtmCampaignContact{OrgID: orgA, CampaignID: camp.ID, ContactID: contact,
			Status: string(ProspectNotAFit), StatusReason: fmt.Sprintf("old reason %02d", i), StatusChangedByKind: string(ActorKindNamePerson),
			StatusChangedAt: old.Add(time.Duration(i) * time.Minute)}
	}
	st.feedback = append(st.feedback, &store.GtmDraftFeedback{ID: "f1", OrgID: orgA, ItemID: "it00", CampaignID: &camp.ID,
		Kind: string(FeedbackReject), Reason: "Fresh: lead with the finding.", CreatedAt: old.Add(30 * 24 * time.Hour)})

	b, err := svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{CampaignID: camp.ID})
	require.NoError(t, err)
	require.Len(t, b.Outcomes.Reasons, maxOutcomeReasons)
	assert.Equal(t, OutcomeReason{Source: "feedback", Text: "Fresh: lead with the finding."}, b.Outcomes.Reasons[0], "the newest, whatever its source")
	assert.Equal(t, fmt.Sprintf("old reason %02d", maxOutcomeReasons+2), b.Outcomes.Reasons[1].Text)
	assert.Equal(t, "old reason 04", b.Outcomes.Reasons[maxOutcomeReasons-1].Text, "the oldest are the ones cut")
}
