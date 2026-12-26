// Copyright (c) 2025 Reliant Labs
package launch

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/machinecatalog"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/untrusted"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflowdraftstest"
)

// The ref list_workflows emits for each source is one start_run accepts: each
// is launched as agentruns.StartRun launches it (an agent.start_run event),
// and each runnable one resolves by the rule that launch resolves it with.
func TestListedWorkflowRefsStart(t *testing.T) {
	repo, ctx, projectID, _ := launchFixture(t)
	// Each definition's description is its own, so a ref that resolved to
	// another workflow of the name would show.
	definition := func(name, extra string) string {
		return "name: " + name + "\napiVersion: v2\n" + extra +
			"entry: [x]\nnodes:\n  - id: x\n    type: save_message\n    args: {role: assistant, content: hi}\n"
	}
	stored := func(name, path string) config.StoredWorkflow {
		return config.StoredWorkflow{Slug: name, Name: name, RelativePath: path, YAMLContent: definition(name, "description: "+path+"\n")}
	}
	seedCompleteWorkflow(t, ctx, repo, "saved-flow", definition("saved-flow", "description: saved flow\n"))
	seedCompleteWorkflow(t, ctx, repo, "saved-automation", definition("saved-automation", "description: saved automation\nautomation_only: true\n"))
	// The owner's own workflow of a builtin's name has a ref of its own.
	seedCompleteWorkflow(t, ctx, repo, "agent", definition("agent", "description: my agent\n"))

	encoded, err := config.EncodeCatalogJSON([]config.StoredWorkflow{
		stored("release", ".reliant/workflows/release.yaml"),
		// A nested repo's workflow of a name the root also has.
		stored("release", "api/.reliant/workflows/release.yaml"),
	})
	require.NoError(t, err)
	laptop := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: laptop, UserID: launchTestUserID}))
	db.HoldProjectOnMachineForTest(t, repo, projectID, laptop)
	_, err = machinecatalog.NewFromORM(repo.ORM(), repo).SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{
		ProjectID: projectID, DaemonID: laptop, ProjectWorkflowsJSON: encoded, PushedAt: time.Now().UTC(),
	}, true, nil)
	require.NoError(t, err)

	toolCtx := context.WithValue(ctx, auth.UserIDContextKey, launchTestUserID)
	resp, err := tools.NewListWorkflowsTool(tools.WithChats(repo), workflowdraftstest.New(t, repo)).Run(
		rctx.NewToolContext(tools.WithNodeCall(toolCtx), "chat", "chat", &rctx.Project{ID: projectID}, nil),
		tools.ToolCall{ID: "list", Name: tools.ListWorkflowsToolName, Input: "{}"})
	require.NoError(t, err)
	var meta tools.ListWorkflowsResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta), resp.Content)

	reads := catalogpintest.Repo(t, repo)
	refs := map[string][]string{}
	for _, entry := range meta.Workflows {
		refs[entry.Source] = append(refs[entry.Source], entry.Ref)
		if !entry.Runnable {
			continue
		}
		wf, err := ResolveRunWorkflow(ctx, reads, launchTestUserID, entry.Ref, projectID)
		if assert.NoError(t, err, "%s ref %q", entry.Source, entry.Ref) {
			assert.Equal(t, entry.Description, untrusted.Line(wf.GetDescription(), 300), "%s ref %q names another workflow", entry.Source, entry.Ref)
			assert.Equal(t, entry.AutomationOnly, wf.GetAutomationOnly(), entry.Ref)
		}
	}
	assert.Contains(t, refs["builtin"], "builtin://agent")
	assert.ElementsMatch(t, []string{"agent", "saved-automation", "saved-flow"}, refs["saved"])
	assert.ElementsMatch(t, []string{"release", "api/release"}, refs["project"])

	starter := &fakeStarter{}
	launcher, _ := newTestLauncher(t, reads, starter)
	for _, ref := range append([]string{"builtin://agent"}, append(refs["saved"], refs["project"]...)...) {
		_, err := launcher.Launch(ctx, Event{
			Kind: core.TriggerEventKindAgentStartRun, DedupeKey: uuid.NewString(), OccurredAt: time.Now().UTC(),
		}, Spec{
			OwnerUserID: launchTestUserID, ProjectID: projectID, Workflow: ref,
			Params: mockModelParams(t), Messages: userSeed("go"),
		})
		assert.NoError(t, err, "start %q", ref)
	}
	assert.Len(t, starter.calls, 6)
}
