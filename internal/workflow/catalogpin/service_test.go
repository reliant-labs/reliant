// Copyright (c) 2025 Reliant Labs
package catalogpin

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/machinecatalog"
	"github.com/reliant-labs/reliant/internal/rowreads"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/projectconfig"
)

// A union pin reads the project's workflows and presets from one committed
// sync. Two reads could straddle a push and pin one sync's workflows beside
// the next one's presets: a catalog that never existed, kept for the run.
// Syncs and pins race here; every stored pair must be one version's.
func TestPinProjectCatalogPairsWorkflowsAndPresetsFromOneSync(t *testing.T) {
	repo, pins := newPinnedCatalogTestRepo(t)
	ctx := context.Background()
	now := time.Now().UTC()
	userID, projectID := "user-"+uuid.NewString(), "project-"+uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: userID, Name: "p", Path: t.TempDir(), CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	daemonID := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).UpsertDaemon(ctx, &db.Daemon{ID: daemonID, UserID: userID}))
	push := func(version int) {
		wj, err := projectconfig.EncodeCatalogJSON([]projectconfig.StoredWorkflow{{Slug: "w", Name: "w", RelativePath: ".reliant/workflows/w.yaml",
			YAMLContent: fmt.Sprintf("name: w\ndescription: v%d\n", version)}})
		require.NoError(t, err)
		pj, err := projectconfig.EncodeCatalogJSON([]projectconfig.StoredPreset{{Name: "p", RelativePath: ".reliant/presets/p.yaml",
			YAMLContent: fmt.Sprintf("name: p\ndescription: v%d\n", version)}})
		require.NoError(t, err)
		db.HoldProjectOnMachineForTest(t, repo, projectID, daemonID)
		_, err = machinecatalog.NewFromORM(repo.ORM(), repo).SyncProjectConfigSnapshot(ctx, &db.ProjectConfigRecord{
			ProjectID: projectID, DaemonID: daemonID, ProjectWorkflowsJSON: wj, ProjectPresetsJSON: pj,
			PushedAt: now.Add(time.Duration(version) * time.Second),
		}, true, nil)

		require.NoError(t, err)
	}
	push(0)

	var wg sync.WaitGroup
	got := make(chan string, 400)
	wg.Add(2)
	go func() {
		defer wg.Done()
		for v := 1; v <= 40; v++ {
			push(v)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			// No machine: the union, the read under test.
			pin, err := pins.PinProjectCatalog(ctx, db.CatalogPinScope{ProjectID: projectID})
			if err != nil {
				t.Error(err)
				return
			}
			got <- pin
		}
	}()
	wg.Wait()
	close(got)

	version := func(s *string) string {
		require.NotNil(t, s)
		i := strings.Index(*s, "description: v")
		require.GreaterOrEqual(t, i, 0, *s)
		rest := (*s)[i+len("description: v"):]
		return rest[:strings.IndexAny(rest, `\"`)]
	}
	seen := map[string]bool{}
	for pin := range got {
		if seen[pin] {
			continue
		}
		seen[pin] = true
		catalog, found, err := pins.GetPinnedProjectCatalog(ctx, pin)
		require.NoError(t, err)
		require.True(t, found)
		assert.Equal(t, version(catalog.Workflows), version(catalog.Presets), "pin %s pairs two syncs", pin)
	}
}
