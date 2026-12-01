// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/featuregate"
)

// stepsCampaign makes a campaign for a's org from the template key ("" for
// none) and returns it with its steps.
func (f *fixture) stepsCampaign(t *testing.T, a Actor, templateKey string) (Campaign, []CampaignStep) {
	t.Helper()
	c, err := f.svc.CreateCampaign(ctx(), a, CreateCampaignInput{Name: "Outbound", StrategyID: f.strategy(t, person), TemplateKey: templateKey})
	require.NoError(t, err)
	steps, err := f.svc.ListCampaignSteps(ctx(), a, ListCampaignStepsInput{CampaignID: c.ID})
	require.NoError(t, err)
	return c, steps
}

func stepByKind(t *testing.T, steps []CampaignStep, kind CampaignStepKind) CampaignStep {
	t.Helper()
	for _, s := range steps {
		if s.Kind == kind {
			return s
		}
	}
	t.Fatalf("no %s step", kind)
	return CampaignStep{}
}

// Every steps and templates method, called by an actor GTM refuses, is
// ErrNotFound and touches nothing behind the gate.
func TestStepsMethodsAreNotFoundWhenTheGateRefuses(t *testing.T) {
	methods := map[string]func(Service, Actor) error{
		"ListCampaignTemplates": func(s Service, a Actor) error { _, err := s.ListCampaignTemplates(ctx(), a); return err },
		"UpsertCampaignTemplate": func(s Service, a Actor) error {
			_, err := s.UpsertCampaignTemplate(ctx(), a, UpsertCampaignTemplateInput{Key: "k", Name: "n", Steps: []TemplateStep{{Title: "t", Kind: StepKindCustom}}})
			return err
		},
		"ApplyCampaignTemplate": func(s Service, a Actor) error {
			_, err := s.ApplyCampaignTemplate(ctx(), a, ApplyCampaignTemplateInput{CampaignID: "x", TemplateKey: TemplateOutreach})
			return err
		},
		"ListCampaignSteps": func(s Service, a Actor) error {
			_, err := s.ListCampaignSteps(ctx(), a, ListCampaignStepsInput{CampaignID: "x"})
			return err
		},
		"UpdateCampaignStep": func(s Service, a Actor) error {
			_, err := s.UpdateCampaignStep(ctx(), a, UpdateCampaignStepInput{ID: "x", ExpectedRevision: 1, Status: ptr(StepDone)})
			return err
		},
		"ReorderCampaignSteps": func(s Service, a Actor) error {
			_, err := s.ReorderCampaignSteps(ctx(), a, ReorderCampaignStepsInput{CampaignID: "x", Steps: []StepRef{{ID: "s", ExpectedRevision: 1}}})
			return err
		},
		"AddCampaignStep": func(s Service, a Actor) error {
			_, err := s.AddCampaignStep(ctx(), a, AddCampaignStepInput{CampaignID: "x", Title: "t"})
			return err
		},
	}
	refusals := map[string]struct {
		gate  Gate
		actor Actor
	}{
		"org not entitled": {allowGate("another-org"), person},
		"gate error": {&featuregate.MockGate{AllowedFunc: func(context.Context, featuregate.Feature, string, string) (bool, error) {
			return true, errors.New("outage")
		}}, person},
		"no gate":           {nil, agent},
		"actor without org": {allowGate(orgA), Actor{UserID: "u", Kind: ActorPerson}},
	}
	for name, r := range refusals {
		for method, call := range methods {
			t.Run(name+"/"+method, func(t *testing.T) {
				st := newFakeStore()
				svc := New(Deps{Store: st, Gate: r.gate})
				err := call(svc, r.actor)
				require.Error(t, err)
				assert.Equal(t, ErrNotFound, err, "the bare sentinel, byte for byte a missing row")
				assert.Nil(t, st.stepsS, "nothing behind the gate was touched (not even the seed)")
			})
		}
	}
}

