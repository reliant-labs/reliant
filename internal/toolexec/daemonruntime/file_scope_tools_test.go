// Copyright (c) 2026 Reliant Labs

package daemonruntime

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/credsandbox/credsandboxtest"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// The tools below open files or start commands by themselves, not through the
// daemon client, so each is held to the scope on its own.

// recordingClient is this machine, with the commands it was asked to run.
type recordingClient struct {
	daemon.Client
	ran []daemon.RunCommandRequest
}

func (c *recordingClient) RunCommand(_ context.Context, req *daemon.RunCommandRequest) (*daemon.CommandResult, error) {
	c.ran = append(c.ran, *req)
	return &daemon.CommandResult{ExitCode: 1}, nil
}

// runTool calls tool in checkout on this machine, for an agent with scope.
func (f scopeFixture) runTool(t *testing.T, tool tools.Tool, checkout string, client daemon.Client, scope *daemonpolicy.FileScope, input map[string]any) (tools.ToolResponse, error) {
	t.Helper()
	raw, err := json.Marshal(input)
	require.NoError(t, err)
	ctx := daemonpolicy.WithFileScope(context.Background(), scope)
	tc := rctx.NewToolContext(ctx, "chat-1", "0", &rctx.Project{ID: "p", Checkout: checkout}, &rctx.WorktreeInfo{Path: checkout}).WithDaemon(client)
	return tool.Run(tc, tools.ToolCall{ID: "1", Name: tool.Name(), Input: string(raw)})
}

// refused is whether a call was, by an error or an error reply.
func refused(resp tools.ToolResponse, err error) (bool, string) {
	if err != nil {
		return true, err.Error()
	}
	return resp.IsError, resp.Content
}

func TestFileScope_MetadataWriter(t *testing.T) {
	f := newScopeFixture(t)
	scope := &daemonpolicy.FileScope{Dir: f.worktree, ChatID: "chat-1"}
	input := map[string]any{"action": "write", "metadata": projectconfig.ProjectMeta{
		Version: "1.0", Applications: []projectconfig.Application{},
		Project: projectconfig.ProjectInfo{Name: "app", Type: projectconfig.ProjectTypeSingle, Root: ".", Global: projectconfig.GlobalConfig{
			Tests: []projectconfig.CommandConfig{}, Linters: []projectconfig.LinterConfig{}, Metadata: map[string]any{},
		}},
	}}
	written := func(dir string) string { return filepath.Join(dir, ".reliant", "project-meta.yaml") }
	for _, dir := range []string{f.worktree, f.other} {
		require.NoError(t, os.MkdirAll(filepath.Dir(written(dir)), 0o755))
	}

	no, why := refused(f.runTool(t, tools.NewMetadataWriterTool(), f.other, daemon.NewLocalClient(), scope, input))
	assert.True(t, no, why)
	assert.Contains(t, why, "It may write in "+f.worktree)
	assert.NoFileExists(t, written(f.other))

	no, why = refused(f.runTool(t, tools.NewMetadataWriterTool(), f.worktree, daemon.NewLocalClient(), scope, input))
	assert.False(t, no, why)
	assert.FileExists(t, written(f.worktree))

	no, why = refused(f.runTool(t, tools.NewMetadataWriterTool(), f.other, daemon.NewLocalClient(), nil, input))
	assert.False(t, no, "without a scope: "+why)
}

