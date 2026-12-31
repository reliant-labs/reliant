// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"

	"github.com/reliant-labs/forge/pkg/orm"
	"go.temporal.io/sdk/activity"
	structpb "google.golang.org/protobuf/types/known/structpb"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/actingidentity"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/automationcred"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/daemonoffline"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/namedconn"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/nomachine"
	"github.com/reliant-labs/reliant/internal/orgfunding"
	cfgpkg "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/telemetry"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/toolinput"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/schema"
)

// ============================================================================
// TYPES (strongly typed inputs/outputs)
// ============================================================================

// ============================================================================
// TOOL EXECUTION CONTEXT BUILDER
// ============================================================================

// toolExecutionContext holds loaded context for tool execution
// It encapsulates context loading and ToolRequest building
type toolExecutionContext struct {
	// Loaded entities
	chat     *db.Chat
	project  *db.Project
	worktree *rctx.WorktreeInfo
	// worktreeThreadBound: the worktree is this thread's own (a sub-agent
	// spawned with `worktree`), not its chat's. It is then authoritative for the
	// thread: neither an inherited project-path override nor an inherited daemon
	// selector may move its tools off that checkout.
	worktreeThreadBound bool

	// repos lists the project's nested repos. Threaded into ToolRequest so
	// tools with a `repo` param can resolve it without a DB call. Empty for
	// single-repo / legacy projects.
	repos []*core.Repo

	// Tool execution parameters (from input, no DB lookup needed)
	chatID     string
	thread     string
	toolName   string
	toolInput  string
	toolCallID string

	// dispatchInput is the input the executor runs: toolInput with the
	// turn's bound parameters merged in (boundToolInput). toolInput stays the
	// model's own, which is what the tool_calls row and the transcript show:
	// a bound value can be a secret.
	dispatchInput string
	// boundParams names the parameters whose values in dispatchInput are
	// bound ones (boundToolInput): the request carries them to the tool
	// (toolexec.ToolRequest.BoundParams), which can then tell them from the
	// model's.
	boundParams []string
	// fileScope limits the call's file access (ExecuteToolsActivity.fileScope).
	fileScope *daemonpolicy.FileScope

	// cpuWeight is the cpu.weight the run declared (RuntimeContext.CPUWeight),
	// for the cgroups of the commands the call starts; 0 for none.
	cpuWeight int
	// cpuTier is the run's CPU tier (RuntimeContext.CPUTier), for the
	// cgroup those go under; "" for none.
	cpuTier string

	// projectPathOverride allows sub-workflows to specify a different working directory
	// When set, this path is used (rebased onto the call machine's checkout)
	// instead of the branch worktree's or the checkout itself
	projectPathOverride string

	// daemonSelector specifies which daemon should execute tools.
	// Set from the workflow or node daemon field. nil means use default resolution.
	daemonSelector *toolexec.DaemonSelector

	// checkout is the machine the call runs on and the project's checkout
	// there (resolveCallCheckout): the request's project root, and the main
	// checkout a run path is rebased onto.
	checkout callCheckout

	// groupFolder is the group chat's folder of its projects' checkouts on
	// that machine, where the call starts (toolexec.ToolRequest.GroupFolder);
	// "" runs it in its checkout, as every call did before (callGroupFolder).
	groupFolder string

	// note goes in front of the call's result: a branch workspace its edit
	// made (makeChatBranch).
	note string
	// branchTarget is the project a group chat's worktree call named, whose
	// created worktree becomes the chat's (bindCreatedWorktree).
	branchTarget *chatProject
	// relinkFolder puts the group folder's links right again once a branch
	// workspace is bound; nil when the batch has no folder.
	relinkFolder func(ctx context.Context)
	// chatPrimary is the chat's primary project when project is another of
	// its projects: the one a call named (routeCallProject), or the one its
	// thread is at home in (threadHome). Nil while project is the primary.
	chatPrimary *db.Project

	// omitInput and omitThread leave a column the database refused out of the
	// call's row (writeToolCall).
	omitInput  bool
	omitThread bool
}

// loadToolExecutionContext loads all required context for tool execution
// Uses chatID and thread directly from input - no message/block lookup required
// projectPathOverride allows sub-workflows to specify a different working directory
// Returns a toolExecutionContext or an error string if loading fails
func (a *ExecuteToolsActivity) loadToolExecutionContext(
	ctx context.Context,
	chatID, thread string,
	toolName, toolInput, toolCallID string,
	projectPathOverride string,
) (*toolExecutionContext, string) {
	tec := &toolExecutionContext{
		chatID:              chatID,
		thread:              thread,
		toolName:            toolName,
		toolInput:           toolInput,
		dispatchInput:       toolInput,
		toolCallID:          toolCallID,
		projectPathOverride: projectPathOverride,
		cpuWeight:           runCPUWeightOf(ctx),
		cpuTier:             runCPUTierOf(ctx),
	}

	// Load chat directly from chatID
	chat, err := chatviews.Of(a.repo).GetChat(ctx, chatID)
	if err != nil {
		return nil, fmt.Sprintf("Failed to load chat context: %v", err)
	}
	if chat.ProjectID == "" {
		return nil, "Chat has no project ID - chats must belong to a project"
	}
	tec.chat = chat

	// Missing workspace storage must use the same graceful failure path as
	// a project lookup error, rather than panicking in no-database setups.
	if a.rows == nil {
		return nil, "Failed to load project: workspace storage is unavailable"
	}

	// Load project
	project, err := a.rows.GetProject(ctx, chat.ProjectID)
	if err != nil {
		return nil, fmt.Sprintf("Failed to load project: %v", err)
	}
	tec.project = project

	// Load worktree (defaults to project path if not set or not found)
	wt, threadBound, err := a.loadWorktreeInfo(ctx, chat, project, thread)
	if errors.Is(err, errThreadWorkspaceArchived) && !tools.NeedsMachine(toolName) {
		// A tool that never touches the machine (spawn_send, report_bug,
		// load_tool, the GitHub tools) has no use for the workspace, so an
		// agent resumed after its workspace was archived can still report
		// and message its parent. It runs as an unbound thread would.
		wt, threadBound, err = &rctx.WorktreeInfo{}, false, nil
	}
	if err != nil {
		return nil, err.Error()
	}
	tec.worktree = wt
	tec.worktreeThreadBound = threadBound
	if threadBound {
		// A group chat's thread bound to a worktree of an attached project
		// works as that project's: its checkout, repos and machine
		// (threadHome). The chat's primary is still its primary.
		home, err := threadHome(ctx, a.rows, chat, project, wt.ID)
		switch {
		case err != nil && tools.NeedsMachine(toolName):
			return nil, err.Error()
		case err != nil:
			// As for an archived workspace above: it runs unbound.
			tec.worktree, tec.worktreeThreadBound = &rctx.WorktreeInfo{}, false
		case home != nil:
			tec.chatPrimary, tec.project, project = project, home, home
		}
	}

	// Load nested repos. Failures degrade gracefully: tools fall back to
	// single-repo behavior when repos is empty.
	if repos, err := a.rows.ListReposByProject(ctx, project.ID); err == nil {
		tec.repos = repos
	}

	return tec, ""
}

// errThreadWorkspaceArchived: the thread is bound to a workspace that was
// archived. Machine tools are refused; the rest run without it.
var errThreadWorkspaceArchived = errors.New("workspace archived")

// loadWorktreeInfo loads the call's branch worktree, if it runs in one.
//
// The worktree is the thread's when the thread has its own (a sub-agent
// spawned with a `worktree`), else the chat's. A result with no Path means the
// main checkout, which is resolved on the call's machine (buildToolRequest):
// the main worktree row mirrors projects.path, the creating machine's. A
// chat's worktree that cannot be loaded degrades to the main checkout, as it
// always has; a thread's does not, because that thread was sent to a specific
// workspace and running its tools in the main checkout instead would write to
// the wrong branch.
func (a *ExecuteToolsActivity) loadWorktreeInfo(ctx context.Context, chat *db.Chat, project *db.Project, thread string) (*rctx.WorktreeInfo, bool, error) {
	worktreeID, threadBound, err := effectiveWorktreeID(ctx, a.repo, chat, thread)
	if err != nil {
		return nil, false, err
	}
	if worktreeID == nil || *worktreeID == "" {
		return &rctx.WorktreeInfo{}, false, nil
	}

	worktree, err := a.rows.GetWorktree(ctx, *worktreeID)
	if err != nil {
		if threadBound {
			return nil, true, fmt.Errorf("this agent's workspace %s could not be loaded: %w", *worktreeID, err)
		}
		// Worktree not found: the main checkout.
		return &rctx.WorktreeInfo{}, false, nil
	}
	if threadBound && worktree.DeletedAt != nil {
		return nil, true, fmt.Errorf("this agent's workspace %q was archived, so its tools cannot run there: %w", worktree.Name, errThreadWorkspaceArchived)
	}

	// The main row mirrors projects.path: no path here. A thread bound to
	// it (threadBound with an empty Path) runs in the main checkout on the
	// call's machine (buildToolRequest).
	if worktree.IsMain {
		return &rctx.WorktreeInfo{ID: worktree.ID}, threadBound, nil
	}
	daemonID := ""
	if worktree.DaemonID != nil {
		daemonID = *worktree.DaemonID
	}
	return &rctx.WorktreeInfo{ID: worktree.ID, Path: worktree.Path, DaemonID: daemonID}, threadBound, nil
}

// buildToolRequest creates a ToolRequest from the loaded context
func (tec *toolExecutionContext) buildToolRequest() *toolexec.ToolRequest {
	// Determine effective working directory path. Priority: thread-bound
	// worktree > projectPathOverride (rebased onto this machine's checkout) >
	// branch worktree > this machine's checkout.
	effectiveWorktreePath := tec.checkout.path(tec.projectPathOverride, tec.worktree.Path)
	switch {
	case tec.worktreeThreadBound && tec.worktree.Path != "":
		effectiveWorktreePath = tec.worktree.Path
	case tec.worktreeThreadBound:
		// Bound to the main worktree row: the main checkout on this
		// machine, never the path the thread inherited.
		effectiveWorktreePath = tec.checkout.main.Path
	}

	return &toolexec.ToolRequest{
		ToolName:         tec.toolName,
		ToolInput:        tec.dispatchInput,
		ToolCallID:       tec.toolCallID,
		ContentBlockID:   "", // Not required - tool calls can be ephemeral
		UserID:           tec.actingUserID(),
		ChatID:           tec.chat.ID,
		ProjectID:        tec.project.ID,
		WorktreeID:       tec.worktree.ID,
		OrgID:            chatOrgID(tec.chat),
		WorktreeDaemonID: tec.worktree.DaemonID,
		Thread:           tec.thread,
		MessageID:        "",                     // Not required - tool calls can be ephemeral
		ProjectPath:      tec.checkout.main.Path, // the project's checkout on the machine running the call
		ProjectName:      tec.project.Name,
		WorktreePath:     effectiveWorktreePath, // Uses override if set
		GroupFolder:      tec.groupFolder,
		Timeout:          toolexec.DefaultToolTimeout,
		DaemonSelector:   tec.daemonSelector,
		Repos:            tec.repos,
		BoundParams:      tec.boundParams,
		FileScope:        tec.fileScope,
		CPUWeight:        tec.cpuWeight,
		CPUTier:          tec.cpuTier,
	}
}

// chatID returns the chat ID for status emissions
// actingUserID is the person a tool call executes as: the user its request
// carries (buildToolRequest), and the one its run scope is bound to.
func (tec *toolExecutionContext) actingUserID() string {
	return tec.project.UserID
}

func (tec *toolExecutionContext) getChatID() string {
	return tec.chatID
}

// threadID is the thread the call runs on, as the record's optional column.
func (tec *toolExecutionContext) threadID() *string {
	if tec.thread == "" {
		return nil
	}
	thread := tec.thread
	return &thread
}

// toolCallIsThisThreads reports whether a recorded call is the one chatID's
// thread is dispatching, rather than another call that happens to share its
// provider-chosen id. A record that never learned its thread is compared on
// the chat alone.
func toolCallIsThisThreads(call *core.ToolCall, chatID, thread string) bool {
	if call.ChatID != chatID {
		return false
	}
	return call.ThreadID == nil || *call.ThreadID == "" || thread == "" || *call.ThreadID == thread
}

