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

// Legacy servers know only the lists, revision, user and timestamp. Their
// person writes must invalidate agent ownership, including after rollback.
func TestFirstPartySources_LegacyPersonWrite(t *testing.T) {
	for _, field := range []string{"domains", "repos", "product_names"} {
		t.Run(field, func(t *testing.T) {
			env := storetest.New(t)
			st := NewStore(env.ORM)
			svc := New(Deps{Store: st, Gate: allowGate(orgA)})
			ctx := context.Background()
			in := UpdateFirstPartySourcesInput{
				Domains: []string{"acme.dev"}, Repos: []string{"github.com/acme/"}, ProductNames: []string{"Acme"},
			}
			set, err := svc.UpdateFirstPartySources(ctx, agent, in)
			require.NoError(t, err)
			// A second explicit agent write must not be mistaken for legacy SQL
			// merely because its ownership values are unchanged.
			in.ExpectedRevision = set.Revision
			in.Domains = []string{"acme.io"}
			set, err = svc.UpdateFirstPartySources(ctx, agent, in)
			require.NoError(t, err)
			row, err := st.GetFirstPartySources(ctx, orgA)
			require.NoError(t, err)
			require.Equal(t, string(WrittenByAgent), row.DomainsWrittenBy)

			_, err = env.ORM.Exec(ctx, `UPDATE gtm_first_party_sources SET
				domains = ARRAY['acme.io'], repos = ARRAY['github.com/acme/'], product_names = ARRAY['Acme'], revision = revision + 1,
				updated_by = $1, updated_at = $2 WHERE org_id = $3 AND revision = $4`,
				"legacy-person", time.Now(), orgA, set.Revision)
			require.NoError(t, err)
			// Change exactly one list using BASE's column set.
			value := "person.example"
			switch field {
			case "repos":
				value = "github.com/person/"
			case "product_names":
				value = "Person Product"
			}
			_, err = env.ORM.Exec(ctx, `UPDATE gtm_first_party_sources SET `+field+` = ARRAY[$1]::text[],
				revision = revision + 1, updated_by = $2, updated_at = $3 WHERE org_id = $4`,
				value, "legacy-person", time.Now(), orgA)
			require.NoError(t, err)
			row, err = st.GetFirstPartySources(ctx, orgA)
			require.NoError(t, err)
			owners := map[string]string{"domains": row.DomainsWrittenBy, "repos": row.ReposWrittenBy, "product_names": row.ProductNamesWrittenBy}
			for name, owner := range owners {
				want := WrittenByAgent
				if name == field {
					want = WrittenByPerson
				}
				require.Equal(t, string(want), owner, name)
			}
			require.Equal(t, string(WrittenByPerson), row.UpdatedByKind)
			require.Empty(t, row.UpdatedChatID)
			require.False(t, row.ConfirmedByPerson)
			in.ExpectedRevision = row.Revision
			_, err = svc.UpdateFirstPartySources(ctx, agent, in)
			require.ErrorIs(t, err, ErrPersonWritten)
		})
	}
}

// Legacy verification updates must not inherit an agent's ownership, even
// when the person is the same user the agent acted for.
func TestClaim_LegacyPersonVerification(t *testing.T) {
	env := storetest.New(t)
	st := NewStore(env.ORM)
	svc := New(Deps{Store: st, Gate: allowGate(orgA)})
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	c := &store.GtmClaim{
		OrgID: orgA, Text: "Supports SAML single sign-on", Category: string(ClaimCapability),
		Status: string(ClaimVerified), SourceURL: "https://docs.example.com/sso",
		SourceKind: string(ClaimSourceDocs), Excerpt: "Supports SAML single sign-on",
		CreatedByKind: string(WrittenByAgent), VerifiedBy: agent.UserID, VerifiedAt: &now,
		VerifiedByKind: string(WrittenByAgent), VerificationMethod: string(VerifiedQuoteFound),
		Revision: 1, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, st.CreateClaim(ctx, c))
	// Explicit new-version re-verification retains ownership even when both
	// provenance values are unchanged.
	later := now.Add(time.Hour)
	c.VerifiedAt = &later
	require.NoError(t, st.UpdateClaim(ctx, c, 1))
	row, err := st.GetClaim(ctx, orgA, c.ID)
	require.NoError(t, err)
	require.Equal(t, string(WrittenByAgent), row.VerifiedByKind)
	require.NoError(t, agentMayEdit(agent, row))

	// BASE's full update column set: no new provenance or revision stamp.
	_, err = env.ORM.Exec(ctx, `UPDATE gtm_claims SET
		status = $1, source_url = $2, source_kind = $3,
		verified_at = $4, verified_by = $5, expires_or_recheck_at = NULL,
		notes = '', excerpt = $6, revision = revision + 1, updated_at = $4
		WHERE org_id = $7 AND id = $8 AND revision = $9`,
		string(ClaimVerified), "https://docs.example.com/new-sso", string(ClaimSourceDocs),
		later.Add(time.Hour), agent.UserID, c.Excerpt, orgA, c.ID, row.Revision)
	require.NoError(t, err)
	row, err = st.GetClaim(ctx, orgA, c.ID)
	require.NoError(t, err)
	require.Empty(t, row.VerifiedByKind)
	require.Empty(t, row.VerificationMethod)
	require.ErrorIs(t, agentMayEdit(agent, row), ErrPersonOnly)
	notes := "agent edit must be refused"
	_, err = svc.UpsertClaim(ctx, agent, UpsertClaimInput{ID: c.ID, ExpectedRevision: row.Revision, Notes: &notes})
	require.ErrorIs(t, err, ErrPersonOnly)
	unchanged, err := st.GetClaim(ctx, orgA, c.ID)
	require.NoError(t, err)
	require.Equal(t, row.Revision, unchanged.Revision)
	require.Empty(t, unchanged.Notes)
}

