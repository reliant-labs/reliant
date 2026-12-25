// Copyright (c) 2026 Reliant Labs

package toolexec

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/llm/tools"
)

// The file tools of an agent with a file scope work in its worktree and are
// refused outside it, in words that say where it may write. The same calls
// without a scope do what they always did.
func TestFileScope_TheAgentsToolsAreLimited(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	home := filepath.Join(root, "home")
	worktree := filepath.Join(home, ".reliant", "worktrees", "app", "fix-1")
	outside := filepath.Join(root, "outside")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "cache"))
	write := func(path, content string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	write(filepath.Join(worktree, ".git", "HEAD"), "ref\n")
	write(filepath.Join(home, ".ssh", "id_rsa"), "SECRET\n")

	executor := NewRemoteExecutor(&recordingDaemonRouter{})
	executor.SetServerExecutor(NewLocalToolExecutor(tools.NewToolsFactory(&tools.ToolsOptions{})))
	executor.SetDaemonClientFactory(func(string, *DaemonSelector) daemon.Client { return daemon.NewLocalClient() })
	call := func(tool string, input map[string]any, scope *daemonpolicy.FileScope) *ToolResult {
		raw, err := json.Marshal(input)
		require.NoError(t, err)
		req := placementTestRequest(tool)
		req.ToolInput, req.ProjectPath, req.WorktreePath, req.FileScope = string(raw), worktree, worktree, scope
		res, err := executor.ExecuteTool(context.Background(), req)
		require.NoError(t, err)
		return res
	}

	for _, dir := range []struct {
		name, path string
		mine       bool
	}{{"worktree", worktree, true}, {"outside", outside, false}} {
		for _, c := range []struct {
			tool  string
			input map[string]any
		}{
			{tools.ToolEdit, map[string]any{"file_path": "SRC", "old_string": "one", "new_string": "uno"}},
			{tools.ToolWrite, map[string]any{"file_path": "SRC", "content": "package y\n"}},
			{tools.ToolMoveCode, map[string]any{"source_file": "SRC", "target_file": "DST", "source_start": 2, "source_end": 2, "target_line": 1}},
		} {
			t.Run(c.tool+" "+dir.name, func(t *testing.T) {
				// A directory of its own: the tools refuse a file that changed
				// since they last wrote it.
				src, dst := filepath.Join(dir.path, c.tool, "src.go"), filepath.Join(dir.path, c.tool, "dst.go")
				for k, v := range c.input {
					switch v {
					case "SRC":
						c.input[k] = src
					case "DST":
						c.input[k] = dst
					}
				}
				const before = "package x\n// one\n// two\n"
				write(src, before)
				write(dst, "package x\n")
				res := call(c.tool, c.input, &daemonpolicy.FileScope{ChatID: "chat-1"})
				got, err := os.ReadFile(src)
				require.NoError(t, err)
				if dir.mine {
					assert.False(t, res.IsError, res.Content)
					assert.NotEqual(t, before, string(got))
					return
				}
				assert.True(t, res.IsError, res.Content)
				assert.Contains(t, res.Content, "It may write in "+worktree)
				assert.Equal(t, before, string(got))

				res = call(c.tool, c.input, nil)
				assert.False(t, res.IsError, "without a scope: "+res.Content)
			})
		}
	}

	key := map[string]any{"file_path": filepath.Join(home, ".ssh", "id_rsa")}
	limited := call(tools.ToolView, key, &daemonpolicy.FileScope{ChatID: "chat-1"})
	assert.True(t, limited.IsError)
	assert.NotContains(t, limited.Content, "SECRET")
	assert.False(t, call(tools.ToolView, key, nil).IsError, "without a scope")
}
