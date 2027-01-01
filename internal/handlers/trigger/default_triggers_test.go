// Copyright (c) 2026 Reliant Labs
package trigger

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/testkit"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
)

// The generic behaviour is tested against a catalog of one: the workflow the
// env's person saved as "digest" stands in for a built-in, so nothing here
// depends on which built-ins happen to be on by default.
const digestWorkflowYAML = `name: digest
title: Team digest
inputs:
  topic: {type: string, default: "all"}
triggers:
  - name: daily
    description: Weekdays at 08:00 where you are.
    enabled_by_default: true
    acting_identity: owner
    schedule: {cron: ["0 8 * * 1-5"], timezone: owner}
    prompt: "Write the digest."
entry: [a]
nodes:
  - id: a
    type: approval
    args: {title: ok}
`

// defaultsEnv is the trigger test env with default triggers wired to a
// catalog of the workflows in yaml, saved as the person's own.
func defaultsEnv(t *testing.T, yaml ...string) *triggerTestEnv {
	t.Helper()
	if len(yaml) == 0 {
		yaml = []string{digestWorkflowYAML}
	}
	env := setupTriggerTest(t)
	var catalog []defaultTrigger
	for _, y := range yaml {
		parsed, err := workflowref.Resolve("catalog", workflowref.Sources{
			Project: workflowref.NewIndex(nil),
			User:    func(string) ([]byte, error) { return []byte(y), nil },
		})
		require.NoError(t, err)
		slug := parsed.Workflow.GetName()
		env.saveWorkflow(t, slug, y)
		catalog = append(catalog, defaultTriggersOf(slug, parsed.Workflow)...)
	}
	env.configure(t, func(d *Deps) {
		d.RecentProjects = store.NewProjectExtStore(env.repo.ORM())
		d.Notices = store.NewInboxNoticeExtStore(env.repo.ORM())
	})
	env.svc.defaults = func() ([]defaultTrigger, error) { return catalog, nil }
	return env
}

func (e *triggerTestEnv) ensureDefaults(t *testing.T) (settled bool) {
	t.Helper()
	settled, err := e.svc.EnsureDefaultTriggers(e.ctx)
	require.NoError(t, err)
	return settled
}

func (e *triggerTestEnv) notices(t *testing.T) []*core.InboxNotice {
	t.Helper()
	notices, err := store.ListInboxNotices(e.ctx, e.repo.ORM(), e.userID, time.Now().UTC(), 50)
	require.NoError(t, err)
	return notices
}

func (e *triggerTestEnv) setting(t *testing.T, key string) string {
	t.Helper()
	s, err := store.GetSetting(e.ctx, e.repo.ORM(), e.userID, nil, key)
	if err != nil {
		return ""
	}
	return s.Value
}

func (e *triggerTestEnv) addProject(t *testing.T, lastActive time.Time) string {
	t.Helper()
	id := uuid.NewString()
	require.NoError(t, rowreads.Of(e.repo).CreateProject(context.Background(), &db.Project{
		ID: id, UserID: e.userID, Name: "p-" + id, Path: t.TempDir(),
		CreatedAt: lastActive, UpdatedAt: lastActive, LastActive: lastActive,
	}))
	return id
}

const digestOff = "default_trigger.off:digest#daily"

// One activation, the row enabling the declared trigger writes, and one
// notice, however often and however concurrently it is asked.
func TestEnsureDefaultTriggers_CreatesOneOrdinaryActivation(t *testing.T) {
	t.Parallel()
	env := defaultsEnv(t)
	newest := env.addProject(t, time.Now().Add(time.Hour))

	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = env.svc.EnsureDefaultTriggers(env.ctx)
		}()
	}
	wg.Wait()
	require.NoError(t, errors.Join(errs...))
	assert.True(t, env.ensureDefaults(t))

	rows := env.storedTriggers(t)
	require.Len(t, rows, 1)
	row := rows[0]
	require.NotNil(t, row.WorkflowTrigger)
	assert.Equal(t, "daily", *row.WorkflowTrigger)
	assert.Equal(t, "digest", row.Workflow)
	assert.Equal(t, "Team digest · daily", row.Name)
	assert.Equal(t, newest, row.ProjectID, "the most recently active project")
	assert.True(t, row.Enabled)
	assert.True(t, row.NoMachine)
	assert.Empty(t, row.Message, "the declaration's prompt runs")
	assert.Empty(t, row.Params)
	assert.Equal(t, core.ActingIdentityOwner, row.ActingIdentity)
	assert.JSONEq(t, `{"cron":["0 8 * * 1-5"],"timezone":"UTC","owner_timezone":true,"overlap":"skip"}`, string(row.Config))

	notices := env.notices(t)
	require.Len(t, notices, 1)
	assert.Equal(t, "Team digest is on", notices[0].Title)
	assert.Equal(t, "/workflows/automations/"+row.ID, notices[0].Link)
	assert.Contains(t, notices[0].BodyMD, "Weekdays at 08:00 where you are.")
}

