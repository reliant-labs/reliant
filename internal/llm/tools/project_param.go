// Copyright (c) 2025 Reliant Labs
package tools

import (
	"encoding/json"
	"fmt"

	"github.com/invopop/jsonschema"

	rctxpkg "github.com/reliant-labs/reliant/internal/rctx"
)

// A CHAT CAN WORK ACROSS SEVERAL PROJECTS: its primary (chats.project_id) and
// the projects attached to it. A file, search or shell call picks one with
// `project`, and `repo` keeps naming a repo inside the one it picked. In a
// chat started on a project group it is required where a call needs exactly
// one project (WithGroupProjectParam).
//
// `project` is the WORKER's argument, never a tool's. No tool's params struct
// has it, and every tool decodes its input strictly (additionalProperties:
// false, DisallowUnknownFields), so a daemon of any version would refuse a call
// that carried it. So it is added to the model-facing schema only
// (WithProjectParam, in call_llm, and only when the chat has more than one
// project), and execute_tools takes it out of the input (TakeProjectArg)
// before dispatch, rewriting the request to the chosen project's checkout. The
// daemon receives an ordinary single-project request.

// ProjectParam is the routing argument's name.
const ProjectParam = "project"

// projectRoutedTools are the built-in tools whose calls run in a checkout of
// the chat's project and take `repo` to name a repo inside it: the ones a
// `project` can send to another of the chat's projects.
// TestProjectRoutedToolsAreTheRepoTakingTools holds this list equal to the
// registry's built-in tools whose schema has `repo`, so a new one cannot be
// left out by accident. MCP and integration tools are never in it: their
// `repo` (a GitHub repository, say) means something else.
var projectRoutedTools = map[string]struct{}{
	ToolView:             {},
	ToolWrite:            {},
	ToolEdit:             {},
	ToolFindReplace:      {},
	ToolMoveCode:         {},
	ToolCodeContext:      {},
	ShellToolName:        {},
	ToolProveTest:        {},
	ToolSaveAttachment:   {},
	ToolPresentImage:     {},
	ToolAttachFile:       {},
	ToolComponentLibrary: {},
	ToolGenerateImage:    {},
	ToolGenerateVideo:    {},
}

// RoutesByProject reports whether a call to the tool named name can be sent to
// another of its chat's projects with `project`.
func RoutesByProject(name string) bool {
	_, ok := projectRoutedTools[name]
	return ok
}

// IN A GROUP CHAT, `project` IS NAMED ONLY WHERE A CALL NEEDS ONE PROJECT.
//
// A chat started on a project group works from its folder of links to every
// project's checkout, so a call that only addresses paths or runs a command
// needs no project: omitted, it starts in the folder. A call that needs
// exactly one project must say which, because the only project an omitted
// `project` could mean is the primary, and that the server picked, not the
// person or the model: such a call is refused, naming the projects to pick
// from (handlers' groupCallNeedsProject decides it, and the conversation
// carries on). WithGroupProjectParam says the same in the schema.

// oneProjectTools are the routed tools that work in one project's tree, never
// a group folder of links (ResolveRepoRoot): a group chat names the project on
// every call to them.
var oneProjectTools = map[string]struct{}{
	ToolCodeContext: {},
	ToolProveTest:   {},
}

// WorksInOneProject reports whether the tool named name works in one
// project's tree, so a group chat's call to it always names its project.
func WorksInOneProject(name string) bool {
	_, ok := oneProjectTools[name]
	return ok
}

// IN A GROUP CHAT THAT WORKS ON BRANCHES, AN EDIT NAMES ITS PROJECT.
//
// A group chat works on a branch per project, made on demand: once it works on
// branches (one of its projects has a branch workspace for it), the first edit
// in another project makes that project's branch workspace and links it into
// the folder in place of its main checkout, so a pull request covers only the
// repositories the chat changed. Which project an edit goes to is its
// `project`, so in such a chat an edit names it (EditsFiles; handlers'
// groupCallNeedsProject refuses one that does not, and the conversation
// carries on). The worktree tool takes `project` in every chat with several
// projects (WorktreeTakesProject); in a group chat, create with it makes that
// project's branch workspace the chat's.

