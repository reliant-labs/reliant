// Copyright (c) 2026 Reliant Labs
package trigger

import (
	"encoding/json"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"gopkg.in/yaml.v3"
)

// briefEnv is the trigger test env with the brief's stores wired.
func briefEnv(t *testing.T) *triggerTestEnv {
	t.Helper()
	env := setupTriggerTest(t)
	env.configure(t, func(d *Deps) {
		d.BriefChoices = store.NewSettingExtStore(env.repo.ORM())
		d.BriefProjects = store.NewProjectExtStore(env.repo.ORM())
		d.BriefNotices = store.NewInboxNoticeExtStore(env.repo.ORM())
	})
	return env
}

func (e *triggerTestEnv) briefs(t *testing.T) []*core.Trigger {
	t.Helper()
	all, err := e.deps.Triggers.ListTriggersForUser(e.ctx, core.TriggerFilters{UserID: e.userID})
	require.NoError(t, err)
	var out []*core.Trigger
	for _, tr := range all {
		if IsBriefTrigger(tr) {
			out = append(out, tr)
		}
	}
	return out
}

func (e *triggerTestEnv) briefChoice(t *testing.T) string {
	t.Helper()
	s, err := store.GetSetting(e.ctx, e.repo.ORM(), e.userID, nil, BriefChoiceSettingKey)
	if err != nil {
		return ""
	}
	return s.Value
}

func (e *triggerTestEnv) briefNotices(t *testing.T) int {
	t.Helper()
	notices, err := store.ListInboxNotices(e.ctx, e.repo.ORM(), e.userID, time.Now().UTC(), 50)
	require.NoError(t, err)
	n := 0
	for _, notice := range notices {
		if notice.DedupeKey == briefNoticeKey {
			n++
		}
	}
	return n
}

// The ensure turns the brief on once: a second (or concurrent-looking
// repeated) run creates nothing and sends no second notice.
func TestEnsureDefaultBrief_IsIdempotentAndNoticesOnce(t *testing.T) {
	t.Parallel()
	env := briefEnv(t)

	got, err := env.svc.EnsureDefaultBrief(env.ctx, "Europe/Berlin")
	require.NoError(t, err)
	assert.Equal(t, DefaultBriefCreated, got)
	for i := 0; i < 2; i++ {
		got, err = env.svc.EnsureDefaultBrief(env.ctx, "Europe/Berlin")
		require.NoError(t, err)
		assert.Equal(t, DefaultBriefDecided, got)
	}

	briefs := env.briefs(t)
	require.Len(t, briefs, 1, "exactly one brief")
	brief := briefs[0]
	assert.True(t, brief.Enabled)
	assert.True(t, brief.NoMachine)
	assert.Equal(t, BriefWorkflow, brief.Workflow)
	assert.Equal(t, env.projectID, brief.ProjectID, "in the person's most recent project")
	sched, err := scheduleOf(brief)
	require.NoError(t, err)
	assert.Equal(t, []string{"0 8 * * 1-5"}, sched.Cron)
	assert.Equal(t, "Europe/Berlin", sched.Timezone)
	assert.Equal(t, []any{"work"}, brief.Params["sections"])

	assert.Equal(t, BriefChoiceAuto, env.briefChoice(t))
	assert.Equal(t, 1, env.briefNotices(t), "the notice is sent once")
}

// Turning the brief off — pausing it, deleting it, or saying no in
// onboarding — is never undone by the ensure.
func TestEnsureDefaultBrief_NeverReenablesAfterTurnedOff(t *testing.T) {
	t.Parallel()

	t.Run("deleted", func(t *testing.T) {
		t.Parallel()
		env := briefEnv(t)
		_, err := env.svc.EnsureDefaultBrief(env.ctx, "")
		require.NoError(t, err)
		brief := env.briefs(t)[0]
		_, err = env.svc.DeleteTrigger(env.ctx, connect.NewRequest(&reliantv1.DeleteTriggerRequest{Id: brief.ID}))
		require.NoError(t, err)
		assert.Equal(t, BriefChoiceOff, env.briefChoice(t))

		got, err := env.svc.EnsureDefaultBrief(env.ctx, "")
		require.NoError(t, err)
		assert.Equal(t, DefaultBriefDecided, got)
		assert.Empty(t, env.briefs(t))
	})

	t.Run("paused", func(t *testing.T) {
		t.Parallel()
		env := briefEnv(t)
		resp, err := env.svc.ChooseDailyBrief(env.ctx, connect.NewRequest(&reliantv1.ChooseDailyBriefRequest{On: true, ProjectId: env.projectID}))
		require.NoError(t, err)
		_, err = env.svc.SetTriggerEnabled(env.ctx, connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: resp.Msg.GetTrigger().GetId()}))
		require.NoError(t, err)
		assert.Equal(t, BriefChoiceOff, env.briefChoice(t))

		got, err := env.svc.EnsureDefaultBrief(env.ctx, "")
		require.NoError(t, err)
		assert.Equal(t, DefaultBriefDecided, got)
		require.Len(t, env.briefs(t), 1)
		assert.False(t, env.briefs(t)[0].Enabled, "still paused")
	})

	t.Run("said no in onboarding", func(t *testing.T) {
		t.Parallel()
		env := briefEnv(t)
		_, err := env.svc.ChooseDailyBrief(env.ctx, connect.NewRequest(&reliantv1.ChooseDailyBriefRequest{On: false}))
		require.NoError(t, err)

		got, err := env.svc.EnsureDefaultBrief(env.ctx, "")
		require.NoError(t, err)
		assert.Equal(t, DefaultBriefDecided, got)
		assert.Empty(t, env.briefs(t))
		assert.Zero(t, env.briefNotices(t))
	})
}

