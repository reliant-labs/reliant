// Copyright (c) 2025 Reliant Labs
package tools

import (
	"log/slog"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/planning"
	"github.com/reliant-labs/reliant/internal/projectfacts"
	"github.com/reliant-labs/reliant/internal/secretexec"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectconfig"
)

// ToolsOptions contains all potential dependency injection parameters for tools
type ToolsOptions struct {
	MCPProjectPath string // Optional MCP project scope path for MCP tool discovery/calls
	// MCPToolCache remembers the last successful MCP tool listing per scope and
	// caller, so a request made while the machine is suspended or starting
	// carries the same tools array as the one before it. Optional:
	// NewToolsFactory supplies one, and every factory cloned from this one
	// shares it.
	MCPToolCache *MCPToolCache
	// AllowPrivateEgress lets the web tools (websearch, sourcegraph, and fetch
	// when it runs on a server role) dial private, loopback and link-local
	// addresses (netguard.ForDeployment). False, the zero value, is the server
	// roles' setting: a shared process must not reach its own network. The
	// daemon sets it, because a daemon IS the user's machine; a self-hosted
	// server opts in with ServerProcessConfig.network.allow_private_egress.
	//
	// fetch on a daemon does NOT read it: see FetchNetwork.
	AllowPrivateEgress bool
	// FetchNetwork, when set, is where fetch may connect, instead of the
	// policy derived from AllowPrivateEgress. The daemon sets it: fetch runs
	// there (PlacementPreferDaemon) and is usually auto-approved, so its reach
	// is its own decision, independent of the daemon-wide egress setting that
	// also covers local model endpoints (see FetchNetwork).
	FetchNetwork *FetchNetwork
	// BraveSearchAPIKey is the Brave Search key websearch uses. Optional: empty
	// leaves DuckDuckGo as its only provider (a daemon, which holds no
	// deployment secret, and a self-hosted server without a key).
	BraveSearchAPIKey string
	// Repo is the database the tools read and write: forge's client rather
	// than an orm.Context, because the catalog reads behind the tools' roles
	// cache by its pool (catalogreads.DB). The factory is composition: it
	// hands Repo, joined with its row reads (RepoWithChats), to each tool as
	// the role that tool declares (deps.go), through store(). Optional: nil
	// means every database-backed tool reports that it is unavailable here (the daemon runtime, catalog
	// listings).
	Repo *orm.Client
	// Publisher is where the updates the tools' writes over Repo commit go
	// out (the app's update hubs). Nil publishes nothing: the daemon, which
	// has no Repo, and the tests.
	Publisher core.UpdatePublisher
	// SpawnQuestions reads the pending questions spawn_status reports agents
	// parked on. store.QuestionExtStore satisfies it. Optional: nil makes
	// spawn_status report it is unavailable here, like every database tool.
	SpawnQuestions SpawnQuestions
	// SpawnMailbox queues spawn_send's messages. Optional: nil makes
	// spawn_send report it is unavailable here.
	SpawnMailbox SpawnMailbox
	// SpawnTree reads the spawn tree the spawn tools resolve agents through.
	// store.ToolCallExtStore satisfies it. Optional: nil makes the spawn tools
	// report they are unavailable here.
	SpawnTree SpawnTree
	// Scenarios, LaunchedRuns, WorktreeChats and WorkflowSlugs are the row
	// stores behind the scenario, start_run, worktree and create_workflow
	// tools (store.WorkflowScenarioExtStore, TriggerEventExtStore,
	// ChatExtStore and WorkflowDraftExtStore). Optional: nil makes the tool
	// that needs one report that it is unavailable here, like a nil Repo.
	Scenarios     ScenarioStore
	LaunchedRuns  LaunchedRunCounter
	WorktreeChats WorktreeChatLister
	WorkflowSlugs WorkflowSlugChecker
	// Placement and Workflows are the row reads behind the worktree,
	// report_bug and get_run tools (daemonplacement.Records and
	// store.WorkflowExtStore). Optional: nil makes the tool that needs one
	// report that it is unavailable here, like a nil Repo.
	Placement PlacementRecords
	Workflows RunWorkflows
	// InboxNotices stores the notices notify sends to the run's owner
	// (store.InboxNoticeExtStore). Optional: nil makes notify report that it
	// is unavailable here, like a nil Repo.
	InboxNotices InboxNoticeWriter
	// Refetch tells the chat's and the user's clients a plan, its tasks or the
	// worktree list changed (chatupdates.Service). Optional: nil announces
	// nothing, and clients fall back to their poll.
	Refetch Refetcher
	// Planning is the plan, task and dependency store behind the planning
	// tools. Optional: nil makes them report that they are unavailable here,
	// like a nil Repo.
	Planning planning.Service
	// WorkflowDrafts is the caller's saved workflows behind the workflow and
	// scenario tools (workflowdrafts.Service). Optional: nil makes those tools
	// report that they are unavailable here, like a nil Repo.
	WorkflowDrafts WorkflowDrafts
	// Skills are injected from the config sync pipeline (daemon → DB → provider).
	// The skill tool operates on this slice exclusively — no filesystem access.
	Skills []projectconfig.StoredSkill
	// AgentMessageNotifier wakes a thread parked on its background spawns
	// when spawn_send queues a message into its mailbox. Optional: nil means
	// no doorbell, and delivery falls back to the recipient's next loop
	// boundary (the daemon runtime has no Temporal connection).
	AgentMessageNotifier AgentMessageNotifier
	// ProviderBackoff lets spawn_status say which sub-agents are parked on a
	// provider usage limit. Optional: nil leaves them reading as running.
	ProviderBackoff providerBackoffReader
	// SpawnStopper lets spawn_stop reach the workflow running a sub-agent.
	// Optional: nil means spawn_stop reports that stopping is unavailable
	// here, which is the honest answer in the daemon runtime (no Temporal
	// connection) — unlike the doorbell above there is no degraded fallback,
	// because an undelivered stop stops nothing.
	SpawnStopper SpawnStopper
	// IntegrationCredentials resolves a saved connection for integration tools
	// (http__request's `connection`). Optional: nil makes a call that names a
	// connection fail with a FailedPrecondition rather than run unauthenticated.
	IntegrationCredentials httpaction.CredentialSource
	// WriteLedger records the agent's mutating integration calls, so an event
	// they cause can be attributed. Optional: nil records nothing.
	WriteLedger writeledger.Service
	// CatalogSearch backs search_integrations / get_integration_schema with
	// the caller's connection state. Optional: nil searches the embedded
	// catalog with no connections, so refs and schemas are still found but
	// nothing that needs a connection reads as connected.
	CatalogSearch CatalogSearcher
	// RunStarter launches a new top-level run for start_run. Optional: nil
	// means start_run reports it is unavailable here (the daemon runtime has
	// no Temporal connection and no launcher).
	RunStarter RunStarter
	// RunLifecycle pauses, resumes and cancels an existing top-level run for
	// control_run. Optional, same as above.
	RunLifecycle RunLifecycle
	// RunMessenger delivers a message to a live top-level run for
	// send_to_run. Optional, same as above.
	RunMessenger RunMessenger
	// TriggerLister lists the calling user's triggers for list_triggers.
	// Optional: nil means the tool reports it is unavailable here (the daemon
	// runtime has no trigger service).
	TriggerLister TriggerLister
	// TriggerFirer and TriggerEventLister operate on existing activations only.
	// Optional, as above: nil reports an unavailable runtime.
	TriggerFirer       TriggerFirer
	TriggerEventLister TriggerEventLister
	ActivationManager  ActivationManager
	// MachineController lists, starts, stops and resizes the user's own
	// machines for list_machines and manage_machine. Optional: nil means
	// both report they are unavailable here (self-hosted, or the daemon
	// runtime).
	MachineController MachineController
	// ChangeController reads and acts on Forge Changes (remote config,
	// rollouts, A/B tests) as the user, for list_changes, get_change and
	// manage_change. Optional: nil means they report they are unavailable
	// here (self-hosted, or the daemon runtime).
	ChangeController ChangeController
	// StatusNoticeController lists and drafts an environment's status page
	// notices as the user, for manage_status_notice. Optional: nil means the
	// tool reports it is unavailable here (self-hosted, or the daemon
	// runtime).
	StatusNoticeController StatusNoticeController
	// SecretLister lists the hosted secrets the run's owner may use, by
	// name, for list_secrets. Optional: nil means the deployment has no
	// control plane (self-hosted, or the daemon runtime), and the tool is
	// not offered (HasControlPlane).
	SecretLister SecretLister
	// GTM is the GTM domain (gtm.Service) behind the GTM tools, which act
	// on it as an agent for the calling chat's user and org. Optional: nil
	// means they report GTM is unavailable here. The tools are feature-gated
	// whether or not it is set (feature_gated.go).
	GTM GTMService
	// GTMEmail sends an approved GTM email for send_gtm_email, behind the
	// owner's card (internal/gtm/email's Approver). Optional: nil refuses
	// every send.
	GTMEmail GTMEmailSender
	// Work is the tasks-and-goals domain (work.Service) behind the work
	// tools, which act on it as an agent for the calling chat's user, org and
	// root run. Optional: nil means they report tasks are unavailable here.
	// The tools are feature-gated whether or not it is set
	// (feature_gated.go).
	Work WorkService
	// Memory is the memory store (memory.Service) behind recall, remember
	// and revise_memory, which act on it as an agent for the calling chat's
	// owner. Optional: nil means they report memory is unavailable here (the
	// daemon runtime).
	Memory MemoryService
	// MemoryToolHistory tells remember whether the calling thread has run a
	// tool whose output is outside text (store.ToolCallExtStore). Optional:
	// nil treats every thread as having read outside text, so every fact an
	// agent writes is unconfirmed until a person approves it.
	MemoryToolHistory MemoryToolHistory
	// FileHistory tells write and move_code which files the calling thread
	// has read or written, whichever worker answered (store.ToolCallExtStore).
	// Optional: nil leaves them what this process answered itself.
	FileHistory FileHistory
	// ConnectionProposer checks a propose_connection call (the chat's org,
	// the person's org role, an identical proposal already waiting) and reads
	// back the connection the person made. Optional: nil means the tool
	// reports it is unavailable here (the daemon runtime).
	ConnectionProposer ConnectionProposer
	// SecretRequester files request_credential's request at the control
	// plane, raises its card and tells the organization's admins. Optional:
	// nil means the tool reports secret requests are unavailable here
	// (self-hosted, or the daemon runtime).
	SecretRequester SecretRequester
	// SecretExecMachines and SecretExecResolver are, with SecretLister,
	// what run_with_secrets needs: the run's own machine pinned by id, and
	// the one-use ticket and sealed resolve. Optional: any nil makes the
	// tool refuse (self-hosted, or the daemon runtime).
	SecretExecMachines SecretExecMachines
	SecretExecResolver secretexec.Resolver
	// ShellPlatform is the shell family of the DAEMON that will execute shell
	// commands, which is frequently not this process's own platform: the
	// server and worker run Linux while the daemon may be Windows. The shell
	// tool's description is written for whatever runs the command, so it is
	// resolved per request from the daemon record and carried here.
	//
	// The zero value (ShellPlatformUnknown) is the honest default — it yields
	// portable, probe-first guidance rather than asserting bash.
	ShellPlatform ShellPlatform
	// ImageGeneratorResolver binds generate_image to the driver layer's model
	// selection. Injected rather than imported because internal/llm/drivers
	// already imports this package. Optional: nil means generate_image reports
	// that image generation is unavailable here, which is correct for the
	// daemon runtime.
	ImageGeneratorResolver ImageGeneratorResolver
	// VideoGeneratorResolver and VideoJobs bind generate_video to the driver
	// layer and to the durable job record. Optional, like the image resolver:
	// nil means generate_video reports it is unavailable here.
	VideoGeneratorResolver VideoGeneratorResolver
	VideoJobs              VideoJobStore
	// ScenarioRunner executes run_scenario on the real DynamicWorkflow.
	// Injected because the runner imports the runtime's activities, which
	// import this package. Optional: nil means run_scenario reports that
	// scenario execution is unavailable here (the daemon runtime).
	ScenarioRunner ScenarioRunner
	// RunMachine sends the worktree tool's git and filesystem work to the
	// machine the run's tools execute on. Optional: nil means the worktree
	// tool reports that creating and deleting worktrees is unavailable here.
	RunMachine RunMachine
	// WorktreeSettler gives the worktree tool's delete the immediate settle
	// attempt the UI's archive makes. Optional: nil leaves the directory to
	// the periodic sweep.
	WorktreeSettler WorktreeSettler
	// MachineObserver lets wait_for_machine see whether the run's machine is
	// connected. Wired where tools reach the machine over the network (the
	// worker); its presence is what makes a run's machine REMOTE, and so what
	// earns a run wait_for_machine (see ObservesMachine). Optional: nil means
	// there is no remote machine to wait for here.
	MachineObserver MachineObserver
	// Waits registers, lists and cancels the calling chat's waits for
	// wait_for, list_waits and cancel_wait (waits.Service). Optional: nil
	// makes them report that waiting is unavailable here. The tools are
	// feature-gated whether or not it is set (feature_gated.go).
	Waits WaitService
}

