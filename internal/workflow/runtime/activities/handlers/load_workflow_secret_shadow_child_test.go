// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/reliant/internal/machinecatalog"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/db/dbtest"
	"github.com/reliant-labs/reliant/internal/hosteduse"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/stepsecrets"
	"github.com/reliant-labs/reliant/internal/store"
)

// shadowEnv is a real database, real workflow resolution, the real recorded run
// source and ticket store, and a stand-in for the hosted controller only.
type shadowEnv struct {
	t         *testing.T
	repo      *db.TestDB
	userID    string
	projectID string
	daemonID  string
	loads     *LoadWorkflowActivity
	statuses  *WorkflowStatusActivity
	resolver  *hosteduse.Client
	ref       stepsecrets.Ref
	asked     atomic.Int32
	now       time.Time
}

// The Temporal test activity environment runs every activity under one fixed
// workflow id, so the run under test takes it.
const shadowRunID = "default-test-workflow-id"

func newShadowEnv(t *testing.T) *shadowEnv {
	t.Helper()
	repo := db.NewTestRepo(t)
	t.Cleanup(func() { _ = repo.Close() })
	ctx := context.Background()
	e := &shadowEnv{
		t: t, repo: repo, now: time.Now().UTC(),
		userID: "user-" + uuid.NewString(), projectID: "project-" + uuid.NewString(), daemonID: uuid.NewString(),
		ref: stepsecrets.Ref{Environment: "trader/staging", Name: "TRADER_KEY"},
	}
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: e.daemonID, UserID: e.userID}))
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: e.projectID, UserID: e.userID, Name: "labs", Path: t.TempDir(),
		CreatedAt: e.now, UpdatedAt: e.now, LastActive: e.now,
	}))
	db.HoldProjectOnMachineForTest(t, repo, e.projectID, e.daemonID)

	tickets := store.NewHostedHttpActionTicketExtStore(repo.ORM())
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.asked.Add(1)
		var req struct {
			TicketID string            `json:"ticket_id"`
			Refs     []stepsecrets.Ref `json:"refs"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		if _, err := hosteduse.Redeem(r.Context(), tickets, hosteduse.RedeemRequest{TicketID: req.TicketID, RequestSHA256: stepsecrets.RefsDigest(req.Refs)}); err != nil {
			http.Error(w, "denied", http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"values": []map[string]any{
			{"environment": e.ref.Environment, "name": e.ref.Name, "value": "live-value", "version": 1},
		}})
	}))
	t.Cleanup(controller.Close)
	resolver, err := hosteduse.NewResolver(hosteduse.Deps{
		Store: tickets, Worker: &configv1.WorkerConfig{HostedActionsUrl: controller.URL}, HTTPClient: controller.Client(),
		Sign: func() (string, error) { return "internal-token", nil },
	})
	require.NoError(t, err)
	e.resolver = resolver
	e.loads = NewLoadWorkflowActivity(catalogpintest.Repo(t, repo), workspaceRowsOf(repo)).WithSources(store.NewWorkflowExtStore(repo.ORM()))
	e.statuses = NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, repo)))
	return e
}

// leaf is a workflow that only saves a message; withRef calls child by ref.
func leaf(name string) string {
	return "name: " + name + "\napiVersion: v2\nentry: [s]\nnodes:\n  - id: s\n    type: save_message\n    args: {role: assistant, content: hi}\n"
}

func withRef(name, child string) string {
	return "name: " + name + "\napiVersion: v2\nentry: [s]\nnodes:\n  - id: s\n    type: workflow\n    ref: " + child + "\n"
}

func (e *shadowEnv) account(slug, definition string) {
	e.t.Helper()
	require.NoError(e.t, store.InsertWorkflowDraft(context.Background(), e.repo.ORM(), &core.WorkflowDraft{
		ID: uuid.NewString(), UserID: e.userID, Name: slug, Slug: slug,
		Definition: definition, Status: db.WorkflowDraftStatusComplete, CreatedAt: e.now, UpdatedAt: e.now,
	}))
}

// project is a machine's catalog push of these project workflow files.
func (e *shadowEnv) project(files ...projectconfig.StoredWorkflow) {
	e.t.Helper()
	data, err := projectconfig.EncodeCatalogJSON(files)
	require.NoError(e.t, err)
	_, err = machinecatalog.NewFromORM(e.repo.ORM(), e.repo).SyncProjectConfigSnapshot(context.Background(), &db.ProjectConfigRecord{
		ProjectID: e.projectID, DaemonID: e.daemonID, ProjectWorkflowsJSON: data, PushedAt: time.Now().UTC(),
	}, true, nil)
	require.NoError(e.t, err)
}

func projectFile(path, slug, definition string) projectconfig.StoredWorkflow {
	return projectconfig.StoredWorkflow{Slug: slug, Name: slug, RelativePath: path, YAMLContent: definition}
}

type shadowRun struct {
	chatID, pin string
	root        *LoadWorkflowOutput
}

// start is a run's root load and its "started" status, as the runtime sends
// them, in a chat of the given origin (on the machine, or with none).
func (e *shadowEnv) start(origin core.ChatOrigin, onMachine bool, rootRef string) *shadowRun {
	e.t.Helper()
	ctx := context.Background()
	chat := &db.Chat{
		ID: "chat-" + uuid.NewString(), UserID: e.userID, ProjectID: e.projectID, Title: "run",
		State: db.ChatStateIdle, CreatedAt: e.now, UpdatedAt: e.now, LastActive: e.now,
	}
	if onMachine {
		chat.ActiveDaemonID = &e.daemonID
	}
	require.NoError(e.t, rowreads.Of(e.repo).CreateChat(ctx, chat))
	dbtest.SetChatOrigin(e.t, e.repo, chat.ID, origin)
	_, err := e.repo.ORM().Bun().NewRaw(`DELETE FROM workflows WHERE id = ?`, shadowRunID).Exec(ctx)
	require.NoError(e.t, err)
	run := &shadowRun{chatID: chat.ID}
	run.root = e.restart(run, rootRef, "")
	run.pin = run.root.CatalogPin
	return run
}

// restart is the root load and "started" of a run that already has its row (a
// continue-as-new successor, a restart from a checkpoint), carrying pin.
func (e *shadowEnv) restart(run *shadowRun, rootRef, pin string) *LoadWorkflowOutput {
	e.t.Helper()
	ctx := context.Background()
	out, err := e.loads.Execute(ctx, LoadWorkflowInput{ChatID: run.chatID, WorkflowName: rootRef, CatalogPin: pin, Root: true})
	require.NoError(e.t, err)
	_, err = e.statuses.Execute(ctx, WorkflowStatusInput{
		ChatID: run.chatID, WorkflowID: shadowRunID, WorkflowName: rootRef, Status: "started", Thread: shadowRunID,
		WorkflowSource: out.WorkflowSource,
	})
	require.NoError(e.t, err)
	return out
}

// loadChild is a later load of the run: a ref child, as the runtime sends it.
func (e *shadowEnv) loadChild(run *shadowRun, ref string) error {
	e.t.Helper()
	_, err := e.loads.Execute(context.Background(), LoadWorkflowInput{
		ChatID: run.chatID, WorkflowName: ref, CatalogPin: run.pin, WorkflowID: shadowRunID,
	})
	return err
}

// resolve is what the action activity does for the run's secret.
func (e *shadowEnv) resolve() (string, error) {
	e.t.Helper()
	var (
		value string
		rerr  error
	)
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivityWithOptions(func(ctx context.Context) error {
		got, err := e.resolver.ResolveSecrets(ctx, activity.GetInfo(ctx).WorkflowExecution.ID, "call", []stepsecrets.Ref{e.ref})
		value, rerr = got[e.ref], err
		return nil
	}, activity.RegisterOptions{Name: "Action"})
	_, execErr := env.ExecuteActivity("Action")
	require.NoError(e.t, execErr)
	return value, rerr
}

func (e *shadowEnv) tickets() int {
	e.t.Helper()
	var n int
	require.NoError(e.t, e.repo.ORM().Bun().NewRaw(`SELECT count(*) FROM hosted_http_action_tickets`).Scan(context.Background(), &n))
	return n
}

func (e *shadowEnv) requireAllowed() {
	e.t.Helper()
	got, err := e.resolve()
	require.NoError(e.t, err)
	assert.Equal(e.t, "live-value", got)
}

func (e *shadowEnv) requireRefused(wantInMessage string) {
	e.t.Helper()
	asked, tickets := e.asked.Load(), e.tickets()
	got, err := e.resolve()
	require.Error(e.t, err)
	assert.Empty(e.t, got)
	var denied *stepsecrets.DeniedError
	require.ErrorAs(e.t, err, &denied, "the refusal is written for the workflow's author")
	assert.Contains(e.t, err.Error(), wantInMessage)
	assert.NotContains(e.t, err.Error(), "live-value")
	assert.Equal(e.t, asked, e.asked.Load(), "the controller was not asked")
	assert.Equal(e.t, tickets, e.tickets(), "no ticket was minted")
}

// An account root that is allowed a secret calls a child by ref. Under an
// automation the child resolves project-first, so a project file of the
// child's name stands in for the account workflow of that name, and the child's
// steps run under the root's run id (the grant's name). The run is refused its
// secrets from the moment that child is loaded, however the run continues.
func TestSecretsAreRefusedWhenARefChildIsAShadowingProjectFile(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		onMachine bool
	}{
		{"on a machine's catalog", true},
		{"no machine: the union catalog", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newShadowEnv(t)
			e.account("trader-bot", withRef("trader-bot", "helper"))
			e.account("helper", leaf("helper"))
			e.project(projectFile(".reliant/workflows/helper.yaml", "helper", leaf("helper")))

			run := e.start(core.ChatOriginAutomation, tc.onMachine, "trader-bot")
			require.Equal(t, "user", run.root.WorkflowSource.Root.Source, "the allowed account root")
			require.NotNil(t, run.root.WorkflowSource.Root.Shadowed)
			require.Empty(t, *run.root.WorkflowSource.Root.Shadowed, "the root itself shadows nothing")
			e.requireAllowed()

			// Loading the shadowing child records it on the run before any
			// of the child's steps can run.
			require.NoError(t, e.loadChild(run, "helper"))
			e.requireRefused(`the same name as one of your account workflows`)

			// The record survives a successor that records its root again.
			e.restart(run, "trader-bot", run.pin)
			e.requireRefused(`the same name as one of your account workflows`)
		})
	}

	t.Run("a load that cannot be recorded fails rather than going unrecorded", func(t *testing.T) {
		t.Parallel()
		e := newShadowEnv(t)
		e.account("trader-bot", withRef("trader-bot", "helper"))
		e.account("helper", leaf("helper"))
		e.project(projectFile(".reliant/workflows/helper.yaml", "helper", leaf("helper")))
		run := e.start(core.ChatOriginAutomation, true, "trader-bot")

		_, err := e.loads.Execute(context.Background(), LoadWorkflowInput{
			ChatID: run.chatID, WorkflowName: "helper", CatalogPin: run.pin, WorkflowID: "run-with-no-row",
		})
		require.Error(t, err)
	})
}

// Everything that does not shadow keeps resolving: a child that is the
// account workflow (nothing in the project shares its name), a project child
// with no account twin, and a person's own run, which resolves account-first.
func TestSecretsResolveWhenNoRefChildShadowsAnything(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		origin core.ChatOrigin
		setup  func(e *shadowEnv)
	}{
		{"account child, nothing in the project", core.ChatOriginAutomation, func(e *shadowEnv) {
			e.account("helper", leaf("helper"))
		}},
		{"project child with no account twin", core.ChatOriginAutomation, func(e *shadowEnv) {
			e.project(projectFile(".reliant/workflows/helper.yaml", "helper", leaf("helper")))
		}},
		{"a person's run: the account child wins for them", core.ChatOriginUser, func(e *shadowEnv) {
			e.account("helper", leaf("helper"))
			e.project(projectFile(".reliant/workflows/helper.yaml", "helper", leaf("helper")))
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := newShadowEnv(t)
			e.account("trader-bot", withRef("trader-bot", "helper"))
			tc.setup(e)
			run := e.start(tc.origin, true, "trader-bot")
			require.NoError(t, e.loadChild(run, "helper"))
			e.requireAllowed()
		})
	}
}

// A qualified ref (repo/name) addresses a project file and nothing else, so its
// resolution never looks at the account's workflows and records no shadow.
// That is safe for a root because the run's recorded workflow_name, which is
// what a secret's access list is matched against, is the qualified one and so
// cannot equal the account workflow's bare name: an allowance for "trader-bot"
// does not match a run of "infra/trader-bot", and one for the qualified
// name was written for that project file. As a ref child it is an explicit
// pull of that file by the (account) root's own author, which a bare-name
// shadow is not: nothing in the project can change what the root refers to.
func TestQualifiedProjectWorkflowIsNeverASameNameShadow(t *testing.T) {
	t.Parallel()
	e := newShadowEnv(t)
	const path = "infra/.reliant/workflows/trader-bot.yaml"
	e.account("trader-bot", leaf("trader-bot"))
	e.project(projectFile(path, "trader-bot", leaf("trader-bot")))

	run := e.start(core.ChatOriginAutomation, true, "infra/trader-bot")
	src := run.root.WorkflowSource
	require.Equal(t, "project", src.Root.Source)
	require.Equal(t, path, src.Root.Path)
	require.NotNil(t, src.Root.Shadowed)
	assert.Empty(t, *src.Root.Shadowed, "a qualified ref skips the account lookup, so nothing is passed over")
	e.requireAllowed()

	var name string
	require.NoError(t, e.repo.ORM().Bun().NewRaw(
		`SELECT workflow_name FROM hosted_http_action_tickets ORDER BY created_at DESC LIMIT 1`).Scan(context.Background(), &name))
	assert.Equal(t, "infra/trader-bot", name, "the grant is matched against the qualified name")
	assert.NotEqual(t, "trader-bot", name, "an allowance written for the account workflow does not match it")
}
