// Copyright (c) 2026 Reliant Labs

package handlers

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/toolbindings"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// fileScopeRecorder is an executor that records the file scope each call of a
// batch was dispatched with.
type fileScopeRecorder struct {
	toolexec.ToolExecutor
	scopes map[string]*daemonpolicy.FileScope
}

func (r *fileScopeRecorder) ExecuteTool(_ context.Context, req *toolexec.ToolRequest) (*toolexec.ToolResult, error) {
	r.scopes[req.ToolCallID] = req.FileScope
	return &toolexec.ToolResult{Success: true, Content: "ok"}, nil
}

// An agent whose shell is bound to `credentials: none` has the matching limit
// on every call of its turn, whether or not it was offered the shell. Any
// other agent has none.
func TestFileScope_FollowsTheShellBinding(t *testing.T) {
	f := setupNoMachineFixture(t, false)
	// On a machine that applies `files: own`: any other refuses such a call
	// (TestOwnFilesNeedsNewerMachine).
	capabilities := `["` + daemonpolicy.CapabilityScopeOwnFiles + `"]`
	require.NoError(t, rowreads.Of(f.h.Repo()).UpsertDaemon(context.Background(),
		&db.Daemon{ID: testMachine, UserID: f.chat.UserID, Capabilities: &capabilities}))
	bound := map[string]any{"credentials": "none", "writable_checkouts": []any{"/cache/run-1/wt"}}
	limited := &daemonpolicy.FileScope{ChatID: f.chat.ID, WritableCheckouts: []string{"/cache/run-1/wt"}}
	both := []string{tools.ShellToolName, tools.ToolView}

	for name, c := range map[string]struct {
		offered []string
		shell   map[string]any
		want    *daemonpolicy.FileScope
	}{
		"bound":                {both, bound, limited},
		"bound, no shell":      {[]string{tools.ToolView}, bound, limited},
		"only none may be set": {both, map[string]any{"credentials": map[string]any{"one_of": []any{"none"}}}, &daemonpolicy.FileScope{ChatID: f.chat.ID}},
		"no network":           {both, map[string]any{"credentials": "none", "network": "none"}, &daemonpolicy.FileScope{ChatID: f.chat.ID, NoNetwork: true}},
		"no network, no shell": {[]string{tools.ToolView}, map[string]any{"credentials": "none", "network": "none"}, &daemonpolicy.FileScope{ChatID: f.chat.ID, NoNetwork: true}},
		"a network":            {both, map[string]any{"credentials": "none", "network": "inherit"}, &daemonpolicy.FileScope{ChatID: f.chat.ID}},
		"own files": {both, map[string]any{"credentials": "none", "files": "own", "readable": []any{"/data"}},
			&daemonpolicy.FileScope{ChatID: f.chat.ID, OwnFiles: true, ThreadID: f.chat.ID, Readable: []string{"/data"}}},
		"own files, no shell":       {[]string{tools.ToolView}, map[string]any{"credentials": "none", "files": "own"}, &daemonpolicy.FileScope{ChatID: f.chat.ID, OwnFiles: true, ThreadID: f.chat.ID}},
		"own files, credentials":    {both, map[string]any{"files": "own"}, &daemonpolicy.FileScope{ChatID: f.chat.ID, OwnFiles: true, ThreadID: f.chat.ID}},
		"the user's files":          {both, map[string]any{"credentials": "none", "files": "inherit", "readable": []any{"/data"}}, &daemonpolicy.FileScope{ChatID: f.chat.ID}},
		"files is no known setting": {both, map[string]any{"credentials": "none", "files": "mine"}, &daemonpolicy.FileScope{ChatID: f.chat.ID, OwnFiles: true, ThreadID: f.chat.ID}},
		"not bound":                 {both, nil, nil},
		"bound to inherit":          {both, map[string]any{"credentials": "inherit"}, nil},
		"inherit may be set":        {both, map[string]any{"credentials": map[string]any{"one_of": []any{"none", "inherit"}}}, nil},
		"another param is bound":    {both, map[string]any{"timeout": 30000}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := toolsConfig(tools.PermissionMutating, c.offered, nil, nil)
			if c.shell != nil {
				cfg.Tools = map[string]*structpb.Struct{tools.ShellToolName: structOf(t, c.shell)}
			}
			recorded := throughHistory(t, f.turn(t, cfg, nil).GetCapabilities())
			rec := &fileScopeRecorder{scopes: map[string]*daemonpolicy.FileScope{}}
			id := "view-" + uuid.NewString()
			out := f.execute(t, rec, recorded, message.ToolCall{ID: id, Name: tools.ToolView, Input: `{"file_path":"/a"}`})
			require.Contains(t, rec.scopes, id, "the call was not dispatched: %s", resultsByID(out.GetToolResults())[id].GetContent())
			assert.Equal(t, c.want, rec.scopes[id])
		})
	}
}

