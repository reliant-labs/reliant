// Copyright (c) 2025 Reliant Labs

package catalogindex

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
)

func integrationIDs(r *IntegrationResult) []string {
	out := make([]string, 0, len(r.Integrations))
	for _, l := range r.Integrations {
		out = append(out, l.Manifest.GetId())
	}
	return out
}

func listIntegrations(t *testing.T, idx *Index, q IntegrationQuery) *IntegrationResult {
	t.Helper()
	r, err := idx.ListIntegrations(q)
	require.NoError(t, err)
	return r
}

// Browsing lists integrations, not entries: one row each, the ones the
// caller can use first, then alphabetical by display name.
func TestListIntegrationsConnectedFirstThenByName(t *testing.T) {
	idx := fixtureIndex(t)

	r := listIntegrations(t, idx, IntegrationQuery{})
	// http takes no connection, so it is usable by everyone.
	assert.Equal(t, []string{"http", "github", "slack"}, integrationIDs(r))
	assert.Equal(t, 3, r.Total)
	assert.Empty(t, r.NextPageToken)

	r = listIntegrations(t, idx, IntegrationQuery{Usable: map[string]bool{"slack": true}})
	assert.Equal(t, []string{"http", "slack", "github"}, integrationIDs(r))
	connected := map[string]bool{}
	for _, l := range r.Integrations {
		connected[l.Manifest.GetId()] = l.Connected
	}
	assert.Equal(t, map[string]bool{"http": true, "slack": true, "github": false}, connected)
}

func TestListIntegrationsCountsEntriesOfTheRequestedKinds(t *testing.T) {
	idx := fixtureIndex(t)
	counts := func(r *IntegrationResult) map[string]int {
		out := map[string]int{}
		for _, l := range r.Integrations {
			out[l.Manifest.GetId()] = l.EntryCount
		}
		return out
	}

	all := listIntegrations(t, idx, IntegrationQuery{Kinds: []Kind{KindAction}})
	assert.Equal(t, map[string]int{"github": 3, "slack": 2, "http": 1}, counts(all))

	// The fixture declares no trigger types, so a trigger browse is empty
	// rather than listing integrations that have nothing to offer.
	triggers := listIntegrations(t, idx, IntegrationQuery{Kinds: []Kind{KindTrigger}})
	assert.Empty(t, triggers.Integrations)
	assert.Zero(t, triggers.Total)
}

func TestListIntegrationsWithTriggersOnlyListsThoseIntegrations(t *testing.T) {
	m, err := manifest.Parse([]byte(triggerFixture), manifest.TrustCurated)
	require.NoError(t, err)
	idx, err := Build(append(fixtureCatalog(t), m))
	require.NoError(t, err)

	r := listIntegrations(t, idx, IntegrationQuery{Kinds: []Kind{KindTrigger}})
	require.Equal(t, []string{"pager"}, integrationIDs(r))
	assert.Equal(t, 1, r.Integrations[0].EntryCount)
	assert.False(t, r.Integrations[0].Connected, "pager needs a connection the caller does not have")

	// With no kind filter it is listed beside the action-only integrations.
	assert.Contains(t, integrationIDs(listIntegrations(t, idx, IntegrationQuery{})), "pager")
}

func TestListIntegrationsCategoryFacetsIgnoreTheCategoryFilter(t *testing.T) {
	idx := fixtureIndex(t)
	r := listIntegrations(t, idx, IntegrationQuery{Category: "communication"})
	assert.Equal(t, []string{"slack"}, integrationIDs(r))
	assert.Equal(t, 1, r.Total)
	// Facets count integrations, not entries: GitHub is one, not three.
	assert.Equal(t, []Facet{
		{Value: "communication", Count: 1},
		{Value: "core", Count: 1},
		{Value: "engineering", Count: 1},
	}, r.CategoryFacets)
}