// The trigger this turns on is not a reason to keep the project a deploy made
// for an app: the store's rule recognises it by the row and the notice written
// here. One the person paused is theirs.
func TestEnsureDefaultTriggers_DoNotKeepAnAppsProject(t *testing.T) {
	t.Parallel()
	for name, paused := range map[string]bool{"unchanged": false, "paused": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := defaultsEnv(t)
			defaults := env.svc.defaults
			env.withOrgs(t) // the person is in acme; this makes a new service
			env.svc.defaults = defaults
			project := env.addProject(t, time.Now().Add(time.Hour))
			raw := env.repo.ORM().Bun()
			for _, q := range []string{
				`UPDATE projects SET org_id = 'acme' WHERE id = ?0`,
				`INSERT INTO project_hosted_apps (org_id, app_name, project_id, linked_by, created_project) VALUES ('acme', 'shop', ?0, 'created', true)`,
			} {
				_, err := raw.NewRaw(q, project).Exec(env.ctx)
				require.NoError(t, err)
			}
			require.True(t, env.ensureDefaults(t))
			rows := env.storedTriggers(t)
			require.Len(t, rows, 1)
			require.Equal(t, project, rows[0].ProjectID)
			want := store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectDeleted, ProjectID: project, PausedTriggerIDs: []string{rows[0].ID}}
			if paused {
				_, err := env.svc.SetTriggerEnabled(env.ctx, connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: rows[0].ID, Enabled: false}))
				require.NoError(t, err)
				want = store.DeleteProjectCreatedForAppResult{Outcome: store.AppProjectKept, ProjectID: project,
					Reason: store.AppProjectKeptHasContent, KeptBy: "triggers"}
			}
			got, err := store.DeleteProjectCreatedForApp(env.ctx, env.repo.ORM(),
				store.DeleteProjectCreatedForAppInput{OrgID: "acme", AppName: "shop", By: "system:test"})
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

// Any trigger of the workflow, in any project, paused or not, is the person's
// answer.
func TestEnsureDefaultTriggers_DecidedByAnyExistingRow(t *testing.T) {
	t.Parallel()
	for name, mutate := range map[string]func(*triggerTestEnv, *reliantv1.TriggerDefinition){
		"an activation of it": func(_ *triggerTestEnv, d *reliantv1.TriggerDefinition) {
			d.Source = &reliantv1.TriggerDefinition_WorkflowTrigger{WorkflowTrigger: "daily"}
		},
		"their own schedule": func(*triggerTestEnv, *reliantv1.TriggerDefinition) {},
		"a paused one": func(_ *triggerTestEnv, d *reliantv1.TriggerDefinition) {
			d.Enabled = new(bool)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			env := defaultsEnv(t)
			env.create(t, env.definition(func(d *reliantv1.TriggerDefinition) {
				d.Workflow = "digest"
				mutate(env, d)
			}))
			// A more recently active project has none of its own.
			env.addProject(t, time.Now().Add(time.Hour))

			assert.True(t, env.ensureDefaults(t))
			assert.Len(t, env.storedTriggers(t), 1)
			assert.Empty(t, env.notices(t))
		})
	}
}