// editTools are the routed tools that change files in the project they run
// in.
var editTools = map[string]struct{}{
	ToolWrite:          {},
	ToolEdit:           {},
	ToolFindReplace:    {},
	ToolMoveCode:       {},
	ToolSaveAttachment: {},
}

// EditsFiles reports whether the tool named name changes files in the
// project its call runs in, so a group chat that works on branches names
// that project on every call to it.
func EditsFiles(name string) bool {
	_, ok := editTools[name]
	return ok
}

// WorktreeTakesProject reports whether a call to the tool named name may carry
// `project` without routing by it: the worktree tool, whose `project` picks
// which of the chat's projects (the primary or an attached one, in any chat
// with several) its worktrees are in.
func WorktreeTakesProject(name string) bool {
	return name == ToolWorktree
}

// WithSpawnProjectParam is the spawn tool of a turn whose chat has several
// projects, offered `project` beside `worktree`: which of the chat's projects
// (accepted) the worktree is in. group says the chat was started on a project
// group, where an omitted `project` looks in every project alike; in a chat
// of attachments the primary's worktree of that name wins, as it did before
// spawn could reach an attached project. Like every `project`, it is the
// worker's, not a tool's: spawn is workflow-native (a SchemaOnlyTool), and the
// workflow reads it from the call's input. Any other tool, a spawn that is not
// a SchemaOnlyTool (a test's), and a chat with one project are returned as
// they are.
func WithSpawnProjectParam(tool Tool, accepted []string, group bool) Tool {
	spawn, ok := tool.(*SchemaOnlyTool)
	if !ok || spawn.name != ToolSpawn || len(accepted) < 2 || spawn.schemaMap == nil {
		return tool
	}
	props, ok := spawn.schemaMap["properties"].(map[string]any)
	if !ok {
		return tool
	}
	nextProps := make(map[string]any, len(props)+1)
	for k, v := range props {
		nextProps[k] = v
	}
	omitted := "Omitted, the worktree is looked up in every one of this chat's projects, the primary first, and a name more than one of them has is refused with the choices; "
	if !group {
		omitted = "Omitted, the primary's worktree of that name is used when it has one, else the worktree is looked up in the attached projects, and a name more than one of them has is refused with the choices; "
	}
	nextProps[ProjectParam] = map[string]any{
		"type": "string",
		"enum": append([]string(nil), accepted...),
		"description": "Multi-project chats only, with `worktree`: the project the worktree is in (the system prompt lists them). " + omitted +
			"`worktree` as `project/name` picks one too. The sub-agent then works in that project's worktree: its working directory is that worktree's checkout, and its calls run in that project.",
	}
	next := make(map[string]any, len(spawn.schemaMap))
	for k, v := range spawn.schemaMap {
		next[k] = v
	}
	next["properties"] = nextProps
	return &SchemaOnlyTool{name: spawn.name, description: spawn.description, schemaMap: next}
}

// GroupProjectParam is how a group chat's turn offers `project`.
type GroupProjectParam struct {
	// Accepted is every value `project` takes, the primary's first.
	Accepted []string
	// Omitted is where a call without `project` starts, as the description
	// words it ("the chat's group folder…").
	Omitted string
	// EveryCall: no call may omit it, because an omitted one could only run
	// in a branch workspace of the primary (the chat's, a thread's, a run
	// path).
	EveryCall bool
	// Branches: the chat works on branches, so an edit (EditsFiles) names
	// the project whose branch it changes.
	Branches bool
	// Home, with EveryCall, is the project whose workspace the turn works
	// in when it is not the primary: an agent spawned into a worktree of
	// another of the chat's projects. "" is the primary (Accepted[0]).
	Home string
}

// WithGroupProjectParam is WithProjectParam for a group chat: `project` is
// required on every call when p.EveryCall, and on a tool that works in one
// project's tree; elsewhere it is optional, required with `repo` by its
// description, and an omitted one means p.Omitted.
//
// The worktree tool is offered `project` too (WorktreeTakesProject), always
// optional: it picks the project the worktrees are in.
func WithGroupProjectParam(tool Tool, p GroupProjectParam) Tool {
	if tool != nil && WorktreeTakesProject(tool.Name()) && len(p.Accepted) >= 2 && tool.ParamSchema() != nil {
		return projectParamTool{Tool: tool, accepted: append([]string(nil), p.Accepted...), group: &p}
	}
	wrapped, ok := WithProjectParam(tool, p.Accepted, "").(projectParamTool)
	if !ok {
		return tool
	}
	wrapped.group = &p
	return wrapped
}

