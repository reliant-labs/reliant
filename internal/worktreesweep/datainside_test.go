package worktreesweep

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// A worktree archived in the app or with the worktree tool is settled through
// its machine at once. Data inside its ignored tmp/ keeps the directory, and
// the row says which file, which is what the clean-up dialog shows.
func TestSettle_ArchivedWithDataInsideAnIgnoredDirectoryIsKept(t *testing.T) {
	testkit.Slow(t, "builds real git worktrees and runs git against them")
	requireSafeRemoval(t)
	t.Parallel()

	e := newEnv(t)
	require.NoError(t, os.WriteFile(filepath.Join(e.project.Path, ".gitignore"), []byte("tmp/\n"), 0o644))
	git(t, e.project.Path, "add", ".gitignore")
	git(t, e.project.Path, "commit", "-q", "-m", "ignore tmp")
	for name, rel := range map[string]string{
		"query-records": "tmp/.forge/audit/prod.jsonl",
		"env":           "tmp/.env",
		"data":          "tmp/data/x",
		"db":            "tmp/x.db",
		"secrets":       "tmp/secrets/key",
		"notes":         "tmp/notes.md",
	} {
		wt, path := e.worktree(t, name, true)
		file := filepath.Join(path, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
		require.NoError(t, os.WriteFile(file, []byte("x"), 0o644))
		e.sweeper.Settle(e.ctx, e.userID, &core.ReclaimCandidate{Worktree: e.get(t, wt.ID), OwnerUserID: e.userID, ProjectPath: e.project.Path})
		meta := e.get(t, wt.ID).CleanupMetadata
		require.NotNil(t, meta, name)
		if name == "notes" {
			assert.True(t, meta.DirectoryDeleted, "a tmp/ with only notes does not keep it: %+v", meta)
			assert.False(t, exists(path))
			continue
		}
		assert.True(t, exists(file), name)
		assert.Equal(t, "data", meta.HeldReason, name)
		assert.Contains(t, meta.HeldDetail, rel)
	}
}