// Deleting it is a no that no later look undoes, and neither does losing the
// row some other way.
func TestEnsureDefaultTriggers_NeverRecreatesWhatIsGone(t *testing.T) {
	t.Parallel()

	t.Run("deleted", func(t *testing.T) {
		t.Parallel()
		env := defaultsEnv(t)
		env.ensureDefaults(t)
		_, err := env.svc.DeleteTrigger(env.ctx, connect.NewRequest(&reliantv1.DeleteTriggerRequest{Id: env.storedTriggers(t)[0].ID}))
		require.NoError(t, err)
		assert.Equal(t, "true", env.setting(t, digestOff))

		assert.True(t, env.ensureDefaults(t))
		assert.Empty(t, env.storedTriggers(t))
		assert.Len(t, env.notices(t), 1)
	})

	t.Run("deleted before the server ever looked", func(t *testing.T) {
		t.Parallel()
		env := defaultsEnv(t)
		own := env.create(t, env.definition(func(d *reliantv1.TriggerDefinition) { d.Workflow = "digest" }))
		_, err := env.svc.DeleteTrigger(env.ctx, connect.NewRequest(&reliantv1.DeleteTriggerRequest{Id: own.GetId()}))
		require.NoError(t, err)

		assert.True(t, env.ensureDefaults(t))
		assert.Empty(t, env.storedTriggers(t))
	})

	t.Run("pointed at another workflow", func(t *testing.T) {
		t.Parallel()
		env := defaultsEnv(t)
		own := env.create(t, env.definition(func(d *reliantv1.TriggerDefinition) { d.Workflow = "digest" }))
		_, err := env.svc.UpdateTrigger(env.ctx, connect.NewRequest(&reliantv1.UpdateTriggerRequest{Id: own.GetId(), Trigger: env.definition(nil)}))
		require.NoError(t, err)

		assert.True(t, env.ensureDefaults(t))
		assert.Len(t, env.storedTriggers(t), 1)
	})

	t.Run("removed with no delete, as a purged project removes it", func(t *testing.T) {
		t.Parallel()
		env := defaultsEnv(t)
		env.ensureDefaults(t)
		require.NoError(t, store.RemoveTrigger(env.ctx, env.repo.ORM(), env.storedTriggers(t)[0].ID))

		assert.True(t, env.ensureDefaults(t))
		assert.Empty(t, env.storedTriggers(t))
	})
}

// A delete while a look is turning things on waits for it, and wins.
func TestEnsureDefaultTriggers_ADeleteDuringALookIsNotUndone(t *testing.T) {
	t.Parallel()
	env := defaultsEnv(t)
	own := env.create(t, env.definition(func(d *reliantv1.TriggerDefinition) { d.Workflow = "digest" }))

	release, err := env.deps.DefaultDecisions.HoldDefaultTriggers(env.ctx, env.userID)
	require.NoError(t, err)
	defer release()

	deleted := make(chan error, 1)
	go func() {
		_, err := env.svc.DeleteTrigger(env.ctx, connect.NewRequest(&reliantv1.DeleteTriggerRequest{Id: own.GetId()}))
		deleted <- err
	}()
	testkit.Eventually(t, "the delete to wait for the lock", func() bool {
		var waiting int
		err := env.repo.ORM().Bun().NewRaw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(context.Background(), &waiting)
		return err == nil && waiting > 0
	})
	require.Len(t, env.storedTriggers(t), 1, "the row stands while a look holds the lock")
	release()
	require.NoError(t, testkit.Receive(t, "the delete to finish", (<-chan error)(deleted)))

	assert.True(t, env.ensureDefaults(t))
	assert.Empty(t, env.storedTriggers(t))
}

// With nothing to run it in, or something it needs and nobody gave, nothing is
// created, the person is not marked, and the look says it is not settled.
func TestEnsureDefaultTriggers_CreatesNothingItCannotRun(t *testing.T) {
	t.Parallel()

	t.Run("no project", func(t *testing.T) {
		t.Parallel()
		env := defaultsEnv(t)
		env.ctx = context.WithValue(context.Background(), auth.UserIDContextKey, uuid.NewString())

		assert.False(t, env.ensureDefaults(t))
		assert.Empty(t, env.storedTriggers(t))
	})

	t.Run("a required input with no default", func(t *testing.T) {
		t.Parallel()
		env := defaultsEnv(t, `name: needy
inputs:
  repo: {type: string, required: true}
triggers:
  - name: daily
    enabled_by_default: true
    schedule: {cron: ["0 8 * * *"]}
    prompt: "Go."
entry: [a]
nodes:
  - id: a
    type: approval
    args: {title: ok}
`)
		settled, err := env.svc.EnsureDefaultTriggers(env.ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "repo", "it says what is missing")
		assert.False(t, settled)
		assert.Empty(t, env.storedTriggers(t))
		assert.Empty(t, env.notices(t))
		assert.Empty(t, env.setting(t, "default_trigger.on:needy#daily"))
	})
}

