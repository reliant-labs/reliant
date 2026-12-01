// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// briefText is the text a brief carries: everything fitBrief counts.
func briefRunes(b DraftingBrief) int {
	n := utf8.RuneCountInString(b.Note) + utf8.RuneCountInString(b.PositioningMD)
	for _, g := range b.Guides {
		n += utf8.RuneCountInString(g.Label) + utf8.RuneCountInString(g.GuideMD)
	}
	for _, a := range b.Audiences {
		n += utf8.RuneCountInString(a)
	}
	if c := b.Channel; c != nil {
		n += utf8.RuneCountInString(c.Name) + utf8.RuneCountInString(c.ManualInstructionsMD)
	}
	if a := b.Angle; a != nil {
		n += utf8.RuneCountInString(a.Name) + utf8.RuneCountInString(a.AudienceMD)
		for _, l := range append(append(append([]string{}, a.KeyPoints...), a.Dos...), a.Donts...) {
			n += utf8.RuneCountInString(l)
		}
		for _, p := range a.Proofs {
			n += utf8.RuneCountInString(p.Text)
		}
	}
	return n
}

func TestShareBudget(t *testing.T) {
	// Short texts keep everything; the long ones share what is left evenly.
	assert.Equal(t, []int{10, 45, 20, 45}, shareBudget([]int{10, 100, 20, 60}, 120))
	assert.Equal(t, []int{10, 100, 20}, shareBudget([]int{10, 100, 20}, 1000), "all fit")
	assert.Equal(t, []int{0, 0}, shareBudget([]int{5, 5}, 0))
	assert.Empty(t, shareBudget(nil, 10))
}

func TestFitBrief(t *testing.T) {
	long := func(c string, n int) string { return strings.Repeat(c, n) }
	brief := func() DraftingBrief {
		return DraftingBrief{
			Note: briefNote,
			Guides: []BriefGuide{
				{Scope: ScopeOrg, Label: "Org voice", GuideMD: "Short and plain."},
				{Scope: ScopeChannel, Label: "Channel: Blog", GuideMD: long("c", 20000)},
				{Scope: ScopeFormat, Label: "Format: LONG_POST", GuideMD: long("f", 20000)},
			},
			PositioningMD: long("p", 9000),
			Angle: &Angle{
				Name: "Own infra", AudienceMD: "Teams.", KeyPoints: []string{"One", long("k", 500)},
				Proofs: []AngleProof{{ClaimID: "c1", Text: long("x", 500), Status: ClaimVerified}},
			},
		}
	}

	b := brief()
	fitBrief(&b, MaxBriefChars)
	assert.True(t, b.Truncated)
	assert.LessOrEqual(t, briefRunes(b), MaxBriefChars, "the whole brief fits the budget")
	assert.Equal(t, "Short and plain.", b.Guides[0].GuideMD, "a short guide is kept whole")
	assert.False(t, b.Guides[0].Truncated)
	assert.True(t, b.Guides[1].Truncated)
	assert.True(t, b.Guides[2].Truncated)
	assert.True(t, strings.HasSuffix(b.Guides[1].GuideMD, briefCut))
	assert.InDelta(t, utf8.RuneCountInString(b.Guides[1].GuideMD), utf8.RuneCountInString(b.Guides[2].GuideMD), 1,
		"the longest are cut to the same length (the last takes an odd budget's remainder)")
	assert.Equal(t, long("x", 500), b.Angle.Proofs[0].Text, "a proof fact is never cut")
	assert.Equal(t, "One", b.Angle.KeyPoints[0])

	again := brief()
	fitBrief(&again, MaxBriefChars)
	assert.Equal(t, b, again, "the same brief is cut the same way")

	// Lines left empty, by cleaning or by the cut, are dropped.
	empty := DraftingBrief{
		Note: briefNote, Audiences: []string{"\u200b", "Platform teams"},
		Angle: &Angle{Name: "A", KeyPoints: []string{"Keep", "\u200b\u202e"}, Dos: []string{"\x00"}, Donts: []string{"No hype"}},
	}
	fitBrief(&empty, MaxBriefChars)
	assert.Equal(t, []string{"Platform teams"}, empty.Audiences)
	assert.Equal(t, []string{"Keep"}, empty.Angle.KeyPoints)
	assert.Empty(t, empty.Angle.Dos)
	assert.Equal(t, []string{"No hype"}, empty.Angle.Donts)
	lines := make([]string, 0, 61)
	for range 60 {
		lines = append(lines, long("l", 500))
	}
	cutAway := DraftingBrief{Note: briefNote, Angle: &Angle{Name: "A", KeyPoints: append(lines, "z")}}
	fitBrief(&cutAway, utf8.RuneCountInString(briefNote)+1+30)
	assert.True(t, cutAway.Truncated)
	assert.Empty(t, cutAway.Angle.KeyPoints, "lines cut to nothing (or to a bare cut mark) are dropped")

	small := DraftingBrief{Note: briefNote, Guides: []BriefGuide{{Scope: ScopeOrg, Label: "Org voice", GuideMD: "Plain."}}}
	fitBrief(&small, MaxBriefChars)
	assert.False(t, small.Truncated)
	assert.Equal(t, "Plain.", small.Guides[0].GuideMD)
}

