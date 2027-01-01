// Copyright (c) 2025 Reliant Labs
package activities

import (
	"reflect"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/approvalclose"
	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/chatactivity"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/integrations/chatattach"
	"github.com/reliant-labs/reliant/internal/llm/drivers/local"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/schema"
)

// nodeTypeActivityDef maps a node type to its Temporal activity name and Go types.
// Only non-structural node types with corresponding Temporal activities are listed.
type nodeTypeActivityDef struct {
	activityName string
	inputType    reflect.Type
	outputType   reflect.Type
}

var nodeTypeActivities = map[string]nodeTypeActivityDef{
	model.NodeTypeCallLLM:        {"CallLLM", reflect.TypeOf(reliantv1.CallLLMArgs{}), reflect.TypeOf((*reliantv1.CallLLMOutput)(nil))},
	model.NodeTypeExecuteTools:   {"ExecuteTools", reflect.TypeOf(reliantv1.ExecuteToolsArgs{}), reflect.TypeOf((*reliantv1.ExecuteToolsOutput)(nil))},
	model.NodeTypeCompact:        {"Compact", reflect.TypeOf(reliantv1.CompactArgs{}), reflect.TypeOf(handlers.CompactOutput{})},
	model.NodeTypeCreateWorktree: {"CreateWorktree", reflect.TypeOf(reliantv1.CreateWorktreeArgs{}), reflect.TypeOf(handlers.CreateWorktreeOutput{})},
	model.NodeTypeAskQuestion:    {"AskQuestion", reflect.TypeOf(reliantv1.AskQuestionArgs{}), reflect.TypeOf((*reliantv1.AskQuestionOutput)(nil))},
	model.NodeTypeSaveMessage:    {"SaveMessage", reflect.TypeOf(reliantv1.SaveMessageNodeArgs{}), reflect.TypeOf((*reliantv1.SaveMessageOutput)(nil))},
	model.NodeTypeInvokeTool:     {"InvokeTool", reflect.TypeOf(reliantv1.InvokeToolArgs{}), reflect.TypeOf((*reliantv1.InvokeToolOutput)(nil))},
	model.NodeTypeAction:         {"Action", reflect.TypeOf(reliantv1.ActionArgs{}), reflect.TypeOf((*reliantv1.ActionOutput)(nil))},
	model.NodeTypeGitPublish:     {"GitPublish", reflect.TypeOf(reliantv1.GitPublishArgs{}), reflect.TypeOf((*reliantv1.GitPublishOutput)(nil))},
}

func init() {
	// Set up the PreflightConfig for RequiresDaemon static analysis.
	// This bridges the tools package (which knows tool locations) with the
	// runtime package (which can't import tools due to import cycles).
	initPreflightConfig()

	// Auto-register node-type activities from NodeMeta proto annotations.
	// Proto descriptors and metadata (display_name, description, category) are
	// discovered from annotations, replacing per-activity boilerplate.
	registerNodeTypeActivities()

	// ExecuteRunStep (not visible in builder, no metadata registration)
	schema.RegisterActivityType("ExecuteRunStep",
		reflect.TypeOf(handlers.ExecuteRunStepInput{}),
		reflect.TypeOf(handlers.ExecuteRunStepOutput{}))

	// DeleteWorktree (utility activity, no node type — not visible in builder)
	schema.RegisterActivityType("DeleteWorktree",
		reflect.TypeOf(handlers.DeleteWorktreeInput{}),
		reflect.TypeOf(handlers.DeleteWorktreeOutput{}))

	// ApprovalCreate (not visible in builder, no metadata registration)
	schema.RegisterActivityType("ApprovalCreate",
		reflect.TypeOf(handlers.ApprovalCreateInput{}),
		reflect.TypeOf(handlers.ApprovalCreateOutput{}))

	// ApprovalResolve (not visible in builder, no metadata registration)
	schema.RegisterActivityType("ApprovalResolve",
		reflect.TypeOf(handlers.ApprovalResolveInput{}),
		reflect.TypeOf(handlers.ApprovalResolveOutput{}))

	// QuestionCreate (not visible in builder, no metadata registration)
	schema.RegisterActivityType("QuestionCreate",
		reflect.TypeOf(handlers.QuestionCreateInput{}),
		reflect.TypeOf(handlers.QuestionCreateOutput{}))

	// QuestionResolve (not visible in builder, no metadata registration)
	schema.RegisterActivityType("QuestionResolve",
		reflect.TypeOf(handlers.QuestionResolveInput{}),
		reflect.TypeOf(handlers.QuestionResolveOutput{}))

	// QuestionAsync (not visible in builder, no metadata registration)
	schema.RegisterActivityType("QuestionAsync",
		reflect.TypeOf(handlers.QuestionAsyncInput{}),
		reflect.TypeOf(handlers.QuestionAsyncOutput{}))

	// CreateWorkflowWithThread (not visible in builder, no metadata registration)
	schema.RegisterActivityType("CreateWorkflowWithThread",
		reflect.TypeOf(handlers.CreateWorkflowWithThreadInput{}),
		reflect.TypeOf(handlers.CreateWorkflowWithThreadOutput{}))

}

