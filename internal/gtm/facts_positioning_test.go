// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
)

const (
	pinnedPermalink = "https://github.com/acme/app/blob/0123456789abcdef0123456789abcdef01234567/internal/billing/plans.go#L10-L20"
	branchLink      = "https://github.com/acme/app/blob/main/internal/billing/plans.go#L10-L20"
)

// sourced is a SOURCED claim input with the evidence for it.
func sourced(text, url string, kind ClaimSourceKind, excerpt string) UpsertClaimInput {
	return UpsertClaimInput{
		Text: ptr(text), Category: ptr(ClaimCapability), Status: ptr(ClaimSourced),
		SourceURL: ptr(url), SourceKind: ptr(kind), Excerpt: ptr(excerpt),
	}
}

func TestFacts_Tiers(t *testing.T) {
	t.Run("an agent's UNVERIFIED fact needs a source, a URL or a citation", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{Text: ptr("Up to 10 seats"), Category: ptr(ClaimLimit)})
		var ve *ValidationError
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, "source_url", ve.Field)

		res, err := f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{Text: ptr("Up to 10 seats"), Category: ptr(ClaimLimit), SourceURL: ptr("https://example.com/plans")})
		require.NoError(t, err)
		assert.Equal(t, ClaimUnverified, res.Claim.Status)
		assert.Equal(t, WrittenByAgent, res.Claim.CreatedByKind, "an agent's fact is badged")

		cited, err := f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{Text: ptr("Runs on Linux"), Category: ptr(ClaimCapability), Notes: ptr("README, Requirements")})
		require.NoError(t, err, "a citation stands in for a URL")
		assert.Equal(t, "README, Requirements", cited.Claim.Notes)

		_, err = f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{ID: res.Claim.ID, ExpectedRevision: res.Claim.Revision, SourceURL: ptr("")})
		require.ErrorAs(t, err, &ve, "an edit cannot drop the agent's source")
		assert.Equal(t, "source_url", ve.Field)
	})
	t.Run("a person's fact may wait for its source, and is a person's", func(t *testing.T) {
		f := newFixture(t)
		res, err := f.svc.UpsertClaim(ctx(), person, UpsertClaimInput{Text: ptr("Up to 10 seats"), Category: ptr(ClaimLimit)})
		require.NoError(t, err)
		assert.Equal(t, WrittenByPerson, res.Claim.CreatedByKind)
	})
	t.Run("an agent sets SOURCED with first-party evidence and an excerpt", func(t *testing.T) {
		for name, in := range map[string]UpsertClaimInput{
			"a pinned permalink":   sourced("Supports SSO", pinnedPermalink, ClaimSourceCode, "func EnableSSO("),
			"a pinned single line": sourced("Supports SSO", "https://github.com/acme/app/blob/0123456789abcdef0123456789abcdef01234567/sso.go#L7", ClaimSourceCode, "SSO"),
			"a gitlab permalink":   sourced("Supports SSO", "https://gitlab.com/acme/app/-/blob/0123456789abcdef0123456789abcdef01234567/sso.go#L7-12", ClaimSourceCode, "SSO"),
			"a docs page":          sourced("Supports SSO", "https://docs.acme.dev/sso", ClaimSourceDocs, "Acme supports SAML SSO."),
			"the pricing page":     sourced("Supports SSO", "https://acme.dev/pricing", ClaimSourcePricingCatalog, "SSO on Team"),
			"a product page":       sourced("Supports SSO", "https://acme.dev/features/sso", ClaimSourceProductPage, "Single sign-on"),
		} {
			t.Run(name, func(t *testing.T) {
				f := newFixture(t)
				res, err := f.svc.UpsertClaim(ctx(), agent, in)
				require.NoError(t, err)
				assert.Equal(t, ClaimSourced, res.Claim.Status)
				assert.Equal(t, *in.Excerpt, res.Claim.Excerpt)
				assert.Empty(t, res.Claim.VerifiedBy, "sourced is not verified")
			})
		}
	})
	t.Run("SOURCED evidence is checked", func(t *testing.T) {
		for name, tc := range map[string]struct {
			in    UpsertClaimInput
			field string
		}{
			"a branch link":                 {sourced("Supports SSO", branchLink, ClaimSourceCode, "x"), "source_url"},
			"a branch link called docs":     {sourced("Supports SSO", branchLink, ClaimSourceDocs, "x"), "source_url"},
			"a short sha":                   {sourced("Supports SSO", "https://github.com/acme/app/blob/0123456/sso.go#L1-L2", ClaimSourceCode, "x"), "source_url"},
			"a permalink with no lines":     {sourced("Supports SSO", "https://github.com/acme/app/blob/0123456789abcdef0123456789abcdef01234567/sso.go", ClaimSourceCode, "x"), "source_url"},
			"a tree link":                   {sourced("Supports SSO", "https://github.com/acme/app/tree/0123456789abcdef0123456789abcdef01234567/sso", ClaimSourceCode, "x"), "source_url"},
			"code that is not a repo link":  {sourced("Supports SSO", "https://acme.dev/sso.go", ClaimSourceCode, "x"), "source_url"},
			"plain http docs":               {sourced("Supports SSO", "http://docs.acme.dev/sso", ClaimSourceDocs, "x"), "source_url"},
			"a missing excerpt":             {sourced("Supports SSO", "https://docs.acme.dev/sso", ClaimSourceDocs, "  "), "excerpt"},
			"no source kind":                {sourced("Supports SSO", "https://docs.acme.dev/sso", ClaimSourceNone, "x"), "source_kind"},
			"a third party is not evidence": {sourced("Supports SSO", "https://news.example.com/acme", ClaimSourcePrimaryThirdParty, "x"), "source_kind"},
		} {
			t.Run(name, func(t *testing.T) {
				f := newFixture(t)
				_, err := f.svc.UpsertClaim(ctx(), agent, tc.in)
				var ve *ValidationError
				require.ErrorAs(t, err, &ve)
				assert.Equal(t, tc.field, ve.Field)
				_, err = f.svc.UpsertClaim(ctx(), person, tc.in)
				require.ErrorAs(t, err, &ve, "the rule is the same for a person")
			})
		}
	})
	t.Run("an agent never sets RETIRED, nor VERIFIED unchecked, nor edits a person's verification; a person may", func(t *testing.T) {
		f := newFixture(t)
		in := sourced("Supports SSO", "https://docs.acme.dev/sso", ClaimSourceDocs, "SAML SSO")
		in.Status = ptr(ClaimRetired)
		_, err := f.svc.UpsertClaim(ctx(), agent, in)
		require.ErrorIs(t, err, ErrPersonOnly)
		in.Status = ptr(ClaimVerified)
		_, err = f.svc.UpsertClaim(ctx(), agent, in)
		require.ErrorIs(t, err, ErrInvalidArgument, "an excerpt too short to check")
		res, err := f.svc.UpsertClaim(ctx(), agent, sourced("Supports SSO", "https://docs.acme.dev/sso", ClaimSourceDocs, "SAML SSO"))
		require.NoError(t, err)
		_, err = f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{ID: res.Claim.ID, ExpectedRevision: res.Claim.Revision, Status: ptr(ClaimVerified)})
		require.ErrorIs(t, err, ErrInvalidArgument)
		assert.Empty(t, f.evidence.CheckQuoteCalls(), "nothing was fetched for an excerpt that cannot pass")

		verified, err := f.svc.UpsertClaim(ctx(), person, UpsertClaimInput{ID: res.Claim.ID, ExpectedRevision: res.Claim.Revision, Status: ptr(ClaimVerified)})
		require.NoError(t, err, "a person verifies a sourced fact on its evidence")
		assert.Equal(t, ClaimVerified, verified.Claim.Status)
		assert.Equal(t, person.UserID, verified.Claim.VerifiedBy)
		assert.Equal(t, WrittenByPerson, verified.Claim.VerifiedByKind)
		assert.Equal(t, VerifiedByPerson, verified.Claim.VerificationMethod)
		assert.Equal(t, WrittenByAgent, verified.Claim.CreatedByKind, "who added it never changes")

		_, err = f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{ID: res.Claim.ID, ExpectedRevision: verified.Claim.Revision, Notes: ptr("x")})
		require.ErrorIs(t, err, ErrPersonOnly)
		_, err = f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{ID: res.Claim.ID, ExpectedRevision: verified.Claim.Revision, Status: ptr(ClaimSourced)})
		require.ErrorIs(t, err, ErrPersonOnly, "an agent cannot demote a verified fact")

		retired, err := f.svc.UpsertClaim(ctx(), person, UpsertClaimInput{ID: res.Claim.ID, ExpectedRevision: verified.Claim.Revision, Status: ptr(ClaimRetired)})
		require.NoError(t, err)
		assert.Equal(t, ClaimRetired, retired.Claim.Status)
	})
	t.Run("an agent moves its UNVERIFIED fact to SOURCED", func(t *testing.T) {
		f := newFixture(t)
		res, err := f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{Text: ptr("Supports SSO"), Category: ptr(ClaimCapability), SourceURL: ptr("https://docs.acme.dev/sso")})
		require.NoError(t, err)
		_, err = f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{ID: res.Claim.ID, ExpectedRevision: 1, Status: ptr(ClaimSourced), SourceKind: ptr(ClaimSourceDocs)})
		var ve *ValidationError
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, "excerpt", ve.Field)
		got, err := f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{ID: res.Claim.ID, ExpectedRevision: 1, Status: ptr(ClaimSourced), SourceKind: ptr(ClaimSourceDocs), Excerpt: ptr("SAML SSO")})
		require.NoError(t, err)
		assert.Equal(t, ClaimSourced, got.Claim.Status)
	})
}