// The run owner's own setting binds the shell too. It is read when the call
// runs, and one that has gone since the turn still limits.
func TestFileScope_FromTheOwnersSetting(t *testing.T) {
	f := setupNoMachineFixture(t, false)
	ctx := context.Background()
	value, err := json.Marshal(map[string]any{"credentials": map[string]any{"literal": "none"}})
	require.NoError(t, err)
	setting := &db.Setting{ID: uuid.NewString(), UserID: f.chat.UserID, Key: toolbindings.GlobalSettingKey(tools.ShellToolName), Value: string(value), ValueType: "json"}
	require.NoError(t, rowreads.Of(f.h.Repo()).CreateSetting(ctx, setting))

	recorded := throughHistory(t, f.turn(t, toolsConfig(tools.PermissionMutating, []string{tools.ToolView}, nil, nil), nil).GetCapabilities())
	rec := &fileScopeRecorder{scopes: map[string]*daemonpolicy.FileScope{}}
	want := &daemonpolicy.FileScope{ChatID: f.chat.ID}
	f.execute(t, rec, recorded, message.ToolCall{ID: "with-setting", Name: tools.ToolView, Input: `{"file_path":"/a"}`})
	assert.Equal(t, want, rec.scopes["with-setting"])

	require.NoError(t, rowreads.Of(f.h.Repo()).DeleteSetting(ctx, setting.ID))
	f.execute(t, rec, recorded, message.ToolCall{ID: "setting-gone", Name: tools.ToolView, Input: `{"file_path":"/a"}`})
	assert.Equal(t, want, rec.scopes["setting-gone"])
}

// A tool that starts commands by itself is refused for an agent without a
// network on a machine that does not say it starts them without one, and named
// in the refusal. Every other call goes there as before.
func TestCommandNeedsNewerMachine(t *testing.T) {
	t.Parallel()
	list := func(caps ...string) *string {
		raw, err := json.Marshal(caps)
		require.NoError(t, err)
		s := string(raw)
		return &s
	}
	machines := map[string]*db.Daemon{
		"new": {Capabilities: list("shell", daemonpolicy.CapabilityScopeNoNetwork)}, "old": {Capabilities: list("shell")}, "silent": {},
	}
	a := &ExecuteToolsActivity{rows: daemonRows{machines: machines}}
	for _, tc := range []struct {
		tool, machine string
		noNetwork     bool
		refused       bool
	}{
		{tools.ToolCodeContext, "new", true, false},
		{tools.ToolCodeContext, "old", true, true},
		{tools.ToolCodeContext, "silent", true, true},
		{tools.ToolCodeContext, "unknown", true, true},
		{tools.ToolCodeContext, "old", false, false},
		{tools.ToolView, "old", true, false},
	} {
		tec := &toolExecutionContext{toolName: tc.tool, chat: &db.Chat{UserID: "u"}, project: &db.Project{UserID: "u"},
			daemonSelector: &toolexec.DaemonSelector{ID: tc.machine}, fileScope: &daemonpolicy.FileScope{NoNetwork: tc.noNetwork}}
		got := a.commandNeedsNewerMachine(context.Background(), tec)
		assert.Equal(t, tc.refused, got != "", "%+v: %s", tc, got)
		if tc.refused {
			assert.Contains(t, got, tc.tool)
		}
	}
}

// An agent with `files: own` gets nothing from a machine that would show it all
// of the user's files, whatever tool asks; one that needs no machine runs.
func TestOwnFilesNeedsNewerMachine(t *testing.T) {
	t.Parallel()
	list := func(caps string) *string { return &caps }
	a := &ExecuteToolsActivity{rows: daemonRows{machines: map[string]*db.Daemon{
		"new": {Capabilities: list(`["file_scope.own_files"]`)}, "old": {Capabilities: list(`["file_scope.no_network"]`)}, "silent": {},
	}}}
	refusal := func(tool, machine string) string {
		return a.commandNeedsNewerMachine(context.Background(), &toolExecutionContext{toolName: tool, project: &db.Project{UserID: "u"},
			daemonSelector: &toolexec.DaemonSelector{ID: machine}, fileScope: &daemonpolicy.FileScope{OwnFiles: true}})
	}
	for _, tool := range []string{tools.ShellToolName, tools.ToolView, tools.ToolWrite, tools.ToolEdit, tools.ToolFindReplace,
		tools.ToolMoveCode, tools.ToolAttachFile, tools.ToolPresentImage, tools.ToolCodeContext, tools.ToolWorktree} {
		for _, machine := range []string{"old", "silent", "unknown"} {
			assert.Contains(t, refusal(tool, machine), "files: own", "%s on %s", tool, machine)
		}
		assert.Empty(t, refusal(tool, "new"), tool)
	}
	assert.Empty(t, refusal(tools.ToolWaitForMachine, "old"), "it only waits")
	assert.Contains(t, refusal(tools.ToolRunWithSecrets, "new"), "files: own", "its command sees every file on any machine")
	assert.Contains(t, refusal("mcp__files__read", "new"), "files: own", "its server sees every file on any machine")
}

type daemonRows struct {
	WorkspaceRows
	machines map[string]*db.Daemon
}

func (r daemonRows) GetDaemon(_ context.Context, id string) (*db.Daemon, error) {
	return r.machines[id], nil
}