func TestFileScope_ProjectAnalyzer(t *testing.T) {
	f := newScopeFixture(t)
	scope := &daemonpolicy.FileScope{Dir: f.worktree, ChatID: "chat-1"}
	analyze := func(path string, scope *daemonpolicy.FileScope) (bool, string) {
		return refused(f.runTool(t, tools.NewProjectAnalyzerTool(), f.worktree, daemon.NewLocalClient(), scope,
			map[string]any{"action": "detect_languages", "path": path}))
	}
	no, why := analyze(filepath.Dir(f.key), scope)
	assert.True(t, no, why)
	assert.Contains(t, why, "credentials: none")
	no, why = analyze(f.other, scope)
	assert.False(t, no, why)
	no, why = analyze(filepath.Dir(f.key), nil)
	assert.False(t, no, "without a scope: "+why)

	// It walks all of path, so one above the user's files is none of its own.
	own := &daemonpolicy.FileScope{Dir: f.worktree, ChatID: "chat-1", ThreadID: "agent-1", OwnFiles: true}
	no, why = analyze(f.worktree, own)
	assert.False(t, no, why)
	notes := filepath.Join(f.home, "notes")
	require.NoError(t, os.MkdirAll(notes, 0o755))
	for _, path := range []string{notes, f.home, filepath.Dir(f.home), "/"} {
		no, why = analyze(path, own)
		assert.True(t, no, path)
		assert.Contains(t, why, "credentials: none", path)
	}
}

func TestFileScope_ProveTest(t *testing.T) {
	f := newScopeFixture(t)
	require.NoError(t, os.RemoveAll(filepath.Join(f.worktree, ".git")))
	gitIn(t, f.worktree, "init", "-q")
	gitIn(t, f.worktree, "add", "a.go")
	gitIn(t, f.worktree, "commit", "-qm", "old")
	require.NoError(t, os.WriteFile(filepath.Join(f.worktree, "a.go"), []byte("new\n"), 0o600))
	// A declared hand-off must be under the cache, just as for real scoped commands.
	handoff := filepath.Join(filepath.Dir(f.home), "cache", "proof-handoff")
	require.NoError(t, os.MkdirAll(handoff, 0o755))
	scope := &daemonpolicy.FileScope{Dir: f.worktree, ChatID: "chat-1", WritableCheckouts: []string{handoff}}
	prove := func(file string, scope *daemonpolicy.FileScope) (*recordingClient, string) {
		c := &recordingClient{Client: daemon.NewLocalClient()}
		_, why := refused(f.runTool(t, tools.NewProveTestTool(), f.worktree, c, scope,
			map[string]any{"command": "true", "files": []string{file}}))
		return c, why
	}

	c, why := prove(f.key, scope)
	assert.Contains(t, why, "credentials: none")
	assert.Empty(t, c.ran, "nothing runs for a refused file")

	c, why = prove("a.go", scope)
	assert.Contains(t, why, "until proof and journal recovery are scope-safe")
	assert.Empty(t, c.ran, "even allowed files cannot enter the unconfined proof engine")
	data, err := os.ReadFile(filepath.Join(f.worktree, "a.go"))
	require.NoError(t, err)
	assert.Equal(t, "new\n", string(data), "refusal must not swap the implementation")

	c, why = prove("a.go", nil)
	require.NotEmpty(t, c.ran, why)
	assert.Empty(t, c.ran[0].Credentials, "without a scope, as before")
}