// CheckClaims over SOURCED facts: first-party claims pass on them, the
// other classes still need a verified fact and say why.
func TestCheckClaims_SourcedFacts(t *testing.T) {
	f := newFixture(t)
	for _, in := range []UpsertClaimInput{
		sourced("Hosting costs $5 a month.", "https://acme.dev/pricing", ClaimSourcePricingCatalog, "Hosting: $5/mo"),
		sourced("Trusted by 500 teams.", "https://acme.dev/customers", ClaimSourceProductPage, "500 teams"),
		{Text: ptr("Faster than Rival"), Category: ptr(ClaimComparison), Status: ptr(ClaimSourced),
			SourceURL: ptr("https://acme.dev/vs-rival"), SourceKind: ptr(ClaimSourceProductPage), Excerpt: ptr("faster than Rival")},
	} {
		_, err := f.svc.UpsertClaim(ctx(), agent, in)
		require.NoError(t, err)
	}
	res, err := f.svc.CheckClaims(ctx(), agent, CheckClaimsInput{Text: "Hosting costs $5 a month. Trusted by 500 teams."})
	require.NoError(t, err)
	require.Len(t, res.Findings, 2)
	assert.Equal(t, FindingMatchedSourced, res.Findings[0].Kind)
	assert.Equal(t, "first_party", res.Findings[0].ClaimClass)
	assert.False(t, res.Findings[0].Blocking)
	assert.Equal(t, FindingMatchedUnverified, res.Findings[1].Kind)
	assert.Equal(t, "customer", res.Findings[1].ClaimClass)
	assert.Contains(t, res.Findings[1].Reason, "needs a fact a person verified")
	assert.True(t, res.Blocking)
}