// WithProjectParam returns tool with `project` in the schema the model sees,
// accepting exactly the values in accepted; primary names the project an
// omitted `project` means (the primary, or the project the turn's thread is
// at home in). The worktree tool takes it too (WorktreeTakesProject). Any
// other tool that does not route by project (or whose schema has no `repo`,
// as a bound or reshaped copy might not) is returned as it is, as is every
// tool when there is nothing to choose between.
func WithProjectParam(tool Tool, accepted []string, primary string) Tool {
	if tool != nil && WorktreeTakesProject(tool.Name()) && len(accepted) >= 2 && tool.ParamSchema() != nil {
		return projectParamTool{Tool: tool, accepted: append([]string(nil), accepted...), primary: primary}
	}
	if tool == nil || len(accepted) < 2 || !RoutesByProject(tool.Name()) || !hasParam(tool.ParamSchema(), "repo") {
		return tool
	}
	return projectParamTool{Tool: tool, accepted: append([]string(nil), accepted...), primary: primary}
}

func hasParam(schema *jsonschema.Schema, name string) bool {
	if schema == nil || schema.Properties == nil {
		return false
	}
	_, ok := schema.Properties.Get(name)
	return ok
}

// projectParamTool is a tool offered with `project`. It exists only in the
// turn's tool array, for the schema; the executor builds the plain tool for
// every call, from input execute_tools has already taken `project` out of.
// Run and RequiresPermission take it out too, so the wrapper is safe to call
// directly.
type projectParamTool struct {
	Tool
	accepted []string
	primary  string
	// group is set for a group chat's turn (WithGroupProjectParam).
	group *GroupProjectParam
}

// ParamSchema is the tool's own model-facing schema plus `project`, a string
// limited to the chat's projects: optional, except where a group chat
// requires it (description). The tool's schema is copied, never changed: a
// hand-rolled tool may hand out a shared one.
func (t projectParamTool) ParamSchema() *jsonschema.Schema {
	inner := t.Tool.ParamSchema()
	if inner == nil {
		return nil
	}
	schema := *inner
	props := jsonschema.NewProperties()
	for pair := inner.Properties.Oldest(); pair != nil; pair = pair.Next() {
		props.Set(pair.Key, pair.Value)
	}
	enum := make([]any, len(t.accepted))
	for i, v := range t.accepted {
		enum[i] = v
	}
	description, required := t.description()
	props.Set(ProjectParam, &jsonschema.Schema{
		Type:        "string",
		Enum:        enum,
		Description: description,
	})
	schema.Properties = props
	if required {
		schema.Required = append(append([]string(nil), inner.Required...), ProjectParam)
	}
	return &schema
}

