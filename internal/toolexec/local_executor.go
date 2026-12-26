// Copyright (c) 2025 Reliant Labs
package toolexec

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/ospath"
	"github.com/reliant-labs/reliant/internal/rctx"
)

// LocalToolExecutor handles the shared logic for executing tools locally (in-process or via daemon)
type LocalToolExecutor struct {
	toolsFactory *tools.ToolsFactory
	daemon       daemon.Client
	mcpBinder    MCPContextBinder
	egress       EgressLimiter
}

// NewLocalToolExecutor creates a new local tool executor
func NewLocalToolExecutor(toolsFactory *tools.ToolsFactory) *LocalToolExecutor {
	return &LocalToolExecutor{
		toolsFactory: toolsFactory,
	}
}

// SetDaemonClient sets the daemon client for tool execution.
// When set, tools receive it via rctx.ToolContext.Daemon.
func (e *LocalToolExecutor) SetDaemonClient(d daemon.Client) {
	e.daemon = d
}

// DaemonEgressSubject is the one subject every egress call through a
// LocalToolExecutor is keyed on. A daemon serves one user, so its rate and
// in-flight budgets are the daemon's own; there is no second account to tell
// apart from the first.
const DaemonEgressSubject = "daemon"

// SetEgressLimiter bounds the egress tools this executor runs (fetch,
// websearch, sourcegraph, integration actions): the daemon's cap on what one
// machine pushes at a third party, and out of the hub's shared NAT when it is a
// managed daemon. Nil (the default) admits everything.
//
// An abuse brake for a well-behaved daemon, not a security boundary: the
// daemon is user-controlled and can run without it. The server-side NAT
// protections are the backstop.
func (e *LocalToolExecutor) SetEgressLimiter(l EgressLimiter) { e.egress = l }

// SetMCPContextBinder sets the execution-time MCP binder.
func (e *LocalToolExecutor) SetMCPContextBinder(binder MCPContextBinder) {
	e.mcpBinder = binder
}

// ExecutionResult holds the result of local tool execution
type ExecutionResult struct {
	Success      bool
	IsError      bool
	Backgrounded bool // True if tool was converted to background execution
	Content      string
	Metadata     string
	ErrorMessage string
	ErrorCode    string
	BinaryParts  []message.BinaryContent // Binary content (images, PDFs)
}

// ExecuteToolWithDaemon executes a tool locally with an explicit daemon client,
// without mutating the executor's shared field. This is the thread-safe variant
// used by RemoteExecutor.executeOnServer where each request may target a
// different user's daemon.
func (e *LocalToolExecutor) ExecuteToolWithDaemon(
	ctx context.Context,
	toolName string,
	toolInput string,
	toolCallID string,
	timeoutMs int,
	contextMap map[string]interface{},
	daemonOverride daemon.Client,
) *ExecutionResult {
	return e.executeTool(ctx, toolName, toolInput, toolCallID, timeoutMs, contextMap, daemonOverride)
}

// ExecuteTool executes a tool locally with the given parameters
// This is the single source of truth for local tool execution logic
func (e *LocalToolExecutor) ExecuteTool(
	ctx context.Context,
	toolName string,
	toolInput string,
	toolCallID string,
	timeoutMs int,
	contextMap map[string]interface{},
) *ExecutionResult {
	return e.executeTool(ctx, toolName, toolInput, toolCallID, timeoutMs, contextMap, e.daemon)
}