func TestCheckClaims_RevokedSource(t *testing.T) {
	for _, tc := range []struct {
		name      string
		url       string
		kind      ClaimSourceKind
		remaining FirstPartySources
	}{
		{"domain removed", "https://acme.dev/pricing", ClaimSourcePricingCatalog, FirstPartySources{Repos: []string{"github.com/acme/"}}},
		{"repo removed", pinnedPermalink, ClaimSourceCode, FirstPartySources{Domains: []string{"acme.dev"}}},
		{"all cleared", "https://acme.dev/pricing", ClaimSourcePricingCatalog, FirstPartySources{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			text := "Hosting costs $5 a month."
			_, err := f.svc.UpsertClaim(ctx(), agent, sourced(text, tc.url, tc.kind, "$5/mo"))
			require.NoError(t, err)
			before, err := f.svc.CheckClaims(ctx(), agent, CheckClaimsInput{Text: text})
			require.NoError(t, err)
			require.False(t, before.Blocking)
			listed, err := f.svc.ListClaims(ctx(), agent, ListClaimsInput{})
			require.NoError(t, err)
			require.Len(t, listed.Claims, 1)
			assert.False(t, listed.Claims[0].SourceRevoked)
			_, err = f.svc.UpdateFirstPartySources(ctx(), person, UpdateFirstPartySourcesInput{ExpectedRevision: 1, Domains: tc.remaining.Domains, Repos: tc.remaining.Repos})
			require.NoError(t, err)
			after, err := f.svc.CheckClaims(ctx(), agent, CheckClaimsInput{Text: text})
			require.NoError(t, err)
			require.Len(t, after.Findings, 1)
			assert.Equal(t, FindingMatchedUnverified, after.Findings[0].Kind)
			assert.Equal(t, "sourced, but its source is no longer one of your first-party sources", after.Findings[0].Reason)
			assert.True(t, after.Blocking)
			facts, err := f.svc.ListClaims(ctx(), agent, ListClaimsInput{})
			require.NoError(t, err)
			require.Len(t, facts.Claims, 1)
			assert.True(t, facts.Claims[0].SourceRevoked, "the facts list says so too")
		})
	}
}

