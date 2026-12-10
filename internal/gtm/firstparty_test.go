// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

// A SOURCED fact's evidence is first-party: on the org's own domains or
// under its own repos, and a repo link is a commit-pinned permalink with a
// line range, whatever kind it is filed under.
func TestCheckSourced_FirstPartyEvidence(t *testing.T) {
	src := FirstPartySources{Domains: []string{"acme.dev"}, Repos: []string{"github.com/acme/", "gitlab.com/acme/", "bitbucket.org/acme/app/"}}
	row := func(url string, kind ClaimSourceKind) *store.GtmClaim {
		return &store.GtmClaim{Status: string(ClaimSourced), SourceURL: url, SourceKind: string(kind), Excerpt: "words"}
	}
	accepted := map[string]*store.GtmClaim{
		"a pinned permalink in a listed repo":    row("https://github.com/acme/app/blob/"+sha+"/sso.go#L10-L20", ClaimSourceCode),
		"a pinned single line":                   row("https://github.com/acme/app/blob/"+sha+"/sso.go#L7", ClaimSourceCode),
		"a case-variant host":                    row("https://GitHub.com/Acme/App/blob/"+sha+"/sso.go#L7", ClaimSourceCode),
		"a gitlab permalink":                     row("https://gitlab.com/acme/app/-/blob/"+sha+"/sso.go#L7-12", ClaimSourceCode),
		"a bitbucket permalink":                  row("https://bitbucket.org/acme/app/src/"+sha+"/sso.go#lines-7:12", ClaimSourceCode),
		"a docs page on a listed domain":         row("https://acme.dev/docs/sso", ClaimSourceDocs),
		"a docs page on a subdomain":             row("https://docs.acme.dev/sso", ClaimSourceDocs),
		"the pricing page":                       row("https://acme.dev/pricing", ClaimSourcePricingCatalog),
		"a docs page with a trailing slash":      row("https://acme.dev/docs/sso/", ClaimSourceDocs),
		"a docs root":                            row("https://docs.acme.dev", ClaimSourceDocs),
		"a product page with an upper-case host": row("https://WWW.Acme.Dev/features", ClaimSourceProductPage),
	}
	for name, r := range accepted {
		t.Run("accepted/"+name, func(t *testing.T) {
			assert.NoError(t, checkSourced(r, src))
		})
	}
	refused := map[string]*store.GtmClaim{
		"a third-party host":                        row("https://docs.other.example/sso", ClaimSourceDocs),
		"a lookalike suffix":                        row("https://acme.dev.evil.example/sso", ClaimSourceDocs),
		"a lookalike prefix":                        row("https://evilacme.dev/sso", ClaimSourceDocs),
		"userinfo before the host":                  row("https://github.com@evil.example/acme/app", ClaimSourceDocs),
		"userinfo on a listed domain":               row("https://user:pass@acme.dev/docs", ClaimSourceDocs),
		"an IPv4 literal":                           row("https://127.0.0.1/docs", ClaimSourceDocs),
		"an IPv6 literal":                           row("https://[::1]/docs", ClaimSourceDocs),
		"a port":                                    row("https://acme.dev:8443/docs", ClaimSourceDocs),
		"plain http":                                row("http://acme.dev/docs", ClaimSourceDocs),
		"a branch link":                             row("https://github.com/acme/app/blob/main/sso.go#L1-L2", ClaimSourceCode),
		"a case-variant branch link":                row("https://GitHub.com/acme/app/blob/Main/sso.go#L1-L2", ClaimSourceCode),
		"a branch link filed as docs":               row("https://github.com/acme/app/blob/main/sso.go#L1-L2", ClaimSourceDocs),
		"an upper-case blob segment":                row("https://github.com/acme/app/BLOB/"+sha+"/sso.go#L1", ClaimSourceCode),
		"an upper-case sha":                         row("https://github.com/acme/app/blob/0123456789ABCDEF0123456789ABCDEF01234567/sso.go#L1", ClaimSourceCode),
		"a short sha":                               row("https://github.com/acme/app/blob/0123456/sso.go#L1-L2", ClaimSourceCode),
		"a permalink with no lines":                 row("https://github.com/acme/app/blob/"+sha+"/sso.go", ClaimSourceCode),
		"a permalink with a query":                  row("https://github.com/acme/app/blob/"+sha+"/sso.go?plain=1#L1", ClaimSourceCode),
		"a blame link":                              row("https://github.com/acme/app/blame/"+sha+"/sso.go#L1", ClaimSourceCode),
		"a tree link":                               row("https://github.com/acme/app/tree/"+sha+"/sso", ClaimSourceCode),
		"a wiki page":                               row("https://github.com/acme/app/wiki/SSO", ClaimSourceDocs),
		"a gist":                                    row("https://gist.github.com/acme/abcdef", ClaimSourceCode),
		"a raw file":                                row("https://raw.githubusercontent.com/acme/app/"+sha+"/sso.go", ClaimSourceCode),
		"a gitlab branch link":                      row("https://gitlab.com/acme/app/-/blob/main/sso.go#L1", ClaimSourceCode),
		"a self-hosted gitlab branch link":          row("https://gitlab.acme.dev/acme/app/-/blob/main/sso.go#L1", ClaimSourceDocs),
		"a bitbucket branch link":                   row("https://bitbucket.org/acme/app/src/main/sso.go#lines-1", ClaimSourceCode),
		"a pinned permalink in an unlisted repo":    row("https://github.com/other/app/blob/"+sha+"/sso.go#L1-L2", ClaimSourceCode),
		"a repo whose owner extends a listed one":   row("https://github.com/acme-evil/app/blob/"+sha+"/sso.go#L1-L2", ClaimSourceCode),
		"a bitbucket repo beside the listed one":    row("https://bitbucket.org/acme/other/src/"+sha+"/sso.go#lines-1", ClaimSourceCode),
		"a pinned permalink filed as docs":          row("https://github.com/acme/app/blob/"+sha+"/sso.go#L1-L2", ClaimSourceDocs),
		"code on a docs domain":                     row("https://acme.dev/sso.go", ClaimSourceCode),
		"dot segments out of a listed repo":         row("https://github.com/acme/r/blob/"+sha+"/../../../evil/r/blob/"+sha+"/x.go#L1-L2", ClaimSourceCode),
		"encoded dot segments out of a listed repo": row("https://github.com/acme/r/blob/"+sha+"/%2e%2e/%2E%2E/%2e%2e/evil/r/blob/"+sha+"/x.go#L1-L2", ClaimSourceCode),
		"a single dot segment":                      row("https://github.com/acme/r/blob/"+sha+"/./x.go#L1-L2", ClaimSourceCode),
		"an encoded slash":                          row("https://github.com/acme/r%2Fblob/"+sha+"/x.go#L1-L2", ClaimSourceCode),
		"a doubled slash":                           row("https://github.com/acme//r/blob/"+sha+"/x.go#L1-L2", ClaimSourceCode),
		"dot segments in a docs page":               row("https://acme.dev/docs/../../evil", ClaimSourceDocs),
		"encoded dot segments in a product page":    row("https://acme.dev/%2e%2e/evil", ClaimSourceProductPage),
		"a dot segment in the pricing page":         row("https://acme.dev/./pricing", ClaimSourcePricingCatalog),
		"a backslash in a docs page":                row(`https://acme.dev/docs\..\evil`, ClaimSourceDocs),
	}
	for name, r := range refused {
		t.Run("refused/"+name, func(t *testing.T) {
			var ve *ValidationError
			require.ErrorAs(t, checkSourced(r, src), &ve)
			assert.Contains(t, []string{"source_url", "source_kind"}, ve.Field)
		})
	}
	t.Run("with no first-party sources set, nothing is SOURCED", func(t *testing.T) {
		err := checkSourced(accepted["the pricing page"], FirstPartySources{})
		require.ErrorIs(t, err, ErrNoFirstPartySources)
		assert.Equal(t, "set your first-party domains and repos in Positioning & facts first", err.Error())
	})
}

