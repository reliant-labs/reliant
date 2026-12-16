// Copyright (c) 2026 Reliant Labs
package toolexec

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
)

// A group chat's folder crosses to the executing tool in the request's
// server-built context, as JSON (the daemon wire); a request without one
// carries no key, so a daemon of any version sees what it always did.
func TestGroupFolderCrossesInTheToolContextOnlyWhenSet(t *testing.T) {
	t.Parallel()
	req := &ToolRequest{UserID: "u", ChatID: "c", GroupFolder: "/home/u/.reliant/group-workspaces/c"}
	wire, err := json.Marshal(req.toolContextMap())
	require.NoError(t, err)
	var contextMap map[string]interface{}
	require.NoError(t, json.Unmarshal(wire, &contextMap))
	assert.Equal(t, "/home/u/.reliant/group-workspaces/c", contextMap[GroupFolderContextKey])

	_, present := (&ToolRequest{UserID: "u", ChatID: "c"}).toolContextMap()[GroupFolderContextKey]
	assert.False(t, present)
}

// groupFolderOnDisk is a primary checkout with a nested repo, another
// project's checkout, and the group folder linking both.
func groupFolderOnDisk(t *testing.T) (folder, primary, landing string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need the right to create them on Windows")
	}
	primary, landing, folder = t.TempDir(), t.TempDir(), t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(primary, "control-plane"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(primary, "control-plane", "wire.go"), []byte("package app\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(landing, "index.html"), []byte("<h1>landing</h1>\n"), 0o644))
	require.NoError(t, os.Symlink(primary, filepath.Join(folder, "reliant")))
	require.NoError(t, os.Symlink(landing, filepath.Join(folder, "landing")))
	return folder, primary, landing
}

func groupFolderExecutor() *RemoteExecutor {
	executor := NewRemoteExecutor(&recordingDaemonRouter{})
	executor.SetServerExecutor(NewLocalToolExecutor(tools.NewToolsFactory(&tools.ToolsOptions{})))
	executor.SetDaemonClientFactory(func(string, *DaemonSelector) daemon.Client { return daemon.NewLocalClient() })
	return executor
}

// File tools of a group chat resolve relative paths against its folder and
// through its links, show the link path, and write into the checkout the link
// points to; `repo` still names a repo of the primary.
func TestGroupFolder_FileToolsWorkThroughTheLinks(t *testing.T) {
	t.Parallel()
	folder, primary, landing := groupFolderOnDisk(t)
	executor := groupFolderExecutor()
	request := func(tool, input string) *ToolRequest {
		req := placementTestRequest(tool)
		req.ToolInput = input
		req.ProjectPath, req.WorktreePath, req.GroupFolder = primary, primary, folder
		req.Repos = []*core.Repo{{ID: "r1", Name: "control-plane", RelativePath: "control-plane"}}
		return req
	}

	res, err := executor.ExecuteTool(context.Background(), request(tools.ViewToolName, `{"file_path":"landing/index.html"}`))
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	assert.Contains(t, res.Content, "<h1>landing</h1>")

	res, err = executor.ExecuteTool(context.Background(), request(tools.ViewToolName, `{"file_path":"wire.go","repo":"control-plane"}`))
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	assert.Contains(t, res.Content, "package app", "repo names a repo of the primary, not of the folder")

	res, err = executor.ExecuteTool(context.Background(), request(tools.WriteToolName, `{"file_path":"landing/new.txt","content":"hello\n"}`))
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	assert.Contains(t, res.Content, "landing/new.txt", "shown by its link path")
	got, err := os.ReadFile(filepath.Join(landing, "new.txt"))
	require.NoError(t, err, "written into the checkout the link points to")
	assert.Equal(t, "hello\n", string(got))
	entries, err := os.ReadDir(folder)
	require.NoError(t, err)
	assert.Len(t, entries, 2, "nothing was written into the folder itself")
}