// ToolsFactory is a global factory for creating tool instances
type ToolsFactory struct {
	opts        *ToolsOptions
	mcpProvider *MCPToolProvider // Project-specific MCP tool provider
}

var (
	// globalFactory can be set for convenience access
	globalFactory *ToolsFactory
)

// NewToolsFactory creates a new tools factory with the given options
func NewToolsFactory(opts *ToolsOptions) *ToolsFactory {
	if opts == nil {
		opts = &ToolsOptions{}
	}

	if opts.MCPToolCache == nil {
		opts.MCPToolCache = NewMCPToolCache()
	}
	f := &ToolsFactory{opts: opts}

	// Initialize MCP provider lazily; execution-time MCP runtime is resolved from tool context.
	if opts.MCPProjectPath != "" {
		f.mcpProvider = NewProjectMCPToolProvider(opts.MCPProjectPath)
	} else {
		f.mcpProvider = NewMCPToolProvider()
	}
	f.mcpProvider.WithCache(opts.MCPToolCache)

	return f
}

// ToolFor builds def's tool through this factory. It is def.Factory(f) as a
// method, so a consumer that only reads tools (the catalog) can depend on an
// interface rather than on *ToolsFactory.
func (f *ToolsFactory) ToolFor(def ToolDefinition) Tool {
	return def.Factory(f)
}