func TestCampaignTemplates(t *testing.T) {
	t.Run("seeded once per org on first read", func(t *testing.T) {
		f := newFixture(t)
		res, err := f.svc.ListCampaignTemplates(ctx(), agent)
		require.NoError(t, err)
		require.Len(t, res.Templates, 2)
		assert.Equal(t, TemplateBlogPost, res.Templates[0].Key)
		outreach := res.Templates[1]
		assert.Equal(t, TemplateOutreach, outreach.Key)
		assert.Equal(t, CampaignTemplateSourceSeed, outreach.Source)
		assert.Empty(t, outreach.CreatedBy)
		require.Len(t, outreach.Steps, 11)
		assert.Equal(t, "Define angle and segments", outreach.Steps[0].Title)
		assert.Equal(t, StepKindLearn, outreach.Steps[10].Kind)
		assert.Equal(t, []ItemFormat{FormatColdOutreach}, outreach.DefaultFormats)
		_, err = f.svc.ListCampaignTemplates(ctx(), agent)
		require.NoError(t, err)
		assert.Equal(t, 1, f.store.st().seeds, "an org with templates is not seeded again")
	})

	t.Run("only a person upserts a template; a stale or missing revision conflicts", func(t *testing.T) {
		f := newFixture(t)
		in := UpsertCampaignTemplateInput{
			Key: "launch", Name: "Launch", Steps: []TemplateStep{{Title: "Announce", Kind: StepKindPublish}},
			DefaultFormats: []ItemFormat{FormatShortPost},
		}
		_, err := f.svc.UpsertCampaignTemplate(ctx(), agent, in)
		var po *PersonOnlyError
		require.ErrorAs(t, err, &po)

		created, err := f.svc.UpsertCampaignTemplate(ctx(), person, in)
		require.NoError(t, err)
		assert.True(t, created.Created)
		assert.Equal(t, CampaignTemplateSourcePerson, created.Template.Source)
		assert.Equal(t, person.UserID, created.Template.CreatedBy)

		_, err = f.svc.UpsertCampaignTemplate(ctx(), person, in)
		var rc *RevisionConflictError
		require.ErrorAs(t, err, &rc, "expected_revision 0 on a held key")
		assert.Equal(t, int32(1), rc.Current)

		in.ExpectedRevision, in.Name = 1, "Launch v2"
		updated, err := f.svc.UpsertCampaignTemplate(ctx(), person, in)
		require.NoError(t, err)
		assert.False(t, updated.Created)
		assert.Equal(t, int32(2), updated.Template.Revision)
		assert.Equal(t, "Launch v2", updated.Template.Name)

		_, err = f.svc.UpsertCampaignTemplate(ctx(), person, in)
		require.ErrorAs(t, err, &rc, "a stale revision")

		// The org holds its own template beside the seeded ones.
		res, err := f.svc.ListCampaignTemplates(ctx(), person)
		require.NoError(t, err)
		require.Len(t, res.Templates, 3)
	})

	t.Run("a template's shape is checked", func(t *testing.T) {
		f := newFixture(t)
		for name, in := range map[string]UpsertCampaignTemplateInput{
			"bad key":        {Key: "Bad Key", Name: "n", Steps: []TemplateStep{{Title: "t", Kind: StepKindCustom}}},
			"no steps":       {Key: "k", Name: "n"},
			"unknown kind":   {Key: "k", Name: "n", Steps: []TemplateStep{{Title: "t", Kind: "GTM_CAMPAIGN_STEP_KIND_NOPE"}}},
			"blank title":    {Key: "k", Name: "n", Steps: []TemplateStep{{Title: " ", Kind: StepKindCustom}}},
			"format twice":   {Key: "k", Name: "n", Steps: []TemplateStep{{Title: "t", Kind: StepKindCustom}}, DefaultFormats: []ItemFormat{FormatAd, FormatAd}},
			"unknown format": {Key: "k", Name: "n", Steps: []TemplateStep{{Title: "t", Kind: StepKindCustom}}, DefaultFormats: []ItemFormat{"GTM_ITEM_FORMAT_NOPE"}},
		} {
			_, err := f.svc.UpsertCampaignTemplate(ctx(), person, in)
			require.ErrorIs(t, err, ErrInvalidArgument, name)
		}
	})
}