func TestListIntegrationsPaging(t *testing.T) {
	idx := fixtureIndex(t)
	q := IntegrationQuery{PageSize: 2}
	p1 := listIntegrations(t, idx, q)
	assert.Equal(t, []string{"http", "github"}, integrationIDs(p1))
	assert.Equal(t, 3, p1.Total)
	require.NotEmpty(t, p1.NextPageToken)

	q.PageToken = p1.NextPageToken
	p2 := listIntegrations(t, idx, q)
	assert.Equal(t, []string{"slack"}, integrationIDs(p2))
	assert.Empty(t, p2.NextPageToken)

	t.Run("a token is bound to its browse", func(t *testing.T) {
		_, err := idx.ListIntegrations(IntegrationQuery{PageSize: 2, Category: "core", PageToken: p1.NextPageToken})
		assert.ErrorIs(t, err, ErrInvalidPageToken)
	})

	t.Run("a search token is not a browse token", func(t *testing.T) {
		search := search(t, idx, Query{PageSize: 2})
		require.NotEmpty(t, search.NextPageToken)
		_, err := idx.ListIntegrations(IntegrationQuery{PageSize: 2, PageToken: search.NextPageToken})
		assert.ErrorIs(t, err, ErrInvalidPageToken)
	})
}

// The newest indexed version is what a browse shows: its name, icon and
// category, with every version's entries counted under one row.
func TestListIntegrationsShowsTheNewestVersion(t *testing.T) {
	parse := func(doc string) *reliantv1.IntegrationManifest {
		m, err := manifest.Parse([]byte(doc), manifest.TrustCurated)
		require.NoError(t, err)
		return m
	}
	v1 := parse(`
id: acme
version: 1
display_name: Acme (old)
icon: acme-old
category: crm
connection: { base_url: https://api.acme.example }
actions:
  - { id: contact.get, display_name: Get contact, placement: server, request: { method: GET, path: /c } }
`)
	v2 := parse(`
id: acme
version: 2
display_name: Acme
icon: acme
category: crm
connection: { base_url: https://api.acme.example }
actions:
  - { id: contact.get, display_name: Get contact, placement: server, request: { method: GET, path: /c } }
  - { id: deal.list, display_name: List deals, placement: server, request: { method: GET, path: /d } }
`)
	idx, err := Build([]*reliantv1.IntegrationManifest{v2, v1})
	require.NoError(t, err)

	r := listIntegrations(t, idx, IntegrationQuery{})
	require.Len(t, r.Integrations, 1)
	assert.Equal(t, "Acme", r.Integrations[0].Manifest.GetDisplayName())
	assert.Equal(t, 3, r.Integrations[0].EntryCount)
}

// The embedded catalog is what the builder browses: every integration in it
// is listed, and nothing the index does not hold.
func TestEmbeddedCatalogListsEveryIntegration(t *testing.T) {
	idx := MustBuiltin()
	r := listIntegrations(t, idx, IntegrationQuery{Kinds: []Kind{KindAction}, PageSize: MaxPageSize})
	ids := integrationIDs(r)
	for _, want := range []string{"github", "gmail", "http", "slack", "twilio"} {
		assert.Contains(t, ids, want)
	}

	// A connection-only manifest (google) holds the grant its consumers
	// (google_drive, google_docs, google_slides, google_tasks, google_chat)
	// connect through with connection.use; it has no actions, so it is the
	// one kind of integration a browse leaves out.
	// Its consumers are listed: their MCP tools are actions.
	cat, err := catalog.Builtin()
	require.NoError(t, err)
	connectionOnly := connectionOnlyIDs(cat.Manifests())
	assert.True(t, connectionOnly["google"], "google holds the grant its products use")
	for _, product := range []string{"google_drive", "google_docs", "google_slides", "google_tasks", "google_chat"} {
		assert.Contains(t, ids, product)
	}
	// A trigger-only manifest (triggers, no actions) is left out of an action
	// browse too, and listed in a trigger browse. reliant_cloud was one until
	// it gained its read actions: it is now in both.
	triggerOnly := triggerOnlyIDs(cat.Manifests())
	assert.False(t, triggerOnly["reliant_cloud"], "reliant_cloud has read actions beside vulnerability.found")
	assert.Contains(t, ids, "reliant_cloud")
	var want []string
	gated := map[string]bool{}
	for _, m := range cat.Manifests() {
		gated[m.GetId()] = m.GetFeature() != ""
	}
	for id := range idx.integrations {
		// A feature-gated integration (cogny) is listed only to a caller
		// entitled to its feature; this query names none.
		if !connectionOnly[id] && !triggerOnly[id] && !gated[id] {
			want = append(want, id)
		}
	}
	assert.ElementsMatch(t, want, ids, "every embedded integration but a connection-only or trigger-only one has an action")
	triggers := integrationIDs(listIntegrations(t, idx, IntegrationQuery{Kinds: []Kind{KindTrigger}, PageSize: MaxPageSize}))
	for id := range triggerOnly {
		assert.Contains(t, triggers, id)
	}
	assert.Contains(t, triggers, "reliant_cloud")
}