// GetMCPTools returns MCP tools from this factory's provider using the given runtime.
func (f *ToolsFactory) GetMCPTools(runtime MCPRuntime) []Tool {
	return f.GetMCPToolSet(runtime).Tools
}

// GetMCPToolSet is GetMCPTools with where the tools came from.
func (f *ToolsFactory) GetMCPToolSet(runtime MCPRuntime) MCPToolSet {
	if f.mcpProvider == nil {
		return MCPToolSet{Tools: []Tool{}, Source: MCPToolsUnrequested}
	}
	return f.mcpProvider.GetToolSet(runtime)
}

// toolStore is every role the factory hands its database to. The factory
// forwards Repo to each tool, so it needs exactly what they need; the compiler
// checks RepoWithChats against it in store(), and it against each tool's role at
// each constructor.
type toolStore interface {
	addDependencyStore
	addTaskStore
	bugReportLookup
	createPlanStore
	createSubtaskStore
	createWorkflowStore
	deleteScenarioStore
	editScenarioStore
	generateImageStore
	generateVideoStore
	getPlanStore
	getRunStore
	getWorkflowStore
	listInboxStore
	listReadyTasksStore
	listRunsStore
	listScenariosStore
	listTasksStore
	listPendingQuestionsStore
	listWorkflowsStore
	readAttachmentStore
	removeDependencyStore
	runCallerStore
	runScenarioStore
	saveAttachmentStore
	spawnSendStore
	spawnStatusStore
	spawnStopStore
	startRunStore
	updatePlanStore
	updateTaskStore
	viewScenarioStore
	withdrawQuestionStore
	workflowWriteStore
	workStore
	worktreeStore
	writeScenarioStore
}

// toolPlanning is every planning role the factory hands its Planning to.
type toolPlanning interface {
	addDependencyPlanning
	addTaskPlanning
	createPlanPlanning
	createSubtaskPlanning
	getPlanPlanning
	listReadyTasksPlanning
	listTasksPlanning
	removeDependencyPlanning
	updatePlanPlanning
	updateTaskPlanning
}

// planning is Planning as the planning tools' roles: nil when the factory has
// none, for the same reason store() is (a nil interface value is not nil
// once converted).
// refetch is the factory's Refetcher, a nil interface when there is none.
func (f *ToolsFactory) refetch() Refetcher {
	if f.opts == nil || f.opts.Refetch == nil {
		return nil
	}
	return f.opts.Refetch
}

// memory is Memory, a nil interface when there is none.
func (f *ToolsFactory) memory() MemoryService {
	if f.opts == nil || f.opts.Memory == nil {
		return nil
	}
	return f.opts.Memory
}