func TestFirstPartySources(t *testing.T) {
	f := newFixture(t)
	delete(f.store.firstParty, orgA)
	got, err := f.svc.GetFirstPartySources(ctx(), agent)
	require.NoError(t, err)
	assert.Equal(t, int32(0), got.Revision)
	assert.True(t, got.Empty())

	t.Run("none set: an agent's SOURCED fact is refused, its UNVERIFIED one is not", func(t *testing.T) {
		_, err := f.svc.UpsertClaim(ctx(), agent, sourced("Supports SSO", "https://acme.dev/sso", ClaimSourceDocs, "SSO"))
		require.ErrorIs(t, err, ErrNoFirstPartySources)
		_, err = f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{Text: ptr("Supports SSO"), Category: ptr(ClaimCapability), SourceURL: ptr("https://acme.dev/sso")})
		require.NoError(t, err)
	})
	t.Run("entries are normalized and checked", func(t *testing.T) {
		for _, bad := range []UpdateFirstPartySourcesInput{
			{Domains: []string{"10.0.0.1"}},
			{Domains: []string{"github.com"}},
			{Domains: []string{"gitlab.acme.dev"}},
			{Domains: []string{"*.acme.dev"}},
			{Domains: []string{"acme.dev/docs"}},
			{Domains: []string{"co.uk"}},
			{Domains: []string{"github.io"}},
			{Domains: []string{"com"}},
			{ProductNames: []string{strings.Repeat("A", 101)}},
			{ProductNames: []string{"123"}},
			{Repos: []string{"evil.example/acme"}},
			{Repos: []string{"github.com"}},
			{Repos: []string{"github.com/acme/app/extra"}},
		} {
			_, err := f.svc.UpdateFirstPartySources(ctx(), person, bad)
			var ve *ValidationError
			require.ErrorAs(t, err, &ve, "%+v", bad)
		}
		many := make([]string, MaxFirstPartySources+1)
		for i := range many {
			many[i] = fmt.Sprintf("d%d.example.com", i)
		}
		_, err := f.svc.UpdateFirstPartySources(ctx(), person, UpdateFirstPartySourcesInput{Domains: many})
		require.ErrorIs(t, err, ErrInvalidArgument)

		set, err := f.svc.UpdateFirstPartySources(ctx(), person, UpdateFirstPartySourcesInput{
			Domains:      []string{"https://Docs.Acme.dev/", "acme.dev", "acme.dev", " ", "acme.github.io"},
			Repos:        []string{"https://github.com/Acme", "gitlab.com/acme/group/app/"},
			ProductNames: []string{" Acme  Cloud ", "Acme", "acme cloud", ""},
		})
		require.NoError(t, err)
		assert.Equal(t, int32(1), set.Revision)
		assert.Equal(t, []string{"docs.acme.dev", "acme.dev", "acme.github.io"}, set.Domains, "a subdomain of a public suffix is a domain")
		assert.Equal(t, []string{"Acme Cloud", "Acme"}, set.ProductNames, "spacing collapsed, duplicates dropped ignoring case")
		assert.Equal(t, []string{"github.com/acme/", "gitlab.com/acme/group/app/"}, set.Repos)
		assert.Equal(t, person.UserID, set.UpdatedBy)

		_, err = f.svc.UpdateFirstPartySources(ctx(), person, UpdateFirstPartySourcesInput{Domains: []string{"acme.dev"}})
		var rc *RevisionConflictError
		require.ErrorAs(t, err, &rc, "a stale revision is a conflict")
		assert.Equal(t, int32(1), rc.Current)
	})
	t.Run("set: an agent's evidence on them is SOURCED", func(t *testing.T) {
		res, err := f.svc.UpsertClaim(ctx(), agent, sourced("Runs on ARM", "https://github.com/acme/app/blob/"+sha+"/arch.go#L3", ClaimSourceCode, "arm64"))
		require.NoError(t, err)
		assert.Equal(t, ClaimSourced, res.Claim.Status)
	})
}