// triggerOnlyIDs names the manifests with triggers and no actions in any
// version.
func triggerOnlyIDs(ms []*reliantv1.IntegrationManifest) map[string]bool {
	actions, triggers := map[string]int{}, map[string]int{}
	for _, m := range ms {
		actions[m.GetId()] += len(m.GetActions())
		triggers[m.GetId()] += len(m.GetTriggers())
	}
	out := map[string]bool{}
	for id, n := range actions {
		if n == 0 && triggers[id] > 0 {
			out[id] = true
		}
	}
	return out
}

// connectionOnlyIDs names the manifests with no actions in any version that
// another manifest's connection.use points at.
func connectionOnlyIDs(ms []*reliantv1.IntegrationManifest) map[string]bool {
	actions := map[string]int{}
	used := map[string]bool{}
	for _, m := range ms {
		actions[m.GetId()] += len(m.GetActions())
		if u := m.GetConnection().GetUse().GetIntegration(); u != "" {
			used[u] = true
		}
	}
	out := map[string]bool{}
	for id, n := range actions {
		if n == 0 && used[id] {
			out[id] = true
		}
	}
	return out
}

// A connection-only manifest adds no entries, so it is never a search hit
// or a browse row, but the index still holds its connection: a connection
// made to it is one the index recognises, so it counts as usable.
func TestConnectionOnlyManifestHoldsTheConnectionButListsNothing(t *testing.T) {
	parse := func(doc string) *reliantv1.IntegrationManifest {
		m, err := manifest.Parse([]byte(doc), manifest.TrustCurated)
		require.NoError(t, err)
		return m
	}
	account := parse(`
id: account
version: 1
display_name: Account
category: productivity
connection:
  base_url: https://id.account.example
  auth:
    - oauth2:
        authorize_url: https://id.account.example/authorize
        token_url: https://id.account.example/token
        scopes: [email]
  probe: { path: /me, external_id: response.sub }
`)
	docs := parse(`
id: docs
version: 1
display_name: Docs
category: productivity
connection:
  base_url: https://docs.account.example
  use: { integration: account, scopes: [docs] }
actions:
  - { id: doc.get, display_name: Get doc, placement: server, request: { method: GET, path: /d } }
`)
	ms := append(fixtureCatalog(t), account, docs)
	require.NoError(t, manifest.CheckConnectionUses(ms))
	idx, err := Build(ms)
	require.NoError(t, err)

	assert.Equal(t, fixtureIndex(t).Len()+1, idx.Len(), "only docs/doc.get@1 is added")
	assert.NotContains(t, integrationIDs(listIntegrations(t, idx, IntegrationQuery{})), "account")
	assert.Contains(t, integrationIDs(listIntegrations(t, idx, IntegrationQuery{})), "docs")
	assert.Empty(t, search(t, idx, Query{Text: "account"}).Hits)

	require.Contains(t, idx.integrations, "account")
	assert.True(t, idx.integrations["account"].authKinds[manifest.AuthOAuth2])
	conns := &fakeConnections{byUser: map[string][]*core.Connection{
		"u": {conn("account", core.ConnectionAuthOAuth2, core.ConnectionStatusActive)},
	}}
	usable, err := NewService(idx, conns, nil).Usable(context.Background(), "u")
	require.NoError(t, err)
	assert.True(t, usable["account"], "an active connection to the grant holder is recognised")
}