// registerNodeTypeActivities uses DiscoverNodeMetas to auto-register activity types,
// proto descriptors, and metadata for non-structural node types.
func registerNodeTypeActivities() {
	metas := model.DiscoverNodeMetas()

	// Build a map of node_type -> args message descriptor from the V2Node.args oneof.
	argsDescs := make(map[string]protoreflect.MessageDescriptor)
	nodeDesc := (&reliantv1.Node{}).ProtoReflect().Descriptor()
	argsOneof := nodeDesc.Oneofs().ByName("args")
	if argsOneof != nil {
		fields := argsOneof.Fields()
		for i := 0; i < fields.Len(); i++ {
			fd := fields.Get(i)
			msgDesc := fd.Message()
			if msgDesc == nil {
				continue
			}
			opts := msgDesc.Options()
			if opts == nil {
				continue
			}
			ext := proto.GetExtension(opts, reliantv1.E_NodeMeta)
			if ext == nil {
				continue
			}
			meta, ok := ext.(*reliantv1.NodeMeta)
			if !ok || meta == nil || meta.NodeType == "" {
				continue
			}
			argsDescs[meta.NodeType] = msgDesc
		}
	}

	// Use TypeRegistry to look up output descriptors for each node type.
	typeRegistry := wfcel.NewTypeRegistry()

	// Structural node types that should appear in the workflow builder sidebar.
	// These don't have separate Temporal activities but need catalog metadata.
	visibleStructuralNodes := map[string]bool{
		model.NodeTypeRun:      true,
		model.NodeTypeWorkflow: true,
		model.NodeTypeLoop:     true,
		model.NodeTypeJoin:     true,
		model.NodeTypeRouter:   true,
		model.NodeTypeCompute:  true,
	}

	for nodeType, meta := range metas {
		def, ok := nodeTypeActivities[nodeType]
		if ok {
			// Non-structural activity node: register types and metadata.
			schema.RegisterActivityType(def.activityName, def.inputType, def.outputType)
			if msgDesc, ok := argsDescs[nodeType]; ok {
				outputDesc, _ := typeRegistry.OutputForNodeType(nodeType)
				schema.RegisterNodeTypeActivity(def.activityName, meta, msgDesc, outputDesc)
			}
		} else if visibleStructuralNodes[nodeType] {
			// Structural node visible in builder: register metadata only (no Temporal activity).
			if msgDesc, ok := argsDescs[nodeType]; ok {
				outputDesc, _ := typeRegistry.OutputForNodeType(nodeType)
				schema.RegisterNodeTypeActivity(meta.NodeType, meta, msgDesc, outputDesc)
			}
		}
	}
}