func TestBriefTextDropsInvisibleCharacters(t *testing.T) {
	assert.Equal(t, "Be brief.\n\tNo hype.", briefText("Be\u200b brief.\u202e\n\tNo hype.\x00\r"))
	assert.Equal(t, "One\nTwo\nThree", briefText("One\u2028Two\u2029Three"), "line and paragraph separators are line breaks")
	assert.Equal(t, "ab\uFFFD", briefText("ab\xff"))
	assert.Equal(t, "", cutText("abc", 0))
	assert.Equal(t, "ab…", cutText("ab cdef", 4), "trailing space trimmed before the cut mark")
}

// Through the service on the fake store: a request's fields win over the
// item's, the limits are read when wired (and left out when they fail), and
// a missing link is the bare NotFound.
func TestGetDraftingBrief(t *testing.T) {
	ctx := context.Background()
	limits := &MockBriefLimits{
		SuppressedCountFunc: func(context.Context, string) (int, error) { return 12, nil },
		CapsFunc: func(_ context.Context, _ string, channelID string) ([]BriefCap, error) {
			return []BriefCap{{Name: "daily sends on " + channelID, Value: "20"}}, nil
		},
	}
	st := newFakeStore()
	svc := New(Deps{Store: st, Gate: allowGate(orgA), BriefLimits: limits})

	_, err := svc.UpdateStyleGuide(ctx, person, UpdateStyleGuideInput{Scope: ScopeOrg, GuideMD: "Voice."})
	require.NoError(t, err)
	_, err = svc.UpdateStyleGuide(ctx, person, UpdateStyleGuideInput{Scope: ScopeFormat, ScopeRef: string(FormatColdOutreach), GuideMD: "Three lines."})
	require.NoError(t, err)
	_, err = svc.UpdateStyleGuide(ctx, person, UpdateStyleGuideInput{Scope: ScopeFormat, ScopeRef: string(FormatLongPost), GuideMD: "Blog style."})
	require.NoError(t, err)

	b, err := svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{Format: FormatColdOutreach})
	require.NoError(t, err)
	require.Len(t, b.Guides, 2)
	assert.Equal(t, "Voice.", b.Guides[0].GuideMD)
	assert.Equal(t, "Three lines.", b.Guides[1].GuideMD)
	assert.Equal(t, "Format: COLD_OUTREACH", b.Guides[1].Label)
	require.NotNil(t, b.SuppressedCount)
	assert.Equal(t, 12, *b.SuppressedCount)
	assert.Equal(t, []BriefCap{{Name: "daily sends on ", Value: "20"}}, b.Caps)

	item, err := svc.CreateItem(ctx, agent, CreateItemInput{Format: FormatLongPost, Title: "Post"})
	require.NoError(t, err)
	b, err = svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{ItemID: item.ID})
	require.NoError(t, err)
	assert.Equal(t, FormatLongPost, b.Format, "the item brings its format")
	assert.Equal(t, "Blog style.", b.Guides[1].GuideMD)
	b, err = svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{ItemID: item.ID, Format: FormatColdOutreach})
	require.NoError(t, err)
	assert.Equal(t, FormatColdOutreach, b.Format, "a requested format wins over the item's")

	limits.SuppressedCountFunc = func(context.Context, string) (int, error) { return 0, errors.New("down") }
	b, err = svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{})
	require.NoError(t, err, "the limits are display only: an outage leaves them out")
	assert.Nil(t, b.SuppressedCount)

	for _, in := range []GetDraftingBriefInput{{ItemID: "missing"}, {CampaignID: "missing"}, {ChannelID: "missing"}} {
		_, err = svc.GetDraftingBrief(ctx, agent, in)
		require.ErrorIs(t, err, ErrNotFound)
	}
	_, err = svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{Format: "GTM_ITEM_FORMAT_NOPE"})
	var ve *ValidationError
	require.ErrorAs(t, err, &ve)

	noLimits := New(Deps{Store: st, Gate: allowGate(orgA)})
	b, err = noLimits.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{})
	require.NoError(t, err)
	assert.Nil(t, b.SuppressedCount, "nil BriefLimits leaves them out")
	assert.Nil(t, b.Caps)
}

