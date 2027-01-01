// Copyright (c) 2026 Reliant Labs
package light_tool

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/viewertest"
)

// The personal tools are off in a chat others may see. One whose access is "the
// same as its project" is such a chat, whether its project is shared or not.
func TestPersonalToolsAreOffInAFollowingChat(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	f := viewertest.New(t, repo)
	ctx := context.Background()
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := repo.ORM().Bun().NewRaw(q, args...).Exec(ctx)
		require.NoError(t, err, q)
	}
	s := &Service{deps: Deps{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), ChatAudience: store.NewMemoryScopeExtStore(repo.ORM())}}
	seen := func() bool {
		t.Helper()
		shared, unknown := s.seenByOthers(ctx, f.PrivateChatID)
		require.False(t, unknown)
		return shared
	}
	assert.False(t, seen(), "a private chat")
	exec(`UPDATE chats SET visibility = 'project' WHERE id = ?`, f.PrivateChatID)
	assert.True(t, seen(), "its project is shared")
	exec(`UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ProjectID)
	assert.True(t, seen(), "its project is private")
}
