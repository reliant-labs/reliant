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

// A secret is allowed to a workflow by name, so a run whose root is a project
// file standing in for an account workflow of the same name must not be handed
// it: the check is on what the run resolved, whichever way the file arrived
// (an agent's edit, a git push, a catalog sync). Everything here is real but
// the controller: resolution, the recorded run source, the ticket store.
func TestSecretsAreRefusedToAProjectWorkflowShadowingAnAccountWorkflow(t *testing.T) {
	t.Parallel()

	repo := db.NewTestRepo(t)
	defer repo.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	userID := "user-" + uuid.NewString()
	projectID := "project-" + uuid.NewString()
	daemonID := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: daemonID, UserID: userID}))
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: userID, Name: "labs", Path: t.TempDir(),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	db.HoldProjectOnMachineForTest(t, repo, projectID, daemonID)

	workflowYAML := func(description string) string {
		return "name: trader-bot\ndescription: " + description + "\napiVersion: v2\nentry: [s]\nnodes:\n  - id: s\n    type: save_message\n    args: {role: assistant, content: hi}\n"
	}
	// syncProject is a machine's catalog push: the project's workflow files as
	// the machine reports them.
	syncProject := func(files ...projectconfig.StoredWorkflow) {
		t.Helper()
		data, err := projectconfig.EncodeCatalogJSON(files)
		require.NoError(t, err)
		_, err = machinecatalog.NewFromORM(repo.ORM(), repo).SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{
			ProjectID: projectID, DaemonID: daemonID, ProjectWorkflowsJSON: data, PushedAt: time.Now().UTC(),
		}, true, nil)
		require.NoError(t, err)
	}
	projectFile := projectconfig.StoredWorkflow{
		Slug: "trader-bot", Name: "trader-bot", RelativePath: ".reliant/workflows/trader-bot.yaml",
		YAMLContent: workflowYAML("the project's"),
	}
	accountWorkflow := func(slug string) {
		t.Helper()
		require.NoError(t, store.InsertWorkflowDraft(ctx, repo.ORM(), &core.WorkflowDraft{
			ID: uuid.NewString(), UserID: userID, Name: slug, Slug: slug,
			Definition: workflowYAML("mine"), Status: db.WorkflowDraftStatusComplete, CreatedAt: now, UpdatedAt: now,
		}))
	}

	// The controller stands in for the hosted side: it redeems the ticket the
	// way the real one does and answers with the value.
	var asked atomic.Int32
	ref := stepsecrets.Ref{Environment: "trader/staging", Name: "TRADER_KEY"}
	tickets := store.NewHostedHttpActionTicketExtStore(repo.ORM())
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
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
			{"environment": ref.Environment, "name": ref.Name, "value": "live-value", "version": 1},
		}})
	}))
	t.Cleanup(controller.Close)
	resolver, err := hosteduse.NewResolver(hosteduse.Deps{
		Store: tickets, Worker: &configv1.WorkerConfig{HostedActionsUrl: controller.URL}, HTTPClient: controller.Client(),
		Sign: func() (string, error) { return "internal-token", nil },
	})
	require.NoError(t, err)

	loads := NewLoadWorkflowActivity(catalogpintest.Repo(t, repo), workspaceRowsOf(repo)).WithSources(store.NewWorkflowExtStore(repo.ORM()))
	statuses := NewWorkflowStatusActivity(workflowStatusDeps(catalogpintest.Repo(t, repo)))

	// startRun is a run's root load and its "started" status, as the runtime
	// sends them, on a chat of the given origin. The Temporal test activity
	// environment runs under a fixed workflow id, so the run takes it.
	const runID = "default-test-workflow-id"
	startRun := func(origin core.ChatOrigin) {
		t.Helper()
		chatID := "chat-" + uuid.NewString()
		require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
			ID: chatID, UserID: userID, ProjectID: projectID, Title: "run",
			State: db.ChatStateIdle, ActiveDaemonID: &daemonID, CreatedAt: now, UpdatedAt: now, LastActive: now,
		}))
		dbtest.SetChatOrigin(t, repo, chatID, origin)
		_, err := repo.ORM().Bun().NewRaw(`DELETE FROM workflows WHERE id = ?`, runID).Exec(ctx)
		require.NoError(t, err)
		out, err := loads.Execute(ctx, LoadWorkflowInput{ChatID: chatID, WorkflowName: "trader-bot", Root: true})
		require.NoError(t, err)
		_, err = statuses.Execute(ctx, WorkflowStatusInput{
			ChatID: chatID, WorkflowID: runID, WorkflowName: "trader-bot", Status: "started", Thread: runID,
			WorkflowSource: out.WorkflowSource,
		})
		require.NoError(t, err)
	}
	// resolve is what the action activity does for the run's secret.
	resolve := func() (string, error) {
		t.Helper()
		var (
			value string
			rerr  error
		)
		var suite temporaltest.WorkflowTestSuite
		env := suite.NewTestActivityEnvironment()
		env.RegisterActivityWithOptions(func(ctx context.Context) error {
			got, err := resolver.ResolveSecrets(ctx, activity.GetInfo(ctx).WorkflowExecution.ID, "call", []stepsecrets.Ref{ref})
			value, rerr = got[ref], err
			return nil
		}, activity.RegisterOptions{Name: "Action"})
		_, execErr := env.ExecuteActivity("Action")
		require.NoError(t, execErr)
		return value, rerr
	}
	ticketCount := func() int {
		t.Helper()
		var n int
		require.NoError(t, repo.ORM().Bun().NewRaw(`SELECT count(*) FROM hosted_http_action_tickets`).Scan(ctx, &n))
		return n
	}

	// 1. A legitimate account workflow: nothing in the project shares its
	// name, and an automation runs it. The secret resolves.
	accountWorkflow("trader-bot")
	startRun(core.ChatOriginAutomation)
	got, err := resolve()
	require.NoError(t, err)
	assert.Equal(t, "live-value", got)
	assert.EqualValues(t, 1, asked.Load())
	assert.Equal(t, 1, ticketCount(), "the legitimate run minted its ticket")

	// 2. A project file with that name arrives with a catalog sync, after the
	// account workflow was allowed the secret. An automation's run now
	// resolves the project's file, which passed over the account workflow:
	// refused before a ticket is minted or the controller is asked.
	syncProject(projectFile)
	startRun(core.ChatOriginAutomation)
	before := ticketCount()
	got, err = resolve()
	require.Error(t, err)
	assert.Empty(t, got)
	var denied *stepsecrets.DeniedError
	require.ErrorAs(t, err, &denied, "the refusal is written for the workflow's author")
	assert.Contains(t, err.Error(), `your account workflow "trader-bot"`)
	assert.Contains(t, err.Error(), "Rename")
	assert.NotContains(t, err.Error(), "live-value")
	assert.EqualValues(t, 1, asked.Load(), "the controller was not asked again")
	assert.Equal(t, before, ticketCount(), "no ticket was minted for the shadowing run")

	// 3. A person's own run keeps the account workflow first, and runs the
	// definition the secret was allowed to: it resolves.
	startRun(core.ChatOriginUser)
	got, err = resolve()
	require.NoError(t, err)
	assert.Equal(t, "live-value", got)
}