// A person who already has a brief trigger keeps it exactly as it is.
func TestEnsureDefaultBrief_LeavesAnExistingBriefAlone(t *testing.T) {
	t.Parallel()
	env := briefEnv(t)
	def, err := briefDefinition(env.projectID, "Asia/Tokyo", []string{"work", "prs"})
	require.NoError(t, err)
	def.Source = &reliantv1.TriggerDefinition_Schedule{Schedule: &reliantv1.ScheduleSource{Cron: []string{"30 6 * * *"}, Timezone: "Asia/Tokyo"}}
	existing := env.create(t, def)

	got, err := env.svc.EnsureDefaultBrief(env.ctx, "Europe/Berlin")
	require.NoError(t, err)
	assert.Equal(t, DefaultBriefKept, got)

	briefs := env.briefs(t)
	require.Len(t, briefs, 1)
	assert.Equal(t, existing.GetId(), briefs[0].ID)
	sched, err := scheduleOf(briefs[0])
	require.NoError(t, err)
	assert.Equal(t, []string{"30 6 * * *"}, sched.Cron, "its schedule is untouched")
	assert.Zero(t, env.briefNotices(t), "nobody is told of a brief they set up")
	assert.Equal(t, BriefChoiceKept, env.briefChoice(t))
}

func TestEnsureDefaultBrief_UsesTheStoredZoneElseUTC(t *testing.T) {
	t.Parallel()
	env := briefEnv(t)
	env.create(t, env.definition(func(d *reliantv1.TriggerDefinition) {
		d.Source = &reliantv1.TriggerDefinition_Schedule{Schedule: &reliantv1.ScheduleSource{Cron: []string{"0 9 * * *"}, Timezone: "America/Chicago"}}
	}))
	_, err := env.svc.EnsureDefaultBrief(env.ctx, "")
	require.NoError(t, err)
	sched, err := scheduleOf(env.briefs(t)[0])
	require.NoError(t, err)
	assert.Equal(t, "America/Chicago", sched.Timezone, "no browser zone: the person's stored one")

	assert.Equal(t, "UTC", BriefTimezone("Not/AZone"))
	assert.Equal(t, "UTC", BriefTimezone(""))
	assert.Equal(t, "UTC", storedTimezone(nil))
}

func TestChooseDailyBrief_OnCreatesOnceInTheBrowsersZone(t *testing.T) {
	t.Parallel()
	env := briefEnv(t)
	req := &reliantv1.ChooseDailyBriefRequest{On: true, ProjectId: env.projectID, Timezone: "Australia/Sydney"}
	first, err := env.svc.ChooseDailyBrief(env.ctx, connect.NewRequest(req))
	require.NoError(t, err)
	assert.True(t, first.Msg.GetCreated())
	again, err := env.svc.ChooseDailyBrief(env.ctx, connect.NewRequest(req))
	require.NoError(t, err)
	assert.False(t, again.Msg.GetCreated())
	assert.Equal(t, first.Msg.GetTrigger().GetId(), again.Msg.GetTrigger().GetId())
	assert.Equal(t, "Australia/Sydney", first.Msg.GetTrigger().GetSchedule().GetTimezone())
	assert.Equal(t, BriefChoiceOn, env.briefChoice(t))
	assert.Zero(t, env.briefNotices(t), "the person chose it: no notice")
}

// The person's own brief moves only the time zone of the workflow's declared
// `daily` trigger: its prompt and cron are the declaration's.
func TestBriefDefinitionMatchesTheDeclaredTrigger(t *testing.T) {
	t.Parallel()
	data, err := builtin.BuiltinWorkflowsFS.ReadFile("daily-brief.yaml")
	require.NoError(t, err)
	var doc struct {
		Triggers []struct {
			Name     string `yaml:"name"`
			Prompt   string `yaml:"prompt"`
			Schedule struct {
				Cron []string `yaml:"cron"`
			} `yaml:"schedule"`
		} `yaml:"triggers"`
	}
	require.NoError(t, yaml.Unmarshal(data, &doc))
	var found bool
	for _, decl := range doc.Triggers {
		if decl.Name != "daily" {
			continue
		}
		found = true
		assert.Equal(t, briefPrompt, decl.Prompt)
		assert.Equal(t, []string{briefCron}, decl.Schedule.Cron)
	}
	require.True(t, found, "daily-brief.yaml declares a `daily` trigger")
}

// scheduleOf is t's stored schedule config.
func scheduleOf(t *core.Trigger) (core.ScheduleConfig, error) {
	var cfg core.ScheduleConfig
	err := json.Unmarshal(t.Config, &cfg)
	return cfg, err
}