// executeTool is the internal implementation shared by ExecuteTool and ExecuteToolWithDaemon.
func (e *LocalToolExecutor) executeTool(
	ctx context.Context,
	toolName string,
	toolInput string,
	toolCallID string,
	timeoutMs int,
	contextMap map[string]interface{},
	daemonClient daemon.Client,
) *ExecutionResult {
	// Add user ID to context for analytics tracking
	if userID, ok := contextMap["user_id"].(string); ok && userID != "" {
		ctx = context.WithValue(ctx, auth.UserIDContextKey, userID)
	}

	// Parse tool input
	var inputMap map[string]interface{}
	if err := json.Unmarshal([]byte(toolInput), &inputMap); err != nil {
		return &ExecutionResult{
			Success:      false,
			IsError:      true,
			Content:      fmt.Sprintf("Failed to parse tool input: %v", err),
			ErrorMessage: err.Error(),
			ErrorCode:    "PARSE_ERROR",
		}
	}

	var tool tools.Tool

	// The run's org stamp (daemonpolicy.OrgStamp), from the worker that
	// enforces the org's policy. Whatever runs this call honours it: it is
	// carried on ctx for what starts MCP servers (mcp.Manager), and an MCP
	// tool of a server the org does not allow is refused here, before its
	// server is started. No stamp: today's behaviour exactly.
	stamp := daemonpolicy.OrgStampFrom(contextMap)
	ctx = daemonpolicy.WithOrgStamp(ctx, stamp)
	if !stamp.MCPToolAllowed(toolName) {
		return orgMCPRefusal(toolName)
	}

	// Extract context fields
	chatID, _ := contextMap["chat_id"].(string)
	thread, _ := contextMap["thread"].(string)

	// The project and its checkout on THIS machine: the request's project
	// path is the dispatcher's projectcheckout resolution for the machine the
	// call was pinned to, never projects.path.
	var project *rctx.Project
	if projectMap, ok := contextMap["project"].(map[string]interface{}); ok {
		projectID, _ := projectMap["id"].(string)
		projectPath, _ := projectMap["path"].(string)
		projectName, _ := projectMap["name"].(string)

		project = &rctx.Project{
			ID:       projectID,
			Name:     projectName,
			Checkout: projectPath,
		}
	}

	// Extract worktree info if present
	var worktreeInfo *rctx.WorktreeInfo
	if worktreeMap, ok := contextMap["worktree"].(map[string]interface{}); ok {
		worktreeID, _ := worktreeMap["id"].(string)
		worktreePath, _ := worktreeMap["path"].(string)
		worktreeDaemonID, _ := worktreeMap["daemon_id"].(string)
		if worktreePath != "" {
			worktreeInfo = &rctx.WorktreeInfo{
				ID:       worktreeID,
				Path:     worktreePath,
				DaemonID: worktreeDaemonID,
			}
		}
	}

	// Create tool context with worktree info
	toolContext := rctx.NewToolContext(ctx, chatID, thread, project, worktreeInfo)
	// A workflow run step, marked by the server (ToolRequest.RunStep). Read
	// from the context map only — never from toolInput, which a model writes.
	toolContext.RunStep, _ = contextMap[RunStepContextKey].(bool)
	if toolContext.RunStep {
		toolContext.RunWorkDir, _ = contextMap[RunWorkDirContextKey].(string)
	}
	// A group chat's folder, where a call that names no repo starts. Only an
	// absolute path is a folder; anything else is ignored.
	if folder, _ := contextMap[GroupFolderContextKey].(string); ospath.IsAbs(folder) {
		toolContext.GroupFolder = ospath.Clean(folder)
	}
	toolContext.BoundParams = boundParamsFrom(contextMap)
	if machine, ok := contextMap[RunMachineContextKey].(map[string]interface{}); ok {
		toolContext.RunMachine.ID, _ = machine["id"].(string)
		toolContext.RunMachine.Name, _ = machine["name"].(string)
	}
	toolContext.CPUWeight = cpuWeightFromContext(contextMap)
	toolContext.CPUTier = cpuTierFromContext(contextMap)

	// Decode the project's nested repos so tools with a `repo` param can
	// resolve it to a workspace-relative path. Absent when single-repo.
	if repos, ok := reposFromContext(contextMap); ok {
		toolContext.Repos = repos
	}
	// The limit on this call's file access, when the server set one: on the
	// daemon client, and on the context for a tool that opens files itself.
	if scope := fileScopeOf(toolContext, contextMap, inputMap); scope != nil {
		toolContext = toolContext.WithContext(daemonpolicy.WithFileScope(toolContext.Context, scope))
		daemonClient = daemon.WithFileScope(daemonClient, scope)
	}
	toolContext = toolContext.WithContext(daemonpolicy.WithProcessScope(toolContext.Context, processScopeOf(toolContext)))
	if daemonClient != nil {
		// An org that forces `credentials: none` on its runs' commands
		// (the worker's OrgStamp; RemoteExecutor.applyMachinePolicy) gets it
		// on every command this tool builds, here on the worker and on a
		// machine that reads the stamp: the tool reaches a command only
		// through this client.
		if stamp.CredentialsForced() {
			daemonClient = daemon.ForceCredentialsNone(daemonClient)
		}
		toolContext = toolContext.WithDaemon(daemonClient)
	}
	if e.mcpBinder != nil {
		toolContext = e.mcpBinder.Bind(toolContext)
	}

	workingDir := toolContext.WorkingDir()
	if toolContext.MCP != nil && workingDir != "" && strings.HasPrefix(strings.TrimSpace(toolName), "mcp__") {
		toolContext.MCP.EnsureProjectServersLoaded(toolContext.Context, workingDir)
	}

	toolsFactory := e.toolsFactory
	if toolsFactory != nil {
		toolsFactory = toolsFactory.WithMCPProjectPath(workingDir)
	}

	// The executor's factory was created at startup without the project's
	// skills, so the skill tool gets them from the context: execute_tools
	// reads them from the project's config row when its batch calls `skill`.
	// They used to come from a process-global store that call_llm filled,
	// which a worker restart — or a second worker — emptied.
	if toolsFactory != nil {
		if skills := tools.SkillsFrom(ctx); len(skills) > 0 {
			toolsFactory = toolsFactory.WithSkills(skills)
		}
	}

	if toolsFactory == nil {
		return &ExecutionResult{
			Success:      false,
			IsError:      true,
			Content:      "Tool execution failed: tools factory is not configured",
			ErrorMessage: "tools factory not configured",
			ErrorCode:    "EXECUTION_ERROR",
		}
	}

	// Get tool from factory (project-scoped for MCP tools)
	tool = toolsFactory.GetToolByName(toolName, toolContext.MCP)
	// A feature-gated tool the turn's capability set does not entitle (or a
	// call that carries no set) does not exist for this caller: it is not
	// found, exactly as a name outside the registry is.
	if tool != nil && tools.CapabilitiesFrom(ctx).HidesTool(toolName) {
		tool = nil
	}
	if tool == nil {
		return &ExecutionResult{
			Success:      false,
			IsError:      true,
			Content:      fmt.Sprintf("Tool '%s' not found", toolName),
			ErrorMessage: fmt.Sprintf("tool not found: %s", toolName),
			ErrorCode:    "TOOL_NOT_FOUND",
		}
	}

	// The org's MCP allowlist, on the server the name actually resolved to:
	// the name-prefix check above only keeps a disallowed server from being
	// started, and cannot tell server "a" from server "a__b" by a name.
	if mcpTool, ok := tool.(interface{ MCPServer() string }); ok && !stamp.MCPServerAllowed(mcpTool.MCPServer()) {
		return orgMCPRefusal(toolName)
	}

	// Admitted only once the tool is known to exist, so a daemon without it
	// still answers TOOL_NOT_FOUND (which is how prefer-daemon falls back).
	releaseEgress, refusal := e.admitEgress(ctx, toolName, toolInput)
	if refusal != nil {
		return refusal
	}
	defer releaseEgress()

	// Apply timeout
	if timeoutMs > 0 {
		timeout := time.Duration(timeoutMs) * time.Millisecond
		toolContext, _ = toolContext.WithTimeout(timeout)
	}

	// Create tool call
	toolCall := tools.ToolCall{
		ID:    toolCallID,
		Name:  toolName,
		Input: toolInput,
	}

	// Execute tool
	response, err := tool.Run(toolContext, toolCall)
	if err != nil {
		return &ExecutionResult{
			Success:      false,
			IsError:      true,
			Content:      fmt.Sprintf("Tool execution failed: %v", err),
			ErrorMessage: err.Error(),
			ErrorCode:    "EXECUTION_ERROR",
		}
	}

	return &ExecutionResult{
		Success:      true,
		IsError:      response.IsError,
		Backgrounded: response.Backgrounded,
		Content:      response.Content,
		Metadata:     response.Metadata,
		BinaryParts:  response.BinaryParts,
		ErrorMessage: "",
		ErrorCode:    "",
	}
}