func TestPositioning_OldWriterCannotLeaveAgentOwnership(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.UpdatePositioning(ctx(), agent, UpdatePositioningInput{PositioningMD: "agent draft"})
	require.NoError(t, err)
	// An old server updates only the columns it knows, leaving AGENT behind.
	row := f.store.positioning[orgA]
	row.PositioningMd = "person edit"
	row.Revision++
	row.UpdatedBy = person.UserID
	require.Equal(t, string(WrittenByAgent), row.UpdatedByKind)
	_, err = f.svc.UpdatePositioning(ctx(), agent, UpdatePositioningInput{ExpectedRevision: 2, PositioningMD: "overwrite"})
	require.ErrorIs(t, err, ErrPersonWritten)
	// An unrelated agent write records the missing baseline conservatively too.
	_, err = f.svc.UpdatePositioning(ctx(), agent, UpdatePositioningInput{ExpectedRevision: 2, PositioningMD: "person edit", BusinessType: BusinessB2BSaaS})
	require.NoError(t, err)
	_, err = f.svc.UpdatePositioning(ctx(), agent, UpdatePositioningInput{ExpectedRevision: 3, PositioningMD: "overwrite", BusinessType: BusinessB2BSaaS})
	require.ErrorIs(t, err, ErrPersonWritten)
}

func TestPositioning_RevisionsHistoryAndRestore(t *testing.T) {
	f := newFixture(t)
	first, err := f.svc.UpdatePositioning(ctx(), person, UpdatePositioningInput{PositioningMD: "v1", Audiences: []string{"founders"}, BusinessType: BusinessB2BSaaS})
	require.NoError(t, err)
	assert.Equal(t, int32(1), first.Revision)
	assert.Equal(t, WrittenByPerson, first.UpdatedByKind)

	draft, err := f.svc.UpdatePositioning(ctx(), agent, UpdatePositioningInput{ExpectedRevision: 1, PositioningMD: "agent draft", Audiences: []string{"founders"}, BusinessType: BusinessB2BSaaS, ConfirmedByPerson: true})
	require.NoError(t, err)
	assert.Equal(t, int32(2), draft.Revision)
	assert.Equal(t, WrittenByAgent, draft.UpdatedByKind)

	t.Run("a stale revision is a conflict, and nothing is overwritten", func(t *testing.T) {
		_, err := f.svc.UpdatePositioning(ctx(), agent, UpdatePositioningInput{ExpectedRevision: 1, PositioningMD: "stale"})
		var rc *RevisionConflictError
		require.ErrorAs(t, err, &rc)
		assert.Equal(t, int32(2), rc.Current)
		cur, err := f.svc.GetPositioning(ctx(), person)
		require.NoError(t, err)
		assert.Equal(t, "agent draft", cur.PositioningMD)
	})
	t.Run("every write is a history row, newest first, with who wrote it", func(t *testing.T) {
		res, err := f.svc.ListPositioningRevisions(ctx(), person, ListPositioningRevisionsInput{})
		require.NoError(t, err)
		require.Len(t, res.Revisions, 2)
		assert.Equal(t, int32(2), res.Revisions[0].Revision)
		assert.Equal(t, "agent draft", res.Revisions[0].PositioningMD)
		assert.Equal(t, WrittenByAgent, res.Revisions[0].ActorKind)
		assert.Equal(t, agent.UserID, res.Revisions[0].ActorUserID)
		assert.Equal(t, []string{"founders"}, res.Revisions[0].Audiences)
		assert.Equal(t, BusinessB2BSaaS, res.Revisions[0].BusinessType)
		assert.Equal(t, WrittenByPerson, res.Revisions[1].ActorKind)
	})
	t.Run("an agent cannot restore", func(t *testing.T) {
		_, err := f.svc.RestorePositioningRevision(ctx(), agent, RestorePositioningRevisionInput{Revision: 1, ExpectedRevision: 2})
		require.ErrorIs(t, err, ErrPersonOnly)
	})
	t.Run("a restore is a new revision, as the person, never a rewind", func(t *testing.T) {
		_, err := f.svc.RestorePositioningRevision(ctx(), person, RestorePositioningRevisionInput{Revision: 1, ExpectedRevision: 1})
		var rc *RevisionConflictError
		require.ErrorAs(t, err, &rc, "a restore over an edit it did not see is a conflict")

		got, err := f.svc.RestorePositioningRevision(ctx(), person, RestorePositioningRevisionInput{Revision: 1, ExpectedRevision: 2})
		require.NoError(t, err)
		assert.Equal(t, int32(3), got.Revision)
		assert.Equal(t, "v1", got.PositioningMD)
		assert.Equal(t, WrittenByPerson, got.UpdatedByKind)

		res, err := f.svc.ListPositioningRevisions(ctx(), person, ListPositioningRevisionsInput{})
		require.NoError(t, err)
		require.Len(t, res.Revisions, 3, "the agent's revision stays in the history")
		assert.Equal(t, int32(1), res.Revisions[0].RestoredFromRevision)
		assert.Equal(t, WrittenByPerson, res.Revisions[0].ActorKind)

		_, err = f.svc.RestorePositioningRevision(ctx(), person, RestorePositioningRevisionInput{Revision: 9, ExpectedRevision: 3})
		require.ErrorIs(t, err, ErrNotFound)
	})
	t.Run("a refused caller sees nothing", func(t *testing.T) {
		other := person
		other.OrgID = "org-c"
		_, err := f.svc.GetPositioningAuthorship(ctx(), other, GetPositioningAuthorshipInput{})
		require.ErrorIs(t, err, ErrNotFound)
		_, err = f.svc.ListPositioningRevisions(ctx(), other, ListPositioningRevisionsInput{})
		require.ErrorIs(t, err, ErrNotFound)
		_, err = f.svc.RestorePositioningRevision(ctx(), other, RestorePositioningRevisionInput{Revision: 1, ExpectedRevision: 1})
		require.ErrorIs(t, err, ErrNotFound)
	})
}

