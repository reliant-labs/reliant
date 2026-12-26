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
	bound := map[string]any{"credentials": "none", "writable_checkouts": []any{"/cache/run-1/wt"}}
	limited := &daemonpolicy.FileScope{ChatID: f.chat.ID, WritableCheckouts: []string{"/cache/run-1/wt"}}
	both := []string{tools.ShellToolName, tools.ToolView}

	for name, c := range map[string]struct {
		offered []string
		shell   map[string]any
		want    *daemonpolicy.FileScope
	}{
		"bound":                  {both, bound, limited},
		"bound, no shell":        {[]string{tools.ToolView}, bound, limited},
		"only none may be set":   {both, map[string]any{"credentials": map[string]any{"one_of": []any{"none"}}}, &daemonpolicy.FileScope{ChatID: f.chat.ID}},
		"not bound":              {both, nil, nil},
		"bound to inherit":       {both, map[string]any{"credentials": "inherit"}, nil},
		"inherit may be set":     {both, map[string]any{"credentials": map[string]any{"one_of": []any{"none", "inherit"}}}, nil},
		"another param is bound": {both, map[string]any{"timeout": 30000}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := toolsConfig(tools.PermissionMutating, c.offered, nil, nil)
			if c.shell != nil {
				cfg.Tools = map[string]*structpb.Struct{tools.ShellToolName: structOf(t, c.shell)}
			}
			recorded := throughHistory(t, f.turn(t, cfg, nil).GetCapabilities())
			rec := &fileScopeRecorder{scopes: map[string]*daemonpolicy.FileScope{}}
			id := "view-" + uuid.NewString()
			f.execute(t, rec, recorded, message.ToolCall{ID: id, Name: tools.ToolView, Input: `{"file_path":"/a"}`})
			require.Contains(t, rec.scopes, id, "the call was dispatched")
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