// The store over a migrated Postgres: the composite foreign keys and CHECKs
// come back as the package's errors, writes are revision-checked, and the
// service's email path writes a SENT row the table accepts.
func TestPGStore(t *testing.T) {
	env := storetest.New(t)
	st := NewStore(env.ORM)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)

	sb := &store.GtmStrategy{OrgID: orgB, Name: "B", Status: string(StrategyProposed), Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now}
	require.NoError(t, st.CreateStrategy(ctx, sb))
	cb := &store.GtmCampaign{OrgID: orgB, Name: "B", Status: string(CampaignDraft), StrategyID: &sb.ID, Revision: 1, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, st.CreateCampaign(ctx, cb))
	require.NotEmpty(t, cb.ID)

	t.Run("a link to another org's campaign is a LinkError", func(t *testing.T) {
		err := st.CreateItem(ctx, &store.GtmItem{
			OrgID: orgA, CampaignID: &cb.ID, Format: string(FormatLongPost), Title: "x",
			Status: string(ItemDraft), Revision: 1, CreatedAt: now, UpdatedAt: now,
		})
		var link *LinkError
		require.ErrorAs(t, err, &link)
		assert.Equal(t, "campaign_id", link.Field)
		_, err = st.GetCampaign(ctx, orgA, cb.ID)
		require.ErrorIs(t, err, ErrNotFound, "and reads are org-scoped")
	})

	t.Run("a CHECK violation is a ValidationError naming it", func(t *testing.T) {
		err := st.CreateItem(ctx, &store.GtmItem{
			OrgID: orgA, Format: string(FormatEmail), Title: "x",
			Status: string(ItemSent), Revision: 1, CreatedAt: now, UpdatedAt: now,
		})
		var ve *ValidationError
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, store.GtmItemConstraintSentHasRecordV2, ve.Field)
	})

	t.Run("an org holds a claim text once", func(t *testing.T) {
		mk := func(org, text string) error {
			return st.CreateClaim(ctx, &store.GtmClaim{
				OrgID: org, Text: text, Category: string(ClaimPricing), Status: string(ClaimUnverified),
				SourceKind: string(ClaimSourceNone), Revision: 1, CreatedAt: now, UpdatedAt: now,
			})
		}
		require.NoError(t, mk(orgA, "Hosting costs $5 a month."))
		require.ErrorIs(t, mk(orgA, "hosting  costs $5 a MONTH!"), ErrClaimExists)
		require.NoError(t, mk(orgB, "Hosting costs $5 a month."))
		rows, err := st.ListClaims(ctx, ClaimFilter{OrgID: orgA, Search: "COSTS $5"})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, "hosting costs $5 a month", *rows[0].TextNorm)
	})

	t.Run("an update is checked against the revision read", func(t *testing.T) {
		i := &store.GtmStrategy{
			OrgID: orgA, Name: "v1", Evidence: []byte("[]"), TailorAnswers: []byte("[]"),
			Status: string(StrategyProposed), Source: string(StrategySourceHuman), CreatedBy: "u", UpdatedBy: "u", Revision: 1,
			CreatedAt: now, UpdatedAt: now,
		}
		require.NoError(t, st.CreateStrategy(ctx, i))
		i.Name, i.BodyMd = "v2", "body"
		require.NoError(t, st.UpdateStrategy(ctx, i, 1))
		got, err := st.GetStrategy(ctx, orgA, i.ID)
		require.NoError(t, err)
		assert.Equal(t, int32(2), got.Revision)
		assert.Equal(t, "v2", got.Name)
		assert.Equal(t, "body", got.BodyMd)
		require.ErrorIs(t, st.UpdateStrategy(ctx, i, 1), ErrRevisionConflict)
		other := *i
		other.OrgID = orgB
		require.ErrorIs(t, st.UpdateStrategy(ctx, &other, 2), ErrRevisionConflict, "another org's write matches no row")
	})

	t.Run("a send hold is taken only when empty and released only by its hash, on an approved row, at its revision", func(t *testing.T) {
		row := &store.GtmItem{
			OrgID: orgA, Format: string(FormatEmail), Title: "Mail", Status: string(ItemApproved),
			EmailTo: []string{"a@example.com"}, EmailSubject: "S", Revision: 1, CreatedAt: now, UpdatedAt: now,
		}
		require.NoError(t, st.CreateItem(ctx, row))
		got, err := st.GetItem(ctx, orgA, row.ID)
		require.NoError(t, err)
		assert.Equal(t, []string{"a@example.com"}, got.EmailTo, "the app role reads the forge:secret email_to")

		heldAt := now.Add(-time.Hour)
		require.ErrorIs(t, st.HoldItemSend(ctx, orgA, row.ID, 2, "h1", heldAt), ErrRevisionConflict, "revision must match")
		require.ErrorIs(t, st.HoldItemSend(ctx, orgB, row.ID, 1, "h1", heldAt), ErrRevisionConflict, "org must match")
		require.NoError(t, st.HoldItemSend(ctx, orgA, row.ID, 1, "h1", heldAt))
		require.ErrorIs(t, st.HoldItemSend(ctx, orgA, row.ID, 1, "h2", heldAt), ErrRevisionConflict, "a second hold loses: approval_hash must be empty")
		got, err = st.GetItem(ctx, orgA, row.ID)
		require.NoError(t, err)
		assert.Equal(t, "h1", got.ApprovalHash)
		assert.Equal(t, int32(1), got.Revision, "a hold never moves the revision")
		assert.True(t, got.UpdatedAt.Equal(heldAt), "the hold is stamped with its own time: %s", got.UpdatedAt)

		require.ErrorIs(t, st.ReleaseItemSend(ctx, orgA, row.ID, 1, "h2", now, true, ItemApproved), ErrRevisionConflict, "approval_hash = the hold's hash")
		require.ErrorIs(t, st.ReleaseItemSend(ctx, orgA, row.ID, 2, "h1", now, true, ItemApproved), ErrRevisionConflict, "revision must match")
		require.NoError(t, st.ReleaseItemSend(ctx, orgA, row.ID, 1, "h1", now, true, ItemApproved))
		got, err = st.GetItem(ctx, orgA, row.ID)
		require.NoError(t, err)
		assert.Empty(t, got.ApprovalHash)
		assert.Equal(t, int32(2), got.Revision, "an invalidating release moves the revision")

		require.NoError(t, st.HoldItemSend(ctx, orgA, row.ID, 2, "h3", now))
		require.NoError(t, st.ReleaseItemSend(ctx, orgA, row.ID, 2, "h3", now, false, ItemApproved))
		got, err = st.GetItem(ctx, orgA, row.ID)
		require.NoError(t, err)
		assert.Equal(t, int32(2), got.Revision, "a plain release does not")

		// An auto-send's hold taken from REVIEW is released to REVIEW.
		require.NoError(t, st.HoldItemSend(ctx, orgA, row.ID, 2, "h4", now))
		require.NoError(t, st.ReleaseItemSend(ctx, orgA, row.ID, 2, "h4", now, false, ItemReview))
		got, err = st.GetItem(ctx, orgA, row.ID)
		require.NoError(t, err)
		assert.Equal(t, string(ItemReview), got.Status)
		assert.Empty(t, got.ApprovalHash)

		draft := &store.GtmItem{OrgID: orgA, Format: string(FormatEmail), Title: "D", Status: string(ItemDraft), Revision: 1, CreatedAt: now, UpdatedAt: now}
		require.NoError(t, st.CreateItem(ctx, draft))
		require.ErrorIs(t, st.HoldItemSend(ctx, orgA, draft.ID, 1, "h", now), ErrRevisionConflict, "only an approved row is held")
	})

	t.Run("an email is never scheduled or published, at the table too", func(t *testing.T) {
		for _, st2 := range []ItemStatus{ItemScheduled, ItemPublished} {
			err := st.CreateItem(ctx, &store.GtmItem{
				OrgID: orgA, Format: string(FormatEmail), Title: "x", Status: string(st2), ScheduledAt: &now,
				Revision: 1, CreatedAt: now, UpdatedAt: now,
			})
			var ve *ValidationError
			require.ErrorAs(t, err, &ve, st2)
		}
	})

	t.Run("the service end to end", func(t *testing.T) {
		em := &MockEmail{SendFunc: sendsAs("gmail-pg")}
		svc := New(Deps{Store: st, Gate: allowGate(orgA), Email: em})
		strat, err := svc.CreateStrategy(ctx, person, CreateStrategyInput{Name: "Grow", PeriodStart: "2026-12-01", PeriodEnd: "2027-01-31"})
		require.NoError(t, err)
		assert.Equal(t, "2027-01-31", strat.PeriodEnd, "a DATE round-trips")
		c, err := svc.CreateCampaign(ctx, person, CreateCampaignInput{Name: "Launch", StrategyID: strat.ID})
		require.NoError(t, err)
		proposal, err := svc.CreateStrategy(ctx, agent, CreateStrategyInput{
			Name:     "Post",
			Evidence: []Evidence{{Kind: "analytics", Title: "signups up", ObservedAt: &now}},
		})
		require.NoError(t, err)
		require.Len(t, proposal.Evidence, 1)
		assert.True(t, proposal.Evidence[0].ObservedAt.Equal(now))
		assert.Equal(t, StrategySourceAgent, proposal.Source)

		when := now.Add(48 * time.Hour)
		_, err = svc.CreateItem(ctx, agent, CreateItemInput{Format: FormatLongPost, Title: "later", CampaignID: c.ID})
		require.NoError(t, err)
		_, err = svc.CreateItem(ctx, agent, CreateItemInput{Format: FormatLongPost, Title: "dated", CampaignID: c.ID, ScheduledAt: &when})
		require.NoError(t, err)
		mail, err := svc.CreateItem(ctx, agent, CreateItemInput{
			Format: FormatEmail, Title: "Mail", BodyMD: "Hi",
			EmailTo: []string{"a@example.com"}, EmailSubject: "News",
		})
		require.NoError(t, err)

		d, err := svc.GetCampaign(ctx, person, GetCampaignInput{ID: c.ID})
		require.NoError(t, err)
		require.Len(t, d.Items, 2)
		assert.Equal(t, "dated", d.Items[0].Title, "scheduled first")

		mail, err = svc.UpdateItem(ctx, person, UpdateItemInput{ID: mail.ID, ExpectedRevision: mail.Revision, Status: ptr(ItemApproved)})
		require.NoError(t, err)
		sent, err := svc.SendItemEmail(ctx, agent, SendItemEmailInput{ItemID: mail.ID, ExpectedRevision: mail.Revision, ApprovalHash: ApprovalHash(mail), Run: EmailRun{RunID: "run"}})
		require.NoError(t, err)
		assert.Equal(t, ItemSent, sent.Status)
		assert.Equal(t, "gmail-pg", sent.GmailMessageID)
		assert.Equal(t, mail.Revision+1, sent.Revision, "the hold kept the revision; the record advanced it")
		_, err = svc.SendItemEmail(ctx, agent, SendItemEmailInput{ItemID: mail.ID, ExpectedRevision: mail.Revision, ApprovalHash: ApprovalHash(mail), Run: EmailRun{RunID: "run"}})
		require.ErrorIs(t, err, ErrAlreadySent)
		assert.Equal(t, 1, em.CallCount("Send"))

		pos, err := svc.UpdatePositioning(ctx, person, UpdatePositioningInput{PositioningMD: "p", Audiences: []string{"devs"}})
		require.NoError(t, err)
		assert.Equal(t, int32(1), pos.Revision)
		_, err = svc.UpdatePositioning(ctx, agent, UpdatePositioningInput{ExpectedRevision: 1, PositioningMD: "p2"})
		require.ErrorIs(t, err, ErrPersonWritten, "a person's fields wait for their yes")
		pos, err = svc.UpdatePositioning(ctx, agent, UpdatePositioningInput{ExpectedRevision: 1, PositioningMD: "p2", ConfirmedByPerson: true})
		require.NoError(t, err)
		assert.Equal(t, int32(2), pos.Revision)
		assert.Empty(t, pos.Audiences)
		assert.Equal(t, WrittenByAgent, pos.UpdatedByKind)

		revs, err := svc.ListPositioningRevisions(ctx, person, ListPositioningRevisionsInput{})
		require.NoError(t, err)
		require.Len(t, revs.Revisions, 2)
		assert.Equal(t, int32(2), revs.Revisions[0].Revision, "newest first")
		assert.Equal(t, WrittenByAgent, revs.Revisions[0].ActorKind)
		assert.Equal(t, []string{"devs"}, revs.Revisions[1].Audiences, "a revision is the whole record")
		pos, err = svc.RestorePositioningRevision(ctx, person, RestorePositioningRevisionInput{Revision: 1, ExpectedRevision: 2})
		require.NoError(t, err)
		assert.Equal(t, int32(3), pos.Revision, "a restore writes a new revision")
		assert.Equal(t, "p", pos.PositioningMD)
		assert.Equal(t, WrittenByPerson, pos.UpdatedByKind)
		revs, err = svc.ListPositioningRevisions(ctx, person, ListPositioningRevisionsInput{})
		require.NoError(t, err)
		require.Len(t, revs.Revisions, 3)
		assert.Equal(t, int32(1), revs.Revisions[0].RestoredFromRevision)
	})

	t.Run("a SOURCED claim carries its evidence, at the table too", func(t *testing.T) {
		mk := func(text, excerpt string) error {
			return st.CreateClaim(ctx, &store.GtmClaim{
				OrgID: orgA, Text: text, Category: string(ClaimCapability), Status: string(ClaimSourced),
				SourceURL: "https://docs.example.com/limits", SourceKind: string(ClaimSourceDocs), Excerpt: excerpt,
				CreatedByKind: string(WrittenByAgent), Revision: 1, CreatedAt: now, UpdatedAt: now,
			})
		}
		var ve *ValidationError
		require.ErrorAs(t, mk("sourced without excerpt", "  "), &ve)
		assert.Equal(t, store.GtmClaimConstraintSourcedHasEvidence, ve.Field)
		require.NoError(t, mk("sourced with excerpt", "Uploads up to 5 GB."))
	})

	t.Run("who added a claim never changes, whatever an update sends", func(t *testing.T) {
		c := &store.GtmClaim{
			OrgID: orgB, Text: "added by an agent", Category: string(ClaimCapability), Status: string(ClaimUnverified),
			SourceKind: string(ClaimSourceNone), CreatedByKind: string(WrittenByAgent), Revision: 1, CreatedAt: now, UpdatedAt: now,
		}
		require.NoError(t, st.CreateClaim(ctx, c))
		upd := *c
		upd.CreatedByKind = string(WrittenByPerson)
		upd.Notes = "edited"
		require.NoError(t, st.UpdateClaim(ctx, &upd, 1))
		got, err := st.GetClaim(ctx, orgB, c.ID)
		require.NoError(t, err)
		assert.Equal(t, "edited", got.Notes)
		assert.Equal(t, string(WrittenByAgent), got.CreatedByKind, "created_by_kind is not an update column")
	})

	t.Run("who verified a claim and how round-trip, paired", func(t *testing.T) {
		c := &store.GtmClaim{
			OrgID: orgB, Text: "verified by an agent", Category: string(ClaimCapability), Status: string(ClaimUnverified),
			SourceKind: string(ClaimSourceNone), CreatedByKind: string(WrittenByAgent), Revision: 1, CreatedAt: now, UpdatedAt: now,
		}
		require.NoError(t, st.CreateClaim(ctx, c))
		upd := *c
		upd.Status, upd.SourceURL, upd.SourceKind, upd.Excerpt = string(ClaimVerified), "https://docs.example.com/sso", string(ClaimSourceDocs), "Supports SAML single sign-on"
		upd.VerifiedBy, upd.VerifiedAt = "u", &now
		upd.VerifiedByKind, upd.VerificationMethod = string(WrittenByAgent), string(VerifiedQuoteFound)
		require.NoError(t, st.UpdateClaim(ctx, &upd, 1))
		got, err := st.GetClaim(ctx, orgB, c.ID)
		require.NoError(t, err)
		assert.Equal(t, string(WrittenByAgent), got.VerifiedByKind)
		assert.Equal(t, string(VerifiedQuoteFound), got.VerificationMethod)

		bad := *got
		bad.VerificationMethod = string(VerifiedByPerson)
		require.Error(t, st.UpdateClaim(ctx, &bad, got.Revision), "an agent's verification is never PERSON")
	})

	t.Run("first-party sources round-trip, revision-checked", func(t *testing.T) {
		_, err := st.GetFirstPartySources(ctx, orgB)
		require.ErrorIs(t, err, ErrNotFound)
		row := &store.GtmFirstPartySource{OrgID: orgB, Domains: []string{"acme.dev"}, Repos: []string{"github.com/acme/"}, UpdatedBy: "u", UpdatedByKind: string(WrittenByPerson), Revision: 1, UpdatedAt: now}
		require.NoError(t, st.CreateFirstPartySources(ctx, row))
		require.ErrorIs(t, st.CreateFirstPartySources(ctx, row), ErrRevisionConflict, "one row per org")
		row.Domains = []string{"acme.dev", "acme.io"}
		row.UpdatedByKind, row.UpdatedChatID, row.ConfirmedByPerson = string(WrittenByAgent), "chat-1", true
		row.DomainsWrittenBy = string(WrittenByAgent)
		row.ReposWrittenBy = string(WrittenByPerson)
		row.ProductNamesWrittenBy = string(WrittenByAgent)
		require.NoError(t, st.UpdateFirstPartySources(ctx, row, 1))
		require.ErrorIs(t, st.UpdateFirstPartySources(ctx, row, 1), ErrRevisionConflict)
		got, err := st.GetFirstPartySources(ctx, orgB)
		require.NoError(t, err)
		assert.Equal(t, int32(2), got.Revision)
		assert.Equal(t, []string{"acme.dev", "acme.io"}, got.Domains)
		assert.Equal(t, []string{"github.com/acme/"}, got.Repos)
		assert.Equal(t, string(WrittenByAgent), got.DomainsWrittenBy)
		assert.Equal(t, string(WrittenByPerson), got.ReposWrittenBy)
		assert.Equal(t, string(WrittenByAgent), got.ProductNamesWrittenBy)
		assert.Equal(t, string(WrittenByAgent), got.UpdatedByKind, "who wrote it is an update column")
		assert.Equal(t, "chat-1", got.UpdatedChatID)
		assert.True(t, got.ConfirmedByPerson)

		person := *got
		person.UpdatedByKind, person.ConfirmedByPerson = string(WrittenByPerson), false
		require.Error(t, st.UpdateFirstPartySources(ctx, &person, 2), "a person's row names no agent chat")
	})

	t.Run("pruning keeps the latest revisions and any a kept one restored", func(t *testing.T) {
		const org = "org-prune"
		for rev := int32(1); rev <= 6; rev++ {
			r := &store.GtmPositioningRevision{OrgID: org, Revision: rev, ActorKind: string(WrittenByPerson), ActorUserID: "u", CreatedAt: now}
			if rev == 5 {
				target := int32(1)
				r.RestoredFromRevision = &target
			}
			require.NoError(t, st.CreatePositioningRevision(ctx, r))
		}
		require.NoError(t, st.PrunePositioningRevisions(ctx, org, 3))
		rows, err := st.ListPositioningRevisions(ctx, org, 100, 0)
		require.NoError(t, err)
		var revs []int32
		for _, r := range rows {
			revs = append(revs, r.Revision)
		}
		assert.Equal(t, []int32{6, 5, 4, 1}, revs, "4-6 are the latest three; 5 restored 1")
	})

	t.Run("an org records a positioning revision once", func(t *testing.T) {
		mk := func(org string) error {
			return st.CreatePositioningRevision(ctx, &store.GtmPositioningRevision{
				OrgID: org, Revision: 7, ActorKind: string(WrittenByPerson), ActorUserID: "u", CreatedAt: now,
			})
		}
		require.NoError(t, mk(orgB))
		require.ErrorIs(t, mk(orgB), ErrRevisionConflict, "(org_id, revision) is unique: a lost write race")
		got, err := st.GetPositioningRevision(ctx, orgB, 7)
		require.NoError(t, err)
		assert.Equal(t, string(WrittenByPerson), got.ActorKind)
		_, err = st.GetPositioningRevision(ctx, orgA, 7)
		require.ErrorIs(t, err, ErrNotFound, "reads are org-scoped")
	})
}
