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
// optional.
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
	assert.Same(t, worktree, WithGroupProjectParam(worktree, GroupProjectParam{Accepted: []string{"app"}}), "one project: nothing to choose")

	assert.True(t, EditsFiles(ToolFindReplace))
	assert.False(t, EditsFiles(ShellToolName), "a command cannot be read for what it changes")
	assert.True(t, WorktreeTakesProject(ToolWorktree))
}

// An agent working in a workspace of a project other than the primary (one
// spawned into an attached project's worktree) is told that project's name.
func TestWithGroupProjectParam_EveryCallNamesTheHomeProject(t *testing.T) {
	view := NewToolsFactory(&ToolsOptions{}).GetToolByName(ToolView, nil)
	require.NotNil(t, view)
	schema := schemaJSON(t, WithGroupProjectParam(view, GroupProjectParam{Accepted: []string{"app", "api"}, EveryCall: true, Home: "api"}))
	desc := schema["properties"].(map[string]any)[ProjectParam].(map[string]any)["description"].(string)
	assert.Contains(t, desc, "you work in a workspace of the project api")
	assert.NotContains(t, desc, "primary project, app")
}

// In a chat of attachments the worktree tool is offered `project` too, always
// optional: create makes the worktree in that project, never binds it to the
// chat, and an omitted one means the project the turn is at home in.
func TestWithProjectParam_WorktreeToolInAChatOfAttachments(t *testing.T) {
	worktree := NewWorktreeTool(nil, nil, nil, nil, nil, nil)
	accepted := []string{"app", "api"}
	schema := schemaJSON(t, WithProjectParam(worktree, accepted, "app"))
	prop := schema["properties"].(map[string]any)[ProjectParam].(map[string]any)
	assert.Equal(t, []any{"app", "api"}, prop["enum"])
	required, _ := schema["required"].([]any)
	assert.NotContains(t, required, ProjectParam)
	desc := prop["description"].(string)
	assert.Contains(t, desc, "create makes the worktree in that project")
	assert.Contains(t, desc, "Omit it for the primary project, app")
	assert.Contains(t, desc, "spawn(worktree=<name>, project=<project>)")
	assert.NotContains(t, desc, "branch workspace", "a chat of attachments never binds a branch workspace")

	homed := schemaJSON(t, WithProjectParam(worktree, accepted, "api"))
	desc = homed["properties"].(map[string]any)[ProjectParam].(map[string]any)["description"].(string)
	assert.Contains(t, desc, "Omit it for api, the project of the workspace you work in (the primary is app)")

	assert.Same(t, worktree, WithProjectParam(worktree, []string{"app"}, "app"), "one project: nothing to choose")
	assert.Contains(t, worktree.Description(), "A repository outside this chat's projects", "the model is told how to reach a sibling repository")
}

// The spawn of a chat with several projects is offered `project` beside
// `worktree`, keeping its raw schema map (drivers read it directly); anything
// else is unchanged.
func TestWithSpawnProjectParam(t *testing.T) {
	spawn := NewSchemaOnlyTool(ToolSpawn, "spawn", map[string]interface{}{
		"type":       "object",
		"properties": map[string]interface{}{"prompt": map[string]interface{}{"type": "string"}, "worktree": map[string]interface{}{"type": "string"}},
		"required":   []string{"prompt"},
	})
	got := WithSpawnProjectParam(spawn, []string{"app", "api"}, true)
	raw := got.(*SchemaOnlyTool).ParamSchemaMap()
	props := raw["properties"].(map[string]any)
	project := props[ProjectParam].(map[string]any)
	assert.Equal(t, []string{"app", "api"}, project["enum"])
	assert.Contains(t, project["description"], "`worktree` as `project/name` picks one too")
	assert.Contains(t, props, "worktree")
	assert.Equal(t, []string{"prompt"}, raw["required"], "optional")
	_, had := spawn.(*SchemaOnlyTool).ParamSchemaMap()["properties"].(map[string]any)[ProjectParam]
	assert.False(t, had, "the spawn tool's own schema is not changed")

	assert.Contains(t, project["description"], "looked up in every one of this chat's projects")

	attachments := WithSpawnProjectParam(spawn, []string{"app", "api"}, false).(*SchemaOnlyTool).ParamSchemaMap()
	desc := attachments["properties"].(map[string]any)[ProjectParam].(map[string]any)["description"]
	assert.Contains(t, desc, "the primary's worktree of that name is used when it has one")

	assert.Same(t, spawn, WithSpawnProjectParam(spawn, []string{"app"}, false), "one project: nothing to choose")
	other := NewSchemaOnlyTool("ask_user", "ask", map[string]interface{}{"type": "object", "properties": map[string]interface{}{}})
	assert.Same(t, other, WithSpawnProjectParam(other, []string{"app", "api"}, true))
}