// pinnedRows is deps.Repo with its row reads and deps.CatalogPins, its writes
// publishing through deps.Publisher; with no Repo, a store whose every read
// fails, as rowreads.Publishing(nil, nil) is.
func pinnedRows(deps *Activities) catalogpin.Repo {
	if deps.Repo == nil {
		return catalogpin.Repo{}
	}
	if deps.CatalogPins == nil {
		panic("activities: RegisterAll requires Activities.CatalogPins beside Activities.Repo")
	}
	return catalogpin.Publishing(deps.Repo, deps.CatalogPins, deps.Publisher)
}

// RegisterAll registers all runtime workflow activities with the Temporal worker registry.
// Activity types and metadata are registered in init() for static analysis.
// This function registers activity instances with their runtime dependencies.
func RegisterAll(registry *v2.ActivityRegistry, deps *Activities) {
	// repoRows is the database handle with the by-id row reads the activities' stores
	// name, and the catalog pins every store that resolves workflows reads.
	repoRows := pinnedRows(deps)
	var workflowRuns handlers.WorkflowRuns
	var toolCalls handlers.ToolCalls
	var questionsByStep handlers.QuestionsByStep
	var questionWriter handlers.QuestionWriter
	var asyncQuestions handlers.AsyncQuestionReader
	var asyncQuestionWriter handlers.AsyncQuestionWriter
	var inboxDismissals handlers.InboxDismissalReader
	var workspaceRows handlers.WorkspaceRows
	// updates tells clients what the activities changed; it publishes through
	// deps.Publisher.
	var updates chatupdates.Service
	if deps.Repo != nil {
		updates = chatupdates.NewFromORM(deps.Repo, deps.Repo, deps.Publisher)
		workspaceRows = handlers.NewWorkspaceRows(deps.Repo)
		workflowRuns = handlers.NewWorkflowRuns(deps.Repo)
		toolCalls = handlers.NewToolCalls(deps.Repo)
		questionsByStep = store.NewQuestionExtStore(deps.Repo)
		questionWriter = questions.Publishing(deps.Repo, deps.Publisher)
		asyncQuestions = store.NewQuestionExtStore(deps.Repo)
		asyncQuestionWriter = questions.Publishing(deps.Repo, deps.Publisher)
		inboxDismissals = store.NewInboxDismissalExtStore(deps.Repo)
	}

	// ========================================================================
	// MESSAGE PROCESSING ACTIVITIES
	// ========================================================================

	saveMessage := handlers.NewSaveMessageActivity(handlers.SaveMessageDeps{Store: repoRows, Threads: deps.Threads})
	v2.RegisterActivity(registry, saveMessage)
	// A node's save_message is written by the worker that executes the node,
	// through the same write path as the SaveMessage activity.
	registry.SetMessageWriter(saveMessage)
	// A node's observe: block is recorded by the same worker, after its
	// save_message (a nil *orm.Client would be a non-nil interface that panics).
	if deps.Repo != nil {
		registry.SetObservationWriter(store.NewNodeObservationExtStore(deps.Repo))
	}
	var modelEndpoints local.EndpointSource
	var spawnTree handlers.SpawnTree
	if deps.Repo != nil {
		modelEndpoints = store.NewModelEndpointExtStore(deps.Repo)
		spawnTree = store.NewToolCallExtStore(deps.Repo)
	}
	var stoppedAgents handlers.StoppedSubAgentReader
	// The mailbox: its queue (drain, late-arrival peek), its enqueue with the
	// announcement, and the writes that resolve or preempt on it. Each is the
	// one generated store or the one Mailbox, nil when there is no database.
	var mailboxStore *agentMessageStores
	if deps.Repo != nil {
		stoppedAgents = store.NewToolCallExtStore(deps.Repo)
		mailboxStore = newAgentMessageStores(store.NewAgentMessageExtStore(deps.Repo), updates)
	} else {
		mailboxStore = &agentMessageStores{}
	}
	// The projects attached to a chat, which its tools can run in (a nil
	// *orm.Client here would be a non-nil interface that panics).
	// The trigger reads of the attendance rule and the run status write; nil
	// without a database, which decides nothing (fail closed).
	var attendanceTriggers handlers.AttendanceTriggers
	var statusTriggers handlers.StatusTriggers
	if deps.Repo != nil {
		reads := handlers.NewTriggerReads(deps.Repo)
		attendanceTriggers, statusTriggers = reads, reads
	}
	// The repos each thread works in, whose memory it carries in full; nil
	// without a database, which reads them from each turn's history alone.
	var memoryRepos handlers.ThreadMemoryRepos
	// Which prompt cache each thread is on; nil keeps all on the 5-minute one.
	var threadCache handlers.ThreadCacheStore
	// Each thread's last served request, which its compaction repeats; nil
	// without a database, which compacts nothing.
	var threadTurns handlers.ThreadTurns
	// What a group chat's earlier turns stated about its folder; nil without
	// a database, which remembers nothing.
	var groupFolders handlers.GroupFolderStatements
	if deps.Repo != nil {
		memoryRepos = store.NewThreadExtStore(deps.Repo)
		groupFolders = store.NewStepExecutionExtStore(deps.Repo)
		threadCache = store.NewThreadExtStore(deps.Repo)
		threadTurns = store.NewThreadRequestSnapshotExtStore(deps.Repo)
	}
	var chatProjects handlers.ChatProjectLister
	// The waits a drained WAIT_RESULT row reports on; nil without a database,
	// which attributes the row without its wait.
	var waitResults handlers.WaitResults
	if deps.Repo != nil {
		chatProjects = store.NewChatProjectExtStore(deps.Repo)
		waitResults = store.NewWaitExtStore(deps.Repo)
	}
	callLLM := handlers.NewCallLLMActivity(handlers.CallLLMDeps{Store: repoRows, Triggers: attendanceTriggers, Spawns: spawnTree, Threads: deps.Threads, ToolResults: toolCalls, Mailbox: mailboxStore.queue, Hub: deps.StreamingHub, ToolsFactory: deps.ToolsFactory, ConfigProvider: deps.ConfigProvider, DriverResolver: deps.DriverResolver, MCPBinder: deps.MCPBinder, MemoryRepos: memoryRepos, ThreadCache: threadCache, GroupFolders: groupFolders, Turns: threadTurns, Waits: waitResults}).WithModelEndpoints(modelEndpoints).WithDaemonRouter(deps.DaemonRouter).WithPrivateEgress(deps.AllowPrivateEgress).WithAccountRouting(deps.AccountRouting).WithUsageRecorder(deps.LLMUsage).WithProviderBackoff(deps.ProviderBackoff).WithChatProjects(chatProjects).WithFeatureGate(deps.FeatureGate).WithCoreMemory(deps.CoreMemory)
	v2.RegisterActivity(registry, callLLM)

	// ========================================================================
	// TOOL EXECUTION ACTIVITIES
	// ========================================================================

	// The skill tool reads the project's skills through the same config
	// provider CallLLM offered them from (cached per config version on the
	// worker), not by re-reading the whole config row per call.
	var reviver handlers.WorktreeReviver
	var approvalsLookup handlers.ApprovalLookup
	var capacitySlots handlers.TriggerCapacitySlotStore
	if deps.Repo != nil {
		approvalsLookup = store.NewApprovalExtStore(deps.Repo)
		capacitySlots = handlers.NewTriggerCapacitySlots(deps.Repo)
	}
	if deps.Repo != nil {
		reviver = store.NewWorktreeExtStore(deps.Repo)
	}
	var runFunding handlers.RunFundingStore
	if deps.Repo != nil {
		runFunding = handlers.NewRunFundingStore(deps.Repo, repoRows)
	}
	// A group chat's branch workspaces per project, made on demand.
	var chatBranches handlers.ChatBranchStore
	if deps.Repo != nil {
		chatBranches = handlers.NewChatBranchStore(repoRows, store.NewChatProjectExtStore(deps.Repo))
	}
	// Waits a continue-as-new handoff needs ended (runtime/wait_release.go):
	// the workflow records them, execute_tools reads them.
	var waitReleaseReader handlers.WaitReleaseReader
	var waitReleaseWriter handlers.WaitReleaseWriter
	if deps.Repo != nil {
		releases := store.NewThreadExtStore(deps.Repo)
		waitReleaseReader, waitReleaseWriter = releases, releases
	}
	v2.RegisterLifecycleActivity(registry, handlers.NewReleaseThreadWaitsActivity(handlers.ReleaseThreadWaitsDeps{Waits: waitReleaseWriter}))
	v2.RegisterActivity(registry, handlers.NewExecuteToolsActivityWithDeps(handlers.ExecuteToolsDeps{Store: repoRows, Triggers: attendanceTriggers, Rows: workspaceRows, ToolExecutor: deps.ToolExecutor, ToolCalls: toolCalls, Preemption: mailboxStore.preempt, Releases: waitReleaseReader}).WithUpdates(userRefetcher(updates)).WithRunFunding(runFunding).WithToolUsage(deps.ToolUsage).WithShellPRLinks(deps.ShellPRLinks).WithWorktreeReviver(reviver).WithConfigProvider(deps.ConfigProvider).WithDaemonRouter(deps.DaemonRouter).WithChatProjects(chatProjects).WithChatBranches(chatBranches))
	v2.RegisterActivity(registry, handlers.NewInvokeToolActivityWithDeps(handlers.ExecuteToolsDeps{Store: repoRows, Triggers: attendanceTriggers, Rows: workspaceRows, ToolExecutor: deps.ToolExecutor, ToolCalls: toolCalls, Preemption: mailboxStore.preempt}).WithUpdates(userRefetcher(updates)).WithRunFunding(runFunding).WithToolUsage(deps.ToolUsage).WithShellPRLinks(deps.ShellPRLinks).WithWorktreeReviver(reviver).WithConfigProvider(deps.ConfigProvider).WithDaemonRouter(deps.DaemonRouter).WithChatProjects(chatProjects).WithFeatureGate(deps.FeatureGate).WithChatBranches(chatBranches))
	// A nil Repo leaves actions without chat attachments rather than handing
	// them a store that would dereference it.
	var chatAttachments chatattach.Store
	if deps.Repo != nil {
		chatAttachments = tools.ChatsPublishing(deps.Repo, deps.Publisher)
	}
	v2.RegisterActivity(registry, handlers.NewActionActivity(deps.Connections).WithLedger(deps.WriteLedger).WithHostedExecutor(deps.HostedActions).WithSecretResolver(deps.SecretResolver).WithSecretRequests(deps.SecretRequests).WithServerActions(deps.ServerActions).WithAttachments(chatAttachments).WithLaunches(attendanceTriggers, chatviews.Of(repoRows)))

	// ========================================================================
	// CONTEXT MANAGEMENT ACTIVITIES
	// ========================================================================

	v2.RegisterActivity(registry, handlers.NewCompactActivity(handlers.CompactDeps{Store: tools.ChatsPublishing(deps.Repo, deps.Publisher), Threads: deps.Threads, Workflows: workflowRuns, Requests: callLLM}))
	titles := handlers.NewGenerateTitleActivity(tools.ChatsPublishing(deps.Repo, deps.Publisher), attendanceTriggers, deps.DriverResolver).WithAccountRouting(deps.AccountRouting).WithUsageRecorder(deps.LLMUsage).WithProviderPreferences(repoRows)
	v2.RegisterActivity(registry, titles)
	var phoneTitles handlers.PhoneTitleRows
	if deps.Repo != nil {
		phoneTitles = store.NewChatExtStore(deps.Repo)
	}
	v2.RegisterActivity(registry, handlers.NewTitlePhoneChatActivity(titles, phoneTitles))
	v2.RegisterActivity(registry, handlers.NewDraftAutomationActivity(deps.DriverResolver).WithAccountRouting(deps.AccountRouting).WithUsageRecorder(deps.LLMUsage).WithProviderPreferences(repoRows))

	// ========================================================================
	// APPROVAL ACTIVITIES
	// ========================================================================

	var approvals handlers.ApprovalResolveStore
	var approvalWrites handlers.ApprovalWriter
	var runEvents runevents.Store
	if deps.Repo != nil {
		approvals = approvalclose.Publishing(deps.Repo, deps.Publisher)
		approvalWrites = approvalwrite.NewFromRepo(deps.Repo, chatactivity.NewFromORM(deps.Repo, deps.Repo, deps.Publisher))
		runEvents = runevents.NewStore(deps.Repo)
	}

	v2.RegisterActivity(registry, handlers.NewApprovalCreateActivity(handlers.ApprovalCreateDeps{Repo: repoRows, ApprovalWrites: approvalWrites, Approvals: approvalsLookup, RunEvents: runEvents}))
	v2.RegisterActivity(registry, handlers.NewAutomationApprovalActivity(deps.ToolsFactory).WithExecutionStore(repoRows, attendanceTriggers, workspaceRows))
	v2.RegisterActivity(registry, handlers.NewApprovalResolveActivity(approvals))

	// ========================================================================
	// QUESTION ACTIVITIES
	// ========================================================================

	v2.RegisterActivity(registry, handlers.NewQuestionCreateActivity(repoRows, questionWriter, questionsByStep, runEvents).WithUpdates(userRefetcher(updates)))
	v2.RegisterActivity(registry, handlers.NewQuestionResolveActivity(repoRows, questionWriter))
	v2.RegisterActivity(registry, handlers.NewQuestionAsyncActivity(handlers.QuestionAsyncDeps{
		Store:      repoRows,
		Writer:     asyncQuestionWriter,
		Questions:  asyncQuestions,
		Dismissals: inboxDismissals,
		Updates:    userRefetcher(updates),
	}))

	// ========================================================================
	// RUN STEP ACTIVITIES
	// ========================================================================

	runStep := handlers.NewExecuteRunStepActivity(repoRows, workspaceRows, deps.ToolExecutor, deps.RunExecutor).WithDaemonRouter(deps.DaemonRouter).WithShellPRLinks(deps.ShellPRLinks)
	if deps.DaemonRouter != nil {
		// A command that never reached its machine watches the machine while
		// it waits, as wait_for_machine does.
		runStep = runStep.WithMachineObserver(toolexec.NewRunMachine(deps.DaemonRouter))
	}
	v2.RegisterActivity(registry, runStep)

	// ========================================================================
	// WORKTREE ACTIVITIES
	// ========================================================================

	v2.RegisterActivity(registry, handlers.NewCreateWorktreeActivity(repoRows, workspaceRows, deps.DaemonRouter).WithUpdates(userRefetcher(updates)))
	v2.RegisterActivity(registry, handlers.NewGitPublishActivity(tools.ChatsPublishing(deps.Repo, deps.Publisher), workspaceRows, deps.DaemonRouter, deps.Connections).WithLedger(deps.WriteLedger))
	v2.RegisterActivity(registry, handlers.NewDeleteWorktreeActivity(repoRows, workspaceRows, deps.DaemonRouter).WithUpdates(userRefetcher(updates)))

	// ========================================================================
	// WORKFLOW MANAGEMENT ACTIVITIES
	// ========================================================================

	var runRecords handlers.RunRecords
	var attention handlers.AttentionRecorder
	var pauser handlers.TriggerPauser
	var checkpoints handlers.WorkflowCheckpointStore
	var machinePause handlers.MachinePause
	var runSources handlers.RunSourceStore
	var chatRows handlers.ChatRowReader
	var chatStarts handlers.ChatStartReader
	if deps.Repo != nil {
		machinePause = store.NewChatExtStore(deps.Repo)
		runSources = store.NewWorkflowExtStore(deps.Repo)
		runRecords = handlers.NewRunRecords(deps.Repo)
		attention = handlers.NewAttentionRecorder(deps.Repo)
		pauser = triggers.NewPauser(deps.Repo, deps.Publisher)
		checkpoints = store.NewWorkflowCheckpointExtStore(deps.Repo)
		chatRows = store.NewChatExtStore(deps.Repo)
		chatStarts = chatStartReads{store.NewTriggerEventExtStore(deps.Repo), store.NewThreadExtStore(deps.Repo)}
	}
	v2.RegisterActivity(registry, handlers.NewLoadWorkflowActivity(repoRows, workspaceRows).WithEngineSwitch(deps.EngineSwitch).WithSources(runSources).WithChatRows(chatRows).WithChatStarts(chatStarts).WithLaunchEvents(attendanceTriggers))
	v2.RegisterActivity(registry, handlers.NewPreflightDaemonCheckActivity(repoRows, attendanceTriggers, workspaceRows, deps.ToolExecutor))
	v2.RegisterActivity(registry, handlers.NewPreflightRequirementsActivity(repoRows, workspaceRows, deps.ToolExecutor, deps.Connections).WithDaemonRouter(deps.DaemonRouter).WithMachineMarker(repoRows))
	v2.RegisterActivity(registry, handlers.NewMachineResumeWakeActivity(repoRows, attendanceTriggers, workspaceRows, deps.ToolExecutor))
	v2.RegisterActivity(registry, handlers.NewMachinePreflightActivity(repoRows, attendanceTriggers, workspaceRows, deps.DaemonRouter))
	v2.RegisterActivity(registry, handlers.NewGreenfieldProbeActivity(repoRows, deps.DaemonRouter, deps.GreenfieldMessages))
	v2.RegisterLifecycleActivity(registry, handlers.NewWorkflowStatusActivity(handlers.WorkflowStatusDeps{Repo: repoRows, Messages: deps.TransitionMessages, FailureMessages: deps.FailureMessages, MachinePause: machinePause, Triggers: statusTriggers, Updates: chatRefetcher(updates), Inbox: userRefetcher(updates), Runs: runRecords, Workflows: workflowRuns, Attention: attention, RunEvents: runEvents, Pauser: pauser, Sources: runSources}))
	v2.RegisterLifecycleActivity(registry, handlers.NewThreadStatusActivity(handlers.ThreadStatusDeps{Store: repoRows, Mailbox: mailboxStore.resolver}))
	v2.RegisterLifecycleActivity(registry, handlers.NewUsageLimitWaitActivity(handlers.UsageLimitWaitDeps{Store: repoRows, Waits: deps.ProviderBackoff, Threads: deps.Threads}))
	v2.RegisterLifecycleActivity(registry, handlers.NewTriggerCapacitySlotActivity(handlers.TriggerCapacitySlotDeps{Slots: capacitySlots}))
	v2.RegisterLifecycleActivity(registry, handlers.NewWorkflowCheckpointActivity(handlers.WorkflowCheckpointDeps{Checkpoints: checkpoints}))
	v2.RegisterLifecycleActivity(registry, handlers.NewWorkflowErrorActivity(updates))
	var toolBlocks handlers.ToolResultFinder
	if deps.Repo != nil {
		toolBlocks = store.NewMessageContentBlockExtStore(deps.Repo)
	}
	v2.RegisterLifecycleActivity(registry, handlers.NewCleanupActivity(handlers.CleanupDeps{Store: tools.ChatsPublishing(deps.Repo, deps.Publisher), ToolBlocks: toolBlocks, Approvals: approvals, Workflows: workflowRuns}))
	v2.RegisterLifecycleActivity(registry, handlers.NewEmitStreamFinalizedActivity(updates))
	v2.RegisterActivity(registry, handlers.NewCreateWorkflowWithThreadActivity(deps.Threads, repoRows, workflowRuns).WithChatProjects(chatProjects, repoRows))

	// ========================================================================
	// UTILITY ACTIVITIES
	// ========================================================================

	v2.RegisterActivity(registry, handlers.NewUnknownStepTypeActivity())
	v2.RegisterActivity(registry, handlers.NewFailStepActivity())
	v2.RegisterActivity(registry, handlers.NewRecordToleratedFailureActivity())
	v2.RegisterActivity(registry, handlers.NewSkippedStepActivity())
	v2.RegisterActivity(registry, handlers.NewFetchThreadResultActivity(deps.Threads))
	v2.RegisterActivity(registry, handlers.NewValidateThreadOwnershipActivity(repoRows))
	v2.RegisterActivity(registry, handlers.NewLoadPresetParamsActivity(repoRows))
	v2.RegisterObservabilityActivity(registry, handlers.NewEmitToolCallStatusActivity(repoRows))
	// Reports a completed node of an Engine run for billing: it reports
	// what already happened, so a stopped run still reports the nodes it ran.
	v2.RegisterObservabilityActivity(registry, handlers.NewReportNodeExecutionActivity(deps.NodeExecutions))
	v2.RegisterActivity(registry, handlers.NewDrainAgentMessagesActivity(handlers.DrainAgentMessagesDeps{Store: repoRows, Mailbox: mailboxStore.queue, Threads: deps.Threads, Waits: waitResults}))
	v2.RegisterActivity(registry, handlers.NewEnqueueAgentMessageActivity(handlers.EnqueueAgentMessageDeps{Mailbox: mailboxStore.enqueue}))
	v2.RegisterActivity(registry, handlers.NewLookupStoppedSubAgentActivity(stoppedAgents))

	if deps.Repo != nil {
		requireRunLimitReads(registry)
	}
}

