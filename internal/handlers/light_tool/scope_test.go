// Copyright (c) 2026 Reliant Labs
package light_tool

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// A call in a branch goes without memory by the rule the branch's own turns
// follow, before its first turn too, and records nothing.
func TestExcludesMemoryInABranch(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := repo.ORM().Bun().NewRaw(q, args...).Exec(ctx)
		require.NoError(t, err)
	}
	// The fixture's chat is made a branch of its private one.
	source, branch := f.PrivateChatID, f.ChatID
	_, err := store.InsertThread(ctx, repo.ORM(), &core.Thread{ID: source, ChatID: source, Origin: core.ThreadOriginNode, CreatedAt: time.Now().UTC()})
	require.NoError(t, err)
	exec(`UPDATE threads SET parent_thread_id = ? WHERE id = ?`, source, branch)

	s := &Service{deps: Deps{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), AmbientMemory: rowreads.Of(repo.ORM())}}
	excludes := func(origin string) bool {
		t.Helper()
		exec(`UPDATE threads SET origin = ?, exclude_ambient_memory = false WHERE id = ?`, origin, branch)
		exec(`UPDATE chats SET workflow_id = ? WHERE id = ?`, branch, branch)
		excluded := s.excludesMemory(ctx, scope{chatID: branch, thread: branch})
		thread, err := store.GetThread(ctx, repo.ORM(), branch)
		require.NoError(t, err)
		assert.False(t, thread.ExcludeAmbientMemory, "listing a call's tools changes nothing")
		return excluded
	}
	assert.False(t, excludes(core.ThreadOriginFork), "its source uses memory")
	exec(`UPDATE threads SET exclude_ambient_memory = true WHERE id = ?`, source)
	assert.True(t, excludes(core.ThreadOriginFork), "its source was excluded after the branch was made")
	exec(`DELETE FROM threads WHERE id = ?`, source)
	assert.True(t, excludes(core.ThreadOriginFork), "its source is gone")
	assert.True(t, excludes(core.ThreadOriginNode), "a policy that cannot be read withholds memory")
	assert.False(t, s.excludesMemory(ctx, scope{}), "a chat that does not exist yet")
}