// memoryToolHistory is MemoryToolHistory, a nil interface when there is none.
func (f *ToolsFactory) memoryToolHistory() MemoryToolHistory {
	if f.opts == nil || f.opts.MemoryToolHistory == nil {
		return nil
	}
	return f.opts.MemoryToolHistory
}

// fileHistory is FileHistory, a nil interface when there is none.
func (f *ToolsFactory) fileHistory() FileHistory {
	if f.opts == nil || f.opts.FileHistory == nil {
		return nil
	}
	return f.opts.FileHistory
}

// inboxNotices is InboxNotices, a nil interface when there is none.
func (f *ToolsFactory) inboxNotices() InboxNoticeWriter {
	if f.opts == nil || f.opts.InboxNotices == nil {
		return nil
	}
	return f.opts.InboxNotices
}

func (f *ToolsFactory) planning() toolPlanning {
	if f.opts == nil || f.opts.Planning == nil {
		return nil
	}
	return f.opts.Planning
}

// drafts is WorkflowDrafts as the tools' roles: nil when the factory has none,
// for the same reason store() is.
func (f *ToolsFactory) drafts() WorkflowDrafts {
	if f.opts == nil || f.opts.WorkflowDrafts == nil {
		return nil
	}
	return f.opts.WorkflowDrafts
}

// store is Repo as the tools' roles: a nil interface when the factory has no
// database. A nil *orm.Client converted to an interface is NOT nil, so handing
// opts.Repo through as is would defeat every tool's "requires a database
// connection" check and turn an unavailable tool into a nil dereference.
// placement is opts.Placement as report_bug's role: nil stays a nil
// interface.
func (f *ToolsFactory) placement() bugReportMachines {
	if f.opts == nil || f.opts.Placement == nil {
		return nil
	}
	return f.opts.Placement
}

// worktreeRecords is opts.Placement as the worktree tool's role.
func (f *ToolsFactory) worktreeRecords() worktreeRecords {
	if f.opts == nil || f.opts.Placement == nil {
		return nil
	}
	return f.opts.Placement
}

func (o *ToolsOptions) workflows() RunWorkflows {
	if o == nil {
		return nil
	}
	return o.Workflows
}

func (f *ToolsFactory) store() toolStore {
	if f.opts == nil || f.opts.Repo == nil {
		return nil
	}
	return ChatsPublishing(f.opts.Repo, f.opts.Publisher)
}

// spawnStatusStore is store() as spawn_status's role: nil when there is no
// database, so the tool reports itself unavailable rather than dereferencing it.
func (f *ToolsFactory) spawnStatusStore() spawnStatusStore {
	if f.opts == nil || f.opts.Repo == nil {
		return nil
	}
	return ChatsPublishing(f.opts.Repo, f.opts.Publisher)
}

// spawnSendStore and spawnStopStore are store() as those tools' roles, nil when
// there is no database.
func (f *ToolsFactory) spawnSendStore() spawnSendStore {
	if f.opts == nil || f.opts.Repo == nil {
		return nil
	}
	return ChatsPublishing(f.opts.Repo, f.opts.Publisher)
}

func (f *ToolsFactory) spawnStopStore() spawnStopStore {
	if f.opts == nil || f.opts.Repo == nil {
		return nil
	}
	return ChatsPublishing(f.opts.Repo, f.opts.Publisher)
}

// cloneOpts copies this factory's options so a With* helper can override one
// field without restating the others.
//
// It copies the struct wholesale rather than listing fields. Hand-enumerated
// clones silently drop any option added later — the new field is simply absent
// from three call sites nobody thinks to revisit — and a dropped ShellPlatform
// would reintroduce exactly the "description does not match the executing
// machine" bug this field exists to fix, with no compile error to catch it.
func (f *ToolsFactory) cloneOpts() *ToolsOptions {
	if f == nil || f.opts == nil {
		return &ToolsOptions{}
	}
	cloned := *f.opts
	return &cloned
}

// WithMCPProjectPath returns a cloned factory scoped to the provided MCP project path.
func (f *ToolsFactory) WithMCPProjectPath(projectPath string) *ToolsFactory {
	if f == nil {
		return nil
	}
	if f.opts != nil && f.opts.MCPProjectPath == projectPath {
		return f
	}

	opts := f.cloneOpts()
	opts.MCPProjectPath = projectPath
	return NewToolsFactory(opts)
}

// WithSkills returns a cloned factory carrying the provided skills. Callers in
// the activity layer build this from a project config load so the skill tool
// (and any future skill-aware tools) never touches the filesystem.
func (f *ToolsFactory) WithSkills(skills []projectconfig.StoredSkill) *ToolsFactory {
	if f == nil {
		return nil
	}
	opts := f.cloneOpts()
	opts.Skills = skills
	return NewToolsFactory(opts)
}

// WithShellPlatform returns a cloned factory whose shell tool describes itself
// for the given platform.
//
// This is the seam that carries the daemon's OS to where tool descriptions are
// built. It rides on the factory rather than on GetToolRegistry() because the
// registry is a static name→constructor table with 13 call sites, while the
// factory is already the per-request dependency carrier that every one of those
// sites funnels through when it actually instantiates a tool (def.Factory(f)).
// Threading a parameter through the registry instead would have touched all 13
// sites, most of which only want tool NAMES and have no daemon in scope.
func (f *ToolsFactory) WithShellPlatform(platform ShellPlatform) *ToolsFactory {
	if f == nil {
		return nil
	}
	if f.opts != nil && f.opts.ShellPlatform == platform {
		return f
	}
	opts := f.cloneOpts()
	opts.ShellPlatform = platform
	return NewToolsFactory(opts)
}

// ShellPlatform returns the platform this factory's shell tool describes.
func (f *ToolsFactory) ShellPlatform() ShellPlatform {
	if f == nil || f.opts == nil {
		return ShellPlatformUnknown
	}
	return f.opts.ShellPlatform
}

