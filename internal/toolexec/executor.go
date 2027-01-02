// Copyright (c) 2025 Reliant Labs
package toolexec

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/models/message"
)

// DefaultToolTimeout bounds a single tool call. It is the hard ceiling every
// blocking tool must stay under: the execution context cancels the call when
// it elapses, which surfaces to the model as an error rather than as a result.
//
// Sized for the blocking waiters (shell_wait) rather than for a typical
// command, because those are what press against it. shell_wait deliberately
// returns a minute early so it can answer "still running, call again" instead
// of being cancelled mid-flight, so this is defined in terms of that budget —
// the two cannot drift apart.
const DefaultToolTimeout = tools.MaxBlockingToolWait + time.Minute

// ToolExecutor defines the interface for executing tools
// Implementation: RemoteExecutor (DB-backed queue + daemon gRPC stream delivery)
type ToolExecutor interface {
	// ExecuteTool executes a tool and returns the result
	ExecuteTool(ctx context.Context, req *ToolRequest) (*ToolResult, error)

	// Close cleans up resources
	Close() error
}

// ToolRequest represents a tool execution request
// All fields are primitives - ToolContext is reconstructed as needed
type ToolRequest struct {
	// Tool identification
	ToolName       string // Name of the tool to execute
	ToolInput      string // JSON-encoded tool parameters
	ToolCallID     string // ID from LLM tool call
	ContentBlockID string // Database content block ID

	// Required identifiers
	UserID     string // User who owns this execution (REQUIRED for routing)
	ChatID     string // Chat this execution belongs to (REQUIRED)
	ProjectID  string // Project ID (REQUIRED)
	WorktreeID string // Worktree ID (optional, empty if none)
	// OrgID is the org the run belongs to (its chat's, chats.org_id), whose
	// policy governs the call (RemoteExecutor.ExecuteTool). Empty for work
	// outside any org.
	OrgID string
	// orgStamp is the daemon-relevant part of OrgID's policy that the worker
	// enforces for this call (its MCP allowlist, refuseMCPByOrgPolicy; its
	// forced credentials:none, applyMachinePolicy), carried to the daemon in
	// the context map (OrgPolicyContextKey). Set by RemoteExecutor only.
	orgStamp *daemonpolicy.OrgStamp
	// WorktreeDaemonID is the daemon that owns the worktree's checkout
	// (rctx.WorktreeInfo.DaemonID). Empty for the main checkout.
	WorktreeDaemonID string

	// Context for tool execution (primitives only)
	Thread       string // Thread path (UUID matching workflow ID)
	MessageID    string // Message that triggered this tool call
	ProjectPath  string // Absolute path to project root
	ProjectName  string // Project display name
	WorktreePath string // Absolute path to worktree (empty if using project path)
	// GroupFolder is a group chat's folder of links to its projects'
	// checkouts on the machine running the call (internal/groupworkspace),
	// where a call that names no repo starts. Set by execute_tools only once
	// that machine's daemon made the folder; it travels in the server-built
	// context map (GroupFolderContextKey). Empty for every other call.
	GroupFolder string

	// Execution options
	WorkingDir  string            // Override working directory (optional)
	Timeout     time.Duration     // Execution timeout
	Environment map[string]string // Additional environment variables

	// Daemon targeting - specifies which daemon should execute this request.
	// nil means use default daemon resolution (local → cloud → wake).
	DaemonSelector *DaemonSelector // Target daemon selector (optional)

	// MachineRefused is why the call may not use a machine for its project
	// (handlers.machineRefusal), worded for the person and the agent; empty
	// when it may. The call then runs on the server alone, and what it would
	// do on a machine fails with this text. It is about this call, unlike
	// nomachine.With, which is about the whole run: a run this call starts is
	// judged by its own project. Only execute_tools sets it.
	MachineRefused string

	// RunStep marks a workflow `run` node's command, as opposed to a model's
	// tool call. Only the run-step executor (handlers.RemoteRunExecutor) sets
	// it; the agent path (execute_tools) never does. It travels in the
	// server-built context map (RunStepContextKey), not in ToolInput, so
	// nothing a model writes can set it. The shell tool reads it as
	// rctx.ToolContext.RunStep and lets the node's own timeout bound the
	// command instead of the model's 10-minute cap.
	RunStep bool

	// RequestID is the transport id the daemon knows this call by (its result
	// subject, its outbox entry, the key tool.status answers for). Empty mints
	// a fresh one per call, which is what every caller but one wants. A run
	// step names it (handlers.runStepRequestID), from its activity and the
	// same on every attempt, so a retry on another worker can find the command
	// its first attempt started (RemoteExecutor.ReattachTool) instead of
	// running it again. It must be unique per execution and match
	// [A-Za-z0-9_-]{1,128}; anything else is replaced by a fresh id.
	RequestID string

	// CPUWeight is the cpu.weight the run the call belongs to declared (its
	// root workflow's placement.cpu_weight): the daemon starts the commands
	// the call runs in cgroups at it. Set by the worker from the activity's
	// runtime context; it travels in the server-built context map
	// (RunCPUWeightContextKey), never in ToolInput. 0 for none.
	CPUWeight int

	// CPUTier is the CPU tier of the run the call belongs to
	// (internal/cputier): the daemon starts the commands the call runs
	// under the machine's cgroup for it. Server-built like CPUWeight
	// (RunCPUTierContextKey). "" for none.
	CPUTier string

	// BoundParams names the parameters the run's configuration bound for
	// this call (tools.ApplyBindings already merged their values into
	// ToolInput and refused a model value that differs). Only execute_tools
	// sets it, from the turn's capability set; it travels in the server-built
	// context map (BoundParamsContextKey) as rctx.ToolContext.BoundParams, so
	// a tool can tell a bound value from one the model wrote.
	BoundParams []string

	// FileScope limits the call's file access to what the agent's shell,
	// bound to `credentials: none`, may do (daemonpolicy.FileScope). Only
	// execute_tools sets it, from the turn's capability set; it travels in
	// the server-built context map (daemonpolicy.FileScopeKey), never in
	// ToolInput. nil for every other call.
	FileScope *daemonpolicy.FileScope

	// Repos lists every repo in the project. Tools with a `repo` param resolve
	// it to workspaceRoot/repo.relative_path. Empty for legacy single-repo /
	// projects.
	Repos []*core.Repo
}