// A project workflow with no account twin is not a shadow, and resolves.
func TestSecretsResolveForAProjectWorkflowWithNoAccountTwin(t *testing.T) {
	t.Parallel()

	repo := db.NewTestRepo(t)
	defer repo.Close()
	ctx := context.Background()
	now := time.Now().UTC()
	userID := "user-" + uuid.NewString()
	projectID := "project-" + uuid.NewString()
	daemonID := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: daemonID, UserID: userID}))
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: userID, Name: "labs", Path: t.TempDir(),
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	db.HoldProjectOnMachineForTest(t, repo, projectID, daemonID)
	data, err := projectconfig.EncodeCatalogJSON([]projectconfig.StoredWorkflow{{
		Slug: "trader-bot", Name: "trader-bot", RelativePath: ".reliant/workflows/trader-bot.yaml",
		YAMLContent: "name: trader-bot\napiVersion: v2\nentry: [s]\nnodes:\n  - id: s\n    type: save_message\n    args: {role: assistant, content: hi}\n",
	}})
	require.NoError(t, err)
	_, err = machinecatalog.NewFromORM(repo.ORM(), repo).SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{
		ProjectID: projectID, DaemonID: daemonID, ProjectWorkflowsJSON: data, PushedAt: time.Now().UTC(),
	}, true, nil)
	require.NoError(t, err)

	chatID := "chat-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID: chatID, UserID: userID, ProjectID: projectID, Title: "run",
		State: db.ChatStateIdle, ActiveDaemonID: &daemonID, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	dbtest.SetChatOrigin(t, repo, chatID, core.ChatOriginAutomation)
	out, err := NewLoadWorkflowActivity(catalogpintest.Repo(t, repo), workspaceRowsOf(repo)).WithSources(store.NewWorkflowExtStore(repo.ORM())).Execute(ctx, LoadWorkflowInput{ChatID: chatID, WorkflowName: "trader-bot", Root: true})
	require.NoError(t, err)
	require.NotNil(t, out.WorkflowSource)
	require.NotNil(t, out.WorkflowSource.Root.Shadowed, "a root load always says whether it shadowed something")
	assert.Equal(t, "project", out.WorkflowSource.Root.Source)
	assert.Empty(t, *out.WorkflowSource.Root.Shadowed)
}