// SetGlobalFactory sets a global factory instance for convenience
func SetGlobalFactory(factory *ToolsFactory) {
	globalFactory = factory
}

// GetGlobalFactory returns the global factory instance if set
func GetGlobalFactory() *ToolsFactory {
	return globalFactory
}

// File tools
func (f *ToolsFactory) View() Tool {
	return NewViewTool()
}

// ReadAttachment reads user-attached files (paginating PDFs) from the database.
func (f *ToolsFactory) ReadAttachment() Tool {
	return NewReadAttachmentTool(f.store())
}

func (f *ToolsFactory) SaveAttachment() Tool {
	return NewSaveAttachmentTool(f.store())
}

// PresentImage shows image files from the machine to the user in the chat.
func (f *ToolsFactory) PresentImage() Tool {
	return NewPresentImageTool(f.store())
}

// AttachFile stores a file from the machine as a chat attachment, for the
// tools that take an attachment id.
func (f *ToolsFactory) AttachFile() Tool {
	return NewAttachFileTool(f.store())
}

func (f *ToolsFactory) Write() Tool {
	return NewWriteTool(f.fileHistory())
}

func (f *ToolsFactory) Edit() Tool {
	return NewEditTool()
}

func (f *ToolsFactory) FindAndReplace() Tool {
	return NewFindAndReplaceTool()
}

// Execution tools

// Shell returns the unified shell tool. Its description is written for the
// DAEMON's platform (bash on Unix, PowerShell on Windows, portable guidance
// when unknown) — not for whatever OS this process was compiled on.
func (f *ToolsFactory) Shell() Tool {
	return NewShellTool(f.ShellPlatform())
}

func (f *ToolsFactory) ShellList() Tool {
	return NewShellListTool()
}

func (f *ToolsFactory) ShellOutput() Tool {
	return NewShellOutputTool()
}

func (f *ToolsFactory) ShellKill() Tool {
	return NewShellKillTool()
}

func (f *ToolsFactory) ShellWait() Tool {
	return NewShellWaitTool()
}

// Test tools
func (f *ToolsFactory) ProveTest() Tool {
	return NewProveTestTool()
}

// Network tools
func (f *ToolsFactory) Fetch() Tool {
	if f.opts.FetchNetwork != nil {
		return NewFetchToolWithNetwork(*f.opts.FetchNetwork)
	}
	return NewFetchTool(f.netPolicy())
}

func (f *ToolsFactory) WebSearch() Tool {
	return NewWebSearchToolWithBrave(f.netPolicy(), f.opts.BraveSearchAPIKey)
}

// netPolicy is the dial policy for tools that reach the network from this
// process: hosted deployments may not dial their own network.
func (f *ToolsFactory) netPolicy() netguard.Policy {
	return netguard.ForDeployment(f.opts.AllowPrivateEgress)
}

// Media tools

// GenerateImage generates an image, stores it as an attachment, and returns
// the bytes to the model.
func (f *ToolsFactory) GenerateImage() Tool {
	return NewGenerateImageTool(f.store(), f.opts.ImageGeneratorResolver)
}

// GenerateVideo generates a video, stores it as an attachment, and returns its
// id. The bytes never enter the tool result.
func (f *ToolsFactory) GenerateVideo() Tool {
	return NewGenerateVideoTool(f.store(), f.opts.VideoJobs, f.opts.VideoGeneratorResolver)
}

// Planning tools
func (f *ToolsFactory) CreatePlan() Tool {
	return NewCreatePlanTool(f.store(), f.planning(), f.refetch())
}

func (f *ToolsFactory) UpdatePlan() Tool {
	return NewUpdatePlanTool(f.store(), f.planning(), f.refetch())
}

func (f *ToolsFactory) GetPlan() Tool {
	return NewGetPlanTool(f.store(), f.planning())
}

// Task tools
func (f *ToolsFactory) ListTasks() Tool {
	return NewListTasksTool(f.store(), f.planning())
}

func (f *ToolsFactory) AddTask() Tool {
	return NewAddTaskTool(f.store(), f.planning(), f.refetch())
}

func (f *ToolsFactory) UpdateTask() Tool {
	return NewUpdateTaskTool(f.store(), f.planning(), f.refetch())
}

func (f *ToolsFactory) CreateSubtask() Tool {
	return NewCreateSubtaskTool(f.store(), f.planning(), f.refetch())
}

func (f *ToolsFactory) AddDependency() Tool {
	return NewAddDependencyTool(f.store(), f.planning(), f.refetch())
}

func (f *ToolsFactory) RemoveDependency() Tool {
	return NewRemoveDependencyTool(f.store(), f.planning(), f.refetch())
}

func (f *ToolsFactory) ListReadyTasks() Tool {
	return NewListReadyTasksTool(f.store(), f.planning())
}

// ListPendingQuestions lists the caller's and its sub-agents' unanswered
// ask_user questions.
func (f *ToolsFactory) ListPendingQuestions() Tool {
	return NewListPendingQuestionsTool(f.store())
}

// WithdrawQuestion withdraws an async question in the caller's subtree.
func (f *ToolsFactory) WithdrawQuestion() Tool {
	return NewWithdrawQuestionTool(f.store())
}

// Spawn observability/messaging tools
func (f *ToolsFactory) SpawnStatus() Tool {
	return NewSpawnStatusTool(SpawnStatusDeps{Store: f.spawnStatusStore(), Questions: f.opts.SpawnQuestions, Tree: f.opts.SpawnTree, Backoff: f.opts.ProviderBackoff})
}

func (f *ToolsFactory) SpawnSend() Tool {
	return NewSpawnSendTool(SpawnSendDeps{Store: f.spawnSendStore(), Mailbox: f.opts.SpawnMailbox, Tree: f.opts.SpawnTree, Notifier: f.opts.AgentMessageNotifier})
}