func ptrValue(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ============================================================================
// ACTIVITY IMPLEMENTATION
// ============================================================================

// ExecuteToolsActivity implements the execute_tools activity.
// This activity executes multiple tool calls in parallel and returns all results
type ExecuteToolsActivity struct {
	repo     ExecuteToolsStore
	triggers AttendanceTriggers
	// limits remembers what each chat's launch limits its run to.
	limits       *launchLimits
	updates      UserRefetcher
	preemption   MailboxPreempter
	releases     WaitReleaseReader
	rows         WorkspaceRows
	toolCalls    ToolCalls
	toolExecutor toolexec.ToolExecutor
	// results reads the durable result of a finished tool call. Set by
	// WithToolCallResults.
	results ToolCallResults
	// funding reads what a chat's person said about spending their own
	// accounts (runFunding). Set by WithRunFunding; nil is org_only.
	funding RunFundingStore
	// reviver brings an archived worktree back when its chat works in it
	// again. Set by WithWorktreeReviver; nil revives nothing.
	reviver WorktreeReviver
	// configProvider resolves the project's skills for the skill tool. Set by
	// WithConfigProvider; nil means the skill tool sees none.
	configProvider cfgpkg.ConfigProvider
	// machines resolves a call's selector to the machine whose synced config
	// it reads (configMachine). Set by WithDaemonRouter; nil reads the
	// project's union for any selector that names no id.
	machines toolexec.DaemonRouter
	// preemptionPoll is how often a preemptable call checks for mail; zero
	// means preemptionPollInterval. Only tests set it.
	preemptionPoll time.Duration
	// folderClock times the waits for a group chat's folder
	// (awaitAdvertisedFolder); zero is the real clock. Only tests set it.
	folderClock folderClock
	// chatProjects reads the projects attached to a chat, which a call's
	// `project` can route it to (routeCallProject). Set by WithChatProjects;
	// nil makes every chat its primary project alone.
	chatProjects ChatProjectLister
	// usage records each call in the tool usage ledger. Set by
	// WithToolUsage; nil records nothing.
	usage ToolUsageRecorder
	// prLinks links the chat to the pull requests its shell commands report.
	// Set by WithShellPRLinks; nil links none.
	prLinks ShellPRLinker
	// branches makes a group chat's branch workspaces on demand. Set by
	// WithChatBranches; nil makes none.
	branches ChatBranchStore
}

// WithUpdates sets what tells the owner's clients a workspace changed; nil
// announces nothing.
func (a *ExecuteToolsActivity) WithUpdates(u UserRefetcher) *ExecuteToolsActivity {
	a.updates = u
	return a
}

// WithToolUsage gives the tool-execution path the tool usage ledger, which
// records every call it runs (tool_usage_record.go).
func (a *ExecuteToolsActivity) WithToolUsage(r ToolUsageRecorder) *ExecuteToolsActivity {
	a.usage = r
	return a
}

// WithShellPRLinks gives the tool-execution path what links a chat to the
// pull requests its shell commands report opening (shell_pr_links.go).
func (a *ExecuteToolsActivity) WithShellPRLinks(l ShellPRLinker) *ExecuteToolsActivity {
	a.prLinks = l
	return a
}

// WithToolCallResults gives the tool-execution path the reader of the durable
// result a finished tool call recorded. RegisterAll always sets it; without it
// a retried terminal call is answered with the interrupted stub rather than its
// recorded result (findToolCallResult), and is still never re-executed.
func (a *ExecuteToolsActivity) WithToolCallResults(r ToolCallResults) *ExecuteToolsActivity {
	a.results = r
	return a
}

// errNoToolCallResults is findToolCallResult's answer for an activity built
// without WithToolCallResults.
var errNoToolCallResults = errors.New("execute tools: no tool call result reader (WithToolCallResults was not set)")

// findToolCallResult reads the durable result recorded for toolCallID, or
// errNoToolCallResults when the activity has no reader. Every caller treats an
// error as "no result survived", the same as a missing row.
func (a *ExecuteToolsActivity) findToolCallResult(ctx context.Context, toolCallID string) (*core.ToolCallResult, error) {
	if a.results == nil {
		if a.toolCalls != nil {
			return a.toolCalls.FindToolCallResult(ctx, toolCallID)
		}
		return nil, errNoToolCallResults
	}
	return a.results.FindToolCallResult(ctx, toolCallID)
}

// WithRunFunding gives the tool-execution path what a chat's person said about
// spending their own accounts; without it a run spends only the org's.
func (a *ExecuteToolsActivity) WithRunFunding(s RunFundingStore) *ExecuteToolsActivity {
	a.funding = s
	return a
}

// WithWorktreeReviver lets a chat that works in its archived worktree bring it
// back (see WorktreeReviver).
func (a *ExecuteToolsActivity) WithWorktreeReviver(r WorktreeReviver) *ExecuteToolsActivity {
	a.reviver = r
	return a
}

// NewExecuteToolsActivity creates a new ExecuteToolsActivity; deps.ToolCalls is
// the tool-call records it reads and writes (NewToolCalls).
// NewExecuteToolsActivity accepts explicit dependencies or the original
// store, rows, tool calls and executor arguments.
// Deprecated: use NewExecuteToolsActivityWithDeps.
func NewExecuteToolsActivity(storeOrDeps any, legacy ...any) *ExecuteToolsActivity {
	if deps, ok := storeOrDeps.(ExecuteToolsDeps); ok {
		return NewExecuteToolsActivityWithDeps(deps)
	}
	var deps ExecuteToolsDeps
	if storeOrDeps != nil {
		deps.Store = storeOrDeps.(ExecuteToolsStore)
		deps.Preemption, _ = storeOrDeps.(MailboxPreempter)
	}
	if len(legacy) != 3 {
		panic("NewExecuteToolsActivity requires store, rows, tool calls and executor")
	}
	if legacy[0] != nil {
		deps.Rows = legacy[0].(WorkspaceRows)
	}
	if legacy[1] != nil {
		deps.ToolCalls = legacy[1].(ToolCalls)
	}
	if legacy[2] != nil {
		deps.ToolExecutor = legacy[2].(toolexec.ToolExecutor)
	}
	return NewExecuteToolsActivityWithDeps(deps)
}

// NewExecuteToolsActivityWithDeps creates a tool activity with explicit dependencies.
func NewExecuteToolsActivityWithDeps(deps ExecuteToolsDeps) *ExecuteToolsActivity {
	return &ExecuteToolsActivity{
		repo:         deps.Store,
		triggers:     deps.Triggers,
		limits:       newLaunchLimits(deps.Store),
		rows:         deps.Rows,
		toolCalls:    deps.ToolCalls,
		preemption:   deps.Preemption,
		releases:     deps.Releases,
		toolExecutor: deps.ToolExecutor,
	}
}

// Name returns the activity name for registration
func (a *ExecuteToolsActivity) Name() string {
	return "ExecuteTools"
}

// OutlivesHeartbeatRPCFailure keeps a running tool alive when a heartbeat RPC
// to the Temporal server merely times out (runtime's
// shieldFromSpuriousHeartbeatCancel).
//
// A tool cannot be retried the way a CallLLM turn can: a redelivered attempt
// deliberately reports "interrupted" rather than run the tool twice
// (isActivityRetry), so an attempt abandoned to a slow heartbeat is a result
// the agent never gets back. Letting the attempt finish is the only way that
// result reaches the conversation without double-executing the tool.
func (a *ExecuteToolsActivity) OutlivesHeartbeatRPCFailure() bool {
	return true
}

// DisplayName returns human-readable name for UI
func (a *ExecuteToolsActivity) DisplayName() string {
	return "Run LLM Tool Calls"
}

// Description returns what the activity does
func (a *ExecuteToolsActivity) Description() string {
	return "Run the tool calls an upstream Call LLM step returned"
}

// Category returns the activity category for UI grouping
func (a *ExecuteToolsActivity) Category() schema.ActivityCategory {
	return schema.CategoryAgentic
}

// Execute contains PURE BUSINESS LOGIC only
func (a *ExecuteToolsActivity) Execute(ctx context.Context, input ActivityInput) (*reliantv1.ExecuteToolsOutput, error) {
	rtx := input.Runtime
	ctx = automationpolicy.WithExecution(ctx, automationpolicy.Execution{Unattended: rtx.Unattended, Approvals: rtx.ActivationApprovals, Connections: rtx.ApprovedConnections, ApprovalIDs: rtx.ApprovalIDs, ChangeApprovalGrants: rtx.ChangeApprovalGrants})
	// The person's decisions on the cards of calls this dispatch replays
	// after they paused for input (runtime/mcp_input_flow.go); the tool or
	// its executor reads its own with toolinput.ResumeFor.
	if len(rtx.InputResumes) > 0 {
		ctx = toolinput.WithResumes(ctx, rtx.InputResumes)
	}
	// The run's own funding order, which may only tighten what the person
	// chose, for the run scope of its tool calls (runFunding).
	ctx = context.WithValue(ctx, runFundingOrderKey{}, rtx.Failover.Funding)
	// The run's user session token, for the tools that act as the user. Each
	// call takes it up once the chat names its user; see withRunSession.
	ctx = context.WithValue(ctx, runUserJWTKey{}, rtx.UserJWT)
	// The run's CPU weight, for the cgroups of the commands its calls start.
	ctx = context.WithValue(ctx, runCPUWeightKey{}, rtx.CPUWeight)
	ctx = context.WithValue(ctx, runCPUTierKey{}, rtx.CPUTier)
	protoArgs := model.GetExecuteToolsArgs(input.Node)
	if protoArgs == nil {
		return nil, fmt.Errorf("expected execute_tools node, got %s", model.NodeType(input.Node))
	}

	// Convert proto ToolCallMsg to message.ToolCall
	resolvedToolCalls := protoToolCallsToMessage(protoArgs.GetResolvedToolCalls())
	expectedResponseTools := protoArgs.GetExpectedResponseTools()
	responseToolSchemas := protoStructMapToGoMap(protoArgs.GetResponseToolSchemas())

	// The capability set of the call_llm turn that produced these calls,
	// carried here in the activity's own input (the runtime copies it from
	// that call_llm's recorded output). It is the whole of execution-time
	// enforcement: a call outside it is refused, and load_tool decides what it
	// may grant from the same set. No worker-local state is consulted, so it
	// holds on whichever worker this lands — research/TOOL_CAPABILITIES.md.
	caps := tools.CapabilitiesFromProto(protoArgs.GetCapabilities())
	ctx = tools.WithCapabilities(ctx, caps)
	// Who this run's integration tools write as: the run's own fact, carried
	// to the call that resolves the credential. See package actingidentity.
	ctx = actingidentity.With(ctx, actingidentity.Identity{Kind: rtx.ActingIdentity, Automation: rtx.Automation})

	// Calls the workflow decided must not run, each answered with its reason:
	// an activation change the person attending did not approve
	// (runtime/activation_approval.go).
	refusedByWorkflow := rtx.ActivationRefusals

	// Build set for O(1) response tool lookups in worker goroutines
	responseToolSet := make(map[string]bool, len(expectedResponseTools))
	for _, name := range expectedResponseTools {
		responseToolSet[name] = true
	}

	// Debug logging to trace loop context
	logging.DebugContext(ctx, "[ExecuteToolsActivity] Received input",
		"stepID", rtx.StepID,
		"loopNodeID", rtx.LoopNodeID,
		"loopIteration", rtx.LoopIteration,
		"chatID", rtx.ChatID,
		"thread", rtx.Thread,
		"toolCallCount", len(resolvedToolCalls),
	)

	// Get activity info for idempotency tracking
	activityInfo := activity.GetInfo(ctx)
	activityID := activityInfo.ActivityID
	workflowRunID := activityInfo.WorkflowExecution.RunID
	attemptNumber := int(activityInfo.Attempt)

	// The directory the batch runs in is checked — and recovered if it has
	// gone missing — once, before any call runs. A retried attempt executes
	// nothing (isActivityRetry), so it has nothing to check.
	workspace := batchWorkspace{noteIndex: -1}
	// A group chat's branch workspaces are checked once a batch, by its
	// pre-flight or its first call to each (chat_branch_repair.go).
	ctx = withBatchBranchRepairs(ctx, newBranchRepairs())
	// An interrupted turn runs nothing either (settleInterruptedCall), so it
	// must not wake or repair a machine.
	if !isActivityRetry(attemptNumber) && !rtx.InterruptedTurn {
		workspace = a.ensureBatchWorkspace(ctx, &rtx, resolvedToolCalls, func(call message.ToolCall) bool {
			return responseToolSet[call.Name] || refusedByWorkflow[call.ID] != ""
		}, advertisedFolder(protoArgs.GetResolvedToolCalls()))
	}
	// Never reinterpret calls generated for a group folder as primary-checkout
	// calls, including when a pre-flight returned early or routing changed. A
	// batch already blocked keeps its reason.
	for _, call := range protoArgs.GetResolvedToolCalls() {
		if workspace.blocked != "" {
			break
		}
		if advertised := call.GetAdvertisedGroupFolder(); advertised != "" && !samePath(advertised, workspace.groupFolder) {
			workspace.blocked, workspace.folderBlocked = groupFolderGoneRefusal, true
			break
		}
	}
	workingPath := rtx.ProjectPath
	if workspace.path != "" {
		workingPath = workspace.path
	}
	// A group chat's calls that run in its primary's checkout start in the
	// chat's folder of its projects instead (callGroupFolder).
	ctx = withBatchGroupFolder(ctx, workspace.groupFolder)

	// Mail for the thread, or a continue-as-new handoff waiting on this batch,
	// ends the batch's waits early; see execute_tools_preemption.go.
	preemption := newBatchPreemption(a.preemption, rtx.Thread, a.preemptionPoll)
	if wait := firstWaitCall(resolvedToolCalls); wait != "" {
		preemption = preemption.releasable(a.releases, rtx.ChatID,
			types.WaitReleaseKey(workflowRunID, rtx.StepID, rtx.LoopIteration, wait))
	}
	ctx = withBatchPreemption(ctx, preemption)

	// Each call's row in the tool usage ledger (tool_usage_record.go).
	meter := newToolUsageMeter(a.usage, a.repo, rtx.ChatID, rtx.Thread)

	// Execute all tool calls in parallel using goroutines
	// This significantly improves performance when multiple tools are called together
	type toolCallJob struct {
		index    int
		toolCall message.ToolCall
	}

	type toolCallResult struct {
		index  int
		result message.ToolResult
	}

	// Create channels for work distribution and result collection
	jobs := make(chan toolCallJob, len(resolvedToolCalls))
	resultsChan := make(chan toolCallResult, len(resolvedToolCalls))

	// Limit parallelism to prevent resource exhaustion from runaway LLM responses
	// Each tool execution may spawn shell processes, open files, etc.
	const maxParallelTools = 10
	numWorkers := len(resolvedToolCalls)
	if numWorkers == 0 {
		numWorkers = 1 // Handle empty case
	}
	if numWorkers > maxParallelTools {
		numWorkers = maxParallelTools
	}

	for w := 0; w < numWorkers; w++ {
		go func() {
			for job := range jobs {
				toolCall := job.toolCall

				// Recover from panics in tool execution to prevent worker death
				func() {
					defer func() {
						if r := recover(); r != nil {
							activity.GetLogger(ctx).Error("[ExecuteTools] Panic in tool execution",
								"tool_call_id", toolCall.ID,
								"panic", r)
							resultsChan <- toolCallResult{
								index: job.index,
								result: message.ToolResult{
									ToolCallID: toolCall.ID,
									Content:    fmt.Sprintf("Internal error: tool execution panic: %v", r),
									IsError:    true,
								},
							}
						}
					}()

					// Use tool info directly from message.ToolCall - no DB lookup required
					toolName := toolCall.Name
					toolCallID := toolCall.ID

					// Validate required fields
					if toolName == "" || toolCallID == "" {
						resultsChan <- toolCallResult{
							index: job.index,
							result: message.ToolResult{
								ToolCallID: toolCallID,
								Content:    "incomplete tool call: missing name or id",
								IsError:    true,
							},
						}
						return
					}

					// The call's span (execute_tool), under the turn that asked
					// for it: refusals included, so a refused call is visible
					// as one. The gateway's round trip to the daemon is its
					// child (ctx carries it into the dispatch).
					// The span's duration and the call's outcome are also
					// its row in the tool usage ledger (meter.run).
					location := toolLocation(toolName)
					if responseToolSet[toolName] {
						location = telemetry.ToolLocationLocal
					}
					call := meteredToolCall{name: toolName, callID: toolCallID, location: location, response: responseToolSet[toolName], turnParent: turnTraceParent(rtx)}
					result := meter.run(ctx, call, func(callCtx context.Context) message.ToolResult {
						callCtx = workspace.callContext(callCtx, toolName)
						return a.runToolCall(callCtx, rtx, toolCall, caps, refusedByWorkflow[toolCallID], responseToolSet[toolName], responseToolSchemas[toolName], workspace.refusalFor(toolCall), activityID, workflowRunID, attemptNumber, workingPath)
					})

					resultsChan <- toolCallResult{
						index:  job.index,
						result: result,
					}
				}()
			}
		}()
	}

	// Send all jobs to workers
	for i, toolCall := range resolvedToolCalls {
		jobs <- toolCallJob{
			index:    i,
			toolCall: toolCall,
		}
	}
	close(jobs)

	// Collect results from all workers
	// Results are indexed by original position to maintain consistent ordering
	// even though tools execute in parallel
	results := make([]message.ToolResult, len(resolvedToolCalls))
	for i := 0; i < len(resolvedToolCalls); i++ {
		result := <-resultsChan
		results[result.index] = result.result
	}

	// Calls that paused for a person's input (toolinput): their payload
	// leaves the per-tool metadata, so it never reaches response_data under
	// the tool's name, and goes to the workflow on its own channel.
	pausedCalls := liftInputRequired(results, rtx.CollectsInputRequired)

	// What happened to the workspace is said once, ahead of the first result
	// that ran on the machine, so the model reads it before the output it
	// explains.
	if workspace.note != "" && workspace.noteIndex >= 0 && workspace.noteIndex < len(results) {
		results[workspace.noteIndex].Content = workspace.note + results[workspace.noteIndex].Content
	}

	// Get current thread token count for compaction decisions
	// This allows edge conditions to check if compaction is needed
	threadTokenCount := 0
	if rtx.ChatID != "" && rtx.Thread != "" {
		contextUsage, err := a.repo.GetContextUsage(ctx, rtx.ChatID, rtx.Thread)
		if err != nil {
			activity.GetLogger(ctx).Warn("[ExecuteTools] Failed to get context usage for token count",
				"error", err)
		} else {
			threadTokenCount = int(contextUsage.ThreadTokenCount)
		}
	}

	// Cap the aggregate batch before it is returned to the workflow and saved as
	// tool_result blocks. Per-tool limits are not enough when one LLM turn asks
	// for several large but individually-valid reads.
	compactionThreshold := resolvedExecuteToolsCompactionThreshold(protoArgs)
	results, totalResultChars, batchTruncated := a.capToolResultBatch(ctx, rtx.ChatID, results, compactionThreshold)
	if batchTruncated {
		activity.GetLogger(ctx).Warn("[ExecuteTools] Tool result batch exceeded budget and was truncated",
			"totalResultChars", totalResultChars,
			"batchLimitBytes", toolResultBatchLimitBytes(compactionThreshold),
			"compactionThreshold", compactionThreshold)
	}

	// Extract response data from tool results with metadata
	// This makes response tool data directly accessible without needing responseData() function
	responseData := make(map[string]interface{})

	// First, ensure expected response tools have entries (with null if not called)
	// This enforces the contract that expected keys always exist in response_data
	for _, expectedTool := range expectedResponseTools {
		responseData[expectedTool] = nil
	}

	// Then populate with actual response data from tool results
	for _, r := range results {
		if r.Metadata != "" && r.Name != "" {
			var data interface{}
			if err := json.Unmarshal([]byte(r.Metadata), &data); err == nil {
				responseData[r.Name] = data
			} else {
				// A tool produced metadata the workflow cannot read, so any
				// expression referencing response_data.<tool> silently gets
				// nothing. Swallowing this is what hid the truncation bug.
				activity.GetLogger(ctx).Warn("[ExecuteTools] Tool metadata is not valid JSON; response_data entry dropped",
					"tool", r.Name,
					"error", err,
					"metadataBytes", len(r.Metadata))
			}
		}
	}
	if len(pausedCalls) > 0 {
		responseData[types.InputRequiredResponseKey] = pausedCalls
	}

	// Build output with explicit Message initialization
	output := &reliantv1.ExecuteToolsOutput{
		ToolResults:      messageToolResultsToProto(results),
		ThreadTokenCount: int32(threadTokenCount),
		TotalResultChars: int32(totalResultChars),
		ResponseData:     goMapToProtoStruct(responseData),
		// What this batch's load_tool calls granted. The workflow records it
		// for the thread, and the thread's next call_llm offers it — the only
		// record of a grant there is.
		GrantedTools: grantedTools(results),
		Message: &reliantv1.MessageOutput{
			Role: "tool",
			Text: "",
		},
	}

	activity.GetLogger(ctx).Debug("[ExecuteTools] Completed",
		"toolResultsCount", len(output.ToolResults),
		"threadTokenCount", threadTokenCount,
		"totalResultChars", totalResultChars)

	return output, nil
}

// runToolCall runs one call of a batch, or answers it without running: a call
// the workflow refused (refusal), one outside the turn's capabilities, a
// response tool (answered inline from its input against responseSchema), or a
// machine call while the batch's workspace is blocked (blocked), or any call
// of a turn the user interrupted (rtx.InterruptedTurn).
func (a *ExecuteToolsActivity) runToolCall(
	ctx context.Context,
	rtx RuntimeContext,
	toolCall message.ToolCall,
	caps *tools.Capabilities,
	refusal string,
	responseTool bool,
	responseSchema map[string]interface{},
	blocked string,
	activityID string,
	workflowRunID string,
	attemptNumber int,
	workingPath string,
) message.ToolResult {
	// The user interrupted this turn: answer every call, response tools
	// included, without running any. A response tool answered here would end
	// the agent's loop before it read the message it was interrupted for.
	if rtx.InterruptedTurn {
		noteToolCancelled(ctx)
		return a.settleInterruptedCall(ctx, rtx, toolCall)
	}

	if refusal != "" {
		noteToolError(ctx, store.ToolErrorRefused)
		return a.refuseToolCall(ctx, rtx, toolCall, refusal)
	}

	// A set made for a limited turn already holds the end-user rule. A batch
	// without one (calls no model turn made) is a step that wrote nothing, and
	// its run's limit may be on the launch event alone.
	if !responseTool && (caps == nil || !caps.EndUserRun) {
		var reason string
		if caps == nil {
			reason = a.unsetCallRefusal(ctx, rtx, toolCall.Name)
		} else {
			reason = endUserStepRefusal(rtx, toolCall.Name, nil)
		}
		if reason != "" {
			noteToolError(ctx, store.ToolErrorRefused)
			return a.refuseToolCall(ctx, rtx, toolCall, reason)
		}
	}

	// The one capability check: was this tool offered in the
	// request that produced this call? That set includes what
	// load_tool granted on earlier turns, so a legitimately
	// loaded tool (generate_image, deliberately outside every
	// default bundle) passes, while a name the model was not
	// shown — carried over from history, or hallucinated — is
	// refused here instead of running. The tier is part of the
	// set: a tool above it is never offered.
	if reason := capabilityRefusal(caps, toolCall); reason != "" {
		noteToolError(ctx, store.ToolErrorRefused)
		return a.refuseToolCall(ctx, rtx, toolCall, reason)
	}

	// Response tools: identified via expected_response_tools list from workflow config.
	// Execute inline (return input as metadata); no external tool call.
	if responseTool {
		// Its only failure is input its schema refuses.
		noteToolError(ctx, store.ToolErrorInvalidInput)
		return executeResponseToolInline(toolCall.ID, toolCall.Name, toolCall.Input, responseSchema)
	}

	// A check that failed because the context ended says nothing about the
	// workspace; executeSingleTool answers such a call as never started.
	if blocked != "" && ctx.Err() == nil && tools.NeedsMachine(toolCall.Name) {
		// The batch's workspace check is the primary project's. A call that
		// names its project may run in an attached one, which that check
		// says nothing about: it is refused only once routed to the primary
		// (executeSingleTool).
		if !namesProject(toolCall) {
			noteToolError(ctx, store.ToolErrorNoWorkspace)
			return a.refuseToolCall(ctx, rtx, toolCall, blocked)
		}
		ctx = withBatchBlocked(ctx, blocked)
	}

	// Execute the tool via normal toolexec path
	return a.executeSingleTool(
		ctx,
		caps,
		rtx.ChatID,
		rtx.Thread,
		toolCall.Name,
		toolCall.Input,
		toolCall.ID,
		activityID,
		workflowRunID,
		attemptNumber,
		workingPath,        // Working directory override: the run's, or where ensureBatchWorkspace moved it
		rtx.DaemonSelector, // Pass daemon selector for targeted routing
	)
}

// ============================================================================
// HELPER METHODS
// ============================================================================

// executeSingleTool executes a single tool and returns the result
func (a *ExecuteToolsActivity) executeSingleTool(
	ctx context.Context,
	caps *tools.Capabilities,
	chatID string,
	thread string,
	toolName string,
	toolInput string,
	toolCallID string,
	activityID string,
	workflowRunID string,
	attemptNumber int,
	projectPath string, // Override working directory for sub-workflows
	daemonSel *types.DaemonSelector, // Target daemon selector (optional)
) message.ToolResult {
	// Idempotency: a call that already reached a terminal status in a prior
	// dispatch of this same tool_call_id must not run again -- see
	// checkPriorTerminalResult.
	//
	// A replay after an input pause is the exception: the paused dispatch
	// recorded the call terminal, and the workflow re-dispatches the same
	// tool_call_id with the person's decision so that it runs again. The
	// resume is the workflow's word that the recorded outcome was that
	// pause; Temporal never re-executes the completed replay activity, and a
	// retried attempt of it is refused just below.
	if _, replay := toolinput.ResumeFor(ctx, toolCallID); !replay {
		if result, ok := a.checkPriorTerminalResult(ctx, chatID, thread, toolCallID, toolName); ok {
			return result
		}
	}

	// Idempotency, the other half: a Temporal ACTIVITY RETRY.
	//
	// checkPriorTerminalResult cannot cover this one. A worker that died
	// mid-tool (crash, OOM, heartbeat timeout) never wrote a terminal row, so
	// the call is still EXECUTING -- deliberately not terminal, because that is
	// also what a legitimately-running call looks like. Temporal re-delivers
	// the SAME activity task with Attempt incremented, and without this the
	// tool runs a second time.
	//
	// Tools are not idempotent, so a redelivered attempt must report what
	// happened rather than repeat it. `ExecuteRunStep` has refused retries this
	// way for shell commands since long before this (run_step.go); this closes
	// the same hole for every tool.
	//
	// Unlike run_step, this does NOT return an error. Failing here would burn
	// the remaining attempts (MaximumAttempts: 5) and eventually kill the step,
	// when the honest outcome is a completed activity carrying an error
	// tool_result: the loop advances, and the model is told the tool was
	// interrupted so it can decide whether to try again.
	if isActivityRetry(attemptNumber) {
		activity.GetLogger(ctx).Warn("[ExecuteTools] Activity retry detected; not re-executing the tool",
			"tool_call_id", toolCallID,
			"tool_name", toolName,
			"attempt", attemptNumber)
		noteToolError(ctx, store.ToolErrorInterrupted)
		result := a.buildToolResult(toolCallID, toolName, InterruptedToolResultContent, "", true, nil, nil)
		a.recordInterruptedRetry(ctx, chatID, thread, toolCallID, toolName, result.Content)
		return result
	}

	// Check for cancellation before starting work
	unloaded := &toolExecutionContext{chatID: chatID, thread: thread, toolName: toolName, toolInput: toolInput, toolCallID: toolCallID}
	if ctx.Err() != nil {
		return a.endedBeforeStart(ctx, unloaded, false)
	}

	// Validate tool input JSON
	var inputMap map[string]interface{}
	if err := json.Unmarshal([]byte(toolInput), &inputMap); err != nil {
		noteToolError(ctx, store.ToolErrorInvalidInput)
		return a.buildToolResult(toolCallID, toolName, fmt.Sprintf("Failed to parse tool inputs: %v", err), "", true, nil, nil)
	}

	// Load execution context (chat -> project -> worktree)
	// projectPath override allows sub-workflows to run tools in a different directory
	tec, errMsg := a.loadToolExecutionContext(ctx, chatID, thread, toolName, toolInput, toolCallID, projectPath)
	if errMsg != "" && ctx.Err() != nil {
		return a.endedBeforeStart(ctx, unloaded, false)
	}
	if errMsg != "" {
		noteToolError(ctx, store.ToolErrorInternal)
		return a.buildToolResult(toolCallID, toolName, errMsg, "", true, nil, nil)
	}
	runJWT, _ := ctx.Value(runUserJWTKey{}).(string)
	ctx = withRunSession(ctx, a.repo, a.triggers, tec.chat, runJWT)
	// For the tools that narrow what they read by the run's limit.
	ctx = a.limits.context(ctx, a.triggers, chatID)

	// A run with no machine (research/DAEMONLESS_RUNS.md) was never offered a
	// tool that needs one; a call to one anyway — named from history, or
	// hallucinated — is refused here, before dispatch. Recorded FAILED like any
	// refusal. The text is not a daemon-offline result, so the offline breaker
	// stays neutral: there is no machine to wait for.
	//
	// The capability check above already refuses such a call on any turn that
	// recorded a set. This one reads the chat row itself, so it holds on every
	// path — a batch with no recorded set included — and it is the boundary
	// the server's lack of a route to the machine actually depends on.
	if tec.chat.NoMachine {
		ctx = nomachine.With(ctx)
		if tools.NeedsMachine(toolName) {
			noteToolError(ctx, store.ToolErrorRefused)
			result := a.buildToolResult(toolCallID, toolName, nomachine.Refusal(toolName), "", true, nil, nil)
			completedAt := time.Now()
			a.upsertTerminalToolCall(ctx, tec, core.ToolCallStatusFailed, toolCallUpsertOpts{
				completedAt:  &completedAt,
				errorMessage: nomachine.ErrNoMachine.Error(),
			}, &toolCallResultWrite{content: result.Content, isError: true})
			return result
		}
	}

	// A run started from an end user's run may not run some tools
	// (end_user_started_run.go).
	if refusal := a.endUserStartedRefusal(ctx, chatID, toolName); refusal != "" {
		noteToolError(ctx, store.ToolErrorRefused)
		result := a.buildToolResult(toolCallID, toolName, refusal, "", true, nil, nil)
		completedAt := time.Now()
		a.upsertTerminalToolCall(ctx, tec, core.ToolCallStatusFailed, toolCallUpsertOpts{
			completedAt:  &completedAt,
			errorMessage: refusal,
		}, &toolCallResultWrite{content: result.Content, isError: true})
		return result
	}

	// Bound parameters take effect here, before dispatch. The executor builds
	// a fresh, unbound tool for the call — on this worker, or on the daemon —
	// so the input it receives has to carry the bound values already. A call
	// the bindings refuse is recorded FAILED with the reason, like the
	// no-machine refusal above.
	dispatchInput, refusal := a.boundToolInput(ctx, caps, tec)
	if refusal != "" {
		noteToolError(ctx, store.ToolErrorRefused)
		result := a.buildToolResult(toolCallID, toolName, refusal, "", true, nil, nil)
		completedAt := time.Now()
		a.upsertTerminalToolCall(ctx, tec, core.ToolCallStatusFailed, toolCallUpsertOpts{
			completedAt:  &completedAt,
			errorMessage: refusal,
		}, &toolCallResultWrite{content: result.Content, isError: true})
		return result
	}
	tec.dispatchInput = dispatchInput
	tec.fileScope = a.fileScope(ctx, caps, tec)

	// Daemon routing priority: explicit node/workflow selector > durable chat
	// pin > the worktree's owner > default resolution, except that a chat pin
	// naming a machine other than a branch workspace's owner yields to the
	// owner (toolDaemonSelector). Read the pin even when this live run's input
	// snapshot predates launch-time pinning.
	// ensureBatchWorkspace routes with the same functions, so the directory it
	// checked is on the disk these calls run on. A thread-bound worktree
	// exists on its owner alone, so an inherited selector (the parent's pin,
	// the workflow's daemon) cannot override it (threadBoundExplicit).
	worktreeDaemon := ""
	if tec.worktree != nil {
		worktreeDaemon = tec.worktree.DaemonID
	}
	tec.daemonSelector = toolDaemonSelector(worktreeDaemon, threadBoundExplicit(tec.worktreeThreadBound, worktreeDaemon, chatDaemonSelector(tec.chat, daemonSel)))

	// Which of the chat's projects the call runs in (its `project`; omitted
	// is the primary), the machine that selector reaches and that project's
	// checkout on it: the directory the call runs in is resolved there, and
	// the call is pinned to it. A machine call to a machine with no checkout
	// is refused with the reason and the way out — the conversation carries
	// on, and the next call re-resolves (cloning or switching machine
	// unblocks it). A call in a branch worktree (Path set) runs without the
	// main checkout.
	namedProject := namesProject(message.ToolCall{Name: toolName, Input: tec.dispatchInput})
	attached, refusal := a.routeCallProject(ctx, tec)
	if ctx.Err() != nil {
		return a.endedBeforeStart(ctx, tec, false)
	}
	if !attached && !namedProject {
		tec.groupFolder = callGroupFolder(ctx, tec)
	}
	if refusal == "" && !attached && tools.NeedsMachine(toolName) {
		// A call that named its project skipped the batch's workspace check
		// in runToolCall, which is the primary's: applied here, once it is
		// known to run there.
		refusal = batchBlockedFrom(ctx)
	}
	if refusal != "" {
		noteToolError(ctx, store.ToolErrorNoWorkspace)
		result := a.buildToolResult(toolCallID, toolName, refusal, "", true, nil, nil)
		completedAt := time.Now()
		a.upsertTerminalToolCall(ctx, tec, core.ToolCallStatusFailed, toolCallUpsertOpts{
			completedAt:  &completedAt,
			errorMessage: refusal,
		}, &toolCallResultWrite{content: result.Content, isError: true})
		return result
	}
	if tec.checkout.missing != nil && tools.NeedsMachine(toolName) {
		refusal := missingRefusal(tec.checkout.missing)
		if attached {
			refusal = attachedMissingRefusal(tec.checkout.missing)
		}
		noteToolError(ctx, store.ToolErrorNoWorkspace)
		result := a.buildToolResult(toolCallID, toolName, refusal, "", true, nil, nil)
		completedAt := time.Now()
		a.upsertTerminalToolCall(ctx, tec, core.ToolCallStatusFailed, toolCallUpsertOpts{
			completedAt:  &completedAt,
			errorMessage: refusal,
		}, &toolCallResultWrite{content: result.Content, isError: true})
		return result
	}
	tec.daemonSelector = tec.checkout.pin(tec.daemonSelector)
	if refusal := a.commandNeedsNewerMachine(ctx, tec); refusal != "" {
		noteToolError(ctx, store.ToolErrorRefused)
		result := a.buildToolResult(toolCallID, toolName, refusal, "", true, nil, nil)
		completedAt := time.Now()
		a.upsertTerminalToolCall(ctx, tec, core.ToolCallStatusFailed, toolCallUpsertOpts{
			completedAt:  &completedAt,
			errorMessage: refusal,
		}, &toolCallResultWrite{content: result.Content, isError: true})
		return result
	}

	// The skill tool reads the project's skills as the machine this call runs
	// on synced them (tec.daemonSelector). Read here, per call, rather than
	// carried from call_llm: the executor's factory has none of its own, and
	// a worker-local copy is what a restart used to lose.
	if toolName == tools.ToolSkill && tec.project != nil {
		ctx = tools.WithSkills(ctx, a.projectSkills(ctx, tec.project.ID, configMachine(ctx, a.machines, tec.project.UserID, tec.daemonSelector)))
	}

	// A tool that spends a provider (an image or a video generation)
	// resolves in the run's scope, read from the chat row as call_llm reads
	// it for the model's own calls: the chat's org, its accounts and policy,
	// and who is behind the run (drivers.WithRunScope). It is bound to the
	// person the call executes as.
	ctx = drivers.WithRunScope(ctx, tec.actingUserID(), a.runScope(ctx, tec.chat))
	// A run that says nothing of whom it was started for goes by the chat as
	// it was read before this call, not as it is when the call stores a file.
	if _, known := authz.RunEndUser(ctx); !known {
		ctx = authz.WithRunEndUser(ctx, authz.ChatEndUser(tec.chat))
	}

	// The call is about to enter real execution -- record it durably as
	// PENDING before dispatch so a reload mid-execution sees at least this
	// much instead of nothing. Calls that never reach here (response tools,
	// permission/preset rejections) have no chat_updates emission today
	// either, so they get no durable row -- consistent with "persist where
	// status transitions already happen."
	a.upsertToolCall(ctx, tec, core.ToolCallStatusPending, toolCallUpsertOpts{})

	// Execute tool with status tracking
	result := a.executeToolWithStatus(ctx, tec)
	if tec.note != "" {
		result.Content = tec.note + result.Content
	}
	result = a.bindCreatedWorktree(ctx, tec, result)

	// A shell call that made a git worktree by hand is told — after it ran,
	// never instead of running — that the worktree tool makes one the UI
	// shows. See execute_tools_worktree_hint.go.
	if suggestion := a.worktreeAddSuggestion(ctx, caps, tec); suggestion != "" {
		result.Content = tools.WithShellSuggestion(result.Content, suggestion)
	}
	return result
}

// runScope resolves the scope of chat's run, as llmCallSpec.scope does for
// its model calls: the chat row's org, attended or not (chatAttendance), and
// what its person said about spending their own accounts there
// (runFunding). It spends the chat owner's accounts, so drivers honours it
// only for a call executing as that owner. It reads the database only when a
// tool asks.
func (a *ExecuteToolsActivity) runScope(ctx context.Context, chat *db.Chat) func() (drivers.Scope, drivers.RunFunding) {
	return func() (drivers.Scope, drivers.RunFunding) {
		who := chatAttendance(ctx, a.repo, a.triggers, chat)
		scope := llmCallSpec{UserID: chat.UserID, OrgID: chatOrgID(chat), Attended: who.attended, UnattendedAnySource: who.anySource, Collaborator: who.collaborator}.scope()
		if scope.Personal() {
			return scope, drivers.RunFunding{}
		}
		runOrder, _ := ctx.Value(runFundingOrderKey{}).(string)
		return scope, runFunding(ctx, a.funding, chat, who, runOrder)
	}
}

// runFundingOrderKey carries the run's funding order (its failover policy)
// from Execute to the run scope of each of its tool calls.
type runFundingOrderKey struct{}

// runFunding is what the person behind chat's run in its org said about
// spending their own accounts there, read as fundingPlanFor reads it for the
// run's model calls (org-provider-accounts §4.4, §10): their per-org setting,
// outranked by the chat's own order, and tightened (never loosened) by the
// run's. An automation stamped to spend any source has its stamp as consent
// (§11.3). A store that cannot answer is org_only: the person's own accounts
// are never spent without their say.
func runFunding(ctx context.Context, store RunFundingStore, chat *db.Chat, who attendance, runOrder string) drivers.RunFunding {
	if store == nil || who.collaborator {
		// A chat member's message is the org's to fund (chat-collaboration
		// §5.3): the owner's own accounts are not spent for it.
		return drivers.RunFunding{OrgOnly: true}
	}
	orgID := chatOrgID(chat)
	pref := orgfunding.Default()
	if v, ok := store.GetSettingValue(ctx, chat.UserID, orgfunding.SettingKey); ok {
		pref = orgfunding.Parse(v).For(orgID)
	}
	order, limit := pref.Order, pref.OnOrgLimit
	if chatOrder, err := store.ChatFundingOrder(ctx, chat.ID); err != nil {
		logging.WarnContext(ctx, "Could not read the chat's funding order; using only the org's accounts", "chatID", chat.ID, "error", err)
		return drivers.RunFunding{OrgOnly: true}
	} else if o := orgfunding.ParseOrder(chatOrder); o != "" {
		order = o
	}
	switch orgfunding.ParseOrder(runOrder) {
	case orgfunding.OrderOrgOnly:
		order = orgfunding.OrderOrgOnly
	case orgfunding.OrderOrgFirst:
		if order == orgfunding.OrderPersonalFirst {
			order = orgfunding.OrderOrgFirst
		}
	}
	if order == orgfunding.OrderOrgOnly {
		return drivers.RunFunding{OrgOnly: true}
	}
	return drivers.RunFunding{
		PersonalFirst:         order == orgfunding.OrderPersonalFirst,
		PersonalWhenOrgCannot: limit == orgfunding.OnOrgLimitUsePersonal || (!who.attended && who.anySource),
	}
}

// checkPriorTerminalResult is the fix for the interrupt livelock (chat
// b7cd65c6, specs/interrupt-pause-spec.md #2): a re-dispatched step runs in a
// FRESH, uncancelled context (ThreadInterrupt mints a new WithCancel per
// epoch), so the ctx.Err() short-circuit above never fires on re-entry and a
// tool would otherwise run again from scratch -- restarting a blocking call
// like spawn_status(wait:true) and starving the mailbox for as long as the
// wait takes, every time.
//
// Tools are not idempotent, so a call that already reached a TERMINAL status
// (Completed/Failed/Cancelled -- see core.ToolCallStatus.IsTerminal) on a
// prior dispatch must never execute again. It returns its recorded outcome
// instead, exactly as if the context were still the cancelled one that
// produced that row. Backgrounded is deliberately excluded: the process is
// still running and owes a real outcome later, so treating it as settled here
// would abandon it.
//
// A call with no row, or a non-terminal (Pending/Executing) row, executes
// normally -- this must not break ordinary retries.
//
// "This same tool_call_id" means this chat's and this thread's. The id is the
// model provider's, not ours: a provider can repeat one across chats (a local
// server numbering calls call_0 in every conversation), or a spawned thread
// can reuse its parent's. Matching on the id alone answered such a call with
// ANOTHER call's recorded output -- another chat's, as readily as this one's --
// without running it. A row from elsewhere is a different call, so it is
// treated as no prior result. A row that never learned its thread (written
// before execute_tools recorded one) is compared on the chat alone.
func (a *ExecuteToolsActivity) checkPriorTerminalResult(ctx context.Context, chatID, thread, toolCallID, toolName string) (message.ToolResult, bool) {
	call, err := a.toolCalls.FindToolCall(ctx, toolCallID)
	if err != nil || call == nil || !call.Status.IsTerminal() {
		return message.ToolResult{}, false
	}
	if !toolCallIsThisThreads(call, chatID, thread) {
		activity.GetLogger(ctx).Warn("[ExecuteTools] Tool call id already used by a call in another chat or thread; executing this one",
			"tool_call_id", toolCallID,
			"tool_name", toolName,
			"chat_id", chatID,
			"thread", thread,
			"recorded_chat_id", call.ChatID,
			"recorded_thread", ptrValue(call.ThreadID))
		return message.ToolResult{}, false
	}

	activity.GetLogger(ctx).Info("[ExecuteTools] Tool call already terminal, returning recorded result instead of re-executing",
		"tool_call_id", toolCallID,
		"status", call.Status)
	// Not run again, so not counted again: its execution was.
	noteToolReplayed(ctx)

	result, err := a.findToolCallResult(ctx, toolCallID)
	if errors.Is(err, errNoToolCallResults) {
		activity.GetLogger(ctx).Warn("[ExecuteTools] Terminal tool call's recorded result cannot be read; answering with the interrupted stub", "tool_call_id", toolCallID, "error", err)
	}
	if err != nil || result == nil {
		// Terminal row, but no result content survived (e.g. a historical
		// Cancelled row that predates durable status). Same stub every other
		// dangling-tool-call repair path uses -- do NOT re-execute.
		return a.buildToolResult(toolCallID, toolName, InterruptedToolResultContent, "", true, nil, nil), true
	}
	return a.buildToolResult(toolCallID, toolName, result.Content, recordedGrantMetadata(result.GrantedTools), result.IsError, nil, nil), true
}

// runCPUWeightKey carries the batch's RuntimeContext.CPUWeight to each call.
type runCPUWeightKey struct{}

// runCPUWeightOf is the run's CPU weight the batch carries (runCPUWeightKey);
// 0 for none.
func runCPUWeightOf(ctx context.Context) int {
	w, _ := ctx.Value(runCPUWeightKey{}).(int)
	return w
}

// runCPUTierKey carries the batch's RuntimeContext.CPUTier to each call.
type runCPUTierKey struct{}

// runCPUTierOf is the run's CPU tier the batch carries (runCPUTierKey); ""
// for none.
func runCPUTierOf(ctx context.Context) string {
	tier, _ := ctx.Value(runCPUTierKey{}).(string)
	return tier
}

// runUserJWTKey carries the batch's RuntimeContext.UserJWT to each call.
type runUserJWTKey struct{}

// withRunSession returns ctx with the session chat's run may act with, jwt
// being the token the run carries ("" for none). Code that acts as the user
// reads it with auth.SessionFor.
//
// An attended run shares its owner's session: jwt is offered to this
// process's map, which is per process, so that a batch's tool calls have it on
// whichever worker picks them up, not only on the one that ran the turn.
//
// An unattended run, or one whose attendance cannot be decided, gets jwt and
// nothing else: never the session another run or request of the same owner
// left in the process. Its token is not offered to them either.
func withRunSession(ctx context.Context, store AttendanceStore, trig AttendanceTriggers, chat *db.Chat, jwt string) context.Context {
	if chat == nil {
		return auth.WithRunSession(ctx, "", "")
	}
	if chatAttended(ctx, store, trig, chat) != verdictAttended {
		return auth.WithRunSession(ctx, chat.UserID, jwt)
	}
	if jwt != "" {
		auth.OfferUserJWT(chat.UserID, jwt)
	}
	return ctx
}

// withWakeSession returns ctx with what chat's run may wake its machine with.
// Only a run a stored trigger launched, of any kind, may use the delegated
// automation token (automationcred.Allow); an unattended one never uses a
// session another run left in this process, and once a person has written in
// the chat it is theirs, and their session comes first (withRunSession). jwt is
// the session the run holds, "" for none.
func withWakeSession(ctx context.Context, store AttendanceStore, trig AttendanceTriggers, chat *db.Chat, jwt string) (_ context.Context, launchedUnattended bool) {
	ctx = withRunSession(ctx, store, trig, chat, jwt)
	if core.TriggerEventKind(chat.LaunchKind).Unattended() {
		return automationcred.Allow(ctx), true
	}
	return ctx, false
}

// recordedGrantMetadata restores a replayed load_tool result's metadata from
// the grants its row recorded, so the batch reports them to the workflow
// (grantedTools) exactly as the original execution did. "" when it granted
// nothing.
func recordedGrantMetadata(granted []string) string {
	if len(granted) == 0 {
		return ""
	}
	encoded, err := json.Marshal(tools.LoadToolMetadata{LoadedTools: granted})
	if err != nil {
		return ""
	}
	return string(encoded)
}

// executeToolWithStatus handles tool execution with proper status emissions
func (a *ExecuteToolsActivity) executeToolWithStatus(ctx context.Context, tec *toolExecutionContext) message.ToolResult {
	toolCallID := tec.toolCallID
	toolName := tec.toolName

	// The call starts only once its row says so (recordStart).
	startedAt := time.Now()
	if err := a.recordStart(ctx, tec, startedAt); ctx.Err() != nil {
		return a.endedBeforeStart(ctx, tec, true)
	} else if err != nil {
		return a.notRecorded(ctx, tec, err)
	}
	// Emit "executing" status before starting. It names the connection an
	// integration tool call says it uses (the run event log's tool.called
	// records it); never a credential.
	a.emitToolStatusWith(ctx, tec.getChatID(), toolCallID, toolName, "executing", namedCallConnection(toolName, tec.dispatchInput))

	// Execute the tool. If its machine drops for a moment (a gateway rollout),
	// the call waits for it to reconnect, and the chat says so meanwhile.
	//
	// A preemptable one runs under the batch's preemption, and a preempted
	// call answers for itself (preemptedOutcome) before the usual handling:
	// it is a success, not a cancellation. Preemption also ends a reconnect
	// wait, since the wait is bound to the call's context.
	execCtx := toolexec.WithDaemonReconnectWait(ctx, a.daemonWaitObserver(ctx, tec.getChatID()))
	var execResult *toolexec.ToolResult
	var execErr error
	batch := batchPreemptionFrom(ctx)
	switch {
	case batch != nil && tools.IsPreemptable(toolName) && batch.fired():
		// The batch was preempted before this call started (a sibling saw the
		// mail first). Starting it now would only race a stop the daemon may
		// not yet know how to deliver, for a call with nothing to lose by
		// not running.
		execResult = batch.outcome(nil, nil)
	case batch != nil && tools.IsPreemptable(toolName):
		armedCtx, release := batch.arm(execCtx)
		execResult, execErr = a.toolExecutor.ExecuteTool(armedCtx, tec.buildToolRequest())
		if release() {
			execResult, execErr = batch.outcome(execResult, execErr), nil
		}
	default:
		execResult, execErr = a.toolExecutor.ExecuteTool(execCtx, tec.buildToolRequest())
	}

	// Handle execution result
	return a.handleToolExecutionResult(ctx, tec, execResult, execErr, startedAt)
}

// handleToolExecutionResult processes the tool execution result and emits appropriate status
func (a *ExecuteToolsActivity) handleToolExecutionResult(
	ctx context.Context,
	tec *toolExecutionContext,
	execResult *toolexec.ToolResult,
	execErr error,
	startedAt time.Time,
) message.ToolResult {
	toolCallID := tec.toolCallID
	toolName := tec.toolName
	chatID := tec.getChatID()

	// First, whatever the call's own outcome turns out to be below: a command
	// that opened a pull request and then failed did open it.
	linkShellPRs(ctx, a.prLinks, chatID, toolName, execResult)

	// The context ended during execution -- but that only decides the outcome
	// of a call that has none of its own. A dead context is not evidence about
	// THIS tool: all of a turn's tool calls run as parallel goroutines sharing
	// one activity context, so a cancellation aimed at one sibling arrives
	// here for every other. Checking ctx.Err() first, before looking at the
	// result already in hand, meant a tool that had completed successfully was
	// reported to the user as cancelled and had its real output thrown away.
	if ctx.Err() != nil && !toolAnswered(ctx, execResult, execErr) {
		return a.endedUnanswered(ctx, tec, execResult, startedAt)
	}

	a.trackDaemonPending(ctx, chatID, execResult, execErr)

	// The machine was told to stop the call and this activity was not, or not
	// yet: a user's stop reaches the machine first, and this context only with
	// the next heartbeat. What the stop recorded is the answer.
	if execErr == nil && execResult.ErrorCode == daemonCancelledCode {
		completedAt := time.Now()
		return a.closeUnanswered(ctx, tec, core.ToolCallStatusFailed, toolCallUpsertOpts{
			startedAt:    &startedAt,
			completedAt:  &completedAt,
			errorMessage: execResult.Content,
		}, execResult.Content)
	}

	// Check for execution error
	if execErr != nil {
		noteExecError(ctx, execErr)
		a.emitToolStatus(ctx, chatID, toolCallID, toolName, "failed")
		result := a.buildToolResult(toolCallID, toolName, fmt.Sprintf("Tool execution failed: %v", execErr), "", true, nil, nil)
		completedAt := time.Now()
		a.upsertTerminalToolCall(ctx, tec, core.ToolCallStatusFailed, toolCallUpsertOpts{
			startedAt:    &startedAt,
			completedAt:  &completedAt,
			errorMessage: execErr.Error(),
		}, &toolCallResultWrite{content: result.Content, isError: true})
		return result
	}

	// Check if tool was backgrounded
	if execResult.Backgrounded {
		// Record WHERE the process runs. It lives in one daemon's memory, and
		// that daemon is the only party that can say when it ends; without
		// both ids on the row the reconciler has no one to ask, and the call
		// reads as running forever (see reconcileBackgroundedProcesses).
		a.upsertToolCall(ctx, tec, core.ToolCallStatusBackgrounded, toolCallUpsertOpts{
			startedAt:           &startedAt,
			backgroundProcessID: backgroundProcessIDFromMetadata(execResult.Metadata),
			daemonID:            execResult.DaemonID,
		})
		if result, stopped := a.endStoppedProcess(ctx, tec, execResult); stopped {
			return result
		}
		a.emitToolStatus(ctx, chatID, toolCallID, toolName, "backgrounded")
		return a.buildToolResult(toolCallID, toolName, execResult.Content, execResult.Metadata, false, execResult.BinaryParts, attachmentIDsFromMetadata(execResult.Metadata))
	}

	noteCommandUsage(ctx, toolName, execResult)

	// The tool ran. Decide the outcome BEFORE announcing it.
	isError := !execResult.Success || execResult.IsError
	content := execResult.Content
	if isError {
		// Classified on what the tool answered, before anything is added.
		noteToolError(ctx, ranErrorClass(content))
	}
	if isError && tools.CapabilitiesFrom(ctx).Offers(tools.ToolWaitForMachine) && daemonoffline.IsToolResultContent(content) {
		// Appended, never replaced: the breaker counts the original text. It
		// is added here, before the model's copy and the durable row are both
		// taken from the result, so the two agree.
		content += machineOfflineHint
	}
	// Images and PDFs reach the model only as attachment ids: the result
	// leaves this activity without its bytes (persistToolMedia).
	content, attachmentIDs := a.persistToolMedia(ctx, tec, content, execResult.BinaryParts, attachmentIDsFromMetadata(execResult.Metadata))
	result := a.buildToolResult(toolCallID, toolName, content, execResult.Metadata, isError, execResult.BinaryParts, attachmentIDs)

	// What the command actually printed. Captured BEFORE the nudge below,
	// because this is what gets stored and rendered: a tip appended to the
	// durable row would show up in the UI as if the command had emitted it,
	// and would still be there on reload months later.
	durableContent := result.Content

	// A grep for a symbol is a question code_context answers outright. Say so
	// on the result the model is already reading — telling agents this in a
	// description ahead of time has been measured at zero uptake, twice.
	if !isError {
		result.Content += maybeCodeContextNudge(toolName, tec.toolInput, durableContent, tec.thread)
	}

	status := core.ToolCallStatusCompleted
	errMsg := ""
	if isError {
		status = core.ToolCallStatusFailed
		errMsg = durableContent
	}

	// Announce the SAME outcome that is about to be written durably.
	//
	// This used to emit "completed" unconditionally, before computing status,
	// and a tool whose result was an error then wrote Failed to the row. The
	// two channels disagreed, and the UI reads the live one first and the
	// durable one on reload -- so a cancelled or failed tool rendered green
	// while the user watched and orange when they came back to the chat. The
	// durable row was right both times; the event was lying.
	a.emitToolStatus(ctx, chatID, toolCallID, toolName, toolStatusEvent(status))

	// Emit refetch signal for file-mutating tools so frontend updates without polling
	if isFileMutatingTool(toolName) {
		a.emitWorktreeRefetch(ctx, tec)
	}
	completedAt := time.Now()
	a.upsertTerminalToolCall(ctx, tec, status, toolCallUpsertOpts{
		startedAt:    &startedAt,
		completedAt:  &completedAt,
		errorMessage: errMsg,
	}, &toolCallResultWrite{
		content:      durableContent,
		isError:      isError,
		grantedTools: grantedByResult(toolName, execResult.Metadata, isError),
	})

	return result
}

// trackDaemonPending keeps chats.daemon_blocked_at in step with what tool calls
// report about the machine: set when a call could not run because it is
// suspended or still starting, cleared by the next call that completed a round
// trip to a daemon. A server-side tool succeeding says nothing about the
// machine, so it does not clear. The marker drives ChatActivity.WAITING_FOR_DAEMON.
//
// Best-effort: a failure to record the marker must not fail the tool call.
func (a *ExecuteToolsActivity) trackDaemonPending(ctx context.Context, chatID string, res *toolexec.ToolResult, execErr error) {
	var blocked, ran bool
	switch {
	case toolexec.IsDaemonPending(execErr):
		blocked = true
	case execErr != nil:
		return
	case res != nil && res.DaemonPending:
		blocked = true
	case res != nil && res.RanOnDaemon:
		ran = true
	default:
		return
	}
	if chatID == "" || (!blocked && !ran) {
		return
	}
	a.setDaemonBlocked(ctx, chatID, blocked)
}

// daemonWaitObserver marks the chat as waiting for its machine while a tool
// call waits for its daemon to reconnect (toolexec.WithDaemonReconnectWait),
// so the run reads WAITING_FOR_DAEMON rather than hanging silently, and clears
// the mark once the daemon is back — including for a worker-side tool such as
// view, whose result never says it ran on a daemon. A wait that ends without
// the daemon leaves the mark for the next round trip to clear, exactly as a
// call that failed on a pending machine does (trackDaemonPending).
func (a *ExecuteToolsActivity) daemonWaitObserver(ctx context.Context, chatID string) toolexec.DaemonWaitObserver {
	if chatID == "" {
		return nil
	}
	return func(string) func(bool) {
		a.setDaemonBlocked(ctx, chatID, true)
		return func(reconnected bool) {
			if reconnected {
				a.setDaemonBlocked(ctx, chatID, false)
			}
		}
	}
}

// setDaemonBlocked records chats.daemon_blocked_at, which drives
// ChatActivity.WAITING_FOR_DAEMON. Best-effort: failing to record it must not
// fail the tool call.
func (a *ExecuteToolsActivity) setDaemonBlocked(ctx context.Context, chatID string, blocked bool) {
	if err := a.repo.SetChatDaemonBlocked(ctx, chatID, blocked); err != nil {
		activity.GetLogger(ctx).Warn("[ExecuteTools] Failed to record daemon-pending state",
			"chatID", chatID, "blocked", blocked, "error", err)
	}
}

// toolCallResultWrite is the result half of a terminal tool-call write.
type toolCallResultWrite struct {
	content string
	isError bool
	// grantedTools is what the result granted the call's thread (a load_tool
	// result's loaded names). Recorded with the content so a run restarted
	// from its checkpoint gets back the grants its history says it has.
	grantedTools []string
}

// upsertTerminalToolCall writes a tool call's terminal STATUS and its RESULT as
// one transaction.
//
// These were two independent best-effort writes, and the gap between them is a
// real failure mode rather than a theoretical one. The two rows answer the same
// question — "how did this tool call end?" — and either half committing alone
// produces a lie:
//
//   - status committed, result lost  -> the call reads as finished with no
//     output, and repairMessageHistory later synthesizes "outcome unknown" for
//     a tool that actually succeeded.
//   - result committed, status lost  -> the call reads as still EXECUTING
//     forever while its answer sits in the database, which is how a completed
//     spawn_status call (status=3, result written 20:30:32.786) left its parent
//     unable to see that its sub-agent was still running.
//
// RunTx is re-entrant, so this joins an ambient transaction when one exists and
// opens its own otherwise. Still best-effort overall — a tool call must not
// fail because its bookkeeping did — but now the bookkeeping is all-or-nothing
// instead of half-applied.
//
// The detached context is preserved for exactly the reason the two writes had
// it individually: a TERMINAL write happens on the paths where the request
// context is most likely already dead (cancellation, termination, timeout), and
// using a cancelled context there leaves the row stuck at EXECUTING forever.
func (a *ExecuteToolsActivity) upsertTerminalToolCall(
	ctx context.Context,
	tec *toolExecutionContext,
	status core.ToolCallStatus,
	opts toolCallUpsertOpts,
	res *toolCallResultWrite,
) {
	detached, cancel := detachedForTerminalWrite(ctx)
	defer cancel()

	if err := a.repo.RunTx(detached, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		return a.writeTerminalToolCall(txCtx, tec, status, opts, res)
	}); err != nil {
		// Best-effort: never fail the tool call over its own bookkeeping. The
		// reconciler's stranded-spawn sweeps and the history loader's
		// recoverPersistedToolResults both repair from whatever did land.
		activity.GetLogger(ctx).Error("[TOOL_STATUS] Failed to persist terminal tool call status+result",
			"error", err,
			"tool_call_id", tec.toolCallID,
			"status", status)
	}
}

