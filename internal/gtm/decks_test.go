// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderDeck(t *testing.T) {
	f := newFixture(t)
	out, err := f.svc.RenderDeck(ctx(), agent, RenderDeckInput{Title: "Seed", BodyMD: "# One\n\nNote: hi\n\n---\n\n## Two"})
	require.NoError(t, err)
	assert.Equal(t, 2, out.Slides)
	assert.Contains(t, out.HTML, "<h1>One</h1>")
	assert.Contains(t, out.HTML, "hi")
	assert.NotEmpty(t, out.RenderVersion)

	public, err := f.svc.RenderDeck(ctx(), person, RenderDeckInput{BodyMD: "# One\n\nNote: hi", OmitNotes: true})
	require.NoError(t, err)
	assert.NotContains(t, public.HTML, "Speaker notes")

	_, err = f.svc.RenderDeck(ctx(), person, RenderDeckInput{BodyMD: "\n---\n"})
	var ve *ValidationError
	require.ErrorAs(t, err, &ve)
	assert.Equal(t, "body_md", ve.Field)
	assert.Equal(t, "it has no slides", ve.Reason)

	_, err = f.svc.RenderDeck(ctx(), Actor{UserID: "u", OrgID: "org-not-gtm", Kind: ActorPerson}, RenderDeckInput{BodyMD: "# x"})
	assert.ErrorIs(t, err, ErrNotFound, "an org GTM is not on for cannot render")
}

func TestDeckFormat(t *testing.T) {
	f := newFixture(t)
	it, err := f.svc.CreateItem(ctx(), agent, CreateItemInput{Format: FormatDeck, Title: "Seed deck", BodyMD: "# Title\n\n---\n\n## Problem"})
	require.NoError(t, err)
	assert.Equal(t, FormatDeck, it.Format)
	assert.False(t, FormatDeck.EmailType())

	_, err = f.svc.CreateAutoRule(ctx(), person, CreateAutoRuleInput{Kind: AutoRuleItemApprove, Settings: AutoRuleSettings{Name: "decks", AllCampaigns: true, Formats: []ItemFormat{FormatDeck}}})
	var ve *ValidationError
	require.ErrorAs(t, err, &ve, "no auto-approve rule covers a deck")
	assert.Equal(t, "formats", ve.Field)
}