// An agent edits only the facts an agent added; a person's notes and
// evidence stay theirs.
func TestFacts_AgentEditsOnlyAgentFacts(t *testing.T) {
	f := newFixture(t)
	theirs, err := f.svc.UpsertClaim(ctx(), person, UpsertClaimInput{Text: ptr("Up to 10 seats"), Category: ptr(ClaimLimit), Notes: ptr("from the sales deck")})
	require.NoError(t, err)
	for name, in := range map[string]UpsertClaimInput{
		"notes":    {Notes: ptr("Agent: maybe 12")},
		"evidence": {SourceURL: ptr("https://acme.dev/plans")},
		"status":   {Status: ptr(ClaimSourced), SourceURL: ptr("https://acme.dev/plans"), SourceKind: ptr(ClaimSourceDocs), Excerpt: ptr("10 seats")},
	} {
		in.ID, in.ExpectedRevision = theirs.Claim.ID, theirs.Claim.Revision
		_, err := f.svc.UpsertClaim(ctx(), agent, in)
		var po *PersonOnlyError
		require.ErrorAs(t, err, &po, name)
		assert.Contains(t, po.Action, "a fact a person added")
	}
	got, err := f.svc.ListClaims(ctx(), person, ListClaimsInput{})
	require.NoError(t, err)
	assert.Equal(t, "from the sales deck", got.Claims[0].Notes, "nothing was written")

	mine, err := f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{Text: ptr("Up to 20 seats"), Category: ptr(ClaimLimit), SourceURL: ptr("https://acme.dev/plans")})
	require.NoError(t, err)
	_, err = f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{ID: mine.Claim.ID, ExpectedRevision: mine.Claim.Revision, Notes: ptr("Plans page, Team tier")})
	require.NoError(t, err, "its own fact an agent may edit")
}