// writeTerminalToolCall writes a terminal status and its result in the
// caller's transaction.
func (a *ExecuteToolsActivity) writeTerminalToolCall(ctx context.Context, tec *toolExecutionContext, status core.ToolCallStatus, opts toolCallUpsertOpts, res *toolCallResultWrite) error {
	if err := db.UpsertToolCallStatus(ctx, a.repo, tec.record(status, opts)); err != nil {
		return err
	}
	if res == nil {
		return nil
	}
	now := time.Now()
	return a.toolCalls.UpsertToolCallResult(ctx, tec.getChatID(), &core.ToolCallResult{
		ToolCallID:   tec.toolCallID,
		Content:      res.content,
		IsError:      res.isError,
		GrantedTools: res.grantedTools,
		CreatedAt:    now,
		UpdatedAt:    now,
	})
}

// attachmentIDsFromMetadata reads the attachment ids a tool reported in its
// structured metadata, so SaveMessage can render them as image blocks.
//
// The metadata JSON is the tool's own structured output — the same value that
// already feeds response_data — so a tool that persists an attachment says so
// once, in the result it already returns, rather than through a second channel
// added to every executor between here and the tool.
//
// Both `attachment_id` (one) and `attachment_ids` (several) are read: the
// single-image case is by far the common one and forcing it to spell a
// one-element array would be a trap for the next tool that generates media.
func attachmentIDsFromMetadata(metadata string) []string {
	if metadata == "" {
		return nil
	}

	var envelope struct {
		AttachmentID  string   `json:"attachment_id"`
		AttachmentIDs []string `json:"attachment_ids"`
	}
	if err := json.Unmarshal([]byte(metadata), &envelope); err != nil {
		// Not every tool's metadata is an object, and that is fine — this is
		// an opt-in read, not a schema. A tool with no attachments simply has
		// nothing here.
		return nil
	}

	ids := make([]string, 0, len(envelope.AttachmentIDs)+1)
	if envelope.AttachmentID != "" {
		ids = append(ids, envelope.AttachmentID)
	}
	for _, id := range envelope.AttachmentIDs {
		if id != "" && id != envelope.AttachmentID {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return ids
}

// buildToolResult creates a message.ToolResult without saving to database
func (a *ExecuteToolsActivity) buildToolResult(
	toolCallID string,
	toolName string,
	content string,
	metadata string,
	isError bool,
	binaryParts []message.BinaryContent,
	attachmentIDs []string,
) message.ToolResult {
	// Ensure content is never empty
	if content == "" {
		if isError {
			content = "Tool execution failed with no error message"
		} else {
			content = "Tool executed successfully with no output"
		}
	}

	return message.ToolResult{
		ToolCallID:    toolCallID,
		Name:          toolName,
		Content:       content,
		Metadata:      metadata,
		IsError:       isError,
		BinaryParts:   binaryParts,
		AttachmentIDs: attachmentIDs,
	}
}

// emitToolStatus emits a tool execution status update to chat_updates so the
// UI can show real-time tool execution progress. Keyed by the LLM tool-call id
// — the only identifier that exists both while the call is still streaming and
// after its message has been persisted under fresh block UUIDs.
func (a *ExecuteToolsActivity) emitToolStatus(ctx context.Context, chatID, toolCallID, toolName, status string) {
	a.emitToolStatusWith(ctx, chatID, toolCallID, toolName, status, "")
}

// namedCallConnection is the connection id an integration tool call names in
// the input it is dispatched with: a `connection` the node bound
// (its `connections` argument) or the model passed. "" for any other tool, and
// for a call that names none (it resolves the owner's default, recorded in
// the connection's use events).
func namedCallConnection(toolName, input string) string {
	if _, ok := namedconn.IntegrationOf(toolName); !ok || input == "" {
		return ""
	}
	var params map[string]any
	if json.Unmarshal([]byte(input), &params) != nil {
		return ""
	}
	id, _ := params[namedconn.Param].(string)
	return strings.TrimSpace(id)
}

// emitToolStatusWith is emitToolStatus naming the connection the call uses.
func (a *ExecuteToolsActivity) emitToolStatusWith(ctx context.Context, chatID, toolCallID, toolName, status, connectionID string) {
	update := db.ToolCallUpdate{
		ToolCallID:   toolCallID,
		ToolName:     toolName,
		Status:       db.ToolCallStatus(status),
		Timestamp:    time.Now().Format(time.RFC3339),
		ConnectionID: connectionID,
	}

	// A final status is emitted on exactly the paths where the context is most
	// likely already dead — the same reasoning as detachedForTerminalWrite,
	// which protects the durable row. The live event needs it too: a tool that
	// finished while a SIBLING was being cancelled would otherwise have its
	// "completed" event dropped with "context canceled", leaving the UI on a
	// spinner until a reload read the (correct) durable status.
	if isTerminalToolStatusEvent(status) {
		detached, cancel := detachedForTerminalWrite(ctx)
		defer cancel()
		ctx = detached
	}

	// Create chat_update (best-effort, don't fail on error)
	if err := db.EmitToolCallUpdate(ctx, a.repo, chatID, update); err != nil {
		// Log error but continue - status updates are best-effort. A write
		// that ran out of context is the activity being cancelled or starved,
		// which its wrapper reports: WARN, not a DB fault.
		logFn := activity.GetLogger(ctx).Error
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			logFn = activity.GetLogger(ctx).Warn
		}
		logFn("[TOOL_STATUS] Failed to create tool status update",
			"error", err,
			"tool_call_id", toolCallID,
			"status", status)
	} else {
		activity.GetLogger(ctx).Debug("[TOOL_STATUS] Emitted tool status update",
			"tool_call_id", toolCallID,
			"status", status)
	}
}

// isActivityRetry reports whether this delivery of the activity task is a
// REDELIVERY of one that already ran, rather than its first attempt.
//
// Temporal's Attempt is 1-indexed, so anything above 1 means a previous
// attempt started and did not report a result — a worker crash, an OOM, or a
// heartbeat timeout. The tool may have done all, some or none of its work, and
// since tools are not idempotent the only safe answer is to report rather than
// repeat.
//
// This is deliberately separate from a loop re-dispatch, which is NOT a retry:
// that arrives as a brand-new activity at attempt 1, and is handled by
// checkPriorTerminalResult keyed on the durable row.
func isActivityRetry(attemptNumber int) bool {
	return attemptNumber > 1
}

// toolStatusEvent maps a durable core.ToolCallStatus to the chat_updates
// status string that names the same outcome.
//
// It exists so the live event and the durable row cannot drift: the caller
// computes the status once and derives both from it, instead of writing one
// and hand-picking a string for the other. The two vocabularies are separate
// (see isTerminalToolStatusEvent) and this is the single point of translation.
func toolStatusEvent(status core.ToolCallStatus) string {
	switch status {
	case core.ToolCallStatusCompleted:
		return "completed"
	case core.ToolCallStatusFailed:
		return "failed"
	case core.ToolCallStatusCancelled:
		return "cancelled"
	case core.ToolCallStatusBackgrounded:
		return "backgrounded"
	default:
		return "executing"
	}
}

// isTerminalToolStatusEvent reports whether a chat_updates status string names
// an outcome the tool will not move off. These are the strings emitToolStatus's
// callers pass, not core.ToolCallStatus values — the event stream has its own
// vocabulary, and "backgrounded" is deliberately absent from both: the process
// is still running and owes a real outcome later.
func isTerminalToolStatusEvent(status string) bool {
	switch status {
	case "completed", "failed", "cancelled":
		return true
	default:
		return false
	}
}

// toolCallUpsertOpts carries the optional, status-dependent fields for
// upsertToolCall. Zero value means "leave unset."
type toolCallUpsertOpts struct {
	startedAt    *time.Time
	completedAt  *time.Time
	errorMessage string
	// daemonID is the machine the call runs on: the one it is sent to, set
	// when it starts, then the one that answered, set with
	// backgroundProcessID on the BACKGROUNDED transition.
	backgroundProcessID string
	daemonID            string
}

// backgroundProcessIDFromMetadata reads the process id a backgrounded shell
// call reports in its structured metadata (llm/tools.ShellResponseMetadata).
// Empty when the metadata is absent or carries none.
func backgroundProcessIDFromMetadata(metadata string) string {
	if metadata == "" {
		return ""
	}
	var parsed struct {
		ProcessID string `json:"process_id"`
	}
	if err := json.Unmarshal([]byte(metadata), &parsed); err != nil {
		return ""
	}
	return parsed.ProcessID
}

// recordInterruptedRetry closes the durable row of a call whose activity was
// re-delivered by Temporal.
//
// The retry path tells the model the call was interrupted, and it has to say
// the same thing durably: before this it returned the interrupted result and
// left the row at EXECUTING, where it stayed forever — a running tool with a
// live Cancel button for a call that will never report again. Observed on
// chat 8bb0a875: three shell calls from 01:46-01:49 still "executing" two days
// later, each carrying exactly this interrupted result block.
//
// Failed, not Cancelled: the call's outcome is unknown, which is an error the
// model was shown, not a stop anyone asked for.
//
// A call attempt 1 already BACKGROUNDED is left alone. That process is still
// running somewhere, and the reconciler closes it from the process's real
// outcome; writing Failed here would report a live dev server as dead.
// UpsertToolCallStatus already refuses to walk a terminal row backwards, so a
// call attempt 1 finished keeps its real outcome. A row that is another chat's
// or thread's call of the same provider-chosen id is left alone too: this
// call's attempt 1 may have run unrecorded, so the model is still told that
// the outcome is unknown.
func (a *ExecuteToolsActivity) recordInterruptedRetry(ctx context.Context, chatID, thread, toolCallID, toolName, content string) {
	if a.repo == nil || chatID == "" || toolCallID == "" {
		return
	}
	readCtx, cancel := detachedForTerminalWrite(ctx)
	defer cancel()
	if existing, err := a.toolCalls.FindToolCall(readCtx, toolCallID); err == nil && existing != nil &&
		(existing.Status == core.ToolCallStatusBackgrounded || !toolCallIsThisThreads(existing, chatID, thread)) {
		return
	}

	completedAt := time.Now()
	a.upsertTerminalToolCall(ctx, &toolExecutionContext{
		chatID:     chatID,
		thread:     thread,
		toolName:   toolName,
		toolCallID: toolCallID,
	}, core.ToolCallStatusFailed, toolCallUpsertOpts{
		completedAt:  &completedAt,
		errorMessage: content,
	}, &toolCallResultWrite{content: content, isError: true})
}

// upsertToolCall persists a durable tool_calls row alongside the transient
// chat_updates event emitted by emitToolStatus. Best-effort: a failure here
// must never fail the tool call itself, matching emitToolStatus's contract.
// terminalWriteTimeout bounds the detached write below. Short: this is a single
// upsert on a primary key, and the activity is already finishing.
const terminalWriteTimeout = 5 * time.Second

// detachedForTerminalWrite returns a context that survives cancellation of its
// parent, carrying the parent's values (Temporal's activity logger, tx handles)
// but not its Done channel.
//
// A tool call's TERMINAL status is written on exactly the paths where the
// request context is most likely to be dead: user cancellation, workflow
// termination, activity timeout. Using the cancelled context there means the
// write fails with "context canceled" and the row stays at EXECUTING forever —
// the UI then shows a spinner on a tool that finished hours ago. This was
// observed 34 times in one worker log, leaving 46 tool calls stuck, 38 of which
// had already written their result content block.
//
// The result and the status must agree, so the same treatment applies to both.
func detachedForTerminalWrite(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), terminalWriteTimeout)
}

