package configadapter

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/store"
)

// recordReadCounter counts reads of the whole project config record.
type recordReadCounter struct {
	ConfigRecordReader
	reads atomic.Int64
}

func (c *recordReadCounter) GetProjectConfigRecord(ctx context.Context, projectID string) (*core.ProjectConfigRecord, error) {
	c.reads.Add(1)
	return c.ConfigRecordReader.GetProjectConfigRecord(ctx, projectID)
}

// The worker's wiring (internal/app NewStoredConfigProvider): a cached provider over the real
// repository. N CallLLM turns read and parse the multi-MB record once, and a
// daemon push — written by whichever server holds the daemon's connection —
// is picked up on the very next turn through the version column.
func TestCachedProviderOverRepo_ReadsTheRecordOncePerPush(t *testing.T) {
	repo := db.NewTestRepo(t)
	ctx := context.Background()
	push := func(skillName string) {
		t.Helper()
		skills := `[{"skill_path":"` + skillName + `","name":"` + skillName + `","body":"` + strings.Repeat("x", 256<<10) + `"}]`
		require.NoError(t, store.UpsertProjectConfigRecord(ctx, repo.ORM(), &db.ProjectConfigRecord{
			ProjectID: "test-project", DaemonID: "daemon-1", ProjectSkillsJSON: &skills,
		}))
	}
	counter := &recordReadCounter{ConfigRecordReader: NewORMRecordReader(repo.ORM())}
	provider := projectconfig.NewCachedStoredConfigProvider(NewRepoConfigStore(counter), store.NewProjectConfigExtStore(repo.ORM()), 0)
	ref := projectconfig.ProjectRef{ProjectID: "test-project"}

	push("first")
	for range 20 {
		cfg, err := provider.GetProjectConfig(ctx, ref)
		require.NoError(t, err)
		require.Len(t, cfg.Skills, 1)
		require.Equal(t, "first", cfg.Skills[0].SkillPath)
	}
	require.EqualValues(t, 1, counter.reads.Load())

	push("second")
	cfg, err := provider.GetProjectConfig(ctx, ref)
	require.NoError(t, err)
	require.Equal(t, "second", cfg.Skills[0].SkillPath)
	require.EqualValues(t, 2, counter.reads.Load())
}
