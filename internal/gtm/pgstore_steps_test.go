// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// The campaign steps tables over a migrated Postgres: the template seed runs
// once per org, a template applies to a campaign, writes are
// revision-checked, a reorder passes steps through each other's positions,
// another org's rows are absent, and the CHECKs and composite foreign key
// come back as the package's errors.
func TestPGStoreSteps(t *testing.T) {
	env := storetest.New(t)
	st := NewStore(env.ORM)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	svc := New(Deps{Store: st, Gate: allowGate(orgA, orgB)})
	personB := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}

	strategy, err := svc.CreateStrategy(ctx, person, CreateStrategyInput{Name: "Grow"})
	require.NoError(t, err)

	t.Run("templates are seeded on first use, once per org", func(t *testing.T) {
		n, err := st.CountCampaignTemplates(ctx, orgA)
		require.NoError(t, err)
		require.Zero(t, n)
		res, err := svc.ListCampaignTemplates(ctx, agent)
		require.NoError(t, err)
		require.Len(t, res.Templates, len(DefaultCampaignTemplates()))
		outreach := res.Templates[1]
		assert.Equal(t, TemplateOutreach, outreach.Key)
		require.Len(t, outreach.Steps, 11)
		assert.Equal(t, TemplateStep{Title: "Send", Kind: StepKindSend}, outreach.Steps[6], "steps round-trip through JSONB")
		assert.Equal(t, []ItemFormat{FormatColdOutreach}, outreach.DefaultFormats)

		_, err = svc.ListCampaignTemplates(ctx, agent)
		require.NoError(t, err)
		rows, err := st.ListCampaignTemplates(ctx, orgA, MaxCampaignTemplates)
		require.NoError(t, err)
		require.Len(t, rows, 2)
		require.NoError(t, st.InTx(ctx, func(ctx context.Context) error { return st.SeedCampaignTemplates(ctx, rows) }), "a re-seed skips held keys")
		n, err = st.CountCampaignTemplates(ctx, orgA)
		require.NoError(t, err)
		assert.Equal(t, int64(2), n)
		n, err = st.CountCampaignTemplates(ctx, orgB)
		require.NoError(t, err)
		assert.Zero(t, n, "org B is seeded on its own first use")
	})

	t.Run("a person's template: create, conflict on a held key, update at the revision read", func(t *testing.T) {
		in := UpsertCampaignTemplateInput{Key: "webinar", Name: "Webinar", Steps: []TemplateStep{{Title: "Invite", Kind: StepKindSend, DescriptionMD: "Who"}}}
		created, err := svc.UpsertCampaignTemplate(ctx, person, in)
		require.NoError(t, err)
		require.True(t, created.Created)
		_, err = svc.UpsertCampaignTemplate(ctx, person, in)
		var rc *RevisionConflictError
		require.ErrorAs(t, err, &rc)
		in.ExpectedRevision, in.Name = 1, "Webinar v2"
		updated, err := svc.UpsertCampaignTemplate(ctx, person, in)
		require.NoError(t, err)
		assert.Equal(t, int32(2), updated.Template.Revision)
		assert.Equal(t, "Webinar v2", updated.Template.Name)
		_, err = svc.UpsertCampaignTemplate(ctx, person, in)
		require.ErrorAs(t, err, &rc, "the store's revision check")
		assert.Equal(t, int32(2), rc.Current)

		err = st.CreateCampaignTemplate(ctx, &store.GtmCampaignTemplate{
			ID: "dup", OrgID: orgA, Key: "webinar", Name: "x", Steps: json.RawMessage(`[{"title":"t","kind":"GTM_CAMPAIGN_STEP_KIND_CUSTOM"}]`),
			Source: string(CampaignTemplateSourcePerson), Revision: 1, CreatedBy: "u", CreatedAt: now, UpdatedAt: now,
		})
		require.ErrorIs(t, err, ErrRevisionConflict, "a key the org holds")
	})

	t.Run("the steps JSON is checked by the table", func(t *testing.T) {
		for name, steps := range map[string]string{
			"unknown kind":    `[{"title":"t","kind":"GTM_CAMPAIGN_STEP_KIND_NOPE"}]`,
			"no title":        `[{"kind":"GTM_CAMPAIGN_STEP_KIND_CUSTOM"}]`,
			"not an object":   `["x"]`,
			"nested array":    `[[{"title":"t","kind":"GTM_CAMPAIGN_STEP_KIND_CUSTOM"}]]`,
			"empty":           `[]`,
			"numeric title":   `[{"title":1,"kind":"GTM_CAMPAIGN_STEP_KIND_CUSTOM"}]`,
			"bad description": `[{"title":"t","kind":"GTM_CAMPAIGN_STEP_KIND_CUSTOM","description_md":3}]`,
		} {
			err := st.CreateCampaignTemplate(ctx, &store.GtmCampaignTemplate{
				ID: "shape-" + name, OrgID: orgA, Key: "shape", Name: "x", Steps: json.RawMessage(steps),
				Source: string(CampaignTemplateSourcePerson), Revision: 1, CreatedBy: "u", CreatedAt: now, UpdatedAt: now,
			})
			var ve *ValidationError
			require.ErrorAs(t, err, &ve, name)
		}
	})

	var campaignID string
	var steps []CampaignStep
	t.Run("a campaign created from a template gets its steps", func(t *testing.T) {
		c, err := svc.CreateCampaign(ctx, agent, CreateCampaignInput{Name: "Outbound", StrategyID: strategy.ID, TemplateKey: TemplateOutreach, DirectionMD: "Start with ML teams."})
		require.NoError(t, err)
		campaignID = c.ID
		assert.Equal(t, "Start with ML teams.", c.DirectionMD)
		got, err := svc.GetCampaign(ctx, person, GetCampaignInput{ID: c.ID})
		require.NoError(t, err)
		assert.Equal(t, "Start with ML teams.", got.Campaign.DirectionMD, "direction_md round-trips")
		assert.Equal(t, agent.UserID, got.Campaign.DirectionUpdatedBy)
		assert.Equal(t, ActorKindNameAgent, got.Campaign.DirectionUpdatedByKind)
		require.NotNil(t, got.Campaign.DirectionUpdatedAt)

		_, err = svc.UpdateCampaign(ctx, person, UpdateCampaignInput{ID: c.ID, ExpectedRevision: got.Campaign.Revision, Status: ptr(CampaignActive)})
		require.NoError(t, err)
		active, err := svc.GetCampaign(ctx, person, GetCampaignInput{ID: c.ID})
		require.NoError(t, err)
		_, err = svc.UpdateCampaign(ctx, agent, UpdateCampaignInput{ID: c.ID, ExpectedRevision: active.Campaign.Revision, DirectionMD: ptr("x")})
		var po *PersonOnlyError
		require.ErrorAs(t, err, &po, "an agent may not change a live campaign's direction")
		edited, err := svc.UpdateCampaign(ctx, person, UpdateCampaignInput{ID: c.ID, ExpectedRevision: active.Campaign.Revision, DirectionMD: ptr("Fintech next.")})
		require.NoError(t, err)
		stored, err := svc.GetCampaign(ctx, person, GetCampaignInput{ID: c.ID})
		require.NoError(t, err)
		assert.Equal(t, edited.Revision, stored.Campaign.Revision)
		assert.Equal(t, "Fintech next.", stored.Campaign.DirectionMD)
		assert.Equal(t, person.UserID, stored.Campaign.DirectionUpdatedBy, "the audit columns are written")
		assert.Equal(t, ActorKindNamePerson, stored.Campaign.DirectionUpdatedByKind)

		// The table holds the stamp's shape too.
		for name, mutate := range map[string]func(*store.GtmCampaign){
			"an unknown kind":     func(r *store.GtmCampaign) { r.DirectionUpdatedByKind = "GTM_ACTOR_KIND_ROBOT" },
			"a kind with no time": func(r *store.GtmCampaign) { r.DirectionUpdatedAt = nil },
			"a time with no kind": func(r *store.GtmCampaign) { r.DirectionUpdatedByKind = "" },
		} {
			row, err := st.GetCampaign(ctx, orgA, c.ID)
			require.NoError(t, err)
			mutate(row)
			err = st.UpdateCampaign(ctx, row, row.Revision)
			var ve *ValidationError
			require.ErrorAs(t, err, &ve, name)
		}
		assert.Equal(t, []ItemFormat{FormatColdOutreach}, got.Campaign.PlannedFormats)

		steps, err = svc.ListCampaignSteps(ctx, agent, ListCampaignStepsInput{CampaignID: c.ID})
		require.NoError(t, err)
		require.Len(t, steps, 11)
		for i, s := range steps {
			assert.Equal(t, int32(i+1), s.Position)
			assert.Equal(t, StepTodo, s.Status)
		}
		_, err = svc.ApplyCampaignTemplate(ctx, person, ApplyCampaignTemplateInput{CampaignID: c.ID, TemplateKey: TemplateBlogPost})
		require.ErrorIs(t, err, ErrCampaignHasSteps)

		bare, err := svc.CreateCampaign(ctx, person, CreateCampaignInput{Name: "Blog", StrategyID: strategy.ID})
		require.NoError(t, err)
		applied, err := svc.ApplyCampaignTemplate(ctx, person, ApplyCampaignTemplateInput{CampaignID: bare.ID, TemplateKey: TemplateBlogPost})
		require.NoError(t, err)
		require.Len(t, applied, 9)
		assert.Equal(t, StepKindPublish, applied[4].Kind)
	})

	t.Run("a step update is revision-checked; DONE carries who and when", func(t *testing.T) {
		s := steps[0]
		done, err := svc.UpdateCampaignStep(ctx, agent, UpdateCampaignStepInput{ID: s.ID, ExpectedRevision: s.Revision, Status: ptr(StepDone), Note: ptr("Two segments")})
		require.NoError(t, err)
		assert.Equal(t, agent.UserID, done.DoneBy)
		require.NotNil(t, done.DoneAt)
		_, err = svc.UpdateCampaignStep(ctx, agent, UpdateCampaignStepInput{ID: s.ID, ExpectedRevision: s.Revision, Status: ptr(StepDoing)})
		var rc *RevisionConflictError
		require.ErrorAs(t, err, &rc)
		assert.Equal(t, s.Revision+1, rc.Current)

		row, err := st.GetCampaignStep(ctx, orgA, s.ID)
		require.NoError(t, err)
		row.DoneAt = nil
		err = st.UpdateCampaignStep(ctx, row, row.Revision)
		var ve *ValidationError
		require.ErrorAs(t, err, &ve)
		assert.Equal(t, store.GtmCampaignStepConstraintDoneHasRecord, ve.Field)
	})

	t.Run("a reorder moves every step in one transaction", func(t *testing.T) {
		cur, err := svc.ListCampaignSteps(ctx, person, ListCampaignStepsInput{CampaignID: campaignID})
		require.NoError(t, err)
		refs := make([]StepRef, 0, len(cur))
		for i := len(cur) - 1; i >= 0; i-- {
			refs = append(refs, StepRef{ID: cur[i].ID, ExpectedRevision: cur[i].Revision})
		}
		out, err := svc.ReorderCampaignSteps(ctx, person, ReorderCampaignStepsInput{CampaignID: campaignID, Steps: refs})
		require.NoError(t, err)
		require.Len(t, out, len(cur))
		assert.Equal(t, cur[len(cur)-1].ID, out[0].ID)
		assert.Equal(t, cur[0].ID, out[len(out)-1].ID)
		added, err := svc.AddCampaignStep(ctx, person, AddCampaignStepInput{CampaignID: campaignID, Title: "Retro", Kind: StepKindLearn})
		require.NoError(t, err)
		assert.Equal(t, int32(len(cur)+1), added.Position)
	})

	t.Run("another org cannot see or touch org A's campaign steps", func(t *testing.T) {
		_, err := svc.ListCampaignSteps(ctx, personB, ListCampaignStepsInput{CampaignID: campaignID})
		require.ErrorIs(t, err, ErrNotFound)
		_, err = svc.UpdateCampaignStep(ctx, personB, UpdateCampaignStepInput{ID: steps[1].ID, ExpectedRevision: steps[1].Revision, Status: ptr(StepDone)})
		require.ErrorIs(t, err, ErrNotFound)
		_, err = svc.ApplyCampaignTemplate(ctx, personB, ApplyCampaignTemplateInput{CampaignID: campaignID, TemplateKey: TemplateOutreach})
		require.ErrorIs(t, err, ErrNotFound)
		_, err = st.GetCampaignStep(ctx, orgB, steps[1].ID)
		require.ErrorIs(t, err, ErrNotFound, "reads are org-scoped")

		err = st.CreateCampaignSteps(ctx, []*store.GtmCampaignStep{{
			ID: "cross", OrgID: orgB, CampaignID: campaignID, Position: 99, Title: "x",
			Kind: string(StepKindCustom), Status: string(StepTodo), Revision: 1, CreatedBy: "u", UpdatedBy: "u", CreatedAt: now, UpdatedAt: now,
		}})
		var link *LinkError
		require.ErrorAs(t, err, &link, "the composite foreign key")
		assert.Equal(t, "campaign_id", link.Field)
	})
}