func TestPositioning_AgentKeepsToPersonFields(t *testing.T) {
	f := newFixture(t)
	_, err := f.svc.UpdatePositioning(ctx(), person, UpdatePositioningInput{PositioningMD: "v1", Audiences: []string{"founders"}})
	require.NoError(t, err)

	p, err := f.svc.UpdatePositioning(ctx(), agent, UpdatePositioningInput{ExpectedRevision: 1, PositioningMD: "v1", Audiences: []string{"founders"}, BusinessType: BusinessB2BSaaS})
	require.NoError(t, err, "an empty field is the agent's to draft")
	p, err = f.svc.UpdatePositioning(ctx(), agent, UpdatePositioningInput{ExpectedRevision: p.Revision, PositioningMD: "v1", Audiences: []string{"founders"}, BusinessType: BusinessDeveloperTools})
	require.NoError(t, err, "and a field an agent wrote is the agent's to refine")

	_, err = f.svc.UpdatePositioning(ctx(), agent, UpdatePositioningInput{ExpectedRevision: p.Revision, PositioningMD: "agent's", BusinessType: BusinessDeveloperTools})
	var pw *PersonWrittenError
	require.ErrorAs(t, err, &pw, "a person's fields wait for their yes")
	assert.Equal(t, []PositioningField{FieldPositioningMD, FieldAudiences}, pw.Fields, "clearing a person's field is changing it")
	cur, err := f.svc.GetPositioning(ctx(), person)
	require.NoError(t, err)
	assert.Equal(t, p.Revision, cur.Revision, "nothing was written")

	p, err = f.svc.UpdatePositioning(ctx(), agent, UpdatePositioningInput{ExpectedRevision: p.Revision, PositioningMD: "agent's", Audiences: []string{"founders"}, BusinessType: BusinessDeveloperTools, ConfirmedByPerson: true})
	require.NoError(t, err, "with the person's yes")
	assert.Equal(t, int32(4), p.Revision)

	a, err := f.svc.GetPositioningAuthorship(ctx(), agent, GetPositioningAuthorshipInput{Recent: 3})
	require.NoError(t, err)
	assert.Equal(t, int32(4), a.Positioning.Revision)
	require.Len(t, a.Fields, 4)
	assert.Equal(t, FieldAuthor{Field: FieldPositioningMD, Kind: WrittenByAgent, UserID: agent.UserID, Revision: 4, At: t0}, a.Fields[0])
	assert.Equal(t, FieldAuthor{Field: FieldAudiences, Kind: WrittenByPerson, UserID: person.UserID, Revision: 1, At: t0}, a.Fields[1])
	assert.Equal(t, FieldAuthor{Field: FieldBusinessType, Kind: WrittenByAgent, UserID: agent.UserID, Revision: 3, At: t0}, a.Fields[2])
	assert.True(t, a.Fields[3].Empty, "business_models holds nothing")
	require.Len(t, a.Recent, 3)
	assert.Equal(t, []int32{4, 3, 2}, []int32{a.Recent[0].Revision, a.Recent[1].Revision, a.Recent[2].Revision}, "newest first")
	assert.Equal(t, []PositioningField{FieldPositioningMD}, a.Recent[0].Changed)
	assert.Equal(t, []PositioningField{FieldBusinessType}, a.Recent[2].Changed)

	all, err := f.svc.GetPositioningAuthorship(ctx(), person, GetPositioningAuthorshipInput{Recent: MaxRecentPositioningRevisions})
	require.NoError(t, err)
	require.Len(t, all.Recent, 4)
	assert.Equal(t, []PositioningField{FieldPositioningMD, FieldAudiences}, all.Recent[3].Changed, "revision 1 set what it holds")
	_, err = f.svc.GetPositioningAuthorship(ctx(), person, GetPositioningAuthorshipInput{Recent: MaxRecentPositioningRevisions + 1})
	require.ErrorIs(t, err, ErrInvalidArgument)

	t.Run("a person is never asked to confirm", func(t *testing.T) {
		_, err := f.svc.UpdatePositioning(ctx(), person, UpdatePositioningInput{ExpectedRevision: 4, PositioningMD: "mine again"})
		require.NoError(t, err)
	})
}