func (f *ToolsFactory) SpawnStop() Tool {
	return NewSpawnStopTool(SpawnStopDeps{Store: f.spawnStopStore(), Tree: f.opts.SpawnTree, Stopper: f.opts.SpawnStopper})
}

func (f *ToolsFactory) StartRun() Tool {
	return NewStartRunTool(f.store(), f.opts.LaunchedRuns, f.opts.RunStarter)
}

func (f *ToolsFactory) ListRuns() Tool {
	return NewListRunsTool(f.store())
}

func (f *ToolsFactory) ListInbox() Tool {
	return NewListInboxTool(f.store(), f.gtm())
}

// ReportBug files a Reliant or forge defect with engineering via Sentry.
func (f *ToolsFactory) ReportBug() Tool {
	return NewReportBugTool(f.store(), f.placement())
}

func (f *ToolsFactory) GetRun() Tool {
	return NewGetRunTool(f.store(), f.opts.workflows())
}

func (f *ToolsFactory) ControlRun() Tool {
	return NewControlRunTool(f.store(), f.opts.RunLifecycle)
}

func (f *ToolsFactory) SendToRun() Tool {
	return NewSendToRunTool(f.store(), f.opts.RunMessenger)
}

func (f *ToolsFactory) CreateTriggerActivation() Tool {
	return NewActivationTool(f.store(), f.opts.ActivationManager, ToolCreateTriggerActivation)
}
func (f *ToolsFactory) UpdateTriggerActivation() Tool {
	return NewActivationTool(f.store(), f.opts.ActivationManager, ToolUpdateTriggerActivation)
}
func (f *ToolsFactory) EnableTrigger() Tool {
	return NewActivationTool(f.store(), f.opts.ActivationManager, ToolEnableTrigger)
}
func (f *ToolsFactory) PauseTrigger() Tool {
	return NewActivationTool(f.store(), f.opts.ActivationManager, ToolPauseTrigger)
}
func (f *ToolsFactory) DeleteTrigger() Tool {
	return NewActivationTool(f.store(), f.opts.ActivationManager, ToolDeleteTrigger)
}

func (f *ToolsFactory) ListMachines() Tool {
	return NewListMachinesTool(f.store(), f.opts.MachineController)
}

func (f *ToolsFactory) ManageMachine() Tool {
	return NewManageMachineTool(f.store(), f.opts.MachineController)
}

func (f *ToolsFactory) ManageMachinePool() Tool {
	return NewManageMachinePoolTool(f.store(), f.opts.MachineController)
}

func (f *ToolsFactory) ListChanges() Tool {
	return NewListChangesTool(f.store(), f.opts.ChangeController)
}

func (f *ToolsFactory) GetChange() Tool {
	return NewGetChangeTool(f.store(), f.opts.ChangeController)
}

func (f *ToolsFactory) ChangeResults() Tool {
	return NewChangeResultsTool(f.store(), f.opts.ChangeController)
}

func (f *ToolsFactory) ManageChange() Tool {
	return NewManageChangeTool(f.store(), f.opts.ChangeController)
}

func (f *ToolsFactory) ManageStatusNotice() Tool {
	return NewManageStatusNoticeTool(f.store(), f.opts.StatusNoticeController)
}

func (f *ToolsFactory) RunWithSecrets() Tool {
	var catalog SecretUseCatalog
	if f.opts.SecretLister != nil {
		catalog = ListerCatalog{Lister: f.opts.SecretLister}
	}
	return NewRunWithSecretsTool(f.store(), catalog, f.opts.SecretExecMachines, f.opts.SecretExecResolver)
}

func (f *ToolsFactory) ListSecrets() Tool {
	var projects secretProjects
	if f.opts.Repo != nil {
		projects = projectfacts.NewAppReads(f.opts.Repo)
	}
	return NewListSecretsTool(f.store(), projects, f.opts.SecretLister)
}

// HasControlPlane reports whether this factory reaches a control plane: a
// worker of a hosted deployment. Without one, the tools that exist only to
// reach it (NeedsControlPlane) are not offered (CapabilityInputs.NoControlPlane).
func (f *ToolsFactory) HasControlPlane() bool {
	return f != nil && f.opts != nil && f.opts.SecretLister != nil
}

func (f *ToolsFactory) ProposeConnection() Tool {
	return NewProposeConnectionTool(f.store(), f.opts.ConnectionProposer)
}

// RequestCredential files a request to use a hosted secret, decided by an
// owner or admin of the chat's organization.
func (f *ToolsFactory) RequestCredential() Tool {
	var requester SecretRequester
	if f.opts != nil {
		requester = f.opts.SecretRequester
	}
	return NewRequestCredentialTool(f.store(), requester)
}

func (f *ToolsFactory) ListTriggers() Tool {
	return NewListTriggersTool(f.store(), f.opts.TriggerLister)
}

func (f *ToolsFactory) FireTrigger() Tool {
	return NewFireTriggerTool(f.store(), f.opts.TriggerFirer)
}

func (f *ToolsFactory) ListTriggerEvents() Tool {
	return NewListTriggerEventsTool(f.store(), f.opts.TriggerEventLister)
}

func (f *ToolsFactory) DraftAutomation() Tool {
	return NewDraftAutomationTool()
}

// Analysis tools
func (f *ToolsFactory) ProjectAnalyzer() Tool {
	return NewProjectAnalyzerTool()
}

func (f *ToolsFactory) Sourcegraph() Tool {
	return NewSourcegraphTool(f.netPolicy())
}

func (f *ToolsFactory) CodeContext() Tool {
	return NewCodeContextTool()
}

// Metadata tools
func (f *ToolsFactory) MetadataWriter() Tool {
	return NewMetadataWriterTool()
}

