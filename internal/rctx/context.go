// Copyright (c) 2025 Reliant Labs
//
// Leaf utility package: the exported surface is concrete helpers over the
// stdlib or the OS, with no collaborator to fake and no second implementation.
// An interface here would have exactly one implementor and one caller shape,
// which is indirection without a seam.
//
//forge:exclude-contract: request-scoped tool context value types
package rctx

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/mcp"
)

// WorktreeInfo contains worktree-related context
type WorktreeInfo struct {
	ID   string
	Path string
	// RepoID identifies which nested repo this worktree belongs to.
	// Empty for legacy single-repo projects whose worktrees pre-date the
	// multi-repo migration.
	RepoID string
	// RepoPath is the absolute on-disk path of the repo's git root.
	// For legacy single-repo projects this equals the project path.
	// Tools that run git commands should use this, not Project.Checkout,
	// so they target the correct nested repo.
	RepoPath string
	// DaemonID is the daemon that owns this worktree's checkouts on disk.
	// Tool execution must route here so a worktree-bound chat runs against its
	// actual branch. Empty for the main checkout (every daemon has it) and for
	// pre-existing worktree rows created before daemon ownership was recorded.
	DaemonID string
}

// Project is the chat's project as a tool sees it on the machine running the
// call. Checkout is the project's main checkout ON THAT MACHINE — the request's
// project root, resolved at dispatch from the machine's own project_daemons
// row (internal/projectcheckout). It is deliberately not a db.Project:
// projects.path is where the project was created, on whichever machine created
// it, and is never a directory a tool may use.
type Project struct {
	ID       string
	Name     string
	Checkout string
}

// ToolContext is a minimal context for tool execution in V2
// It provides only what tools actually need without requiring V1 sessions
type ToolContext struct {
	context.Context // Standard context for cancellation, etc.

	// Identifiers
	ChatID    string // Chat this tool execution belongs to
	MessageID string // Message that triggered this tool call (optional)
	Thread    string // Thread path for this execution (UUID matching workflow ID)

	// Execution context
	Project  *Project      // the project and its checkout on this machine
	Worktree *WorktreeInfo // Worktree for working directory

	// Repos is the list of nested repos in the project. Each repo's nested
	// path (relative to the workspace root, i.e. worktree.Path or Project.Checkout)
	// is the on-disk location of that repo's checkout for this chat. Tools
	// resolve a `repo` param to workspaceRoot/repo.relative_path. Empty for
	// legacy single-repo projects.
	Repos []*core.Repo

	// GroupFolder is a group chat's folder on this machine: a link per
	// project of the chat to its checkout, side by side
	// (internal/groupworkspace). It is where a call that names no repo
	// starts (CallDir), and nothing else: the project's root, its repos, its
	// git and its config stay WorkingDir's. Empty for every other chat, and
	// for a call the server routed to one project. Set only from the
	// request's server-built context (toolexec.GroupFolderContextKey).
	GroupFolder string

	// Daemon provides filesystem and execution primitives on the user's machine.
	// Nil when no daemon is available (tools that need it should check and return an error).
	Daemon daemon.Client

	// MCP provides execution-time MCP access for tool discovery and invocation.
	// Implementations may be local-manager-backed or daemon/NATS-backed.
	MCP mcp.Runtime

	// RunStep is true when the call is a workflow `run` node's command rather
	// than a model's tool call. The shell tool then honours the node's declared
	// timeout instead of the model's 10-minute foreground cap.
	//
	// It is set only from the request's server-built context
	// (toolexec.ToolRequest.RunStep, which only the run-step executor sets),
	// never from tool input, so a model cannot claim it.
	RunStep bool

	// RunWorkDir is a run step's working directory: the run node's work_dir
	// (resolved against its checkout), else the checkout. Set only with
	// RunStep, from the request's server-built context, never tool input.
	RunWorkDir string

	// BoundParams names the tool's parameters that the run's configuration
	// (the workflow's tool_params, a preset, a global setting) bound for this
	// call. Their values are in the tool input, merged there by
	// tools.ApplyBindings, which refuses a call whose own value for one
	// differs; so a parameter named here holds the bound value, not the
	// model's. Set only from the request's server-built context
	// (toolexec.BoundParamsContextKey), never from tool input.
	BoundParams []string

	// RunMachine is the machine the server routed this call's run to, as the
	// run's daemon selector names it (a workflow or node `daemon:`): an exact
	// id, or a name that may also be an id. Zero when the run had no selector
	// and its calls go to the chat's default machine. Set only from the
	// request's server-built context (toolexec.RunMachineContextKey).
	RunMachine RunMachine

	// CPUWeight is the cpu.weight the run this call belongs to declared
	// (its root workflow's placement.cpu_weight), which the shell tool hands
	// the daemon with each command for its cgroup. Set only from the
	// request's server-built context (toolexec.RunCPUWeightContextKey); 0
	// for none.
	CPUWeight int

	// CPUTier is the CPU tier of the run this call belongs to
	// (internal/cputier), which the shell tool hands the daemon with each
	// command for the cgroup its own goes under. Set only from the
	// request's server-built context (toolexec.RunCPUTierContextKey); ""
	// for none.
	CPUTier string
}