// ToolResult represents the result of tool execution.
// This is an internal type for the toolexec package with execution-specific
// fields (timing, error codes). For the domain model, see message.ToolResult.
// Conversion: toolexec.ToolResult -> message.ToolResult happens in execute_tools.go.
type ToolResult struct {
	// Execution status
	Success      bool   // Whether execution succeeded
	IsError      bool   // Whether the content represents an error
	Backgrounded bool   // Whether the tool was converted to background execution
	Content      string // Tool output/result

	// Execution-specific metadata (not in domain model)
	Metadata     string    // JSON-encoded metadata
	StartTime    time.Time // Execution start time
	EndTime      time.Time // Execution end time
	ErrorMessage string    // Error message if success=false
	ErrorCode    string    // Error code for categorization

	// Binary content (images, PDFs) to pass to the LLM
	BinaryParts []message.BinaryContent

	// DaemonPending is true when the tool never ran because the machine it needs
	// is suspended or still starting (ErrDaemonPending). It carries the typed
	// error across the flattening into a result, so nothing downstream has to
	// parse Content to learn why the run is stuck.
	DaemonPending bool
	// NotDispatched is true when the call's failure proves the request never
	// reached a daemon (ErrNotDispatched), so nothing of it ran and sending it
	// again is safe for any tool. False says nothing either way.
	NotDispatched bool
	// RanOnDaemon is true when the call completed a round trip to a daemon. A
	// success with this set is proof the machine is reachable again.
	RanOnDaemon bool
	// DaemonID names the daemon that ran the call, as reported by the gateway
	// connection that answered. Recorded on a backgrounded call's row, because
	// that daemon is the only party that can later say the process ended.
	DaemonID string

	// ExecutedAt and FallbackReason report where a PlacementPreferDaemon call
	// actually ran (ExecutedAtDaemon / ExecutedAtServer) and, when that is the
	// server although a daemon was preferred, why (the Fallback* constants).
	// Empty for every other placement. They mirror the "_placement" note in
	// Metadata and the reliant_tool_execution_placement_total metric.
	ExecutedAt     string
	FallbackReason string
}

// Where a PlacementPreferDaemon call ran (ToolResult.ExecutedAt).
const (
	ExecutedAtDaemon = "daemon"
	ExecutedAtServer = "server"
)

// Why a PlacementPreferDaemon call ran on the server (ToolResult.FallbackReason).
const (
	// FallbackNoMachine: the run has no machine, by design, or the call may
	// not use one for its project (ToolRequest.MachineRefused).
	FallbackNoMachine = "no_machine"
	// FallbackNoRouter: this executor has no daemon transport.
	FallbackNoRouter = "no_router"
	// FallbackDispatchFailed: the daemon could not be reached or did not run
	// the tool: disconnected, suspended or starting, a transport failure, or a
	// daemon that predates the tool.
	FallbackDispatchFailed = "dispatch_failed"
)

// ExecutionMetrics provides telemetry for tool execution
type ExecutionMetrics struct {
	ToolName   string
	Success    bool
	Duration   time.Duration
	IsRemote   bool // True if executed remotely, false if local
	ErrorCode  string
	RetryCount int
}