// fileScopeOf is the file scope of the call (daemonpolicy.FileScope), nil when
// the server set none. Its directory is where the agent's shell would start
// for the same call: the repo it names, else the call's own directory.
func fileScopeOf(tc *rctx.ToolContext, contextMap, input map[string]interface{}) *daemonpolicy.FileScope {
	scope := daemonpolicy.FileScopeFrom(contextMap)
	if scope == nil {
		return nil
	}
	repo, _ := input["repo"].(string)
	dir, err := tools.ResolveRepoPath(tc, repo)
	if err != nil {
		dir = tc.CallDir()
	}
	scope.Dir = dir
	if scope.Machine = tc.RunMachine.ID; scope.Machine == "" {
		scope.Machine = tc.RunMachine.Name
	}
	return scope
}

// processScopeOf is which background processes the call may use: its chat's
// own, and those of the workspace it shares with other chats. A call with a file
// scope, which only an agent bound to `credentials: none` has, may use those its
// own thread started that way. nil for a call that belongs to no chat.
func processScopeOf(tc *rctx.ToolContext) *daemonpolicy.ProcessScope {
	if tc.ChatID == "" {
		return nil
	}
	scope := &daemonpolicy.ProcessScope{ChatID: tc.ChatID, ThreadID: tc.Thread, OwnOnly: daemonpolicy.FileScopeFromContext(tc.Context) != nil}
	// A group chat's commands start in its folder (rctx.GroupFolder), which
	// is not under the project's checkout.
	for _, dir := range []string{tc.WorkingDir(), tc.GroupFolder} {
		if dir != "" {
			scope.Dirs = append(scope.Dirs, dir)
		}
	}
	return scope
}