// acting_identity is the default of a new activation however it is made, and
// never overrides a choice.
func TestActivationTakesTheDeclaredActingIdentity(t *testing.T) {
	t.Parallel()
	activation := func(identity reliantv1.ActingIdentity) func(*reliantv1.TriggerDefinition) {
		return func(d *reliantv1.TriggerDefinition) {
			d.Workflow, d.Message, d.ActingIdentity = "digest", "", identity
			d.Source = &reliantv1.TriggerDefinition_WorkflowTrigger{WorkflowTrigger: "daily"}
		}
	}

	t.Run("CreateTrigger", func(t *testing.T) {
		t.Parallel()
		env := defaultsEnv(t).hosted(t)
		got := env.create(t, env.definition(activation(reliantv1.ActingIdentity_ACTING_IDENTITY_UNSPECIFIED)))
		assert.Equal(t, reliantv1.ActingIdentity_ACTING_IDENTITY_OWNER, got.GetActingIdentity())

		app := env.create(t, env.definition(func(d *reliantv1.TriggerDefinition) {
			activation(reliantv1.ActingIdentity_ACTING_IDENTITY_APP)(d)
			d.Name = "as the app"
		}))
		assert.Equal(t, reliantv1.ActingIdentity_ACTING_IDENTITY_APP, app.GetActingIdentity())

		// An update that names none changes nothing.
		updated, err := env.svc.UpdateTrigger(env.ctx, connect.NewRequest(&reliantv1.UpdateTriggerRequest{
			Id: app.GetId(), Trigger: env.definition(func(d *reliantv1.TriggerDefinition) {
				activation(reliantv1.ActingIdentity_ACTING_IDENTITY_UNSPECIFIED)(d)
				d.Name = "as the app"
			}),
		}))
		require.NoError(t, err)
		assert.Equal(t, reliantv1.ActingIdentity_ACTING_IDENTITY_APP, updated.Msg.GetTrigger().GetActingIdentity())
	})

	t.Run("EnableWorkflow", func(t *testing.T) {
		t.Parallel()
		env := defaultsEnv(t).hosted(t)
		resp := env.enable(t, &reliantv1.EnableWorkflowRequest{Workflow: "digest", ProjectId: env.projectID, NoMachine: true})
		require.True(t, resp.Enabled, "%v", resp.Results)
		assert.Equal(t, reliantv1.ActingIdentity_ACTING_IDENTITY_OWNER, resp.Results[0].GetActivation().GetActingIdentity())
	})
}

// Every built-in that declares a trigger on by default really can be turned on
// for a person who has chosen nothing but a project: the real catalog, through
// the real activation path.
func TestEnsureDefaultTriggers_TurnsOnEveryBuiltinDefault(t *testing.T) {
	t.Parallel()
	env := defaultsEnv(t)
	env.svc.defaults = builtinDefaultTriggers
	defaults, err := builtinDefaultTriggers()
	require.NoError(t, err)
	require.NotEmpty(t, defaults, "no built-in is on by default, so nothing here is tested")

	assert.True(t, env.ensureDefaults(t))

	var want, got []string
	for _, d := range defaults {
		assert.NotEmpty(t, d.title, d.ref)
		want = append(want, d.ref+"#"+d.trigger.GetName())
	}
	for _, row := range env.storedTriggers(t) {
		require.NotNil(t, row.WorkflowTrigger)
		assert.True(t, row.Enabled)
		assert.True(t, row.NoMachine)
		got = append(got, row.Workflow+"#"+*row.WorkflowTrigger)
	}
	assert.ElementsMatch(t, want, got)
	assert.Len(t, env.notices(t), len(defaults))
}
