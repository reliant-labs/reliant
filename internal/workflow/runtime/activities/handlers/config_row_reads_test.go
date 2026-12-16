// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/catalogreads"
	"github.com/reliant-labs/reliant/internal/rowreads"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
)

// fullConfigRowReads records every read of the WHOLE project config record,
// with the caller that made it. The record carries every skill body the
// daemon indexed — 18 MB in prod — and these worker paths need only the
// presets column. getSpawnTool alone (every orchestrating turn) was 3.3 GB of
// worker allocation per 22 minutes.
type fullConfigRowReads struct {
	*db.Repo
	catalogreads.Catalog
	rowreads.Reads
	rowreads.Drafts

	mu      sync.Mutex
	callers []string
}

func (r *fullConfigRowReads) GetProjectMachineConfigRecord(ctx context.Context, projectID, daemonID string) (*db.ProjectConfigRecord, bool, error) {
	return store.GetProjectMachineConfigRecord(ctx, r.ORM(), projectID, daemonID)
}

func (r *fullConfigRowReads) GetProjectConfigRecord(ctx context.Context, projectID string) (*db.ProjectConfigRecord, error) {
	pc, _, _, _ := runtime.Caller(1)
	r.mu.Lock()
	r.callers = append(r.callers, runtime.FuncForPC(pc).Name())
	r.mu.Unlock()
	return store.GetProjectConfigRecord(ctx, r.ORM(), projectID)
}

// The worker's preset paths read only the presets column — and a project
// preset, which lives in that column, is still found by each of them.
func TestWorkerPresetPathsReadOnlyThePresetsColumn(t *testing.T) {
	t.Parallel()

	repo := db.NewTestRepo(t)
	ctx := context.Background()

	presets := `[{"name":"project-reviewer","yaml_content":"name: project-reviewer\ndescription: Reviews with house rules\ntag: agent\nparams:\n  mode: plan\n"}]`
	skills := `[{"name":"big","body":"` + strings.Repeat("x", 64<<10) + `"}]`
	require.NoError(t, store.UpsertProjectConfigRecord(ctx, repo.ORM(), &db.ProjectConfigRecord{
		ProjectID: "test-project", DaemonID: "daemon-1",
		ProjectPresetsJSON: &presets, ProjectSkillsJSON: &skills,
	}))
	spy := &fullConfigRowReads{Repo: repo, Catalog: catalogreads.Over(repo.ORM()), Reads: rowreads.Of(repo), Drafts: rowreads.DraftsOf(repo)}

	// CallLLM: the spawn tool's description lists the project preset's own.
	spawn := (&CallLLMActivity{repo: spy}).getSpawnTool(ctx, spawnPresetSource{projectID: "test-project"}, &SpawnConfig{Presets: []string{"project-reviewer"}})
	require.NotNil(t, spawn)
	require.Contains(t, spawn.Description(), "- project-reviewer: Reviews with house rules")

	// LoadPresetParams (spawned workflows).
	loadPreset := NewLoadPresetParamsActivity(spy)
	env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.RegisterActivity(loadPreset.Execute)
	val, err := env.ExecuteActivity(loadPreset.Execute, LoadPresetParamsInput{ProjectID: "test-project", PresetName: "project-reviewer"})
	require.NoError(t, err)
	var params map[string]interface{}
	require.NoError(t, val.Get(&params))
	require.Equal(t, "plan", params["mode"])

	// LoadWorkflow's validation preset loader.
	params, err = (&LoadWorkflowActivity{repo: spy}).createPresetLoader(ctx, &workflowContext{projectID: "test-project"})("project-reviewer")
	require.NoError(t, err)
	require.Equal(t, "plan", params["mode"])

	spy.mu.Lock()
	defer spy.mu.Unlock()
	require.Empty(t, spy.callers, "worker preset paths read the whole project config row")
}

func (s *fullConfigRowReads) ChatPersonTurnAt(ctx context.Context, chatID string) (*time.Time, error) {
	return store.ChatPersonTurnAt(ctx, s.ORM(), chatID)
}

func (s *fullConfigRowReads) ResolveThreadAmbientMemoryExclusion(ctx context.Context, chatID, threadID string, requested bool) (bool, error) {
	return store.NewThreadExtStore(s.ORM()).ResolveThreadAmbientMemoryExclusion(ctx, chatID, threadID, requested)
}

func (s *fullConfigRowReads) GetChat(ctx context.Context, id string) (*db.Chat, error) {
	return chatviews.Of(s.Repo).GetChat(ctx, id)
}