// Component library
func (f *ToolsFactory) ComponentLibrary() Tool {
	return NewComponentLibraryTool()
}

// WaitForMachine returns wait_for_machine, which watches the run's machine
// through the factory's MachineObserver.
func (f *ToolsFactory) WaitForMachine() Tool {
	return NewWaitForMachineTool(f.opts.MachineObserver)
}

// Worktree tools
func (f *ToolsFactory) Worktree() Tool {
	return NewWorktreeTool(f.store(), f.worktreeRecords(), f.opts.WorktreeChats, f.opts.RunMachine, f.opts.WorktreeSettler, f.refetch())
}

// Skill tools
func (f *ToolsFactory) Skill() Tool {
	slog.Debug("[ToolsFactory] Creating skill tool", "skillCount", len(f.opts.Skills))
	return NewSkillTool(f.opts.Skills)
}

// Load tool (dynamic tool loading)
func (f *ToolsFactory) LoadTool() Tool {
	return NewLoadToolTool()
}

// Code manipulation tools
func (f *ToolsFactory) MoveCode() Tool {
	return NewMoveCodeTool(f.fileHistory())
}

// Workflow editing tools
func (f *ToolsFactory) CreateWorkflow() Tool {
	return NewCreateWorkflowTool(f.store(), f.drafts(), f.opts.WorkflowSlugs, f.workflowToolOptions()...)
}

func (f *ToolsFactory) EditWorkflow() Tool {
	return NewEditWorkflowTool(f.store(), f.drafts(), f.workflowToolOptions()...)
}

func (f *ToolsFactory) WriteWorkflow() Tool {
	return NewWriteWorkflowTool(f.store(), f.drafts(), f.workflowToolOptions()...)
}

// workflowToolOptions files a saved workflow's secret asks through the
// secret requester, when it can.
func (f *ToolsFactory) workflowToolOptions() []WorkflowToolOption {
	if f.opts == nil {
		return nil
	}
	var opts []WorkflowToolOption
	if filer, ok := f.opts.SecretRequester.(DeclaredSecretFiler); ok && filer != nil {
		opts = append(opts, WithDeclaredSecretFiler(filer))
	}
	if src := gtmTemplateSource(f.store(), f.gtm()); src != nil {
		opts = append(opts, WithGTMTemplateSource(src))
	}
	return opts
}

// Workflow discovery tools
func (f *ToolsFactory) GetSchema() Tool {
	return NewGetSchemaTool()
}

func (f *ToolsFactory) GetCELReference() Tool {
	return NewGetCELReferenceTool()
}

func (f *ToolsFactory) CELEval() Tool {
	return NewCELEvalTool()
}

func (f *ToolsFactory) ListWorkflows() Tool {
	return NewListWorkflowsTool(f.store(), f.drafts())
}

func (f *ToolsFactory) GetWorkflow() Tool {
	return NewGetWorkflowTool(f.store(), f.drafts())
}

func (f *ToolsFactory) GetWorkflowSuggestions() Tool {
	return NewGetWorkflowSuggestionsTool()
}

func (f *ToolsFactory) ListPresets() Tool {
	return NewListPresetsTool()
}

func (f *ToolsFactory) GetPreset() Tool {
	return NewGetPresetTool()
}

// Scenario tools
func (f *ToolsFactory) ListScenarios() Tool {
	return NewListScenariosTool(f.store(), f.drafts(), f.opts.Scenarios)
}

func (f *ToolsFactory) ViewScenario() Tool {
	return NewViewScenarioTool(f.store(), f.drafts(), f.opts.Scenarios)
}

func (f *ToolsFactory) EditScenario() Tool {
	return NewEditScenarioTool(f.store(), f.drafts(), f.opts.Scenarios)
}

func (f *ToolsFactory) WriteScenario() Tool {
	return NewWriteScenarioTool(f.store(), f.drafts(), f.opts.Scenarios, f.opts.ScenarioRunner)
}

func (f *ToolsFactory) DeleteScenario() Tool {
	return NewDeleteScenarioTool(f.store(), f.drafts(), f.opts.Scenarios)
}

func (f *ToolsFactory) RunScenario() Tool {
	return NewRunScenarioTool(f.store(), f.drafts(), f.opts.Scenarios, f.opts.ScenarioRunner)
}

// RequestMachine returns request_machine, the no-machine run's way to offer
// the user a machine.
func (f *ToolsFactory) RequestMachine() Tool {
	return NewRequestMachineTool()
}

// GetToolByName returns a tool by name using the given execution-time MCP runtime.
func (f *ToolsFactory) GetToolByName(name string, runtime MCPRuntime) Tool {
	// SPECIAL CASE: agent tool is schema-only and workflow-native
	// It doesn't execute through the normal tool registry
	// Return a schema-only stub that will error if executed
	// (execution should be intercepted by workflow before reaching here)
	if name == "agent" {
		return NewSchemaOnlyTool(
			"agent",
			"Workflow-native agent delegation tool",
			map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"agent": map[string]interface{}{
						"type":        "string",
						"description": "Name of the sub-agent to spawn",
					},
					"prompt": map[string]interface{}{
						"type":        "string",
						"description": "Task description for the sub-agent",
					},
				},
				"required": []string{"agent", "prompt"},
			},
		)
	}

	// First check the static registry
	if def, ok := toolDefinition(name); ok {
		return def.Factory(f)
	}

	// If not found in registry, check MCP tools
	if f.mcpProvider != nil {
		mcpTools := f.mcpProvider.GetTools(runtime)
		for _, tool := range mcpTools {
			if tool.Name() == name {
				return tool
			}
		}
	}

	return nil
}

// ListAvailableTools returns a list of all available tool names
func (f *ToolsFactory) ListAvailableTools() []string {
	registry := GetToolRegistry()
	names := make([]string, len(registry))
	for i, def := range registry {
		names[i] = def.Name
	}
	return names
}

