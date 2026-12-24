// Copyright (c) 2026 Reliant Labs
package trigger

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/triggers"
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

// briefZone is the time zone of the person's one brief.
func (e *triggerTestEnv) briefZone(t *testing.T) string {
	t.Helper()
	briefs := e.briefs(t)
	require.Len(t, briefs, 1)
	sched, err := scheduleOf(briefs[0])
	require.NoError(t, err)
	return sched.Timezone
}

// The brief makes no GitHub writes and its memory step consolidates only in
// an owner-private run, so a new one acts as its owner on a deployment with
// the GitHub App, however it is created, unless app is chosen explicitly.
func TestBriefActsAsTheOwnerByDefault(t *testing.T) {
	t.Parallel()

	t.Run("EnsureDefaultBrief", func(t *testing.T) {
		t.Parallel()
		env := briefEnv(t).hosted(t)
		_, err := env.svc.EnsureDefaultBrief(env.ctx, "Europe/Berlin")
		require.NoError(t, err)
		assert.Equal(t, core.ActingIdentityOwner, env.briefs(t)[0].ActingIdentity)
	})

	t.Run("ChooseDailyBrief", func(t *testing.T) {
		t.Parallel()
		env := briefEnv(t).hosted(t)
		resp, err := env.svc.ChooseDailyBrief(env.ctx, connect.NewRequest(&reliantv1.ChooseDailyBriefRequest{On: true, ProjectId: env.projectID}))
		require.NoError(t, err)
		assert.Equal(t, reliantv1.ActingIdentity_ACTING_IDENTITY_OWNER, resp.Msg.GetTrigger().GetActingIdentity())
		assert.Equal(t, core.ActingIdentityOwner, env.storedIdentity(t, resp.Msg.GetTrigger().GetId()))
	})

	t.Run("a plain create, as Settings sends it", func(t *testing.T) {
		t.Parallel()
		env := briefEnv(t).hosted(t)
		def, err := briefDefinition(env.projectID, "UTC", []string{"work"})
		require.NoError(t, err)
		got := env.create(t, def)
		assert.Equal(t, core.ActingIdentityOwner, env.storedIdentity(t, got.GetId()))
	})

	t.Run("app chosen explicitly is honoured", func(t *testing.T) {
		t.Parallel()
		env := briefEnv(t).hosted(t)
		def, err := briefDefinition(env.projectID, "UTC", []string{"work"})
		require.NoError(t, err)
		asApp(def)
		got := env.create(t, def)
		assert.Equal(t, core.ActingIdentityApp, env.storedIdentity(t, got.GetId()))
	})
}

// A brief the server turned on in UTC, because the first request it saw
// carried no zone, moves once to the zone of a later caller, through the
// update path so the schedule itself is rescheduled. Everything else about it
// stays as it was.
func TestEnsureDefaultBrief_MovesItsOwnUTCBriefToTheCallersZone(t *testing.T) {
	t.Parallel()
	env := briefEnv(t).hosted(t)
	got, err := env.svc.EnsureDefaultBrief(env.ctx, "")
	require.NoError(t, err)
	require.Equal(t, DefaultBriefCreated, got)
	require.Equal(t, "UTC", env.briefZone(t))
	before := env.briefs(t)[0]
	syncs := env.backend.syncCount()

	got, err = env.svc.EnsureDefaultBrief(env.ctx, "America/New_York")
	require.NoError(t, err)
	assert.Equal(t, DefaultBriefDecided, got)
	assert.Equal(t, "America/New_York", env.briefZone(t))
	assert.Equal(t, syncs+1, env.backend.syncCount(), "the schedule is rescheduled, not only the row")
	after := env.briefs(t)[0]
	assert.Equal(t, before.ID, after.ID)
	assert.True(t, after.Enabled)
	assert.Equal(t, before.Params, after.Params)
	assert.Equal(t, before.ActingIdentity, after.ActingIdentity)
	sched, err := scheduleOf(after)
	require.NoError(t, err)
	assert.Equal(t, []string{briefCron}, sched.Cron)
	assert.Equal(t, BriefChoiceAuto, env.briefChoice(t))

	// Once: it is no longer the server's UTC brief.
	_, err = env.svc.EnsureDefaultBrief(env.ctx, "Europe/Berlin")
	require.NoError(t, err)
	assert.Equal(t, "America/New_York", env.briefZone(t))
}