// boundParamsFrom is the parameters the run's configuration bound, as the
// server recorded them in the context map (ToolRequest.BoundParams). The map
// has crossed JSON on the way to a daemon, and stayed a []string on the way to
// a worker.
func boundParamsFrom(contextMap map[string]interface{}) []string {
	var out []string
	switch bound := contextMap[BoundParamsContextKey].(type) {
	case []string:
		out = append(out, bound...)
	case []interface{}:
		for _, name := range bound {
			if s, ok := name.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// reposFromContext is the project's nested repos as the server recorded them in
// the context map (ToolRequest.Repos), and whether the map carries any. Like
// boundParamsFrom it reads both shapes: a []interface{} once the map has
// crossed JSON on the way to a daemon, and the []map[string]interface{}
// toolContextMap built when it stays in process — a server-placed tool (view,
// edit, write). Reading only the first left every server-placed call with no
// repos, so its `repo` param failed "not found in project (available: root)"
// while shell and code_context resolved it (reliant#2755).
func reposFromContext(contextMap map[string]interface{}) ([]*core.Repo, bool) {
	var objs []map[string]interface{}
	switch raw := contextMap["repos"].(type) {
	case []map[string]interface{}:
		objs = raw
	case []interface{}:
		for _, item := range raw {
			if obj, ok := item.(map[string]interface{}); ok {
				objs = append(objs, obj)
			}
		}
	default:
		return nil, false
	}
	repos := make([]*core.Repo, 0, len(objs))
	for _, obj := range objs {
		id, _ := obj["id"].(string)
		name, _ := obj["name"].(string)
		rel, _ := obj["relative_path"].(string)
		repos = append(repos, &core.Repo{ID: id, Name: name, RelativePath: rel})
	}
	return repos, true
}

// orgMCPRefusal is the result of an MCP tool call the run's org does not allow.
func orgMCPRefusal(toolName string) *ExecutionResult {
	return &ExecutionResult{
		Success:      false,
		IsError:      true,
		Content:      fmt.Sprintf("Your organization does not allow the MCP server of %s for its agents.", toolName),
		ErrorMessage: "refused by the organization's MCP policy",
		ErrorCode:    ErrorCodeOrgPolicy,
	}
}
