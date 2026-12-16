// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// A group chat's call that names no repo starts in its folder; `root` and a
// named repo are still the primary's, and so is the tree code_context and
// prove_test work in. Without a folder nothing changes.
func TestResolveRepoPath_GroupFolder(t *testing.T) {
	t.Parallel()
	tc := rctx.NewToolContext(context.Background(), "c", "t", &rctx.Project{ID: "p", Checkout: "/w/reliant"}, nil)
	tc.Repos = []*core.Repo{{ID: "r", Name: "control-plane", RelativePath: "control-plane"}}

	for _, folder := range []string{"", "/home/u/.reliant/group-workspaces/c"} {
		tc.GroupFolder = folder
		callDir := folder
		if callDir == "" {
			callDir = "/w/reliant"
		}
		got, err := ResolveRepoPath(tc, "")
		require.NoError(t, err)
		assert.Equal(t, callDir, got, "folder %q", folder)

		got, err = ResolveRepoPath(tc, "root")
		require.NoError(t, err)
		assert.Equal(t, "/w/reliant", got)

		got, err = ResolveRepoPath(tc, "control-plane")
		require.NoError(t, err)
		assert.Equal(t, "/w/reliant/control-plane", got)

		got, err = ResolveRepoRoot(tc, "")
		require.NoError(t, err)
		assert.Equal(t, "/w/reliant", got, "code_context and prove_test work in the primary")

		got, err = GetCallDirectory(tc)
		require.NoError(t, err)
		assert.Equal(t, callDir, got)
	}
}

// Background processes a group chat started from its folder are its
// workspace's, as those started in its checkout are; another chat's folder is
// not.
func TestShellList_AGroupChatSeesWhatItStartedFromItsFolder(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	folder := "/home/u/.reliant/group-workspaces/chat-1"
	d := &listingDaemon{processes: []*daemon.ProcessInfo{
		{ID: "p-checkout", Command: "go test", Status: "running", StartTime: now, WorkingDir: "/w/reliant", LastActive: now},
		{ID: "p-folder", Command: "npm run dev", Status: "running", StartTime: now, WorkingDir: folder, LastActive: now},
		{ID: "p-other-chat", Command: "vite", Status: "running", StartTime: now, WorkingDir: "/home/u/.reliant/group-workspaces/chat-2", LastActive: now},
	}}
	tc := &rctx.ToolContext{Context: context.Background(), ChatID: "chat-1", Daemon: d, Project: &rctx.Project{Checkout: "/w/reliant"}, GroupFolder: folder}

	resp, err := (&shellListTool{clock: func() time.Time { return now }}).Execute(tc, ShellListParams{})
	require.NoError(t, err)
	assert.Contains(t, resp.Content, "p-checkout")
	assert.Contains(t, resp.Content, "p-folder")
	assert.NotContains(t, resp.Content, "p-other-chat")
}