func TestEnsureDefaultBrief_PreservesExplicitlySavedUTCSchedule(t *testing.T) {
	t.Parallel()
	for _, restore := range []bool{false, true} {
		t.Run(fmt.Sprintf("restore=%t", restore), func(t *testing.T) {
			t.Parallel()
			env := briefEnv(t).hosted(t)
			_, err := env.svc.EnsureDefaultBrief(env.ctx, "")
			require.NoError(t, err)
			brief := env.briefs(t)[0]
			read, err := env.svc.GetTrigger(env.ctx, connect.NewRequest(&reliantv1.GetTriggerRequest{Id: brief.ID}))
			require.NoError(t, err)
			def := triggers.StoredDefinition(read.Msg.GetTrigger())
			if restore {
				def.GetSchedule().Timezone = "Asia/Tokyo"
				_, err = env.svc.UpdateTrigger(env.ctx, connect.NewRequest(&reliantv1.UpdateTriggerRequest{Id: brief.ID, Trigger: def}))
				require.NoError(t, err)
			}
			def.GetSchedule().Timezone = "UTC"
			_, err = env.svc.UpdateTrigger(env.ctx, connect.NewRequest(&reliantv1.UpdateTriggerRequest{Id: brief.ID, Trigger: def}))
			require.NoError(t, err)
			assert.Equal(t, BriefChoiceOn, env.briefChoice(t))
			syncs := env.backend.syncCount()
			_, err = env.svc.EnsureDefaultBrief(env.ctx, "America/New_York")
			require.NoError(t, err)
			assert.Equal(t, "UTC", env.briefZone(t))
			assert.Equal(t, syncs, env.backend.syncCount())
		})
	}
}

// Never a brief whose time, zone or choice the person set, and never to a
// zone that is UTC or unknown.
func TestEnsureDefaultBrief_LeavesTheZoneOfAnyOtherBriefAlone(t *testing.T) {
	t.Parallel()
	const caller = "America/New_York"
	cases := map[string]struct {
		setup func(t *testing.T, env *triggerTestEnv)
		zone  string // the caller's
		want  string
	}{
		"chosen on": {
			setup: func(t *testing.T, env *triggerTestEnv) {
				_, err := env.svc.ChooseDailyBrief(env.ctx, connect.NewRequest(&reliantv1.ChooseDailyBriefRequest{On: true, ProjectId: env.projectID, Timezone: "UTC"}))
				require.NoError(t, err)
			},
			zone: caller, want: "UTC",
		},
		"chosen off": {
			setup: func(t *testing.T, env *triggerTestEnv) {
				_, err := env.svc.EnsureDefaultBrief(env.ctx, "")
				require.NoError(t, err)
				_, err = env.svc.ChooseDailyBrief(env.ctx, connect.NewRequest(&reliantv1.ChooseDailyBriefRequest{On: false}))
				require.NoError(t, err)
			},
			zone: caller, want: "UTC",
		},
		"kept": {
			setup: func(t *testing.T, env *triggerTestEnv) {
				def, err := briefDefinition(env.projectID, "UTC", []string{"work"})
				require.NoError(t, err)
				env.create(t, def)
				got, err := env.svc.EnsureDefaultBrief(env.ctx, "")
				require.NoError(t, err)
				require.Equal(t, DefaultBriefKept, got)
			},
			zone: caller, want: "UTC",
		},
		"time changed by the person": {
			setup: func(t *testing.T, env *triggerTestEnv) {
				_, err := env.svc.EnsureDefaultBrief(env.ctx, "")
				require.NoError(t, err)
				brief := env.briefs(t)[0]
				read, err := env.svc.GetTrigger(env.ctx, connect.NewRequest(&reliantv1.GetTriggerRequest{Id: brief.ID}))
				require.NoError(t, err)
				def := triggers.StoredDefinition(read.Msg.GetTrigger())
				def.Source = &reliantv1.TriggerDefinition_Schedule{Schedule: &reliantv1.ScheduleSource{Cron: []string{"30 7 * * 1-5"}, Timezone: "UTC"}}
				_, err = env.svc.UpdateTrigger(env.ctx, connect.NewRequest(&reliantv1.UpdateTriggerRequest{Id: brief.ID, Trigger: def}))
				require.NoError(t, err)
			},
			zone: caller, want: "UTC",
		},
		"already in a zone": {
			setup: func(t *testing.T, env *triggerTestEnv) {
				_, err := env.svc.EnsureDefaultBrief(env.ctx, "Asia/Tokyo")
				require.NoError(t, err)
			},
			zone: caller, want: "Asia/Tokyo",
		},
		"caller in UTC": {
			setup: func(t *testing.T, env *triggerTestEnv) {
				_, err := env.svc.EnsureDefaultBrief(env.ctx, "")
				require.NoError(t, err)
			},
			zone: "UTC", want: "UTC",
		},
		"caller's zone unknown": {
			setup: func(t *testing.T, env *triggerTestEnv) {
				_, err := env.svc.EnsureDefaultBrief(env.ctx, "")
				require.NoError(t, err)
			},
			zone: "Not/AZone", want: "UTC",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := briefEnv(t).hosted(t)
			tc.setup(t, env)
			syncs := env.backend.syncCount()
			_, err := env.svc.EnsureDefaultBrief(env.ctx, tc.zone)
			require.NoError(t, err)
			assert.Equal(t, tc.want, env.briefZone(t))
			assert.Equal(t, syncs, env.backend.syncCount(), "nothing rescheduled")
		})
	}
}