func TestCampaignSteps(t *testing.T) {
	t.Run("a campaign created from a template starts with its steps and formats", func(t *testing.T) {
		f := newFixture(t)
		c, steps := f.stepsCampaign(t, agent, TemplateOutreach)
		require.Len(t, steps, 11)
		for i, s := range steps {
			assert.Equal(t, int32(i+1), s.Position)
			assert.Equal(t, StepTodo, s.Status)
			assert.Equal(t, agent.UserID, s.CreatedBy)
		}
		assert.Equal(t, []ItemFormat{FormatColdOutreach}, c.PlannedFormats, "the template's default formats")

		_, err := f.svc.ApplyCampaignTemplate(ctx(), agent, ApplyCampaignTemplateInput{CampaignID: c.ID, TemplateKey: TemplateBlogPost})
		require.ErrorIs(t, err, ErrCampaignHasSteps, "applying never replaces a checklist")

		_, err = f.svc.CreateCampaign(ctx(), person, CreateCampaignInput{Name: "x", StrategyID: f.strategy(t, person), TemplateKey: "no-such"})
		var link *LinkError
		require.ErrorAs(t, err, &link)
		assert.Equal(t, "template_key", link.Field)
	})

	t.Run("apply to a campaign with no steps; planned formats given win", func(t *testing.T) {
		f := newFixture(t)
		c, err := f.svc.CreateCampaign(ctx(), person, CreateCampaignInput{
			Name: "Post", StrategyID: f.strategy(t, person), PlannedFormats: []ItemFormat{FormatVideo}, TemplateKey: TemplateBlogPost,
		})
		require.NoError(t, err)
		assert.Equal(t, []ItemFormat{FormatVideo}, c.PlannedFormats)

		bare, steps := f.stepsCampaign(t, person, "")
		require.Empty(t, steps)
		applied, err := f.svc.ApplyCampaignTemplate(ctx(), agent, ApplyCampaignTemplateInput{CampaignID: bare.ID, TemplateKey: TemplateBlogPost})
		require.NoError(t, err)
		require.Len(t, applied, 9)
		assert.Equal(t, "Outline", applied[0].Title)
	})

	t.Run("an agent moves a step to DOING or DONE with a note, and nothing else", func(t *testing.T) {
		f := newFixture(t)
		_, steps := f.stepsCampaign(t, person, TemplateOutreach)
		s := steps[1]

		doing, err := f.svc.UpdateCampaignStep(ctx(), agent, UpdateCampaignStepInput{ID: s.ID, ExpectedRevision: s.Revision, Status: ptr(StepDoing), Note: ptr("10 of 40 found")})
		require.NoError(t, err)
		assert.Equal(t, StepDoing, doing.Status)
		assert.Equal(t, "10 of 40 found", doing.Note)
		assert.Empty(t, doing.DoneBy)

		done, err := f.svc.UpdateCampaignStep(ctx(), agent, UpdateCampaignStepInput{ID: s.ID, ExpectedRevision: doing.Revision, Status: ptr(StepDone)})
		require.NoError(t, err)
		assert.Equal(t, StepDone, done.Status)
		assert.Equal(t, agent.UserID, done.DoneBy)
		require.NotNil(t, done.DoneAt)
		assert.Equal(t, t0, *done.DoneAt)
		assert.Equal(t, "10 of 40 found", done.Note, "an unset note is left alone")

		var po *PersonOnlyError
		for name, in := range map[string]UpdateCampaignStepInput{
			"skip":   {Status: ptr(StepSkipped)},
			"reopen": {Status: ptr(StepTodo)},
			"title":  {Title: ptr("x")},
			"desc":   {DescriptionMD: ptr("x")},
			"kind":   {Kind: ptr(StepKindCRM)},
		} {
			in.ID, in.ExpectedRevision = s.ID, done.Revision
			_, err := f.svc.UpdateCampaignStep(ctx(), agent, in)
			require.ErrorAs(t, err, &po, name)
		}

		// A DONE step is a person's: an agent neither reopens it nor
		// touches its note, even moving it to DONE again.
		for name, in := range map[string]UpdateCampaignStepInput{
			"reopen DONE to DOING":   {Status: ptr(StepDoing)},
			"note on a DONE step":    {Note: ptr("actually 39")},
			"DONE again with a note": {Status: ptr(StepDone), Note: ptr("x")},
		} {
			in.ID, in.ExpectedRevision = s.ID, done.Revision
			_, err := f.svc.UpdateCampaignStep(ctx(), agent, in)
			require.ErrorAs(t, err, &po, name)
		}

		reopened, err := f.svc.UpdateCampaignStep(ctx(), person, UpdateCampaignStepInput{
			ID: s.ID, ExpectedRevision: done.Revision, Status: ptr(StepTodo), Title: ptr("Find 40 companies"),
		})
		require.NoError(t, err)
		assert.Equal(t, StepTodo, reopened.Status)
		assert.Empty(t, reopened.DoneBy)
		assert.Nil(t, reopened.DoneAt)
		assert.Equal(t, person.UserID, reopened.UpdatedBy)

		// A SKIPPED step is a person's too: an agent cannot un-skip it,
		// finish it or note it.
		skip := steps[2]
		skipped, err := f.svc.UpdateCampaignStep(ctx(), person, UpdateCampaignStepInput{ID: skip.ID, ExpectedRevision: skip.Revision, Status: ptr(StepSkipped)})
		require.NoError(t, err)
		for name, in := range map[string]UpdateCampaignStepInput{
			"un-skip to DOING":       {Status: ptr(StepDoing)},
			"un-skip to DONE":        {Status: ptr(StepDone)},
			"note on a SKIPPED step": {Note: ptr("x")},
		} {
			in.ID, in.ExpectedRevision = skip.ID, skipped.Revision
			_, err := f.svc.UpdateCampaignStep(ctx(), agent, in)
			require.ErrorAs(t, err, &po, name)
		}

		// TODO -> DONE directly, and a note on a TODO step, are the agent's.
		todo := steps[3]
		noted, err := f.svc.UpdateCampaignStep(ctx(), agent, UpdateCampaignStepInput{ID: todo.ID, ExpectedRevision: todo.Revision, Note: ptr("starting soon")})
		require.NoError(t, err)
		assert.Equal(t, StepTodo, noted.Status)
		finished, err := f.svc.UpdateCampaignStep(ctx(), agent, UpdateCampaignStepInput{ID: todo.ID, ExpectedRevision: noted.Revision, Status: ptr(StepDone)})
		require.NoError(t, err)
		assert.Equal(t, StepDone, finished.Status)
	})

	t.Run("a stale revision is a RevisionConflictError", func(t *testing.T) {
		f := newFixture(t)
		_, steps := f.stepsCampaign(t, person, TemplateOutreach)
		s := steps[0]
		_, err := f.svc.UpdateCampaignStep(ctx(), agent, UpdateCampaignStepInput{ID: s.ID, ExpectedRevision: s.Revision, Status: ptr(StepDoing)})
		require.NoError(t, err)
		_, err = f.svc.UpdateCampaignStep(ctx(), agent, UpdateCampaignStepInput{ID: s.ID, ExpectedRevision: s.Revision, Status: ptr(StepDone)})
		var rc *RevisionConflictError
		require.ErrorAs(t, err, &rc)
		assert.Equal(t, s.Revision+1, rc.Current)
	})

	t.Run("another org's campaign and steps are not found", func(t *testing.T) {
		f := newFixture(t)
		c, steps := f.stepsCampaign(t, person, TemplateOutreach)
		other := Actor{UserID: "u-b", OrgID: orgB, Kind: ActorPerson}
		_, err := f.svc.ListCampaignSteps(ctx(), other, ListCampaignStepsInput{CampaignID: c.ID})
		require.ErrorIs(t, err, ErrNotFound)
		_, err = f.svc.UpdateCampaignStep(ctx(), other, UpdateCampaignStepInput{ID: steps[0].ID, ExpectedRevision: 1, Status: ptr(StepDone)})
		require.ErrorIs(t, err, ErrNotFound)
		_, err = f.svc.ApplyCampaignTemplate(ctx(), other, ApplyCampaignTemplateInput{CampaignID: c.ID, TemplateKey: TemplateOutreach})
		require.ErrorIs(t, err, ErrNotFound)
		_, err = f.svc.AddCampaignStep(ctx(), other, AddCampaignStepInput{CampaignID: c.ID, Title: "x"})
		require.ErrorIs(t, err, ErrNotFound)
		_, err = f.svc.ReorderCampaignSteps(ctx(), other, ReorderCampaignStepsInput{CampaignID: c.ID, Steps: []StepRef{{ID: steps[0].ID, ExpectedRevision: 1}}})
		require.ErrorIs(t, err, ErrNotFound)
	})

	t.Run("a person adds and reorders; an agent does neither", func(t *testing.T) {
		f := newFixture(t)
		c, steps := f.stepsCampaign(t, person, TemplateBlogPost)
		var po *PersonOnlyError
		_, err := f.svc.AddCampaignStep(ctx(), agent, AddCampaignStepInput{CampaignID: c.ID, Title: "Extra"})
		require.ErrorAs(t, err, &po)

		added, err := f.svc.AddCampaignStep(ctx(), person, AddCampaignStepInput{CampaignID: c.ID, Title: "Extra"})
		require.NoError(t, err)
		assert.Equal(t, int32(len(steps)+1), added.Position)
		assert.Equal(t, StepKindCustom, added.Kind)

		all, err := f.svc.ListCampaignSteps(ctx(), person, ListCampaignStepsInput{CampaignID: c.ID})
		require.NoError(t, err)
		refs := make([]StepRef, 0, len(all))
		for i := len(all) - 1; i >= 0; i-- {
			refs = append(refs, StepRef{ID: all[i].ID, ExpectedRevision: all[i].Revision})
		}
		_, err = f.svc.ReorderCampaignSteps(ctx(), agent, ReorderCampaignStepsInput{CampaignID: c.ID, Steps: refs})
		require.ErrorAs(t, err, &po)
		_, err = f.svc.ReorderCampaignSteps(ctx(), person, ReorderCampaignStepsInput{CampaignID: c.ID, Steps: refs[1:]})
		require.ErrorIs(t, err, ErrInvalidArgument, "every step, each once")

		reordered, err := f.svc.ReorderCampaignSteps(ctx(), person, ReorderCampaignStepsInput{CampaignID: c.ID, Steps: refs})
		require.NoError(t, err)
		assert.Equal(t, "Extra", reordered[0].Title)
		assert.Equal(t, "Outline", reordered[len(reordered)-1].Title)

		_, err = f.svc.ReorderCampaignSteps(ctx(), person, ReorderCampaignStepsInput{CampaignID: c.ID, Steps: refs})
		var rc *RevisionConflictError
		require.ErrorAs(t, err, &rc, "the moved steps' revisions advanced")
	})

	t.Run("counters are derived from the campaign's items", func(t *testing.T) {
		f := newFixture(t)
		c, _ := f.stepsCampaign(t, person, TemplateOutreach)
		for _, st := range []ItemStatus{ItemDraft, ItemApproved, ItemPaused} {
			it, err := f.svc.CreateItem(ctx(), person, CreateItemInput{
				Format: FormatColdOutreach, Title: "Hi", BodyMD: "Body", CampaignID: c.ID,
				EmailTo: []string{"a@example.com"}, EmailSubject: "Subject",
			})
			require.NoError(t, err)
			if st != ItemDraft {
				_, err = f.svc.UpdateItem(ctx(), person, UpdateItemInput{ID: it.ID, ExpectedRevision: it.Revision, Status: ptr(st)})
				require.NoError(t, err)
			}
		}
		steps, err := f.svc.ListCampaignSteps(ctx(), person, ListCampaignStepsInput{CampaignID: c.ID})
		require.NoError(t, err)
		assert.Equal(t, &StepProgress{Done: 3, Unit: "drafted"}, stepByKind(t, steps, StepKindDraft).Progress)
		assert.Equal(t, &StepProgress{Done: 1, Total: 2, Unit: "approved"}, stepByKind(t, steps, StepKindApprove).Progress)
		assert.Equal(t, &StepProgress{Done: 0, Total: 2, Unit: "sent"}, stepByKind(t, steps, StepKindSend).Progress)
		assert.Nil(t, stepByKind(t, steps, StepKindResearch).Progress, "prospect counters land with N4")
	})

	t.Run("direction_md is set on create and replaced on update", func(t *testing.T) {
		f := newFixture(t)
		c, err := f.svc.CreateCampaign(ctx(), agent, CreateCampaignInput{Name: "x", StrategyID: f.strategy(t, person), DirectionMD: "Target ML teams."})
		require.NoError(t, err)
		assert.Equal(t, "Target ML teams.", c.DirectionMD)
		u, err := f.svc.UpdateCampaign(ctx(), agent, UpdateCampaignInput{ID: c.ID, ExpectedRevision: c.Revision, DirectionMD: ptr("")})
		require.NoError(t, err)
		assert.Empty(t, u.DirectionMD)
		long := make([]byte, MaxDirectionLen+1)
		for i := range long {
			long[i] = 'a'
		}
		_, err = f.svc.UpdateCampaign(ctx(), agent, UpdateCampaignInput{ID: c.ID, ExpectedRevision: u.Revision, DirectionMD: ptr(string(long))})
		require.ErrorIs(t, err, ErrInvalidArgument)
	})
}