// GetStyleGuides is broadest scope first whatever the store's order, and
// ListAngles is by key.
func TestVoiceListOrder(t *testing.T) {
	ctx := context.Background()
	svc := New(Deps{Store: newFakeStore(), Gate: allowGate(orgA)})
	ch, err := svc.CreateChannel(ctx, person, CreateChannelInput{Key: "forum", Name: "Forum", Mode: ChannelManual})
	require.NoError(t, err)
	zeta, err := svc.CreateAngle(ctx, person, CreateAngleInput{Key: "zeta", Name: "Zeta"})
	require.NoError(t, err)
	_, err = svc.CreateAngle(ctx, agent, CreateAngleInput{Key: "alpha", Name: "Alpha"})
	require.NoError(t, err)
	for _, in := range []UpdateStyleGuideInput{
		{Scope: ScopeAngle, ScopeRef: zeta.ID, GuideMD: "a"},
		{Scope: ScopeFormat, ScopeRef: string(FormatLongPost), GuideMD: "f2"},
		{Scope: ScopeFormat, ScopeRef: string(FormatEmail), GuideMD: "f1"},
		{Scope: ScopeChannel, ScopeRef: ch.ID, GuideMD: "c"},
		{Scope: ScopeOrg, GuideMD: "o"},
	} {
		_, err := svc.UpdateStyleGuide(ctx, person, in)
		require.NoError(t, err)
	}
	guides, err := svc.GetStyleGuides(ctx, agent, GetStyleGuidesInput{})
	require.NoError(t, err)
	var got []string
	for _, g := range guides {
		got = append(got, g.GuideMD)
	}
	assert.Equal(t, []string{"o", "c", "f1", "f2", "a"}, got, "ORG, CHANNEL, FORMAT (by ref), ANGLE")

	angles, err := svc.ListAngles(ctx, agent, ListAnglesInput{})
	require.NoError(t, err)
	require.Len(t, angles, 2)
	assert.Equal(t, []string{"alpha", "zeta"}, []string{angles[0].Key, angles[1].Key})
}

// With an item, its own campaign decides which angles serve: another
// campaign named beside it is refused (it could be a DRAFT one, opening
// DRAFT angles to a live campaign's item), and the item's own DRAFT angle
// is not served while that campaign is live.
func TestDraftingBriefItemCampaign(t *testing.T) {
	ctx := context.Background()
	st := newFakeStore()
	svc := New(Deps{Store: st, Gate: allowGate(orgA)})
	strategy, err := svc.CreateStrategy(ctx, person, CreateStrategyInput{Name: "Grow"})
	require.NoError(t, err)
	live, err := svc.CreateCampaign(ctx, person, CreateCampaignInput{Name: "Live", StrategyID: strategy.ID, Status: CampaignActive})
	require.NoError(t, err)
	setup, err := svc.CreateCampaign(ctx, agent, CreateCampaignInput{Name: "Setup", StrategyID: strategy.ID})
	require.NoError(t, err)
	draftAngle, err := svc.CreateAngle(ctx, agent, CreateAngleInput{Key: "unvetted", Name: "Unvetted"})
	require.NoError(t, err)

	item, err := svc.CreateItem(ctx, agent, CreateItemInput{Format: FormatShortPost, Title: "Post", CampaignID: live.ID})
	require.NoError(t, err)
	st.items[item.ID].AngleID = &draftAngle.ID

	b, err := svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{ItemID: item.ID})
	require.NoError(t, err)
	assert.Nil(t, b.Angle, "the item's own DRAFT angle is not served on a live campaign")
	assert.Empty(t, b.AngleFrom)
	assert.Equal(t, angleNotActive, b.AngleNote)

	_, err = svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{ItemID: item.ID, CampaignID: setup.ID})
	var ve *ValidationError
	require.ErrorAs(t, err, &ve, "a DRAFT campaign named beside a live campaign's item")
	assert.Equal(t, "campaign_id", ve.Field)

	b, err = svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{ItemID: item.ID, CampaignID: live.ID})
	require.NoError(t, err, "naming the item's own campaign is fine")
	assert.Nil(t, b.Angle)

	loose, err := svc.CreateItem(ctx, agent, CreateItemInput{Format: FormatShortPost, Title: "Loose"})
	require.NoError(t, err)
	_, err = svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{ItemID: loose.ID, CampaignID: setup.ID})
	require.ErrorAs(t, err, &ve, "an item with no campaign is not briefed under one")

	// The same DRAFT angle serves an item of the DRAFT campaign being set up.
	setupItem, err := svc.CreateItem(ctx, agent, CreateItemInput{Format: FormatShortPost, Title: "Setup post", CampaignID: setup.ID})
	require.NoError(t, err)
	st.items[setupItem.ID].AngleID = &draftAngle.ID
	b, err = svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{ItemID: setupItem.ID})
	require.NoError(t, err)
	require.NotNil(t, b.Angle)
	assert.Equal(t, AngleFromItem, b.AngleFrom)
}

// The brief's note says what check_gtm_claims passes since SOURCED facts.
func TestBriefNoteClaimsWording(t *testing.T) {
	assert.NotContains(t, briefNote, "only VERIFIED")
	assert.Contains(t, briefNote, "check_gtm_claims passes VERIFIED facts, and SOURCED ones for first-party product claims only")
}