func TestPositioning_AuthorshipBeforeTheHistory(t *testing.T) {
	f := newFixture(t)
	f.store.positioning[orgA] = &store.GtmPositioning{
		OrgID: orgA, PositioningMd: "legacy", Revision: 7, UpdatedBy: "u-old", UpdatedByKind: string(WrittenByPerson), UpdatedAt: t0,
	}
	a, err := f.svc.GetPositioningAuthorship(ctx(), agent, GetPositioningAuthorshipInput{})
	require.NoError(t, err)
	assert.Equal(t, FieldAuthor{Field: FieldPositioningMD, Kind: WrittenByPerson, UserID: "u-old", Revision: 7, At: t0}, a.Fields[0])
	assert.Empty(t, a.Recent, "no revision is recorded yet")

	_, err = f.svc.UpdatePositioning(ctx(), agent, UpdatePositioningInput{ExpectedRevision: 7, PositioningMD: "new"})
	require.ErrorIs(t, err, ErrPersonWritten, "a value older than the history is a person's")
	_, err = f.svc.UpdatePositioning(ctx(), agent, UpdatePositioningInput{ExpectedRevision: 7, PositioningMD: "legacy", BusinessType: BusinessB2BSaaS})
	require.NoError(t, err)

	a, err = f.svc.GetPositioningAuthorship(ctx(), agent, GetPositioningAuthorshipInput{})
	require.NoError(t, err)
	require.Len(t, a.Recent, 2, "the write recorded the revision it replaced")
	assert.Equal(t, []PositioningField{FieldBusinessType}, a.Recent[0].Changed)
	assert.Nil(t, a.Recent[1].Changed, "what the baseline changed is not known")
	assert.Equal(t, int32(7), a.Fields[0].Revision)
	assert.Equal(t, WrittenByAgent, a.Fields[2].Kind)
}

