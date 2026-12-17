// Copyright (c) 2025 Reliant Labs
package tools

import (
	"encoding/json"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/rctx"
)

// The list RoutesByProject reads is exactly the registry's built-in tools
// whose model-facing schema has `repo`: a new file or shell tool cannot be
// left unable to reach the chat's other projects, and an integration tool
// whose `repo` is a GitHub repository is never routed.
func TestProjectRoutedToolsAreTheRepoTakingTools(t *testing.T) {
	integration := map[string]bool{}
	for _, def := range GetToolRegistry() {
		for _, tag := range def.Tags {
			if tag == TagIntegration {
				integration[def.Name] = true
			}
		}
	}
	f := NewToolsFactory(&ToolsOptions{})
	var takesRepo []string
	for _, name := range f.ListAvailableTools() {
		if integration[name] {
			continue
		}
		tool := f.GetToolByName(name, nil)
		if tool != nil && hasParam(tool.ParamSchema(), "repo") {
			takesRepo = append(takesRepo, name)
		}
	}
	var routed []string
	for name := range projectRoutedTools {
		routed = append(routed, name)
	}
	sort.Strings(takesRepo)
	sort.Strings(routed)
	assert.Equal(t, takesRepo, routed)
}

func schemaJSON(t *testing.T, tool Tool) map[string]any {
	t.Helper()
	raw, err := json.Marshal(tool.ParamSchema())
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func TestWithProjectParam_AddsAnOptionalEnumOnlyToRepoTakingTools(t *testing.T) {
	f := NewToolsFactory(&ToolsOptions{})
	view := f.GetToolByName(ToolView, nil)
	require.NotNil(t, view)
	before, err := json.Marshal(view.ParamSchema())
	require.NoError(t, err)

	wrapped := WithProjectParam(view, []string{"app", "api"}, "app")
	props := schemaJSON(t, wrapped)["properties"].(map[string]any)
	project, ok := props[ProjectParam].(map[string]any)
	require.True(t, ok, "view gains `project`")
	assert.Equal(t, []any{"app", "api"}, project["enum"])
	assert.NotContains(t, schemaJSON(t, wrapped)["required"], ProjectParam)
	assert.Contains(t, props, "repo", "repo stays")

	after, err := json.Marshal(view.ParamSchema())
	require.NoError(t, err)
	assert.JSONEq(t, string(before), string(after), "the tool's own schema is not changed")

	assert.Same(t, view, WithProjectParam(view, []string{"app"}, "app"), "one project: nothing to choose")
	plan := f.GetToolByName(ToolCreatePlan, nil)
	require.NotNil(t, plan)
	assert.Same(t, plan, WithProjectParam(plan, []string{"app", "api"}, "app"), "a tool without repo is unchanged")
}

func TestTakeProjectArg(t *testing.T) {
	value, rest, present, err := TakeProjectArg(`{"file_path":"a.go","project":"api","repo":"web"}`)
	require.NoError(t, err)
	assert.True(t, present)
	assert.Equal(t, "api", value)
	assert.JSONEq(t, `{"file_path":"a.go","repo":"web"}`, rest)

	in := `{"file_path": "a.go"}`
	_, rest, present, err = TakeProjectArg(in)
	require.NoError(t, err)
	assert.False(t, present)
	assert.Equal(t, in, rest, "input without project is passed byte for byte")

	_, rest, present, err = TakeProjectArg(`not json`)
	require.NoError(t, err)
	assert.False(t, present)
	assert.Equal(t, `not json`, rest)

	_, _, present, err = TakeProjectArg(`{"project":3}`)
	assert.True(t, present)
	assert.Error(t, err)
}

// The wrapper's permission check and run see the input without `project`, so
// the tool's strict decoder never rejects it.
func TestWithProjectParam_PermissionAndRunSeeNoProject(t *testing.T) {
	f := NewToolsFactory(&ToolsOptions{})
	view := f.GetToolByName(ToolView, nil)
	require.NotNil(t, view)
	wrapped := WithProjectParam(view, []string{"app", "api"}, "app")
	ctx := rctx.NewToolContext(t.Context(), "chat", "thread", nil, nil)

	_, err := view.RequiresPermission(ctx, ToolCall{Input: `{"file_path":"a.go","project":"api"}`})
	require.ErrorIs(t, err, ErrInvalidParameters, "the plain tool refuses project: why it must never reach it")
	_, err = wrapped.RequiresPermission(ctx, ToolCall{Input: `{"file_path":"a.go","project":"api"}`})
	require.NoError(t, err)
}

// In a group chat `project` is required where a call needs one project: on a
// tool that works in one project's tree, and on every call when the chat
// works in a branch workspace of its primary. Elsewhere it is optional, and
// its description says what an omitted one means and that `repo` needs it.
func TestWithGroupProjectParam_RequiredWhereACallNeedsOneProject(t *testing.T) {
	f := NewToolsFactory(&ToolsOptions{})
	view := f.GetToolByName(ToolView, nil)
	code := f.GetToolByName(ToolCodeContext, nil)
	require.NotNil(t, view)
	require.NotNil(t, code)
	accepted := []string{"app", "api"}
	project := func(tool Tool) (string, []any) {
		schema := schemaJSON(t, tool)
		prop := schema["properties"].(map[string]any)[ProjectParam].(map[string]any)
		assert.Equal(t, []any{"app", "api"}, prop["enum"])
		required, _ := schema["required"].([]any)
		return prop["description"].(string), required
	}

	folder := GroupProjectParam{Accepted: accepted, Omitted: "the chat's group folder"}
	desc, required := project(WithGroupProjectParam(view, folder))
	assert.NotContains(t, required, ProjectParam)
	assert.Contains(t, desc, "Required with `repo`")
	assert.Contains(t, desc, "Omitted, the call starts in the chat's group folder")

	desc, required = project(WithGroupProjectParam(code, folder))
	assert.Contains(t, required, ProjectParam)
	assert.Contains(t, desc, "this tool works in one project's tree")

	desc, required = project(WithGroupProjectParam(view, GroupProjectParam{Accepted: accepted, EveryCall: true}))
	assert.Contains(t, required, ProjectParam)
	assert.Contains(t, required, "file_path", "the tool's own required stay")
	assert.Contains(t, desc, "Required on every call")
	assert.Contains(t, desc, "branch workspace of its primary project, app")

	_, required = project(WithProjectParam(code, accepted, "app"))
	assert.NotContains(t, required, ProjectParam, "a chat of attachments: optional, as always")
	viewRequired, _ := schemaJSON(t, view)["required"].([]any)
	assert.NotContains(t, viewRequired, ProjectParam, "the tool's own schema is not changed")

	assert.Same(t, view, WithGroupProjectParam(view, GroupProjectParam{Accepted: []string{"app"}}), "one project: nothing to choose")
	assert.True(t, WorksInOneProject(ToolProveTest))
	assert.False(t, WorksInOneProject(ShellToolName))
}

// A group chat that works on branches names the project of every edit, and
// only of an edit; the worktree tool takes `project` in any group chat, always
// optional, and a chat of attachments is never offered it there.
func TestWithGroupProjectParam_EditsNameTheirProjectOnBranches(t *testing.T) {
	f := NewToolsFactory(&ToolsOptions{})
	edit := f.GetToolByName(ToolEdit, nil)
	view := f.GetToolByName(ToolView, nil)
	require.NotNil(t, edit)
	require.NotNil(t, view)
	accepted := []string{"app", "api"}
	project := func(tool Tool) (string, []any) {
		schema := schemaJSON(t, tool)
		prop := schema["properties"].(map[string]any)[ProjectParam].(map[string]any)
		required, _ := schema["required"].([]any)
		return prop["description"].(string), required
	}

	branches := GroupProjectParam{Accepted: accepted, Omitted: "the chat's group folder", Branches: true}
	desc, required := project(WithGroupProjectParam(edit, branches))
	assert.Contains(t, required, ProjectParam)
	assert.Contains(t, desc, "this chat works on branches")
	_, required = project(WithGroupProjectParam(view, branches))
	assert.NotContains(t, required, ProjectParam, "a read starts in the folder")
	_, required = project(WithGroupProjectParam(edit, GroupProjectParam{Accepted: accepted, Omitted: "the chat's group folder"}))
	assert.NotContains(t, required, ProjectParam, "not on branches: an edit may start in the folder")

	worktree := NewWorktreeTool(nil, nil, nil, nil, nil, nil)
	desc, required = project(WithGroupProjectParam(worktree, branches))
	assert.NotContains(t, required, ProjectParam)
	assert.Contains(t, desc, "THIS CHAT's branch workspace")
	assert.Same(t, worktree, WithProjectParam(worktree, accepted, "app"), "a chat of attachments: the worktree tool is as it was")
	assert.Same(t, worktree, WithGroupProjectParam(worktree, GroupProjectParam{Accepted: []string{"app"}}), "one project: nothing to choose")

	assert.True(t, EditsFiles(ToolFindReplace))
	assert.False(t, EditsFiles(ShellToolName), "a command cannot be read for what it changes")
	assert.True(t, WorktreeTakesProject(ToolWorktree))
}
