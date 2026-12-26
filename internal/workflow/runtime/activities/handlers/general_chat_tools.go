// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"slices"

	"google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// generalChatTools is every tool a general chat (a chat without a project,
// chats.general_chat) may be offered. It is the ceiling, not the offer: a turn
// is offered the names its node declares that are on this list, so a run of
// builtin://conversation loaded before the node declared any (and so without
// an execute_tools node to run them) is still offered nothing.
//
// The durable chat profile wins over workflow arguments and presets, so
// nothing a preset adds — loadable tools, spawn, named connections, bound
// parameters — reaches a general chat. Each entry must run without the user's
// machine (tools.NeedsMachine) and touch none of the user's files, machines or
// accounts: a general chat promises no access to them. To offer another tool,
// add it here AND to builtin://conversation's preloaded_tools, and bind in
// generalChatBindings any parameter of it that reaches for a project.
var generalChatTools = []string{
	tools.ToolWebSearch,
	tools.ToolFetch,
	tools.ToolReadAttachment,
	tools.ToolSourcegraph,
	tools.ToolGenerateImage,
	tools.ToolAskUser,
}

// generalChatBindings are the parameters of generalChatTools a general chat
// fixes, so the model is never shown them: each writes into a project, and a
// general chat has none. Bound to their empty value, the tool behaves as if
// they were omitted.
var generalChatBindings = map[string]map[string]string{
	// The image is stored and returned in the chat either way; save_to only
	// also writes it to disk, and repo says which checkout save_to is in.
	tools.ToolGenerateImage: {"save_to": "", "repo": ""},
}

// generalChatToolsNote is the system note a general chat's turn gets when it
// was offered any tool. It names no tool, so it stays true as generalChatTools
// grows.
const generalChatToolsNote = "Use your tools when an answer depends on current or external " +
	"information. You can see files the user attaches to this conversation: images and text are " +
	"provided in the conversation, and documents can be read with read_attachment when offered. You have no " +
	"access to the user's computer, other files or accounts. If a task needs them, tell the user " +
	"they can move this conversation into a project with \"Continue in a project\"."

// generalChatToolsConfig is the tools_config a general chat's turn runs with:
// the node's preloaded tools that generalChatTools allows, bound by
// generalChatBindings, and nothing else of the node's declaration. nil (no
// tools) when the node allows none.
func generalChatToolsConfig(declared *reliantv1.ToolsConfig) *reliantv1.ToolsConfig {
	allowed := generalChatToolNames(model.CelStringListValue(declared.GetPreloadedTools()))
	if len(allowed) == 0 {
		return nil
	}
	tc := &reliantv1.ToolsConfig{PreloadedTools: &reliantv1.CelStringList{
		Value: &reliantv1.CelStringList_Literal{Literal: &reliantv1.StringList{Values: allowed}},
	}}
	for _, name := range allowed {
		params, ok := generalChatBindings[name]
		if !ok {
			continue
		}
		bound := &structpb.Struct{Fields: make(map[string]*structpb.Value, len(params))}
		for param, value := range params {
			bound.Fields[param] = structpb.NewStringValue(value)
		}
		if tc.Tools == nil {
			tc.Tools = map[string]*structpb.Struct{}
		}
		tc.Tools[name] = bound
	}
	return tc
}

// generalChatAccess narrows a general chat's resolved access to
// generalChatTools, with nothing load_tool may reach. A declaration with no
// loadable_tools resolves to "load anything" (tools.ToolAccess.LoadableAll),
// so this is what keeps load_tool away. It runs after the no-machine
// narrowing, which hands every no-machine run request_machine: a general chat
// cannot be given a machine (it is continued in a project instead), so it is
// never offered one.
func generalChatAccess(access tools.ToolAccess) tools.ToolAccess {
	return tools.ToolAccess{
		Preloaded: generalChatToolNames(access.Preloaded),
		Named:     generalChatToolNames(access.Named),
	}
}

// generalChatToolNames keeps the names generalChatTools allows, in order.
func generalChatToolNames(names []string) []string {
	var kept []string
	for _, name := range names {
		if slices.Contains(generalChatTools, name) && !slices.Contains(kept, name) {
			kept = append(kept, name)
		}
	}
	return kept
}