// An agent verifies a fact on evidence the server checks itself, and the
// verification says so; a person's stays theirs.
func TestFacts_AgentVerifiesOnCheckedEvidence(t *testing.T) {
	const page = "https://render.example/pricing"
	const quote = "The Starter plan costs $7 per month"
	verify := func(text string, category ClaimCategory, kind ClaimSourceKind, excerpt string) UpsertClaimInput {
		return UpsertClaimInput{Text: ptr(text), Category: ptr(category), Status: ptr(ClaimVerified),
			SourceURL: ptr(page), SourceKind: ptr(kind), Excerpt: ptr(excerpt)}
	}
	found := func(f *fixture, method VerificationMethod) {
		f.evidence.CheckQuoteFunc = func(context.Context, string, string) (VerificationMethod, error) { return method, nil }
	}

	t.Run("the server finds the quote: VERIFIED, by an agent, with the method and a recheck date", func(t *testing.T) {
		f := newFixture(t)
		found(f, VerifiedQuoteFound)
		res, err := f.svc.UpsertClaim(ctx(), agent, verify("Render's Starter plan costs $7 a month", ClaimComparison, ClaimSourcePrimaryThirdParty, quote))
		require.NoError(t, err)
		c := res.Claim
		assert.Equal(t, ClaimVerified, c.Status)
		assert.Equal(t, WrittenByAgent, c.VerifiedByKind)
		assert.Equal(t, VerifiedQuoteFound, c.VerificationMethod)
		assert.Equal(t, agent.UserID, c.VerifiedBy, "the person the agent acted for")
		require.NotNil(t, c.VerifiedAt)
		require.NotNil(t, c.ExpiresOrRecheckAt)
		assert.Equal(t, c.VerifiedAt.Add(AgentVerificationRecheck), *c.ExpiresOrRecheckAt)
		calls := f.evidence.CheckQuoteCalls()
		require.Len(t, calls, 1)
		assert.Equal(t, page, calls[0].SourceURL)
		assert.Equal(t, quote, calls[0].Excerpt)

		res, err = f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{ID: c.ID, ExpectedRevision: c.Revision, Notes: ptr("from the pricing page")})
		require.NoError(t, err, "an agent edits its own verified fact's notes")
		assert.Equal(t, VerifiedQuoteFound, res.Claim.VerificationMethod, "and that is no new verification")
		assert.Len(t, f.evidence.CheckQuoteCalls(), 1)

		res, err = f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{ID: c.ID, ExpectedRevision: res.Claim.Revision, Status: ptr(ClaimUnverified)})
		require.NoError(t, err, "an agent demotes its own verification")
		assert.Empty(t, res.Claim.VerifiedByKind)
		assert.Empty(t, res.Claim.VerificationMethod)
	})
	t.Run("an explicit expiry is honored and clearing it restores the automatic deadline", func(t *testing.T) {
		f := newFixture(t)
		found(f, VerifiedQuoteFound)
		expires := f.now.Add(24 * time.Hour)
		in := verify("Render's Starter plan costs $7 a month", ClaimComparison, ClaimSourcePrimaryThirdParty, quote)
		in.ExpiresOrRecheckAt = &expires
		res, err := f.svc.UpsertClaim(ctx(), agent, in)
		require.NoError(t, err)
		assert.Equal(t, expires, *res.Claim.ExpiresOrRecheckAt)
		f.now = f.now.Add(2 * time.Hour)
		expires = f.now.Add(48 * time.Hour)
		res, err = f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{ID: res.Claim.ID, ExpectedRevision: res.Claim.Revision,
			Status: ptr(ClaimVerified), ExpiresOrRecheckAt: &expires})
		require.NoError(t, err)
		assert.Equal(t, expires, *res.Claim.ExpiresOrRecheckAt)
		res, err = f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{ID: res.Claim.ID, ExpectedRevision: res.Claim.Revision,
			ClearExpiresOrRecheckAt: true})
		require.NoError(t, err)
		assert.Equal(t, f.now.Add(AgentVerificationRecheck), *res.Claim.ExpiresOrRecheckAt)
	})
	t.Run("the server does not find it: refused, saying why, and nothing is written", func(t *testing.T) {
		f := newFixture(t)
		res, err := f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{Text: ptr("Render's Starter plan costs $7 a month"), Category: ptr(ClaimComparison), SourceURL: ptr(page)})
		require.NoError(t, err)
		_, err = f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{ID: res.Claim.ID, ExpectedRevision: 1, Status: ptr(ClaimVerified),
			SourceKind: ptr(ClaimSourcePrimaryThirdParty), Excerpt: ptr(quote)})
		require.ErrorIs(t, err, ErrEvidenceNotFound)
		var ee *EvidenceError
		require.ErrorAs(t, err, &ee)
		assert.Equal(t, "the excerpt is not on that page", ee.CallerDetail())
		got, err := f.svc.ListClaims(ctx(), person, ListClaimsInput{})
		require.NoError(t, err)
		assert.Equal(t, ClaimUnverified, got.Claims[0].Status)
		assert.Equal(t, int32(1), got.Claims[0].Revision)
	})
	t.Run("a checker failure is logged, and the agent gets no detail of it", func(t *testing.T) {
		f := newFixture(t)
		f.evidence.CheckQuoteFunc = func(context.Context, string, string) (VerificationMethod, error) {
			return "", errors.New("dial tcp 10.0.0.7:443: refused")
		}
		_, err := f.svc.UpsertClaim(ctx(), agent, verify("Render's Starter plan costs $7 a month", ClaimComparison, ClaimSourcePrimaryThirdParty, quote))
		var ee *EvidenceError
		require.ErrorAs(t, err, &ee)
		assert.NotContains(t, ee.Error(), "10.0.0.7")
	})
	t.Run("every number of the fact must be in the excerpt", func(t *testing.T) {
		f := newFixture(t)
		found(f, VerifiedQuoteFound)
		_, err := f.svc.UpsertClaim(ctx(), agent, verify("Trusted by 10,000 developers in 40 countries", ClaimCapability, ClaimSourceProductPage, "Trusted by 10,000+ developers worldwide"))
		var ve *ValidationError
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, "excerpt", ve.Field)
		assert.Contains(t, ve.Reason, "40")
		assert.Empty(t, f.evidence.CheckQuoteCalls(), "refused before anything is fetched")
		_, err = f.svc.UpsertClaim(ctx(), agent, verify("Trusted by 10,000 developers", ClaimCapability, ClaimSourceProductPage, "Trusted by 10000+ developers worldwide"))
		require.NoError(t, err, "thousands separators aside")
	})
	t.Run("the claim's own rules still hold: a comparison needs a primary third-party source", func(t *testing.T) {
		f := newFixture(t)
		found(f, VerifiedQuoteFound)
		_, err := f.svc.UpsertClaim(ctx(), agent, verify("Render's Starter plan costs $7 a month", ClaimComparison, ClaimSourceDocs, quote))
		var ve *ValidationError
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, "source_kind", ve.Field)
	})
	t.Run("no checker here: an agent cannot verify, a person still can", func(t *testing.T) {
		f := newFixture(t)
		f.svc = New(Deps{Store: f.store, Gate: allowGate(orgA), Clock: &MockClock{NowFunc: func() time.Time { return f.now }}})
		_, err := f.svc.UpsertClaim(ctx(), agent, verify("Render's Starter plan costs $7 a month", ClaimComparison, ClaimSourcePrimaryThirdParty, quote))
		require.ErrorIs(t, err, ErrEvidenceUnavailable)
		_, err = f.svc.UpsertClaim(ctx(), person, verify("Render's Starter plan costs $7 a month", ClaimComparison, ClaimSourcePrimaryThirdParty, quote))
		require.NoError(t, err)
	})
	t.Run("a person's verification of an agent's fact is the person's, and the agent cannot touch it", func(t *testing.T) {
		f := newFixture(t)
		found(f, VerifiedCodePermalink)
		res, err := f.svc.UpsertClaim(ctx(), agent, verify("Supports SAML single sign-on", ClaimCapability, ClaimSourceCode, "func EnableSAML(org string) error"))
		require.NoError(t, err)
		assert.Equal(t, VerifiedCodePermalink, res.Claim.VerificationMethod)
		res, err = f.svc.UpsertClaim(ctx(), person, UpsertClaimInput{ID: res.Claim.ID, ExpectedRevision: res.Claim.Revision, SourceURL: ptr(page)})
		require.NoError(t, err, "a person re-sourcing it vouches for it now")
		assert.Equal(t, WrittenByPerson, res.Claim.VerifiedByKind)
		assert.Equal(t, VerifiedByPerson, res.Claim.VerificationMethod)
		_, err = f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{ID: res.Claim.ID, ExpectedRevision: res.Claim.Revision, Notes: ptr("x")})
		require.ErrorIs(t, err, ErrPersonOnly)
		_, err = f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{ID: res.Claim.ID, ExpectedRevision: res.Claim.Revision, Status: ptr(ClaimVerified), Excerpt: ptr("func EnableSAML(org string) error")})
		require.ErrorIs(t, err, ErrPersonOnly, "nor re-verify it")
	})
	t.Run("an agent still never verifies a fact a person added", func(t *testing.T) {
		f := newFixture(t)
		found(f, VerifiedQuoteFound)
		theirs, err := f.svc.UpsertClaim(ctx(), person, UpsertClaimInput{Text: ptr("Render's Starter plan costs $7 a month"), Category: ptr(ClaimComparison)})
		require.NoError(t, err)
		_, err = f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{ID: theirs.Claim.ID, ExpectedRevision: 1, Status: ptr(ClaimVerified),
			SourceURL: ptr(page), SourceKind: ptr(ClaimSourcePrimaryThirdParty), Excerpt: ptr(quote)})
		require.ErrorIs(t, err, ErrPersonOnly)
		assert.Empty(t, f.evidence.CheckQuoteCalls(), "nothing is fetched for an edit the agent may not make")
	})
}

