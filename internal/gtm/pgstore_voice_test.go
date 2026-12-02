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

// The voice tables over a migrated Postgres: a style guide is created once
// per scope and replaced at the revision read; an angle's status is a
// person's; proof facts and campaign picks link only rows of the same org;
// another org reads nothing; and the drafting brief reads it all back in
// order.
func TestPGStoreVoice(t *testing.T) {
	env := storetest.New(t)
	st := NewStore(env.ORM)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	svc := New(Deps{Store: st, Gate: allowGate(orgA, orgB)})
	personB := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}

	claim := func(org, text string) *store.GtmClaim {
		t.Helper()
		c := &store.GtmClaim{
			OrgID: org, Text: text, Category: string(ClaimCapability), Status: string(ClaimUnverified),
			SourceKind: string(ClaimSourceNone), Revision: 1, CreatedAt: now, UpdatedAt: now,
		}
		require.NoError(t, st.CreateClaim(ctx, c))
		return c
	}
	claimA := claim(orgA, "Runs on your own machines")
	claimB := claim(orgB, "Works offline")

	t.Run("a style guide: created once per scope, replaced at the revision read, a person's", func(t *testing.T) {
		in := UpdateStyleGuideInput{Scope: ScopeOrg, GuideMD: "Plain words. Short sentences."}
		_, err := svc.UpdateStyleGuide(ctx, agent, in)
		require.ErrorIs(t, err, ErrPersonOnly, "an agent proposes; a person writes")

		created, err := svc.UpdateStyleGuide(ctx, person, in)
		require.NoError(t, err)
		assert.True(t, created.Created)
		assert.Equal(t, int32(1), created.Guide.Revision)
		assert.Equal(t, person.UserID, created.Guide.CreatedBy)

		_, err = svc.UpdateStyleGuide(ctx, person, in)
		var rc *RevisionConflictError
		require.ErrorAs(t, err, &rc, "a second create of the scope")
		assert.Equal(t, int32(1), rc.Current)

		in.ExpectedRevision, in.GuideMD = 1, "Plain words."
		updated, err := svc.UpdateStyleGuide(ctx, person, in)
		require.NoError(t, err)
		assert.False(t, updated.Created)
		assert.Equal(t, int32(2), updated.Guide.Revision)
		assert.Equal(t, "Plain words.", updated.Guide.GuideMD)
		_, err = svc.UpdateStyleGuide(ctx, person, in)
		require.ErrorAs(t, err, &rc, "a stale revision")
		assert.Equal(t, int32(2), rc.Current)

		row, err := st.GetStyleGuide(ctx, orgA, ScopeOrg, "")
		require.NoError(t, err)
		err = st.CreateStyleGuide(ctx, &store.GtmStyleGuide{
			ID: "dup", OrgID: orgA, Scope: string(ScopeOrg), Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now,
		})
		require.ErrorIs(t, err, ErrRevisionConflict, "the table holds one guide per scope")
		row.Revision = 7
		require.ErrorIs(t, st.UpdateStyleGuide(ctx, row, 7), ErrRevisionConflict, "the store's revision check")

		err = st.CreateStyleGuide(ctx, &store.GtmStyleGuide{
			ID: "bad-ref", OrgID: orgA, Scope: string(ScopeFormat), ScopeRef: "BLOG", Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now,
		})
		var ve *ValidationError
		require.ErrorAs(t, err, &ve, "a FORMAT guide names a format")
		assert.Equal(t, store.GtmStyleGuideConstraintScopeRefShape, ve.Field)

		_, err = svc.UpdateStyleGuide(ctx, person, UpdateStyleGuideInput{Scope: ScopeChannel, ScopeRef: "no-such-channel", GuideMD: "x"})
		var link *LinkError
		require.ErrorAs(t, err, &link, "a CHANNEL guide names a channel of the org")

		guides, err := svc.GetStyleGuides(ctx, personB, GetStyleGuidesInput{})
		require.NoError(t, err)
		assert.Empty(t, guides, "org B has none of org A's guides")
	})

	var angle Angle
	t.Run("an angle: an agent drafts it, a person activates it, and then only a person edits it", func(t *testing.T) {
		_, err := svc.CreateAngle(ctx, agent, CreateAngleInput{Key: "own-infra", Name: "Own infra", Status: AngleActive})
		require.ErrorIs(t, err, ErrPersonOnly)

		angle, err = svc.CreateAngle(ctx, agent, CreateAngleInput{
			Key: "own-infra", Name: "Own infra", AudienceMD: "Platform teams.",
			KeyPoints: []string{"Your machines"}, Dos: []string{"Be concrete"}, Donts: []string{"No hype"},
			ClaimIDs: []string{claimA.ID},
		})
		require.NoError(t, err)
		assert.Equal(t, AngleDraft, angle.Status)
		assert.Equal(t, AngleSourceAgent, angle.Source)
		require.Len(t, angle.Proofs, 1)
		assert.Equal(t, AngleProof{ClaimID: claimA.ID, Text: claimA.Text, Status: ClaimUnverified}, angle.Proofs[0])

		_, err = svc.CreateAngle(ctx, person, CreateAngleInput{Key: "own-infra", Name: "Again"})
		require.ErrorIs(t, err, ErrAngleExists)

		edited, err := svc.UpdateAngle(ctx, agent, UpdateAngleInput{ID: angle.ID, ExpectedRevision: angle.Revision, Name: ptr("Own infrastructure")})
		require.NoError(t, err, "an agent edits a DRAFT")
		_, err = svc.UpdateAngle(ctx, agent, UpdateAngleInput{ID: angle.ID, ExpectedRevision: edited.Revision, Status: ptr(AngleActive)})
		require.ErrorIs(t, err, ErrPersonOnly, "an agent never activates")

		active, err := svc.UpdateAngle(ctx, person, UpdateAngleInput{ID: angle.ID, ExpectedRevision: edited.Revision, Status: ptr(AngleActive)})
		require.NoError(t, err)
		assert.Equal(t, AngleActive, active.Status)
		_, err = svc.UpdateAngle(ctx, agent, UpdateAngleInput{ID: angle.ID, ExpectedRevision: active.Revision, Name: ptr("x")})
		require.ErrorIs(t, err, ErrPersonOnly, "an ACTIVE angle is a person's to edit")

		_, err = svc.UpdateAngle(ctx, person, UpdateAngleInput{ID: angle.ID, ExpectedRevision: edited.Revision, Name: ptr("stale")})
		var rc *RevisionConflictError
		require.ErrorAs(t, err, &rc)
		assert.Equal(t, active.Revision, rc.Current)

		cleared, err := svc.UpdateAngle(ctx, person, UpdateAngleInput{ID: angle.ID, ExpectedRevision: active.Revision, ClaimIDs: &[]string{}, KeyPoints: &[]string{}})
		require.NoError(t, err)
		assert.Empty(t, cleared.Proofs)
		assert.Empty(t, cleared.KeyPoints)
		assert.Equal(t, []string{"Be concrete"}, cleared.Dos, "unset is left alone")
		angle, err = svc.UpdateAngle(ctx, person, UpdateAngleInput{ID: angle.ID, ExpectedRevision: cleared.Revision, ClaimIDs: &[]string{claimA.ID}})
		require.NoError(t, err)
		require.Len(t, angle.Proofs, 1)

		row, err := st.GetAngle(ctx, orgA, angle.ID)
		require.NoError(t, err)
		row.KeyPoints = []string{""}
		var ve *ValidationError
		require.ErrorAs(t, st.UpdateAngle(ctx, row, row.Revision), &ve, "the table refuses an empty line")
		assert.Equal(t, store.GtmAngleConstraintKeyPointsLines, ve.Field)
	})

	t.Run("proof facts and picks link rows of the same org only", func(t *testing.T) {
		_, err := svc.UpdateAngle(ctx, person, UpdateAngleInput{ID: angle.ID, ExpectedRevision: angle.Revision, ClaimIDs: &[]string{claimB.ID}})
		var link *LinkError
		require.ErrorAs(t, err, &link, "org B's claim")
		assert.Equal(t, "claim_ids", link.Field)

		err = st.InTx(ctx, func(ctx context.Context) error {
			return st.ReplaceAngleClaims(ctx, orgA, angle.ID, []*store.GtmAngleClaim{{
				ID: "cross-claim", OrgID: orgA, AngleID: angle.ID, ClaimID: claimB.ID, Position: 1, CreatedBy: "u", CreatedAt: now,
			}})
		})
		require.ErrorAs(t, err, &link, "the composite foreign key to gtm_claims")
		assert.Equal(t, "claim_ids", link.Field)

		err = st.InTx(ctx, func(ctx context.Context) error {
			return st.ReplaceAngleClaims(ctx, orgB, angle.ID, []*store.GtmAngleClaim{{
				ID: "cross-angle", OrgID: orgB, AngleID: angle.ID, ClaimID: claimB.ID, Position: 1, CreatedBy: "u", CreatedAt: now,
			}})
		})
		require.ErrorAs(t, err, &link, "the composite foreign key to gtm_angles")
		assert.Equal(t, "angle_id", link.Field)

		sb := &store.GtmStrategy{OrgID: orgB, Name: "B", Status: string(StrategyProposed), Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now}
		require.NoError(t, st.CreateStrategy(ctx, sb))
		cb := &store.GtmCampaign{OrgID: orgB, Name: "B", Status: string(CampaignDraft), StrategyID: &sb.ID, Revision: 1, CreatedAt: now, UpdatedAt: now}
		require.NoError(t, st.CreateCampaign(ctx, cb))
		err = st.CreateCampaignAngle(ctx, &store.GtmCampaignAngle{
			ID: "cross-pick", OrgID: orgB, CampaignID: cb.ID, AngleID: angle.ID, Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now,
		})
		require.ErrorAs(t, err, &link, "org B's campaign cannot pick org A's angle")
		assert.Equal(t, "angle_id", link.Field)

		err = st.CreateItem(ctx, &store.GtmItem{
			OrgID: orgB, Format: string(FormatLongPost), Title: "x", Status: string(ItemDraft), AngleID: &angle.ID,
			Revision: 1, CreatedAt: now, UpdatedAt: now,
		})
		require.ErrorAs(t, err, &link, "gtm_items.angle_id is a same-org link")
		assert.Equal(t, "angle_id", link.Field)
	})

	t.Run("another org cannot see or touch org A's angles", func(t *testing.T) {
		_, err := svc.GetAngle(ctx, personB, GetAngleInput{ID: angle.ID})
		require.ErrorIs(t, err, ErrNotFound)
		_, err = svc.UpdateAngle(ctx, personB, UpdateAngleInput{ID: angle.ID, ExpectedRevision: angle.Revision, Name: ptr("x")})
		require.ErrorIs(t, err, ErrNotFound)
		list, err := svc.ListAngles(ctx, personB, ListAnglesInput{})
		require.NoError(t, err)
		assert.Empty(t, list)
		_, err = svc.UpdateStyleGuide(ctx, personB, UpdateStyleGuideInput{Scope: ScopeAngle, ScopeRef: angle.ID, GuideMD: "x"})
		var link *LinkError
		require.ErrorAs(t, err, &link, "an ANGLE guide names an angle of the org")
		_, err = svc.GetDraftingBrief(ctx, Actor{UserID: "u-c", OrgID: "org-c", Kind: ActorPerson}, GetDraftingBriefInput{})
		require.ErrorIs(t, err, ErrNotFound, "the gate first")
	})

	t.Run("the brief reads the guides in order, the item's angle over the campaign's", func(t *testing.T) {
		strategy, err := svc.CreateStrategy(ctx, person, CreateStrategyInput{Name: "Grow"})
		require.NoError(t, err)
		ch, err := svc.CreateChannel(ctx, person, CreateChannelInput{Key: "blog-x", Name: "Blog", Mode: ChannelManual, ManualInstructionsMD: "Open a PR."})
		require.NoError(t, err)
		c, err := svc.CreateCampaign(ctx, person, CreateCampaignInput{
			Name: "Launch", StrategyID: strategy.ID, PlannedChannelIDs: []string{ch.ID}, PlannedFormats: []ItemFormat{FormatLongPost},
		})
		require.NoError(t, err)
		other, err := svc.CreateAngle(ctx, person, CreateAngleInput{Key: "speed", Name: "Speed", Status: AngleActive})
		require.NoError(t, err)

		res, err := svc.SetCampaignDefaultAngle(ctx, agent, SetCampaignDefaultAngleInput{CampaignID: c.ID, AngleID: other.ID})
		require.NoError(t, err)
		require.NotNil(t, res.Angle, "an agent may pick while the campaign is a DRAFT")
		assert.Equal(t, int32(1), res.Revision)
		res, err = svc.SetCampaignDefaultAngle(ctx, person, SetCampaignDefaultAngleInput{CampaignID: c.ID, AngleID: angle.ID, ExpectedRevision: 1})
		require.NoError(t, err, "a second pick replaces the first")
		assert.Equal(t, angle.ID, res.Angle.ID)

		for scope, ref := range map[StyleScope]string{ScopeChannel: ch.ID, ScopeFormat: string(FormatLongPost), ScopeAngle: angle.ID} {
			_, err := svc.UpdateStyleGuide(ctx, person, UpdateStyleGuideInput{Scope: scope, ScopeRef: ref, GuideMD: string(scope) + " guide"})
			require.NoError(t, err)
		}
		_, err = svc.UpdatePositioning(ctx, person, UpdatePositioningInput{PositioningMD: "Agents that ship.", Audiences: []string{"Platform teams"}})
		require.NoError(t, err)

		cb, err := svc.GetCampaignBrief(ctx, agent, GetCampaignBriefInput{CampaignID: c.ID})
		require.NoError(t, err)
		assert.Equal(t, ch.ID, cb.ChannelID)
		assert.Equal(t, FormatLongPost, cb.Format)
		require.NotNil(t, cb.DefaultAngle)
		assert.Equal(t, angle.ID, cb.DefaultAngle.ID)
		b := cb.Brief
		var scopes []StyleScope
		for _, g := range b.Guides {
			scopes = append(scopes, g.Scope)
		}
		assert.Equal(t, []StyleScope{ScopeOrg, ScopeChannel, ScopeFormat, ScopeAngle}, scopes, "most specific last")
		assert.Equal(t, "Channel: Blog", b.Guides[1].Label)
		assert.Equal(t, AngleFromCampaign, b.AngleFrom)
		require.Len(t, b.Angle.Proofs, 1)
		assert.Equal(t, "Agents that ship.", b.PositioningMD)
		assert.Equal(t, "Open a PR.", b.Channel.ManualInstructionsMD)
		assert.Nil(t, b.SuppressedCount, "no BriefLimits wired: left out")
		assert.Equal(t, briefNote, b.Note)

		item := &store.GtmItem{
			OrgID: orgA, CampaignID: &c.ID, Format: string(FormatShortPost), Title: "Teaser", Status: string(ItemDraft),
			AngleID: &other.ID, Revision: 1, CreatedAt: now, UpdatedAt: now,
		}
		require.NoError(t, st.CreateItem(ctx, item))
		b, err = svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{ItemID: item.ID})
		require.NoError(t, err)
		assert.Equal(t, AngleFromItem, b.AngleFrom)
		assert.Equal(t, other.ID, b.Angle.ID)
		assert.Equal(t, FormatShortPost, b.Format)
		assert.Len(t, b.Guides, 1, "only the ORG guide applies to a short post under speed")

		_, err = svc.UpdateAngle(ctx, person, UpdateAngleInput{ID: other.ID, ExpectedRevision: other.Revision, Status: ptr(AngleArchived)})
		require.NoError(t, err)
		b, err = svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{ItemID: item.ID})
		require.NoError(t, err)
		assert.Nil(t, b.Angle, "an archived angle is not drafted under")
		assert.Equal(t, angleNotActive, b.AngleNote)
		_, err = svc.SetCampaignDefaultAngle(ctx, person, SetCampaignDefaultAngleInput{CampaignID: c.ID, AngleID: other.ID, ExpectedRevision: 2})
		require.ErrorIs(t, err, ErrAngleArchived)

		_, err = svc.SetCampaignDefaultAngle(ctx, person, SetCampaignDefaultAngleInput{CampaignID: c.ID, ExpectedRevision: 2})
		require.NoError(t, err, "an empty angle clears the pick")
		b, err = svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{CampaignID: c.ID})
		require.NoError(t, err)
		assert.Nil(t, b.Angle)

		_, err = svc.GetDraftingBrief(ctx, personB, GetDraftingBriefInput{CampaignID: c.ID})
		require.ErrorIs(t, err, ErrNotFound, "org B cannot brief on org A's campaign")
		_, err = svc.SetCampaignDefaultAngle(ctx, personB, SetCampaignDefaultAngleInput{CampaignID: c.ID})
		require.ErrorIs(t, err, ErrNotFound)
		_, err = svc.GetCampaignDefaultAngle(ctx, personB, GetCampaignDefaultAngleInput{CampaignID: c.ID})
		require.ErrorIs(t, err, ErrNotFound)

		list, err := svc.ListAngles(ctx, agent, ListAnglesInput{})
		require.NoError(t, err)
		var keys []string
		for _, a := range list {
			keys = append(keys, a.Key)
		}
		assert.Equal(t, []string{"own-infra", "speed"}, keys, "by key")
	})

	t.Run("a campaign's default angle: an agent's while it is a DRAFT, revision-checked, ACTIVE-only once it is live", func(t *testing.T) {
		strategy, err := svc.CreateStrategy(ctx, person, CreateStrategyInput{Name: "Setup"})
		require.NoError(t, err)
		c, err := svc.CreateCampaign(ctx, agent, CreateCampaignInput{
			Name: "Outbound", StrategyID: strategy.ID, TemplateKey: TemplateOutreach, DirectionMD: "ML teams first.",
		})
		require.NoError(t, err)
		require.Equal(t, CampaignDraft, c.Status)
		draftAngle, err := svc.CreateAngle(ctx, agent, CreateAngleInput{Key: "setup-draft", Name: "Setup draft"})
		require.NoError(t, err)

		set, err := svc.SetCampaignDefaultAngle(ctx, agent, SetCampaignDefaultAngleInput{CampaignID: c.ID, AngleID: draftAngle.ID})
		require.NoError(t, err, "an agent sets up a DRAFT campaign")
		assert.Equal(t, int32(1), set.Revision)
		b, err := svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{CampaignID: c.ID})
		require.NoError(t, err)
		require.NotNil(t, b.Angle, "a DRAFT campaign drafts under a DRAFT angle")
		assert.Equal(t, draftAngle.ID, b.Angle.ID)
		assert.Empty(t, b.AngleNote)

		_, err = svc.SetCampaignDefaultAngle(ctx, person, SetCampaignDefaultAngleInput{CampaignID: c.ID, AngleID: angle.ID})
		var rc *RevisionConflictError
		require.ErrorAs(t, err, &rc, "a writer that read no pick, after another set one")
		assert.Equal(t, int32(1), rc.Current)
		_, err = svc.SetCampaignDefaultAngle(ctx, person, SetCampaignDefaultAngleInput{CampaignID: c.ID, ExpectedRevision: 5})
		require.ErrorAs(t, err, &rc, "a clear at a stale revision")

		live, err := svc.UpdateCampaign(ctx, person, UpdateCampaignInput{ID: c.ID, ExpectedRevision: c.Revision, Status: ptr(CampaignActive)})
		require.NoError(t, err)
		// The bypass N5 closed: an agent cannot take a live campaign back to
		// DRAFT to repoint its angle, then make it live again.
		_, err = svc.UpdateCampaign(ctx, agent, UpdateCampaignInput{ID: c.ID, ExpectedRevision: live.Revision, Status: ptr(CampaignDraft)})
		require.ErrorIs(t, err, ErrPersonOnly, "an agent never changes a campaign's status")

		cb, err := svc.GetCampaignBrief(ctx, agent, GetCampaignBriefInput{CampaignID: c.ID})
		require.NoError(t, err)
		require.NotNil(t, cb.Direction, "the direction, with who wrote it and when")
		assert.Equal(t, "ML teams first.", cb.Direction.Markdown)
		assert.Equal(t, agent.UserID, cb.Direction.UpdatedBy)
		assert.Equal(t, ActorAgent, cb.Direction.UpdatedByKind)
		require.NotNil(t, cb.Direction.UpdatedAt)
		require.Len(t, cb.Steps, 11, "the campaign's checklist, from its template")
		assert.Equal(t, int32(1), cb.Steps[0].Position)

		b, err = svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{CampaignID: c.ID})
		require.NoError(t, err)
		assert.Nil(t, b.Angle, "a live campaign serves only an ACTIVE angle")
		assert.Empty(t, b.AngleFrom)
		assert.Equal(t, angleNotActive, b.AngleNote)

		_, err = svc.SetCampaignDefaultAngle(ctx, agent, SetCampaignDefaultAngleInput{CampaignID: c.ID, AngleID: angle.ID, ExpectedRevision: 1})
		require.ErrorIs(t, err, ErrPersonOnly, "an agent cannot repoint a live campaign")
		_, err = svc.SetCampaignDefaultAngle(ctx, agent, SetCampaignDefaultAngleInput{CampaignID: c.ID, ExpectedRevision: 1})
		require.ErrorIs(t, err, ErrPersonOnly, "nor clear it")

		set, err = svc.SetCampaignDefaultAngle(ctx, person, SetCampaignDefaultAngleInput{CampaignID: c.ID, AngleID: angle.ID, ExpectedRevision: 1})
		require.NoError(t, err, "a person may at any time")
		assert.Equal(t, int32(2), set.Revision)
		got, err := svc.GetCampaignDefaultAngle(ctx, agent, GetCampaignDefaultAngleInput{CampaignID: c.ID})
		require.NoError(t, err)
		assert.Equal(t, angle.ID, got.Angle.ID)
		assert.Equal(t, int32(2), got.Revision)
		b, err = svc.GetDraftingBrief(ctx, agent, GetDraftingBriefInput{CampaignID: c.ID})
		require.NoError(t, err)
		require.NotNil(t, b.Angle, "an ACTIVE angle is served")

		_, err = svc.SetCampaignDefaultAngle(ctx, person, SetCampaignDefaultAngleInput{CampaignID: c.ID, ExpectedRevision: 2})
		require.NoError(t, err)
		got, err = svc.GetCampaignDefaultAngle(ctx, agent, GetCampaignDefaultAngleInput{CampaignID: c.ID})
		require.NoError(t, err)
		assert.Nil(t, got.Angle)
		assert.Equal(t, int32(3), got.Revision)
		set, err = svc.SetCampaignDefaultAngle(ctx, person, SetCampaignDefaultAngleInput{CampaignID: c.ID, AngleID: angle.ID, ExpectedRevision: got.Revision})
		require.NoError(t, err)
		assert.Equal(t, int32(4), set.Revision)
		_, err = svc.SetCampaignDefaultAngle(ctx, person, SetCampaignDefaultAngleInput{CampaignID: c.ID, AngleID: draftAngle.ID, ExpectedRevision: 1})
		require.ErrorAs(t, err, &rc, "the original revision stays stale after clear and recreate")
		assert.Equal(t, int32(4), rc.Current)
		_, err = svc.SetCampaignDefaultAngle(ctx, person, SetCampaignDefaultAngleInput{CampaignID: c.ID, ExpectedRevision: 1})
		require.ErrorAs(t, err, &rc, "a stale clear also conflicts after recreation")

		require.NoError(t, st.DeleteCampaignAngle(ctx, orgA, c.ID, "", 4))

		row := &store.GtmCampaignAngle{ID: "race", OrgID: orgA, CampaignID: c.ID, AngleID: angle.ID, Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now}
		require.NoError(t, st.CreateCampaignAngle(ctx, row))
		row.ID = "race-2"
		require.ErrorIs(t, st.CreateCampaignAngle(ctx, row), ErrRevisionConflict, "one pick per (campaign, segment)")
		row.ID = "race"
		require.ErrorIs(t, st.UpdateCampaignAngle(ctx, row, 4), ErrRevisionConflict)
		require.ErrorIs(t, st.DeleteCampaignAngle(ctx, orgA, c.ID, "", 4), ErrRevisionConflict)
		require.NoError(t, st.DeleteCampaignAngle(ctx, orgA, c.ID, "", 1))
	})
}
