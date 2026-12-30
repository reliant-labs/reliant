// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/projectpurge"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// remove schedules p's deletion, as its owner does; restore undoes it.
func (f *multiProjectChat) remove(t *testing.T, p *db.Project) (restore func()) {
	t.Helper()
	ctx := context.Background()
	row, err := store.GetProject(ctx, f.h.Repo().ORM(), p.ID)
	require.NoError(t, err)
	purges := projectpurge.New(projectpurge.Deps{DB: f.h.Repo().ORM()})
	_, err = purges.ScheduleProjectDeletion(ctx, p.ID, f.user, time.Now().Add(7*24*time.Hour), row.Decision())
	require.NoError(t, err)
	return func() {
		_, err := purges.RestoreProject(ctx, p.ID, row.Decision())
		require.NoError(t, err)
	}
}

// A deleted project is no longer one of the chat's, for its tools as for the
// person who looks at the chat. Restoring it brings it back.
func TestChatProjects_ADeletedProjectIsLeftOutUntilRestored(t *testing.T) {
	t.Parallel()
	f := newMultiProjectChat(t)
	restore := f.remove(t, f.api)
	const input = `{"command":"pwd","project":"api"}`

	result, _, req := f.call(t, tools.ShellToolName, input)
	assert.Nil(t, req, "nothing ran")
	assert.Contains(t, result.GetContent(), `"api" is not one of this chat's projects`)

	restore()
	result, _, req = f.call(t, tools.ShellToolName, input)
	require.False(t, result.GetIsError(), result.GetContent())
	require.NotNil(t, req)
	assert.Equal(t, f.api.ID, req.ProjectID)
}

// Nor does an agent whose workspace is in the deleted project go on there.
func TestThreadHome_ADeletedProjectIsNoHome(t *testing.T) {
	t.Parallel()
	f := newMultiProjectChat(t)
	ctx := context.Background()
	wt := f.h.CreateTestWorktree(ctx, f.api.ID, f.chat, t.TempDir()).ID
	chat, err := store.GetChat(ctx, f.h.Repo().ORM(), f.chat)
	require.NoError(t, err)
	primary, err := store.GetProject(ctx, f.h.Repo().ORM(), f.project)
	require.NoError(t, err)
	home, err := threadHome(ctx, rowreads.WithRepo(f.h.Repo()), chat, primary, wt)
	require.NoError(t, err)
	require.NotNil(t, home)
	f.remove(t, f.api)

	home, err = threadHome(ctx, rowreads.WithRepo(f.h.Repo()), chat, primary, wt)

	assert.Nil(t, home)
	assert.ErrorContains(t, err, "no confirmed access")
}

// A group chat left with one project has no folder of its projects any more.
// What the agent had already asked to run there is refused, never run in the
// remaining project instead, and its next turn starts in that project.
func TestGroupFolder_AGroupChatLeftWithOneProjectHasNone(t *testing.T) {
	t.Parallel()
	f, router := groupChat(t)
	f.remove(t, f.api)
	executor := &daemonLikeExecutor{}
	var clock fakeFolderClock

	out := folderBatch(t, f, router, &clock, executor, shellCall())
	assert.True(t, out.ToolResults[0].GetIsError())
	assert.Contains(t, out.ToolResults[0].GetContent(), groupFolderGoneRefusal)
	assert.Empty(t, executor.requests, "nothing ran")

	result, req := f.callWith(t, router, tools.ShellToolName, `{"command":"ls"}`)
	require.False(t, result.IsError, result.Content)
	require.NotNil(t, req)
	assert.Empty(t, req.GroupFolder)
	assert.Equal(t, f.primaryDir, req.WorktreePath)
}