// confirmed_by_person is the agent tool's, in a chat: a token caller (an
// agent with no chat) may not send it, and a revision records it only where
// a person's field needed the yes.
func TestPositioning_ConfirmedByPerson(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.UpdatePositioning(ctx(), person, UpdatePositioningInput{PositioningMD: "v1"})
	require.NoError(t, err)

	token := agent
	token.ChatID = ""
	_, err = f.svc.UpdatePositioning(ctx(), token, UpdatePositioningInput{ExpectedRevision: 1, PositioningMD: "token's", ConfirmedByPerson: true})
	var ve *ValidationError
	require.ErrorAs(t, err, &ve)
	assert.Equal(t, "confirmed_by_person", ve.Field)
	_, err = f.svc.UpdatePositioning(ctx(), token, UpdatePositioningInput{ExpectedRevision: 1, PositioningMD: "token's"})
	require.ErrorIs(t, err, ErrPersonWritten, "and without it a person's field is refused")

	_, err = f.svc.UpdatePositioning(ctx(), agent, UpdatePositioningInput{ExpectedRevision: 1, PositioningMD: "v1", Audiences: []string{"devs"}, ConfirmedByPerson: true})
	require.NoError(t, err, "filling an empty field needs no yes")
	_, err = f.svc.UpdatePositioning(ctx(), agent, UpdatePositioningInput{ExpectedRevision: 2, PositioningMD: "agent's, with the yes", Audiences: []string{"devs"}, ConfirmedByPerson: true})
	require.NoError(t, err)

	revs, err := f.svc.ListPositioningRevisions(ctx(), person, ListPositioningRevisionsInput{})
	require.NoError(t, err)
	require.Len(t, revs.Revisions, 3)
	assert.True(t, revs.Revisions[0].ConfirmedByPerson, "the yes changed a person's field")
	assert.Equal(t, WrittenByAgent, revs.Revisions[0].ActorKind)
	assert.False(t, revs.Revisions[1].ConfirmedByPerson, "a yes nothing needed is not recorded")
	assert.False(t, revs.Revisions[2].ConfirmedByPerson)
}

// The history keeps the latest MaxPositioningRevisions, and any revision a
// kept one restored.
func TestPositioning_HistoryIsBounded(t *testing.T) {
	f := newFixture(t)
	write := func(rev int32) {
		t.Helper()
		_, err := f.svc.UpdatePositioning(ctx(), person, UpdatePositioningInput{ExpectedRevision: rev, PositioningMD: fmt.Sprint("v", rev+1)})
		require.NoError(t, err)
	}
	for rev := int32(0); rev < 150; rev++ {
		write(rev)
	}
	_, err := f.svc.RestorePositioningRevision(ctx(), person, RestorePositioningRevisionInput{Revision: 1, ExpectedRevision: 150})
	require.NoError(t, err)
	for rev := int32(151); rev < 251; rev++ {
		write(rev)
	}
	kept := f.store.revisions[orgA]
	assert.Len(t, kept, MaxPositioningRevisions+1, "the latest 200, and the revision 151 restored")
	assert.Contains(t, kept, int32(1), "a restore target a kept revision points at stays")
	assert.NotContains(t, kept, int32(51))
	assert.Contains(t, kept, int32(52))
	assert.Contains(t, kept, int32(251))
}

