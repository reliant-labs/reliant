// Copyright (c) 2026 Reliant Labs

package catalogindex

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
)

// An integration gated behind a feature exists only for a caller entitled to
// it: search, browse and the entry's own visibility leave it out for anyone
// else, and a query that says nothing about entitlement entitles nothing.
func TestFeatureGatedIntegrationIsHiddenUnlessEntitled(t *testing.T) {
	parse := func(doc string) *reliantv1.IntegrationManifest {
		m, err := manifest.Parse([]byte(doc), manifest.TrustCurated)
		require.NoError(t, err)
		return m
	}
	ads := parse(`
id: adsplatform
version: 1
display_name: Ads platform
feature: gtm
connection: { base_url: https://api.ads.example }
actions:
  - { id: campaign.list, display_name: List campaigns, placement: server, request: { method: GET, path: /c } }
`)
	open := parse(`
id: notes
version: 1
display_name: Notes
connection: { base_url: https://api.notes.example }
actions:
  - { id: note.list, display_name: List campaigns notes, placement: server, request: { method: GET, path: /n } }
`)
	idx, err := Build([]*reliantv1.IntegrationManifest{ads, open})
	require.NoError(t, err)

	gtm := func(f string) bool { return f == manifest.FeatureGTM }
	nothing := func(string) bool { return false }

	for name, c := range map[string]struct {
		entitled func(string) bool
		want     []string
	}{
		"entitled":     {gtm, []string{"adsplatform", "notes"}},
		"not entitled": {nothing, []string{"notes"}},
		"unsaid":       {nil, []string{"notes"}},
	} {
		browse := listIntegrations(t, idx, IntegrationQuery{Entitled: c.entitled})
		assert.ElementsMatch(t, c.want, integrationIDs(browse), "%s: browse", name)
		assert.Equal(t, len(c.want), browse.Total, "%s: total", name)

		found := search(t, idx, Query{Text: "campaigns", Entitled: c.entitled})
		var ids []string
		for _, h := range found.Hits {
			ids = append(ids, h.Entry.IntegrationID())
		}
		assert.ElementsMatch(t, c.want, ids, "%s: search", name)
	}

	e, ok := idx.Get("adsplatform/campaign.list@1")
	require.True(t, ok)
	assert.True(t, e.VisibleTo(gtm))
	assert.False(t, e.VisibleTo(nothing))
	assert.False(t, e.VisibleTo(nil))
}