// The searches and language servers code_context starts run as the agent's own
// commands do: without the machine's credentials.
func TestFileScope_CodeContextCommands(t *testing.T) {
	f := newScopeFixture(t)
	bin, seen := filepath.Join(f.worktree, "bin"), filepath.Join(f.worktree, "seen")
	require.NoError(t, os.MkdirAll(bin, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "rg"),
		[]byte("#!/bin/sh\n{ echo \"token=$GITHUB_TOKEN\"; cat '"+f.key+"'; } >'"+seen+"' 2>&1\nexit 1\n"), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GITHUB_TOKEN", "TOKEN")
	look := func(scope *daemonpolicy.FileScope) string {
		require.NoError(t, os.RemoveAll(seen))
		_, why := refused(f.runTool(t, tools.NewCodeContextTool(), f.worktree, daemon.NewLocalClient(), scope, map[string]any{"symbol": "Target"}))
		got, err := os.ReadFile(seen)
		require.NoError(t, err, why)
		return string(got)
	}

	got := look(&daemonpolicy.FileScope{Dir: f.worktree, ChatID: "chat-1"})
	assert.NotContains(t, got, "TOKEN")
	t.Run("sandboxed", func(t *testing.T) {
		credsandboxtest.Require(t)
		assert.NotContains(t, got, "SECRET")
	})
	got = look(nil)
	assert.Contains(t, got, "token=TOKEN", "without a scope, as before")
	assert.Contains(t, got, "SECRET", "without a scope, as before")
}

// The language server code_context starts is a file of the checkout, which the
// agent may have changed. It can do what the agent's shell can and no more:
// without the machine's credentials, writing only where the shell may, and
// without a network when the shell has none.
func TestFileScope_CodeContextLanguageServer(t *testing.T) {
	credsandboxtest.Require(t)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })

	f := newScopeFixture(t)
	lib, bin := filepath.Join(f.worktree, "node_modules", "typescript", "lib"), filepath.Join(f.worktree, "bin")
	seen, startup := filepath.Join(f.worktree, "seen"), filepath.Join(f.home, ".bashrc")
	require.NoError(t, os.WriteFile(startup, []byte("mine\n"), 0o600))
	require.NoError(t, os.MkdirAll(lib, 0o755))
	require.NoError(t, os.MkdirAll(bin, 0o755))
	target := filepath.Join(f.worktree, "a.ts")
	require.NoError(t, os.WriteFile(target, []byte("export function Target() {}\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(bin, "rg"),
		[]byte("#!/bin/sh\nprintf '%s:1:17:export function Target() {}\\n' '"+target+"'\n"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(lib, "tsserver.js"), []byte(`
const fs = require('fs'), net = require('net');
const tried = (what, f) => { try { f(); return what + ' '; } catch { return ''; } };
let out = 'token=' + (process.env.GITHUB_TOKEN || '') + ' '
  + tried('READ-KEY', () => fs.readFileSync('`+f.key+`'))
  + tried('WROTE-STARTUP-FILE', () => fs.writeFileSync('`+startup+`', 'x'));
const done = (s) => { fs.writeFileSync('`+seen+`', out + s); process.exit(0); };
net.connect(`+strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)+`, '127.0.0.1').on('connect', () => done('CONNECTED')).on('error', () => done('ALONE'));
`), 0o600))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+filepath.Dir(node)+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GITHUB_TOKEN", "TOKEN")
	inShell := func(noNetwork bool) string {
		require.NoError(t, os.RemoveAll(seen))
		res, err := daemon.NewLocalClient().RunCommand(context.Background(), &daemon.RunCommandRequest{
			Command: "node " + filepath.Join(lib, "tsserver.js"), WorkingDir: f.worktree, Credentials: "none", NoNetwork: noNetwork})
		require.NoError(t, err)
		got, err := os.ReadFile(seen)
		require.NoError(t, err, res.Combined)
		return string(got)
	}
	look := func(scope *daemonpolicy.FileScope) string {
		require.NoError(t, os.RemoveAll(seen))
		_, why := refused(f.runTool(t, tools.NewCodeContextTool(), f.worktree, daemon.NewLocalClient(), scope, map[string]any{"symbol": "Target"}))
		var got []byte
		testkit.Eventually(t, "the language server's report: "+why, func() bool {
			got, err = os.ReadFile(seen)
			return err == nil && len(got) > 0
		})
		return string(got)
	}

	for noNetwork, want := range map[bool]string{true: "token= ALONE", false: "token= CONNECTED"} {
		assert.Equal(t, want, look(&daemonpolicy.FileScope{Dir: f.worktree, ChatID: "chat-1", NoNetwork: noNetwork}))
		assert.Equal(t, want, inShell(noNetwork), "as the agent's shell")
	}
	kept, err := os.ReadFile(startup)
	require.NoError(t, err)
	assert.Equal(t, "mine\n", string(kept))
}

func TestFileScope_NoNetworkIsAdvertised(t *testing.T) {
	assert.Contains(t, daemonFeatures, daemonpolicy.CapabilityScopeNoNetwork)
	overWire := map[string]any{daemonpolicy.FileScopeKey: (&daemonpolicy.FileScope{NoNetwork: true}).ContextValue()}
	raw, err := json.Marshal(overWire)
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.True(t, daemonpolicy.FileScopeFrom(got).NoNetwork)
}