// An agent sets or replaces a campaign's direction only while it is DRAFT;
// a person always may; every change records who and when.
func TestCampaignDirection(t *testing.T) {
	var po *PersonOnlyError

	t.Run("an agent on a DRAFT campaign: allowed, and stamped", func(t *testing.T) {
		f := newFixture(t)
		c, err := f.svc.CreateCampaign(ctx(), agent, CreateCampaignInput{Name: "x", StrategyID: f.strategy(t, person), DirectionMD: "ML teams first."})
		require.NoError(t, err)
		assert.Equal(t, agent.UserID, c.DirectionUpdatedBy)
		assert.Equal(t, ActorKindNameAgent, c.DirectionUpdatedByKind)
		require.NotNil(t, c.DirectionUpdatedAt)
		assert.Equal(t, t0, *c.DirectionUpdatedAt)

		f.advance(time.Hour)
		u, err := f.svc.UpdateCampaign(ctx(), agent, UpdateCampaignInput{ID: c.ID, ExpectedRevision: c.Revision, DirectionMD: ptr("Fintech first.")})
		require.NoError(t, err)
		assert.Equal(t, "Fintech first.", u.DirectionMD)
		assert.Equal(t, t0.Add(time.Hour), *u.DirectionUpdatedAt)

		f.advance(time.Hour)
		same, err := f.svc.UpdateCampaign(ctx(), agent, UpdateCampaignInput{ID: c.ID, ExpectedRevision: u.Revision, DirectionMD: ptr("Fintech first."), Goal: ptr("g")})
		require.NoError(t, err)
		assert.Equal(t, t0.Add(time.Hour), *same.DirectionUpdatedAt, "an unchanged direction is not re-stamped")
	})

	t.Run("a campaign created without a direction has no stamp", func(t *testing.T) {
		f := newFixture(t)
		c, err := f.svc.CreateCampaign(ctx(), agent, CreateCampaignInput{Name: "x", StrategyID: f.strategy(t, person)})
		require.NoError(t, err)
		assert.Empty(t, c.DirectionUpdatedBy)
		assert.Empty(t, c.DirectionUpdatedByKind)
		assert.Nil(t, c.DirectionUpdatedAt)
	})

	t.Run("an agent on an ACTIVE campaign: refused, nothing written; a person: allowed", func(t *testing.T) {
		f := newFixture(t)
		c, err := f.svc.CreateCampaign(ctx(), person, CreateCampaignInput{Name: "x", StrategyID: f.strategy(t, person), Status: CampaignActive, DirectionMD: "v1"})
		require.NoError(t, err)
		assert.Equal(t, ActorKindNamePerson, c.DirectionUpdatedByKind)

		_, err = f.svc.UpdateCampaign(ctx(), agent, UpdateCampaignInput{ID: c.ID, ExpectedRevision: c.Revision, DirectionMD: ptr("v2")})
		require.ErrorAs(t, err, &po)
		assert.Contains(t, po.Error(), "propose the new direction in the chat")
		_, err = f.svc.UpdateCampaign(ctx(), agent, UpdateCampaignInput{ID: c.ID, ExpectedRevision: c.Revision, DirectionMD: ptr("")})
		require.ErrorAs(t, err, &po, "clearing it is a change too")
		got, err := f.svc.GetCampaign(ctx(), person, GetCampaignInput{ID: c.ID})
		require.NoError(t, err)
		assert.Equal(t, "v1", got.Campaign.DirectionMD)
		assert.Equal(t, c.Revision, got.Campaign.Revision, "nothing was written")

		ok, err := f.svc.UpdateCampaign(ctx(), agent, UpdateCampaignInput{ID: c.ID, ExpectedRevision: c.Revision, Goal: ptr("still the agent's")})
		require.NoError(t, err, "an agent's other edits of a live campaign are unchanged")

		f.advance(time.Minute)
		p, err := f.svc.UpdateCampaign(ctx(), person, UpdateCampaignInput{ID: c.ID, ExpectedRevision: ok.Revision, DirectionMD: ptr("v2")})
		require.NoError(t, err)
		assert.Equal(t, "v2", p.DirectionMD)
		assert.Equal(t, person.UserID, p.DirectionUpdatedBy)
		assert.Equal(t, ActorKindNamePerson, p.DirectionUpdatedByKind)
		assert.Equal(t, t0.Add(time.Minute), *p.DirectionUpdatedAt)
	})

	t.Run("an agent never changes a campaign's status, so it cannot launder a live direction", func(t *testing.T) {
		f := newFixture(t)
		c, err := f.svc.CreateCampaign(ctx(), person, CreateCampaignInput{Name: "x", StrategyID: f.strategy(t, person), Status: CampaignActive, DirectionMD: "v1"})
		require.NoError(t, err)

		// The bypass: ACTIVE -> DRAFT, set the direction, DRAFT -> ACTIVE.
		// Refused at the first call, and nothing is written.
		_, err = f.svc.UpdateCampaign(ctx(), agent, UpdateCampaignInput{ID: c.ID, ExpectedRevision: c.Revision, Status: ptr(CampaignDraft)})
		require.ErrorAs(t, err, &po)
		assert.Equal(t, "only a person can change a campaign's status", po.Error())
		got, err := f.svc.GetCampaign(ctx(), person, GetCampaignInput{ID: c.ID})
		require.NoError(t, err)
		assert.Equal(t, CampaignActive, got.Campaign.Status)
		assert.Equal(t, c.Revision, got.Campaign.Revision)

		same, err := f.svc.UpdateCampaign(ctx(), agent, UpdateCampaignInput{ID: c.ID, ExpectedRevision: c.Revision, Status: ptr(CampaignActive), Goal: ptr("g")})
		require.NoError(t, err, "resending the stored status is not a change")
		assert.Equal(t, CampaignActive, same.Status)
		for _, st := range []CampaignStatus{CampaignDone, CampaignArchived} {
			_, err = f.svc.UpdateCampaign(ctx(), agent, UpdateCampaignInput{ID: c.ID, ExpectedRevision: same.Revision, Status: ptr(st)})
			require.ErrorAs(t, err, &po, st)
		}

		// A DRAFT campaign of the agent's own is no different.
		d, err := f.svc.CreateCampaign(ctx(), agent, CreateCampaignInput{Name: "y", StrategyID: f.strategy(t, person)})
		require.NoError(t, err)
		_, err = f.svc.UpdateCampaign(ctx(), agent, UpdateCampaignInput{ID: d.ID, ExpectedRevision: d.Revision, Status: ptr(CampaignActive)})
		require.ErrorAs(t, err, &po, "a person activates")

		// A person does every step of it.
		p1, err := f.svc.UpdateCampaign(ctx(), person, UpdateCampaignInput{ID: c.ID, ExpectedRevision: same.Revision, Status: ptr(CampaignDraft)})
		require.NoError(t, err)
		p2, err := f.svc.UpdateCampaign(ctx(), person, UpdateCampaignInput{ID: c.ID, ExpectedRevision: p1.Revision, DirectionMD: ptr("v2")})
		require.NoError(t, err)
		p3, err := f.svc.UpdateCampaign(ctx(), person, UpdateCampaignInput{ID: c.ID, ExpectedRevision: p2.Revision, Status: ptr(CampaignActive)})
		require.NoError(t, err)
		assert.Equal(t, CampaignActive, p3.Status)
		assert.Equal(t, "v2", p3.DirectionMD)
	})

	t.Run("an agent creates DRAFT campaigns only; a person creates any", func(t *testing.T) {
		f := newFixture(t)
		for _, st := range []CampaignStatus{CampaignActive, CampaignDone, CampaignArchived} {
			_, err := f.svc.CreateCampaign(ctx(), agent, CreateCampaignInput{Name: "x", StrategyID: f.strategy(t, person), Status: st})
			require.ErrorAs(t, err, &po, st)
			assert.Equal(t, "only a person can create a campaign that is not DRAFT", po.Error())
			c, err := f.svc.CreateCampaign(ctx(), person, CreateCampaignInput{Name: "x", StrategyID: f.strategy(t, person), Status: st})
			require.NoError(t, err)
			assert.Equal(t, st, c.Status)
		}
		c, err := f.svc.CreateCampaign(ctx(), agent, CreateCampaignInput{Name: "x", StrategyID: f.strategy(t, person), Status: CampaignDraft})
		require.NoError(t, err)
		assert.Equal(t, CampaignDraft, c.Status)
	})

	t.Run("an agent may not create a live campaign with a direction, or leave DRAFT while setting one", func(t *testing.T) {
		f := newFixture(t)
		_, err := f.svc.CreateCampaign(ctx(), agent, CreateCampaignInput{Name: "x", StrategyID: f.strategy(t, person), Status: CampaignActive, DirectionMD: "d"})
		require.ErrorAs(t, err, &po)
		c, err := f.svc.CreateCampaign(ctx(), agent, CreateCampaignInput{Name: "x", StrategyID: f.strategy(t, person)})
		require.NoError(t, err)
		_, err = f.svc.UpdateCampaign(ctx(), agent, UpdateCampaignInput{ID: c.ID, ExpectedRevision: c.Revision, DirectionMD: ptr("d"), Status: ptr(CampaignActive)})
		require.ErrorAs(t, err, &po)
	})
}