// description is `project`'s description, and whether the schema requires it.
func (t projectParamTool) description() (string, bool) {
	const which = "Which of this group chat's projects the call runs in (the system prompt lists them)."
	switch g := t.group; {
	case g != nil && WorktreeTakesProject(t.Name()):
		return "Group chats only. The project whose worktrees the action is on (the system prompt lists them). " +
			"With it, create makes the new worktree THIS CHAT's branch workspace of that project, unless the chat has one there already: the chat then works on branches, " +
			"its edits to that project run in the new worktree, the group folder links it in place of the project's main checkout, and each other project gets its own branch on its first edit. " +
			"list, get and delete act on that project's worktrees. Omit it for the primary project's, and create then makes a worktree the chat does not work in.", false
	case g == nil && WorktreeTakesProject(t.Name()):
		return fmt.Sprintf("Multi-project chats only. The project whose worktrees the action is on (the system prompt lists them): create makes the worktree in that project, "+
			"with one checkout per repository of it, and it appears in the Reliant sidebar under that project; list, get and delete act on that project's worktrees. "+
			"Omit it for %s. To work in a worktree it made, pass the same project to spawn: spawn(worktree=<name>, project=<project>).", t.omitted()), false
	case g == nil:
		return fmt.Sprintf("Multi-project chats only. Which of this chat's projects the call runs in (the system prompt lists them). "+
			"Omit it for %s. The call runs in that project's main checkout, and `repo` names a repo inside it.", t.omitted()), false
	case g.EveryCall && g.Home != "" && g.Home != t.accepted[0]:
		return which + " Required on every call: you work in a workspace of the project " + g.Home + ", so a call without it could only run there. " +
			g.Home + "'s calls run in that workspace, another project's in this chat's branch workspace of it (else its main checkout), and `repo` names a repo inside the project.", true
	case g.EveryCall:
		return which + " Required on every call: this chat works in a branch workspace of its primary project, " + t.accepted[0] + ", so a call without it could only run there. " +
			"The primary's calls run in that workspace, another project's in this chat's branch workspace of it (else its main checkout), and `repo` names a repo inside the project.", true
	case WorksInOneProject(t.Name()):
		return which + " Required: this tool works in one project's tree. It runs in that project's checkout, and `repo` names a repo inside it.", true
	case g.Branches && EditsFiles(t.Name()):
		return which + " Required: this chat works on branches, one per project, so an edit names the project whose branch it changes; the project's first edit makes its branch workspace. " +
			"The call runs in that branch workspace, its relative paths resolve there, and `repo` names a repo inside the project.", true
	default:
		return which + " Required with `repo`, which names a repo inside the project it picks; otherwise omit it unless the call must run in one project's checkout. " +
			"Omitted, the call starts in " + g.Omitted + ", and its relative paths resolve there.", false
	}
}

// omitted names the project an omitted `project` means in a chat of
// attachments: the primary, or the project of the workspace the turn's
// thread was sent to work in.
func (t projectParamTool) omitted() string {
	if len(t.accepted) > 0 && t.primary != "" && t.primary != t.accepted[0] {
		return fmt.Sprintf("%s, the project of the workspace you work in (the primary is %s)", t.primary, t.accepted[0])
	}
	return "the primary project, " + t.primary
}

// Unwrap returns the tool inside, for the optional interfaces callers look
// for on the turn's tools.
func (t projectParamTool) Unwrap() any {
	if u, ok := t.Tool.(interface{ Unwrap() any }); ok {
		return u.Unwrap()
	}
	return t.Tool
}

func (t projectParamTool) RequiresPermission(tc *rctxpkg.ToolContext, call ToolCall) (bool, error) {
	_, input, _, err := TakeProjectArg(call.Input)
	if err != nil {
		return false, fmt.Errorf("%w: %v", ErrInvalidParameters, err)
	}
	call.Input = input
	return t.Tool.RequiresPermission(tc, call)
}

func (t projectParamTool) Run(tc *rctxpkg.ToolContext, call ToolCall) (ToolResponse, error) {
	_, input, _, err := TakeProjectArg(call.Input)
	if err != nil {
		return NewTextErrorResponse(err.Error()), nil
	}
	call.Input = input
	return t.Tool.Run(tc, call)
}

// TakeProjectArg takes `project` out of a call's input: its value, the input
// without it, and whether the input had it. Input without the key is returned
// byte for byte, and so is input that is not a JSON object (the tool's own
// decoder reports that better). A `project` that is not a string is an error.
func TakeProjectArg(input string) (value, rest string, present bool, err error) {
	trimmed := trimJSONWhitespace(input)
	if trimmed == "" || trimmed[0] != '{' {
		return "", input, false, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &fields); err != nil {
		return "", input, false, nil
	}
	raw, ok := fields[ProjectParam]
	if !ok {
		return "", input, false, nil
	}
	if string(raw) != "null" {
		if err := json.Unmarshal(raw, &value); err != nil {
			return "", input, true, fmt.Errorf("`%s` must be a string naming one of this chat's projects", ProjectParam)
		}
	}
	delete(fields, ProjectParam)
	out, err := json.Marshal(fields)
	if err != nil {
		return "", input, true, fmt.Errorf("removing `%s` from the call: %w", ProjectParam, err)
	}
	return value, string(out), true, nil
}