func (a *ExecuteToolsActivity) upsertToolCall(ctx context.Context, tec *toolExecutionContext, status core.ToolCallStatus, opts toolCallUpsertOpts) {
	// Terminal statuses must be recorded even when the caller's context is
	// already cancelled; see detachedForTerminalWrite. So must BACKGROUNDED:
	// without the process id on the row nothing follows the process.
	if status.IsTerminal() || status == core.ToolCallStatusBackgrounded {
		detached, cancel := detachedForTerminalWrite(ctx)
		defer cancel()
		ctx = detached
	}

	if err := a.writeToolCall(ctx, tec, status, opts); err != nil {
		activity.GetLogger(ctx).Error("[TOOL_STATUS] Failed to persist tool call",
			"error", err,
			"tool_call_id", tec.toolCallID,
			"status", status)
	}
}

// upsertToolCallResult persists the durable tool_call_results row. Content is
// the same string placed in the tool_result content block the LLM sees --
// the durable record and the live conversation must agree.
func (a *ExecuteToolsActivity) upsertToolCallResult(ctx context.Context, chatID, toolCallID, content string, isError bool) {
	// A result is only ever written alongside a terminal status, so it needs the
	// same survival guarantee: a row whose status committed but whose result did
	// not reads as "finished with no output".
	detached, cancel := detachedForTerminalWrite(ctx)
	defer cancel()
	ctx = detached

	now := time.Now()
	result := &core.ToolCallResult{
		ToolCallID: toolCallID,
		Content:    content,
		IsError:    isError,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := a.toolCalls.UpsertToolCallResult(ctx, chatID, result); err != nil {
		activity.GetLogger(ctx).Error("[TOOL_STATUS] Failed to persist tool call result",
			"error", err,
			"tool_call_id", toolCallID)
	}
}

// toolInputToJSON returns the raw tool input as jsonb-storable bytes, or nil
// if the input is absent or not valid JSON -- input is a best-effort record,
// not something worth failing a tool call over.
func toolInputToJSON(input string) []byte {
	if input == "" || !json.Valid([]byte(input)) {
		return nil
	}
	return []byte(input)
}

// ============================================================================
// RESPONSE TOOL HELPERS
// ============================================================================

// executeResponseToolInline executes a response tool without going through toolexec.
// Response tools simply return their input as both content and metadata, making
// the structured data available to the workflow via response_data.
//
// If a schema is provided, the input is validated against it before returning.
// This catches LLM errors where required fields are missing from structured responses.
// Stringified array/object values (a model failure mode where e.g. an array is
// emitted as a JSON-encoded string) are repaired in place before failing — see
// internal/llm/tools/schema_repair.go.
//
// This mirrors the logic in internal/llm/tools/response_tool.go:Run()
func executeResponseToolInline(toolCallID, toolName, toolInput string, schema map[string]interface{}) message.ToolResult {
	// Parse the input to validate it's proper JSON
	var input map[string]interface{}
	if err := json.Unmarshal([]byte(toolInput), &input); err != nil {
		return message.ToolResult{
			ToolCallID: toolCallID,
			Name:       toolName,
			Content:    "Invalid JSON input: " + err.Error(),
			IsError:    true,
		}
	}

	// Validate against schema if provided, repairing stringified values.
	if schema != nil {
		repairedInput, err := validateResponseToolData(toolName, toolInput, schema)
		if err != nil {
			logging.Warn("[ExecuteTools] Response tool data failed schema validation",
				"tool", toolName,
				"tool_call_id", toolCallID,
				"error", err,
				"inputBytes", len(toolInput))
			return message.ToolResult{
				ToolCallID: toolCallID,
				Name:       toolName,
				Content:    fmt.Sprintf("Response tool schema validation failed: %v", err),
				IsError:    true,
			}
		}
		if repairedInput != toolInput {
			// A repair fired — re-parse so the repaired values (not the
			// stringified originals) flow into content/metadata/response_data.
			if err := json.Unmarshal([]byte(repairedInput), &input); err != nil {
				return message.ToolResult{
					ToolCallID: toolCallID,
					Name:       toolName,
					Content:    "Invalid JSON input after repair: " + err.Error(),
					IsError:    true,
				}
			}
		}
	}

	// Return the input as-is - this makes the structured data available
	// to the workflow through both content and metadata
	responseJSON, err := json.Marshal(input)
	if err != nil {
		return message.ToolResult{
			ToolCallID: toolCallID,
			Name:       toolName,
			Content:    "Failed to serialize response: " + err.Error(),
			IsError:    true,
		}
	}

	// Return JSON as both content and metadata
	// This allows workflows to access it via:
	// - nodes.<node_id>.tool_results[*].content (as JSON string)
	// - nodes.<node_id>.response_data.<tool_name> (as parsed object)
	return message.ToolResult{
		ToolCallID: toolCallID,
		Name:       toolName,
		Content:    string(responseJSON),
		Metadata:   string(responseJSON), // Metadata is the key for response_data extraction
		IsError:    false,
	}
}

// validateResponseToolData validates JSON data against a JSON Schema,
// repairing stringified array/object values before failing (shared helper in
// internal/llm/tools/schema_repair.go). Returns the (possibly repaired) JSON
// string; a nil error means the returned JSON validates against the schema.
func validateResponseToolData(toolName, jsonStr string, schema map[string]interface{}) (string, error) {
	// Convert schema map to JSON bytes
	schemaBytes, err := json.Marshal(schema)
	if err != nil {
		return jsonStr, fmt.Errorf("failed to marshal schema: %w", err)
	}
	return tools.ValidateJSONWithRepair(toolName, jsonStr, schemaBytes)
}

// fileMutatingTools is the set of tool names that can modify files on disk.
var fileMutatingTools = map[string]bool{
	"write":        true,
	"edit":         true,
	"shell":        true,
	"move_code":    true,
	"find_replace": true,
	"insert_at":    true,
	"edit_lines":   true,
}

func isFileMutatingTool(toolName string) bool {
	return fileMutatingTools[toolName]
}

// toolCallInputEnvelope is the wrapper call_llm used to put around a spawn
// call's input to carry the spawn tool's preset list
// (`__reliant_tool_meta__`). The preset list now travels in the turn's
// capability set and nothing writes the wrapper any more, but tool calls
// recorded in histories from before that still carry it, so an input is
// unwrapped on the way in.
type toolCallInputEnvelope struct {
	Input    string          `json:"input"`
	Metadata json.RawMessage `json:"__reliant_tool_meta__,omitempty"`
}

func decodeToolCallInputFromProto(encodedInput string) string {
	var envelope toolCallInputEnvelope
	if err := json.Unmarshal([]byte(encodedInput), &envelope); err != nil {
		return encodedInput
	}
	if len(envelope.Metadata) == 0 || string(envelope.Metadata) == "null" {
		return encodedInput
	}
	return envelope.Input
}

// protoToolCallsToMessage converts proto ToolCallMsg slice to message.ToolCall slice.
func protoToolCallsToMessage(protoTCs []*reliantv1.ToolCallMsg) []message.ToolCall {
	if protoTCs == nil {
		return nil
	}
	result := make([]message.ToolCall, len(protoTCs))
	for i, tc := range protoTCs {
		result[i] = message.ToolCall{
			ID:               tc.GetId(),
			Name:             tc.GetName(),
			Input:            decodeToolCallInputFromProto(tc.GetInput()),
			ThoughtSignature: tc.GetThoughtSignature(),
		}
	}
	return result
}

// protoToolResultsToMessage converts proto ToolResultMsg slice to message.ToolResult slice.
func protoToolResultsToMessage(protoTRs []*reliantv1.ToolResultMsg) []message.ToolResult {
	if protoTRs == nil {
		return nil
	}
	result := make([]message.ToolResult, len(protoTRs))
	for i, tr := range protoTRs {
		result[i] = message.ToolResult{
			ToolCallID:    tr.GetToolCallId(),
			Name:          tr.GetName(),
			Content:       tr.GetContent(),
			IsError:       tr.GetIsError(),
			AttachmentIDs: tr.GetAttachmentIds(),
		}
	}
	return result
}

// messageToolCallsToProto converts message.ToolCall slice to proto ToolCallMsg slice.
func messageToolCallsToProto(toolCalls []message.ToolCall) []*reliantv1.ToolCallMsg {
	if toolCalls == nil {
		return nil
	}
	result := make([]*reliantv1.ToolCallMsg, len(toolCalls))
	for i, tc := range toolCalls {
		result[i] = &reliantv1.ToolCallMsg{
			Id:               tc.ID,
			Name:             tc.Name,
			Input:            tc.Input,
			ThoughtSignature: tc.ThoughtSignature,
		}
	}
	return result
}

// InputRequiredUnhandledContent answers a call that paused for a person's
// input (toolinput) in a dispatch whose workflow does not ask for it: one
// recorded before runtime/mcp_input_flow.go, or a path that never replays.
const InputRequiredUnhandledContent = "This call needs a person's approval, and this run cannot ask for it; nothing was done. Do not retry it here."

// liftInputRequired takes each paused call's toolinput payload out of its
// result's metadata. With collect it returns the payloads by tool call id,
// for the workflow to raise their cards and replay the calls; without, each
// paused call is answered as needing an approval the run cannot ask for.
// Either way the payload, which carries the vendor's opaque request state,
// never reaches response_data under the tool's name, and is never logged.
func liftInputRequired(results []message.ToolResult, collect bool) map[string]interface{} {
	var paused map[string]interface{}
	for i := range results {
		r := &results[i]
		if r.Metadata == "" || !strings.Contains(r.Metadata, toolinput.MetadataKey) {
			continue
		}
		var md map[string]interface{}
		if err := json.Unmarshal([]byte(r.Metadata), &md); err != nil {
			continue
		}
		if _, has := md[toolinput.MetadataKey]; !has {
			continue
		}
		ir, ok := toolinput.Decode(md)
		delete(md, toolinput.MetadataKey)
		r.Metadata = ""
		if len(md) > 0 {
			if b, err := json.Marshal(md); err == nil {
				r.Metadata = string(b)
			}
		}
		switch {
		case !ok:
			// A payload that does not decode is no pause: the tool's own
			// answer stands, without it.
		case !collect:
			r.Content = InputRequiredUnhandledContent
			r.IsError = true
		default:
			if paused == nil {
				paused = map[string]interface{}{}
			}
			paused[r.ToolCallID] = toolinput.Encode(ir)[toolinput.MetadataKey]
		}
	}
	return paused
}

// messageToolResultsToProto converts message.ToolResult slice to proto ToolResultMsg slice.
func messageToolResultsToProto(toolResults []message.ToolResult) []*reliantv1.ToolResultMsg {
	if toolResults == nil {
		return nil
	}
	result := make([]*reliantv1.ToolResultMsg, len(toolResults))
	for i, tr := range toolResults {
		result[i] = &reliantv1.ToolResultMsg{
			ToolCallId:    tr.ToolCallID,
			Name:          tr.Name,
			Content:       strings.ToValidUTF8(tr.Content, "\uFFFD"),
			IsError:       tr.IsError,
			AttachmentIds: tr.AttachmentIDs,
		}
	}
	return result
}

// protoStructMapToGoMap converts map[string]*structpb.Struct to map[string]map[string]interface{}.
func protoStructMapToGoMap(protoMap map[string]*structpb.Struct) map[string]map[string]interface{} {
	if protoMap == nil {
		return nil
	}
	result := make(map[string]map[string]interface{}, len(protoMap))
	for k, v := range protoMap {
		if v != nil {
			result[k] = v.AsMap()
		}
	}
	return result
}

// goMapToProtoStruct converts map[string]interface{} into *structpb.Struct.
func goMapToProtoStruct(data map[string]interface{}) *structpb.Struct {
	if data == nil {
		return nil
	}
	result, err := structpb.NewStruct(data)
	if err != nil {
		logging.Warn("[ExecuteTools] Failed to convert response_data to proto struct", "error", err)
		return nil
	}
	return result
}

// emitWorktreeRefetch emits a refetch signal for worktree changes after a file-mutating tool completes.
// It says so (FilesOnly): no workspace was made, renamed or archived.
func (a *ExecuteToolsActivity) emitWorktreeRefetch(ctx context.Context, tec *toolExecutionContext) {
	if tec.chat == nil {
		return
	}

	worktreeID := ""
	if tec.worktree != nil {
		worktreeID = tec.worktree.ID
	}

	var worktreePtr *string
	if worktreeID != "" {
		worktreePtr = &worktreeID
	}

	var projectPtr *string
	if tec.project != nil && tec.project.ID != "" {
		projectPtr = &tec.project.ID
	}

	if a.updates == nil {
		return
	}
	err := a.updates.EmitUserRefetch(ctx, tec.chat.UserID, db.RefetchWorktreeChanges, db.RefetchOpts{
		ProjectID:  projectPtr,
		WorktreeID: worktreePtr,
		FilesOnly:  true,
	})
	if err != nil {
		logging.WarnContext(ctx, "[ExecuteTools] Failed to emit worktree refetch", "error", err)
	}
}