// AskUser returns the ask_user schema-only tool.
// The ask_user tool lets the LLM ask the user questions. Execution is intercepted
// by the workflow runtime's splitProtoToolCalls → executeAskUserInline, not by
// the normal tool execution path. By default the question is posted without
// waiting and the answer arrives later as a user message; blocking: true stops
// and waits for it. task: true makes each entry a to-do the user marks done or
// not done instead of a question (research/ASYNC_ASK_USER.md).
func (f *ToolsFactory) AskUser() Tool {
	return NewSchemaOnlyTool(
		ToolAskUser,
		`Ask the user one or more questions (up to 4, related ones in one call): to clarify, get a decision or preference, offer implementation choices, or confirm a significant action.

- Default (async), the norm: the question is posted (chat and inbox) and the tool returns at once. Proceed on a sensible default, usually your recommended option, and say in the question which one. An answer arrives later as a user message; adjust then if needed. Do not wait or ask again.
- blocking: true, the exception: stop until the user answers. Only when every reasonable default would be wrong or wasted work, or the next action is significant or hard to undo and needs their go-ahead.
- task: true: each entry is a to-do only the user can do (sign in or run a command on their machine, change something in an external system, provide a secret or file, a physical action). Write it as an instruction (what and why), say what you do meanwhile and what happens once it is done; no options. The user marks it done or not done, optionally with a note. Combines with blocking (e.g. "Run gcloud auth login, then mark this done").

Before asking, call list_pending_questions if you may have asked already: never re-ask a pending question. Withdraw (withdraw_question) any question your work or default made moot, so it leaves the user's inbox; check before finishing.

Each question stands on its own: the user may see it alone in their inbox, without this chat. Name what it is about (the issue, PR, file or system, not a bare id: "PR #123, retrying on daemon reconnect", not "#123"), why you are asking now, and what you will do by default. No internal shorthand, no "above" or "earlier". Each option's description says what choosing it means in practice and its main trade-off, never the label again.

Markdown renders, in the chat and the inbox: a question, a to-do and an option's description as Markdown (lists, `+"`code`"+`, code blocks, links), an option's label as inline Markdown only (bold, `+"`code`"+`, links). Use it where it helps the reader scan; raw HTML and images are not shown.

Voice: "I" is you, the agent; "you" is the reader. Never write "the user", "they", "the agent" or "we"; name anyone else ("the PR author", "the sub-agent fixing the build"). Every option names who acts, the same party in its label and its description: "I…" when you will do it once it is picked, "You…" when the reader must do it. A bare verb ("Apply it") is ambiguous.
- Good: label "I add the label (Recommended)", description "I add breaking:approved to PR #4174 once the fixes are in; you do nothing more."
- Bad: label "You apply it", description "I add breaking:approved to #4174…" (who acts: the reader or you?)

The user can always answer in free text. List the option you recommend first, with "(Recommended)" in its label. allow_multiple: true when choices are not mutually exclusive.`,
		map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"questions": map[string]interface{}{
					"type":        "array",
					"description": "Questions to ask the user (1-4 questions).",
					"minItems":    1,
					"maxItems":    4,
					"items": map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"question": map[string]interface{}{
								"type":        "string",
								"description": "The question, able to stand alone (the user may see it without this chat): what it is about, why now, and your default. 'I' is you, the agent; 'you' is the reader. Rendered as Markdown.",
							},
							"options": map[string]interface{}{
								"type":        "array",
								"description": "Choices: required for a question, omitted for a task (task: true). The user can always answer in free text.",
								"minItems":    2,
								"maxItems":    6,
								"items": map[string]interface{}{
									"type": "object",
									"properties": map[string]interface{}{
										"label": map[string]interface{}{
											"type":        "string",
											"description": "1-5 words naming who acts: 'I…' (you, the agent, once picked) or 'You…' (the reader must), the same party as the description. Rendered as inline Markdown.",
										},
										"description": map[string]interface{}{
											"type":        "string",
											"description": "What choosing it means in practice and its main trade-off, not the label again; names the same actor as the label. Rendered as Markdown.",
										},
										"preview": map[string]interface{}{
											"type":        "string",
											"description": "Optional preview content (code snippet, mockup) rendered as markdown.",
										},
									},
									"required":             []string{"label", "description"},
									"additionalProperties": false,
								},
							},
							"allow_multiple": map[string]interface{}{
								"type":        "boolean",
								"description": "If true, the user can select multiple options. Default is false.",
								"default":     false,
							},
						},
						"required":             []string{"question"},
						"additionalProperties": false,
					},
				},
				"blocking": map[string]interface{}{
					"type":        "boolean",
					"description": "Stop and wait for the answer; only when you cannot make progress without it. Default false: post, keep working on your default; an answer arrives later as a message.",
					"default":     false,
				},
				"task": map[string]interface{}{
					"type":        "boolean",
					"description": "Each entry is a to-do only the user can do, written as an instruction, with no options; the user marks it done or not done. Independent of blocking. Default false.",
					"default":     false,
				},
			},
			"required":             []string{"questions"},
			"additionalProperties": false,
		},
	)
}

// ListAvailableToolsForPlacement returns tool names that can run at the given location.
// Tools with PlacementAny or PlacementPreferDaemon are included for all
// locations (Placement.RunsAt). No integration places an action on the daemon
// (TestIntegrationsRunOnTheServer), so its list is made without their catalog.
func (f *ToolsFactory) ListAvailableToolsForPlacement(location Placement) []string {
	registry := GetToolRegistry
	if location == PlacementDaemon {
		registry = builtinToolDefinitions
	}
	var names []string
	for _, def := range registry() {
		if location == "" || def.Placement.RunsAt(location) {
			names = append(names, def.Name)
		}
	}
	return names
}