// CheckClaims reads the org's product names: its own name backs a SOURCED
// price; with none set, the name fails closed.
func TestCheckClaims_ProductNames(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.UpsertClaim(ctx(), agent, sourced("Acme costs $20/mo.", "https://acme.dev/pricing", ClaimSourcePricingCatalog, "$20/mo"))
	require.NoError(t, err)
	res, err := f.svc.CheckClaims(ctx(), agent, CheckClaimsInput{Text: "Acme costs $20/mo."})
	require.NoError(t, err)
	require.Len(t, res.Findings, 1)
	assert.Equal(t, "third_party", res.Findings[0].ClaimClass, "no product names: the name is someone else's")
	assert.True(t, res.Blocking)

	f.store.firstParty[orgA].ProductNames = []string{"Acme"}
	res, err = f.svc.CheckClaims(ctx(), agent, CheckClaimsInput{Text: "Acme costs $20/mo. Render costs $25/mo."})
	require.NoError(t, err)
	require.Len(t, res.Findings, 2)
	assert.Equal(t, FindingMatchedSourced, res.Findings[0].Kind)
	assert.Equal(t, "first_party", res.Findings[0].ClaimClass)
	assert.Equal(t, "third_party", res.Findings[1].ClaimClass)
	assert.True(t, res.Blocking, "the other company's price still blocks")
}

// An agent sets the first-party sources, and the record says so; a list a
// person set it changes only with the person's yes, and a person changes or
// clears anything.
func TestFirstPartySources_PreserveListOwnership(t *testing.T) {
	for _, save := range []string{"no-op", "fill repos", "fill product names"} {
		t.Run(save, func(t *testing.T) {
			f := newFixture(t)
			delete(f.store.firstParty, orgA)
			set, err := f.svc.UpdateFirstPartySources(ctx(), person, UpdateFirstPartySourcesInput{Domains: []string{"acme.dev"}})
			require.NoError(t, err)
			in := UpdateFirstPartySourcesInput{ExpectedRevision: set.Revision, Domains: set.Domains}
			switch save {
			case "fill repos":
				in.Repos = []string{"github.com/acme"}
			case "fill product names":
				in.ProductNames = []string{"Acme"}
			}
			set, err = f.svc.UpdateFirstPartySources(ctx(), agent, in)
			require.NoError(t, err)
			assert.Equal(t, string(WrittenByPerson), f.store.firstParty[orgA].DomainsWrittenBy)
			in.ExpectedRevision = set.Revision
			in.Domains = []string{"other.dev"}
			for _, caller := range []Actor{agent, {Kind: agent.Kind, UserID: agent.UserID, OrgID: agent.OrgID}} {
				_, err = f.svc.UpdateFirstPartySources(ctx(), caller, in)
				var pw *PersonWrittenError
				require.ErrorAs(t, err, &pw)
				assert.Equal(t, []PositioningField{FieldDomains}, pw.Fields)
			}
			assert.Equal(t, []string{"acme.dev"}, f.store.firstParty[orgA].Domains)
			// The newly filled lists are independently agent-owned.
			in.Domains = set.Domains
			switch save {
			case "fill repos":
				in.Repos = []string{"github.com/acme/other"}
			case "fill product names":
				in.ProductNames = []string{"Acme Cloud"}
			}
			_, err = f.svc.UpdateFirstPartySources(ctx(), agent, in)
			require.NoError(t, err)
		})
	}
}