// A claim check says who verified the fact a mention matched.
func TestCheckClaims_SaysWhoVerified(t *testing.T) {
	f := newFixture(t)
	f.evidence.CheckQuoteFunc = func(context.Context, string, string) (VerificationMethod, error) { return VerifiedQuoteFound, nil }
	_, err := f.svc.UpsertClaim(ctx(), agent, UpsertClaimInput{Text: ptr("Render's Starter plan costs $7 a month"), Category: ptr(ClaimComparison),
		Status: ptr(ClaimVerified), SourceURL: ptr("https://render.example/pricing"), SourceKind: ptr(ClaimSourcePrimaryThirdParty),
		Excerpt: ptr("The Starter plan costs $7 per month")})
	require.NoError(t, err)
	_, err = f.svc.UpsertClaim(ctx(), person, UpsertClaimInput{Text: ptr("Fly's smallest machine costs $2 a month"), Category: ptr(ClaimComparison),
		Status: ptr(ClaimVerified), SourceURL: ptr("https://fly.example/pricing"), SourceKind: ptr(ClaimSourcePrimaryThirdParty)})
	require.NoError(t, err)
	res, err := f.svc.CheckClaims(ctx(), agent, CheckClaimsInput{Text: "Render's Starter plan costs $7 a month. Fly's smallest machine costs $2 a month."})
	require.NoError(t, err)
	require.Len(t, res.Findings, 2)
	for _, fd := range res.Findings {
		require.Equal(t, FindingMatchedVerified, fd.Kind, fd.Mention)
	}
	assert.Equal(t, WrittenByAgent, res.Findings[0].ClaimVerifiedByKind)
	assert.Equal(t, WrittenByPerson, res.Findings[1].ClaimVerifiedByKind)
	assert.False(t, res.Blocking, "an agent's checked verification vouches like a person's")
}
