package db

import (
	"context"
	"testing"

	"github.com/reliant-labs/reliant/internal/catalogreads"
	"github.com/reliant-labs/reliant/internal/store"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// TestProjectConfigColumnReads: the single-column reads return exactly the
// column the full record would, and report a project with no record the same
// way (svcerr.NotFound), so callers that switched from
// GetProjectConfigRecord keep their "nothing synced yet" handling.
func TestProjectConfigColumnReads(t *testing.T) {
	t.Parallel()

	repo, cleanup := SetupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	workflows := `[{"relative_path":".reliant/workflows/a.yaml","yaml_content":"name: a"}]`
	presets := `[{"name":"p","yaml_content":"name: p"}]`
	skills := `[{"name":"big"}]`
	if err := store.UpsertProjectConfigRecord(ctx, repo.ORM(), &ProjectConfigRecord{
		ProjectID:            "test-project",
		DaemonID:             "daemon-1",
		ProjectWorkflowsJSON: &workflows,
		ProjectPresetsJSON:   &presets,
		ProjectSkillsJSON:    &skills,
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}

	gotWorkflows, err := catalogreads.Over(repo.ORM()).GetProjectWorkflowsJSON(ctx, "test-project")
	if err != nil || gotWorkflows == nil || *gotWorkflows != workflows {
		t.Fatalf("GetProjectWorkflowsJSON = %v, %v; want %q", gotWorkflows, err, workflows)
	}
	gotPresets, err := catalogreads.Over(repo.ORM()).GetProjectPresetsJSON(ctx, "test-project")
	if err != nil || gotPresets == nil || *gotPresets != presets {
		t.Fatalf("GetProjectPresetsJSON = %v, %v; want %q", gotPresets, err, presets)
	}

	// A record whose column was never synced reads as nil, not "".
	if err := store.UpsertProjectConfigRecord(ctx, repo.ORM(), &ProjectConfigRecord{
		ProjectID: "test-project", DaemonID: "daemon-1", ProjectSkillsJSON: &skills,
	}); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if got, err := catalogreads.Over(repo.ORM()).GetProjectPresetsJSON(ctx, "test-project"); err != nil || got != nil {
		t.Fatalf("unsynced presets = %v, %v; want nil, nil", got, err)
	}

	if _, err := catalogreads.Over(repo.ORM()).GetProjectWorkflowsJSON(ctx, "no-such-project"); !svcerr.IsNotFound(err) {
		t.Fatalf("no record: err = %v; want svcerr.NotFound", err)
	}
	if _, err := catalogreads.Over(repo.ORM()).GetProjectPresetsJSON(ctx, "no-such-project"); !svcerr.IsNotFound(err) {
		t.Fatalf("no record: err = %v; want svcerr.NotFound", err)
	}
}