// runLimitReader is an activity that decides by its run's limit.
type runLimitReader interface {
	// ReadsRunLimit reports whether it was given what the limit is read from.
	ReadsRunLimit() bool
}

var (
	_ runLimitReader = (*handlers.ActionActivity)(nil)
	_ runLimitReader = (*handlers.AutomationApprovalActivity)(nil)
	_ runLimitReader = (*handlers.CallLLMActivity)(nil)
	_ runLimitReader = (*handlers.CompactActivity)(nil)
	_ runLimitReader = (*handlers.ExecuteToolsActivity)(nil)
	_ runLimitReader = (*handlers.InvokeToolActivity)(nil)
	_ runLimitReader = (*handlers.LoadWorkflowActivity)(nil)
)

// requireRunLimitReads stops a worker whose wiring left an activity that
// decides by its run's limit unable to read it: it would limit no run.
func requireRunLimitReads(registry *v2.ActivityRegistry) {
	for name, act := range registry.Instances() {
		if reader, ok := act.(runLimitReader); ok && !reader.ReadsRunLimit() {
			panic("activities: RegisterAll built " + name + " without what its run's limit is read from")
		}
	}
}

// initPreflightConfig sets up the PreflightConfig for RequiresDaemon.
// This bridges the tools and runtime packages which can't import each other.
func initPreflightConfig() {
	v2.SetPreflightConfig(newPreflightConfig())
}