func TestFirstPartySources_Agent(t *testing.T) {
	f := newFixture(t)
	delete(f.store.firstParty, orgA)

	set, err := f.svc.UpdateFirstPartySources(ctx(), agent, UpdateFirstPartySourcesInput{
		Domains: []string{"https://Acme.dev/"}, Repos: []string{"github.com/acme"},
	})
	require.NoError(t, err, "with none set, an agent sets them")
	assert.Equal(t, []string{"acme.dev"}, set.Domains, "an agent's entries are normalized like a person's")
	assert.Equal(t, []string{"github.com/acme/"}, set.Repos)
	assert.Equal(t, WrittenByAgent, set.UpdatedByKind)
	assert.Equal(t, agent.ChatID, set.UpdatedChatID)
	assert.Equal(t, agent.UserID, set.UpdatedBy, "the person the agent acted for")
	assert.False(t, set.ConfirmedByPerson)

	_, err = f.svc.UpdateFirstPartySources(ctx(), agent, UpdateFirstPartySourcesInput{Domains: []string{"10.0.0.1"}})
	var ve *ValidationError
	require.ErrorAs(t, err, &ve, "an agent's entries are checked like a person's")

	t.Run("an agent's evidence on what an agent set is SOURCED", func(t *testing.T) {
		res, err := f.svc.UpsertClaim(ctx(), agent, sourced("Supports SSO", "https://acme.dev/sso", ClaimSourceDocs, "SSO"))
		require.NoError(t, err)
		assert.Equal(t, ClaimSourced, res.Claim.Status)
	})

	set, err = f.svc.UpdateFirstPartySources(ctx(), agent, UpdateFirstPartySourcesInput{ExpectedRevision: 1, Domains: []string{"acme.dev", "acme.io"}, Repos: set.Repos})
	require.NoError(t, err, "an agent changes what an agent set")
	assert.Equal(t, int32(2), set.Revision)

	set, err = f.svc.UpdateFirstPartySources(ctx(), person, UpdateFirstPartySourcesInput{ExpectedRevision: 2, Domains: []string{"acme.dev"}, Repos: set.Repos})
	require.NoError(t, err, "a person changes an agent's")
	assert.Equal(t, WrittenByPerson, set.UpdatedByKind)
	assert.Empty(t, set.UpdatedChatID)

	t.Run("a list a person set needs their yes", func(t *testing.T) {
		_, err := f.svc.UpdateFirstPartySources(ctx(), agent, UpdateFirstPartySourcesInput{ExpectedRevision: 3, Domains: []string{"evil.example"}, Repos: set.Repos, ProductNames: []string{"Acme"}})
		var pw *PersonWrittenError
		require.ErrorAs(t, err, &pw)
		assert.Equal(t, []PositioningField{FieldDomains}, pw.Fields, "repos is unchanged, and product names were empty")
	})
	t.Run("a stale revision is a conflict, before anything else", func(t *testing.T) {
		_, err := f.svc.UpdateFirstPartySources(ctx(), agent, UpdateFirstPartySourcesInput{ExpectedRevision: 1, Domains: []string{"acme.dev"}})
		var rc *RevisionConflictError
		require.ErrorAs(t, err, &rc)
		assert.Equal(t, int32(3), rc.Current)
	})
	t.Run("an agent fills an empty list a person left", func(t *testing.T) {
		got, err := f.svc.UpdateFirstPartySources(ctx(), agent, UpdateFirstPartySourcesInput{ExpectedRevision: 3, Domains: set.Domains, Repos: set.Repos, ProductNames: []string{"Acme"}})
		require.NoError(t, err)
		assert.Equal(t, []string{"Acme"}, got.ProductNames)
		assert.False(t, got.ConfirmedByPerson, "a yes nothing needed is not recorded")
		set = got
	})
	t.Run("an access token cannot say the person said yes", func(t *testing.T) {
		_, err := f.svc.UpdateFirstPartySources(ctx(), person, UpdateFirstPartySourcesInput{ExpectedRevision: 4, Domains: set.Domains, Repos: set.Repos, ProductNames: set.ProductNames})
		require.NoError(t, err)
		token := agent
		token.ChatID = ""
		_, err = f.svc.UpdateFirstPartySources(ctx(), token, UpdateFirstPartySourcesInput{ExpectedRevision: 5, Domains: []string{"acme.io"}, ConfirmedByPerson: true})
		var ve *ValidationError
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, "confirmed_by_person", ve.Field)
	})
	t.Run("with the yes, an agent changes a person's list, and it is recorded", func(t *testing.T) {
		got, err := f.svc.UpdateFirstPartySources(ctx(), agent, UpdateFirstPartySourcesInput{ExpectedRevision: 5, Domains: []string{"acme.io"}, Repos: set.Repos, ProductNames: set.ProductNames, ConfirmedByPerson: true})
		require.NoError(t, err)
		assert.True(t, got.ConfirmedByPerson)
		assert.Equal(t, WrittenByAgent, got.UpdatedByKind)
	})
	t.Run("a person clears them", func(t *testing.T) {
		got, err := f.svc.UpdateFirstPartySources(ctx(), person, UpdateFirstPartySourcesInput{ExpectedRevision: 6})
		require.NoError(t, err)
		assert.True(t, got.Empty())
		assert.False(t, got.ConfirmedByPerson)
	})
}