// RunMachine names the machine a run's selector routes it to.
type RunMachine struct {
	ID   string
	Name string
}

// NewToolContext creates a context for V2 tool execution
// This doesn't require a session since V2 uses threads/contexts instead
func NewToolContext(ctx context.Context, chatID, thread string, proj *Project, worktree *WorktreeInfo) *ToolContext {
	return &ToolContext{
		Context:  ctx,
		ChatID:   chatID,
		Project:  proj,
		Worktree: worktree,
		Thread:   thread,
	}
}

// WithDaemon returns a copy of the ToolContext with the given daemon client.
// IsBound reports whether the run's configuration bound the tool parameter
// name for this call (BoundParams).
func (tc *ToolContext) IsBound(name string) bool {
	if tc == nil {
		return false
	}
	for _, b := range tc.BoundParams {
		if b == name {
			return true
		}
	}
	return false
}

func (tc *ToolContext) WithDaemon(d daemon.Client) *ToolContext {
	newTC := *tc
	newTC.Daemon = d
	return &newTC
}

// WithMCP returns a copy of the ToolContext with the given MCP runtime.
func (tc *ToolContext) WithMCP(runtime mcp.Runtime) *ToolContext {
	newTC := *tc
	newTC.MCP = runtime
	return &newTC
}

// WithMessageID adds message context to a ToolContext
func (tc *ToolContext) WithMessageID(messageID string) *ToolContext {
	newTC := *tc
	newTC.MessageID = messageID
	return &newTC
}

// WorkingDir returns the working directory for file operations
func (tc *ToolContext) WorkingDir() string {
	if tc.Worktree != nil {
		return tc.Worktree.Path
	}
	if tc.Project != nil {
		return tc.Project.Checkout
	}
	return ""
}

// CallDir is where a call that names no repo starts, and what its relative
// paths resolve against: the group chat's folder when it has one, else
// WorkingDir.
func (tc *ToolContext) CallDir() string {
	if tc.GroupFolder != "" {
		return tc.GroupFolder
	}
	return tc.WorkingDir()
}

// GitDir returns the absolute path of the underlying git repo for this
// execution context — the directory that should be the cwd for git
// commands targeting the parent repo (worktree add/list/prune, etc.).
// Falls back to WorkingDir for legacy contexts predating multi-repo.
func (tc *ToolContext) GitDir() string {
	if tc.Worktree != nil && tc.Worktree.RepoPath != "" {
		return tc.Worktree.RepoPath
	}
	return tc.WorkingDir()
}

// WithCancel returns a copy with a new Done channel
func (c *ToolContext) WithCancel() (*ToolContext, context.CancelFunc) {
	ctx, cancel := context.WithCancel(c.Context)
	newC := *c // Copy all fields
	newC.Context = ctx
	return &newC, cancel
}

// WithTimeout returns a copy with a timeout
func (c *ToolContext) WithTimeout(timeout time.Duration) (*ToolContext, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(c.Context, timeout)
	newC := *c // Copy all fields
	newC.Context = ctx
	return &newC, cancel
}

// WithDeadline returns a copy with a deadline
func (c *ToolContext) WithDeadline(deadline time.Time) (*ToolContext, context.CancelFunc) {
	ctx, cancel := context.WithDeadline(c.Context, deadline)
	newC := *c // Copy all fields
	newC.Context = ctx
	return &newC, cancel
}

// WithValue returns a copy with an additional value
// This is for compatibility but should be avoided in favor of structured fields
func (c *ToolContext) WithValue(key, val interface{}) *ToolContext {
	newC := *c // Copy all fields
	newC.Context = context.WithValue(c.Context, key, val)
	return &newC
}

// HasProject returns true if a project is set in the context
func (c *ToolContext) HasProject() bool {
	return c.Project != nil
}

// Clone creates a shallow copy of the context
func (c *ToolContext) Clone() *ToolContext {
	newC := *c
	return &newC
}

// WithContext returns a new rctx.Context with the underlying context replaced
func (c *ToolContext) WithContext(ctx context.Context) *ToolContext {
	newC := *c
	newC.Context = ctx
	return &newC
}

// SIMPLIFIED CANCELLATION DESIGN:
// 1. Most operations (LLM calls, tools, sub-agents) respect cancellation immediately
// 2. Only critical database operations get a grace period to complete
// 3. No complex context switching - everything uses the main context

// IsCancelled checks if the context has been cancelled
// All operations should check this and stop immediately
func (c *ToolContext) IsCancelled() bool {
	return c.Err() != nil
}

type Worktree struct {
	ID   string
	Path string
}