// newPreflightConfig builds the production PreflightConfig.
func newPreflightConfig() *v2.PreflightConfig {
	return tools.PreflightConfig()
}

// agentMessageStores is the mailbox's roles over one database: the generated
// store for the queue and the preemption write, and the Mailbox for the
// changes that must be announced: an enqueue, and mail its thread never read.
// All nil when there is no database, as every other optional role in
// RegisterAll.
type agentMessageStores struct {
	queue    handlers.MailboxQueue
	resolver handlers.MailboxResolver
	preempt  handlers.MailboxPreempter
	enqueue  handlers.EnqueueAgentMessageStore
}

func newAgentMessageStores(rows store.AgentMessageExtStore, updates agentmailbox.Announcer) *agentMessageStores {
	mailbox := agentmailbox.New(agentmailbox.Deps{Store: rows, Announcer: updates})
	return &agentMessageStores{queue: rows, resolver: mailbox, preempt: rows, enqueue: mailbox}
}

// userRefetcher and chatRefetcher turn an absent writer into a nil role: a nil
// chatupdates.Service converted to an activity's role is not nil.
func userRefetcher(u chatupdates.Service) handlers.UserRefetcher {
	if u == nil {
		return nil
	}
	return u
}

func chatRefetcher(u chatupdates.Service) handlers.ChatRefetcher {
	if u == nil {
		return nil
	}
	return u
}

// chatStartReads is handlers.ChatStartReader over the two tables it reads.
type chatStartReads struct {
	store.TriggerEventExtStore
	store.ThreadExtStore
}
