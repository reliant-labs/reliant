// Copyright (c) 2025 Reliant Labs

// Package workersetup registers reliant's Temporal workflows and activities
// on a worker (NewWorker) and runs it as a supervised component (Worker), for
// the temporal-worker and the test harnesses alike.
//
//forge:exclude-contract: Temporal worker composition (workflow/activity registration over injected collaborators), built as the worker root's TemporalWorker node (internal/app) and by the test harnesses; it wires services rather than being one
package workersetup

import (
	"context"
	"fmt"
	"runtime"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/chatactivity"
	"github.com/reliant-labs/reliant/internal/rowreads"

	"github.com/reliant-labs/reliant/internal/automationcred"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/instanceid"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/llmusage"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/observability/temporalobs"
	"github.com/reliant-labs/reliant/internal/orgmove"
	"github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/providerbackoff"
	"github.com/reliant-labs/reliant/internal/serveraction"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/streaming"
	"github.com/reliant-labs/reliant/internal/telemetry"
	rtemporal "github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/triggers/workflowevent"
	"github.com/reliant-labs/reliant/internal/version"
	webhookdelivery "github.com/reliant-labs/reliant/internal/webhookout/delivery"
	v2workflow "github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	v2activities "github.com/reliant-labs/reliant/internal/workflow/runtime/activities"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	"github.com/reliant-labs/reliant/internal/workflowcarry"
	"github.com/reliant-labs/reliant/internal/workflowcarry/pgcarry"
	"github.com/reliant-labs/reliant/internal/workflowcheck"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
)

// maxHeartbeatThrottleInterval is worker.Options.MaxHeartbeatThrottleInterval.
// Pulled out as a named constant, rather than inlined in workerOpts below, so
// TestMaxHeartbeatThrottleInterval can pin it: this one value sets the
// heartbeat RPC's own deadline, how many heartbeat writes Temporal's database
// takes per running activity, and — for a stop no nudge reached — how late a
// cancellation arrives. See the comment on its use below before changing it.
const maxHeartbeatThrottleInterval = 15 * time.Second

// StopNudgeSource is Config.StopNudges: per workflow, a channel that receives
// a value whenever a stop is requested for it.
type StopNudgeSource interface {
	Watch(workflowID string) (nudged <-chan struct{}, unwatch func())
}

// Config holds the dependencies needed to create and start a Temporal worker.
type Config struct {
	// Required dependencies
	TemporalClient client.Client
	// Database is forge's client rather than an orm.Context: the catalog
	// reads the worker builds over it cache by its pool (catalogreads.DB).
	Database *orm.Client
	// Publisher is where the updates the worker's writes over Database commit
	// go out: the app's update hubs. Nil publishes nothing (tests).
	Publisher core.UpdatePublisher
	// CatalogPins pins and reads the workflow catalogs runs start with
	// (catalogpin.Service), and holds the process's cache of them: pass the
	// process's one. Nil builds one over Database for this worker.
	CatalogPins catalogpin.Service
	// TransitionMessages writes workflow transition notes; nil skips the note.
	TransitionMessages handlers.TransitionMessageWriter
	// GreenfieldMessages writes hidden greenfield guidance.
	GreenfieldMessages handlers.GreenfieldMessageWriter
	// FailureMessages writes automation failure messages; nil skips the message.
	FailureMessages handlers.AutomationFailureMessageWriter
	// Checks records what a workflow's `check:` fire and run activities
	// report (workflowcheck), never writing GitHub; nil builds the
	// record-only one over Database.
	Checks workflowcheck.Service
	// Carries reads and saves workflows' activation carry (workflowcarry);
	// nil builds it over Database.
	Carries workflowcarry.Service
	// ProviderAccounts holds the accounts, limit state and thread assignments the call_llm
	// routing reads and writes (credentials/provideraccounts).
	ProviderAccounts AccountStore
	// Connections holds the saved logins the trigger pollers read (credentials/connectionvault).
	Connections TriggerConnections
	// OrgAccounts holds the org key notices the sweep claims and confirms (credentials/orgaccounts).
	OrgAccounts    OrgKeyNoticeStore
	StreamingHub   streaming.StreamingHub
	ToolsFactory   *tools.ToolsFactory
	ToolExecutor   toolexec.ToolExecutor
	DaemonRouter   toolexec.DaemonRouter // Routes commands to user's daemon (nil = worktree ops unavailable)
	MCPBinder      toolexec.MCPContextBinder
	ConfigProvider projectconfig.ConfigProvider

	// TriggerLauncher is the one door a scheduled fire launches through,
	// normally *launch.Launcher.
	//
	// INJECTED rather than constructed here on purpose. launch.NewLauncher
	// needs a run recorder and a daemon prober that this package does not
	// have and should not acquire — the api-server and the worker build them
	// differently, and a test wants neither. nil registers the schedule
	// workflow but not its activity, so a fire that arrives at a worker with
	// no launcher fails loudly and is retried on one that has it, instead of
	// being silently dropped.
	TriggerLauncher triggers.Launcher

	// TriggerRunCanceller stops the run a firing supersedes under a workflow's
	// concurrency.cancel_running, normally *runs.Service (the cancel a user's
	// stop takes). nil: such a firing waits for the run to finish.
	TriggerRunCanceller triggers.RunCanceller

	// Membership is on every activity's context (authz.WithMembership,
	// through worker.Options.BackgroundActivityContext), so a tool, a launch
	// or a trigger fire decides org resources against live membership as an
	// API request does. nil is a deployment with no orgs: owner-only.
	Membership authz.Membership

	// Policies is on every activity's context beside Membership
	// (orgpolicy.WithResolver), so an enforcement point in a tool, a launch
	// or a trigger fire reads the run's org policy. nil is a deployment with
	// no org policies.
	Policies *orgpolicy.Resolver
	// OrgMoves runs the steps of a project's move to another org
	// (orgmove.ProjectOrgMoveWorkflow). The workflow is always registered;
	// its activities only with this set, so a move's saga on a worker
	// without them retries until one that has them takes it.
	OrgMoves orgmove.Service

	// TriggerPollers looks up a polled integration's poll function. nil
	// registers the poll workflow without its activity: a poll that reaches
	// this worker retries until one that has it picks it up.
	TriggerPollers   triggers.Pollers
	TriggerPollInbox triggers.PollDeliverySink

	// TriggerCredentials resolves a polled trigger's credential from the
	// trigger row (owner and connection), for the poll activity. Normally the
	// same connauth.Service as IntegrationCredentials. nil skips every poll
	// rather than letting a poller run unauthenticated.
	TriggerCredentials triggers.PollCredentials

	// IntegrationCredentials authenticates the action node's integration
	// calls (research/CONNECTIONS_VAULT.md §3.1): saved connections, plus
	// control-plane-delegated GitHub tokens when hosted. It exists on the
	// worker only: the worker is the one reader of connection secrets. It is
	// the SAME source the http__request tool uses, so the two doors resolve
	// a credential identically. nil refuses every authenticated call.
	IntegrationCredentials httpaction.CredentialSource

	// HostedActions is fixed-action-only hosted HTTP execution, never a tool
	// credential source. nil refuses nodes that request hosted_use.
	HostedActions handlers.HostedActionExecutor

	// SecretResolver resolves declared secrets for the step activities (a
	// command, a request); nil refuses every step that uses one.
	SecretResolver handlers.SecretResolver
	// SecretRequests files a request to use a refused secret (a
	// control-plane credential request). nil files none.
	SecretRequests handlers.SecretRequestFiler

	// ServerActions is the Reliant server actions (uses: reliant/...) this
	// worker runs: Enabled is ServerProcessConfig.pipeline.enabled, Handlers
	// the actions bound here. NewWorker supplies the Resolver over Database.
	// The zero value refuses every server action as switched off.
	ServerActions serveraction.Config

	// AllowPrivateEgress is ServerProcessConfig.network.allow_private_egress:
	// whether a user-supplied model endpoint may resolve to a private,
	// loopback or link-local address. False is the default.
	AllowPrivateEgress bool

	// WebhookDeliveries are the webhook delivery workflow's activities
	// (internal/webhookout/delivery); nil registers the workflow only.
	WebhookDeliveries *webhookdelivery.Activities

	// WriteLedger records the action node's mutating integration calls, so an
	// event they cause can be attributed. nil records nothing.
	WriteLedger writeledger.Service
	// ShellPRLinks links a chat to the pull requests its shell commands
	// report opening (chatprlinks.Service). nil links none.
	ShellPRLinks handlers.ShellPRLinker
	// FeatureGate decides which feature-gated tools (featuregate) a run's
	// owner is offered in the run's org. nil entitles nothing: every gated
	// tool is absent.
	FeatureGate featuregate.Gate
	// CoreMemory builds call_llm's core memory block; nil injects none.
	CoreMemory handlers.CoreMemory
	// EngineSwitch decides, when a run's root loads, whether its org has
	// Reliant Engine on, so its node executions are metered. nil is Engine
	// off for every org.
	EngineSwitch handlers.EngineSwitch
	// NodeExecutions reports an Engine run's node executions for billing.
	// nil reports nothing (no control plane).
	NodeExecutions handlers.NodeExecutionReporter

	// AccountLimits records the rate-limit state of the accounts that serve
	// requests and benches one the provider refused. Optional: nil records
	// nothing and a refused account is waited out, not switched away from.
	AccountLimits handlers.AccountLimitRecorder

	// OrgAdmins emails an org's owners and admins when a provider rejects
	// one of the org's own API keys (OrgKeyRejectedNoticeWorkflow). Optional:
	// nil sends no email (the inbox item is the only notice).
	OrgAdmins OrgAdminNotifier

	// MemberNudges asks control-plane to email a member, at most daily,
	// how many notices wait unread in their Inbox (member_nudge.go).
	// Optional: nil sends no nudge (the Inbox is the only notice).
	MemberNudges MemberNudger

	// StopNudges tells running activities that a stop was just requested
	// for their workflow, so they ask the server for the cancel at once
	// instead of a heartbeat window later (workflow/runtime/stop_nudge.go).
	// Normally a *stopnudge.Hub fed over NATS. nil leaves cancellation to
	// the regular heartbeat (maxHeartbeatThrottleInterval).
	StopNudges StopNudgeSource

	// Optional overrides (for testing)
	RunExecutorOverride handlers.RunExecutor
	DriverResolver      drivers.DriverResolver // Custom LLM driver resolver (nil = production default)
	// WorkflowInterceptors run after the production interceptors. The replay
	// fixture generator injects a workflow panic through one; production
	// passes none.
	WorkflowInterceptors []interceptor.WorkerInterceptor

	// WorkflowTaskSlots is worker.Options.MaxConcurrentWorkflowTaskExecutionSize
	// (WorkerConfig's RELIANT_WORKER_MAX_CONCURRENT_WORKFLOW_TASKS). 0 derives
	// it from the CPU budget; see WorkflowTaskSlots.
	WorkflowTaskSlots int
	// WorkflowTaskPollers is worker.Options.MaxConcurrentWorkflowTaskPollers.
	// 0 keeps defaultWorkflowTaskPollers.
	WorkflowTaskPollers int

	// Task queue configuration
	TaskQueueSuffix string // Optional suffix for test isolation

	// recordRegistrations wraps the worker before anything is registered on
	// it, so a test sees every activity this process runs.
	recordRegistrations func(worker.Worker) worker.Worker
}

// defaultWorkflowTaskPollers is the workflow-task poller count when the
// config names none.
const defaultWorkflowTaskPollers = 5

// WorkflowTaskSlots is how many workflow tasks a worker runs at once:
// configured when it is set, else max(2, gomaxprocs-1).
//
// The cap exists because a workflow task can be a full history replay, which
// is CPU-bound for as long as the history takes to re-execute (a 37k-event
// run took ~15 minutes of two cores in prod, 2026-10-23). The SDK's default is
// 1000 slots, so a burst of replays took every core, and the activities in the
// same process missed their DB deadlines. Activities draw from their own
// slots, so capping workflow tasks below the core count leaves them a core.
//
// gomaxprocs-1, not gomaxprocs: a replay runs on one goroutine, so N slots
// can occupy N cores, and a cap equal to the core count protects nothing. The
// floor of 2 is the SDK's: it refuses 1, which would leave its sticky-queue
// poller the only one. The cost of a low cap is head-of-line blocking: while
// every slot is held by a long replay, this worker starts no other workflow
// task until one finishes (queries waiting for a slot time out instead of
// replaying, which is the other half of the point). Raise the setting when
// that latency matters more than isolation.
//
// gomaxprocs is the runtime's, which since Go 1.25 already honours the
// container's CPU limit (ceil(limit), at least 2), so a 3-core pod gets 2.
func WorkflowTaskSlots(configured, gomaxprocs int) int {
	if configured > 0 {
		return configured
	}
	return max(2, gomaxprocs-1)
}

// workflowTaskPollers is the configured poller count, or the default.
func workflowTaskPollers(configured int) int {
	if configured > 0 {
		return configured
	}
	return defaultWorkflowTaskPollers
}

// taskQueueName returns the full task queue name with optional suffix.
func (c *Config) taskQueueName() string {
	base := v2workflow.SharedTaskQueue
	if c.TaskQueueSuffix == "" {
		return base
	}
	return base + "-" + c.TaskQueueSuffix
}

// NewWorker creates a Temporal worker and registers every workflow and
// activity on it. It does not start it: the returned Worker is a component,
// polling from Run until Drain stops it (see Worker).
// sdkClient is the SDK's own client under any decorator of it. worker.New
// type-asserts its client and panics on anything else ("Client must be created
// with client.Dial() or client.NewLazyClient()"), and the process's client is
// decorated (stopnudge.Wrap) so its stop requests nudge running activities:
// passing it straight through crash-looped the v1.7.85 worker at boot. The
// activities keep the decorated client; only the poller needs the bare one.
func sdkClient(c client.Client) client.Client {
	for {
		u, ok := c.(interface{ Unwrap() client.Client })
		if !ok {
			return c
		}
		c = u.Unwrap()
	}
}

func NewWorker(cfg *Config) (*Worker, *v2.ActivityRegistry, error) {
	// Create activity registry
	var workflows v2.WorkflowRows
	pins := cfg.CatalogPins
	if cfg.Database != nil {
		workflows = store.NewWorkflowExtStore(cfg.Database)
		if pins == nil {
			var err error
			if pins, err = catalogpin.NewInstrumented(catalogpin.Deps{DB: cfg.Database}); err != nil {
				return nil, nil, fmt.Errorf("catalog pins: %w", err)
			}
		}
	}
	registry := v2.NewActivityRegistry(v2.ActivityRegistryDeps{Store: rowreads.Publishing(cfg.Database, cfg.Publisher), Workflows: workflows})
	if cfg.StopNudges != nil {
		registry.SetStopNudges(cfg.StopNudges)
	}

	// Create threads service
	threadsService := threads.New(threads.Deps{Repo: rowreads.Publishing(cfg.Database, cfg.Publisher), Chats: chataccess.NewFromORM(cfg.Database), Messages: store.NewMessageExtStore(cfg.Database), Senders: store.NewThreadExtStore(cfg.Database)})

	// Create activity dependencies
	activityDeps := v2activities.NewActivities(
		cfg.Database,
		cfg.StreamingHub,
		threadsService,
		cfg.ToolsFactory,
		cfg.ToolExecutor,
		cfg.DaemonRouter,
		cfg.MCPBinder,
		cfg.TemporalClient,
		cfg.ConfigProvider,
	)
	activityDeps.CatalogPins = pins
	activityDeps.Publisher = cfg.Publisher

	activityDeps.TransitionMessages = cfg.TransitionMessages
	activityDeps.GreenfieldMessages = cfg.GreenfieldMessages
	activityDeps.FailureMessages = cfg.FailureMessages

	// Apply overrides for testing
	if cfg.RunExecutorOverride != nil {
		activityDeps.RunExecutor = cfg.RunExecutorOverride
	}
	if cfg.DriverResolver != nil {
		activityDeps.DriverResolver = cfg.DriverResolver
	}

	activityDeps.Connections = cfg.IntegrationCredentials
	activityDeps.HostedActions = cfg.HostedActions
	activityDeps.SecretResolver = cfg.SecretResolver
	activityDeps.SecretRequests = cfg.SecretRequests
	serverActions := cfg.ServerActions
	if serverActions.Resolver == nil && cfg.Database != nil {
		serverActions.Resolver = handlers.NewServerActionResolver(catalogpin.Publishing(cfg.Database, pins, cfg.Publisher), store.NewWorkflowExtStore(cfg.Database))
	}
	dispatcher, err := serveraction.NewDispatcher(serverActions)
	if err != nil {
		return nil, nil, fmt.Errorf("server actions: %w", err)
	}
	activityDeps.ServerActions = dispatcher
	activityDeps.AllowPrivateEgress = cfg.AllowPrivateEgress
	activityDeps.WriteLedger = cfg.WriteLedger
	activityDeps.ShellPRLinks = cfg.ShellPRLinks
	activityDeps.FeatureGate = cfg.FeatureGate
	activityDeps.CoreMemory = cfg.CoreMemory
	activityDeps.EngineSwitch = cfg.EngineSwitch
	activityDeps.NodeExecutions = cfg.NodeExecutions
	if cfg.Database != nil {
		usage, err := llmusage.NewInstrumented(llmusage.Deps{Ledger: store.NewLlmCallUsageExtStore(cfg.Database), Tools: store.NewToolCallUsageExtStore(cfg.Database), Contributions: store.NewChangeContributionExtStore(cfg.Database), Tx: cfg.Database})
		if err != nil {
			return nil, nil, fmt.Errorf("llm usage ledger: %w", err)
		}
		activityDeps.LLMUsage = usage
		activityDeps.ToolUsage = usage
		backoff, err := providerbackoff.NewInstrumented(providerbackoff.Deps{Markers: store.NewProviderBackoffExtStore(cfg.Database), Tx: cfg.Database, Activity: chatactivity.NewFromORM(cfg.Database, cfg.Database, cfg.Publisher)})
		if err != nil {
			return nil, nil, fmt.Errorf("provider backoff markers: %w", err)
		}
		activityDeps.ProviderBackoff = backoff
	}
	if cfg.ProviderAccounts != nil && cfg.Database != nil {
		activityDeps.AccountRouting = accountRouting(cfg.ProviderAccounts, cfg.OrgAccounts, rowreads.Publishing(cfg.Database, cfg.Publisher), cfg.Database, cfg.AccountLimits, orgKeyNoticeQueueFor(cfg))
		activityDeps.AccountRouting.Inbox = chatupdates.NewFromORM(cfg.Database, cfg.Database, cfg.Publisher)
	}

	// Register all activities
	v2activities.RegisterAll(registry, activityDeps)

	onFatalError, fatal := fatalErrorSink()
	w := worker.New(sdkClient(cfg.TemporalClient), cfg.taskQueueName(), workerOptions(cfg, onFatalError, runtime.GOMAXPROCS(0)))
	if cfg.recordRegistrations != nil {
		w = cfg.recordRegistrations(w)
	}

	// Register activities with worker
	registry.RegisterWithWorker(w)

	// Register workflows
	w.RegisterWorkflowWithOptions(v2.DynamicWorkflow, workflow.RegisterOptions{
		Name: v2workflow.WorkflowDynamic,
	})
	w.RegisterWorkflowWithOptions(GenerateTitleWorkflow, workflow.RegisterOptions{
		Name: "GenerateTitleWorkflow",
	})
	w.RegisterWorkflowWithOptions(TitlePhoneChatWorkflow, workflow.RegisterOptions{
		Name: core.TitlePhoneChatWorkflowName,
	})
	w.RegisterWorkflowWithOptions(DraftAutomationWorkflow, workflow.RegisterOptions{
		Name: DraftAutomationWorkflowName,
	})

	// Schedule triggers. The workflow is always registered — it is pure
	// orchestration — but the activity needs a launcher. Registering the
	// workflow without the activity means a fire on a launcher-less worker
	// retries rather than failing to start at all, which is what makes a
	// partially-rolled-out deploy safe.
	w.RegisterWorkflowWithOptions(triggers.TriggerFireWorkflow, workflow.RegisterOptions{
		Name: triggers.FireWorkflowName,
	})
	w.RegisterWorkflow(triggers.TriggerCapacityRedriveWorkflow)
	// Inbound triggers (webhook, integration, workflow event) fire through
	// their own workflow: the api-server's receiver records the event and
	// starts it, and its activity launches the recorded event.
	w.RegisterWorkflowWithOptions(triggers.TriggerEventFireWorkflow, workflow.RegisterOptions{
		Name: triggers.EventFireWorkflowName,
	})
	// Polled integration triggers: the schedule runs the poll workflow; the
	// activity asks the integration's poller what is new and records it.
	w.RegisterWorkflowWithOptions(triggers.TriggerPollWorkflow, workflow.RegisterOptions{
		Name: triggers.PollWorkflowName,
	})
	// An activation of a workflow-declared trigger fires from the
	// declaration as it is now; every fire path reads it through the same
	// resolution run start uses.
	var declarations triggers.LaunchWorkflows
	if cfg.Database != nil {
		declarations = triggers.LaunchWorkflows{Repo: catalogpin.Publishing(cfg.Database, pins, cfg.Publisher), Pinner: pins}
	}
	// A workflow's `check:` (workflowcheck): an event fire opens the check
	// and the run reports its start and end through these activities. They
	// only record; the worker's check syncer writes GitHub.
	checks := cfg.Checks
	if cfg.Database != nil {
		if checks == nil {
			checks = workflowcheck.NewInstrumented(workflowcheck.Deps{Store: store.NewWorkflowCheckRunExtStore(cfg.Database)})
		}
		reports := workflowcheck.Activities{Service: checks}
		w.RegisterActivityWithOptions(reports.Started, activity.RegisterOptions{Name: workflowcheck.StartedActivityName})
		w.RegisterActivityWithOptions(reports.Ended, activity.RegisterOptions{Name: workflowcheck.EndedActivityName})
		// A workflow's `carry:` (workflowcarry): an activation's run reads
		// its carry before its first node and saves it when it ends.
		carries := cfg.Carries
		if carries == nil {
			carries = workflowcarry.NewInstrumented(workflowcarry.Deps{Store: pgcarry.NewInstrumented(pgcarry.Deps{DB: cfg.Database})})
		}
		w.RegisterActivityWithOptions(carries.Snapshot, activity.RegisterOptions{Name: workflowcarry.SnapshotActivityName})
		w.RegisterActivityWithOptions(carries.Save, activity.RegisterOptions{Name: workflowcarry.SaveActivityName})

		// A workflow's `daemon: {pool: …}` or labels-only `daemon:
		// {labels: …}` places its run (or a node) through this, on every
		// worker with a database: a run is not a trigger fire, so it needs
		// no launcher.
		poolStore := store.NewMachinePoolExtStore(cfg.Database)
		placements := store.NewRunMachinePlacementExtStore(cfg.Database)
		runs := machinepool.NewRunPlacer(poolStore, placements, cfg.Database).WithQueue(store.NewMachinePoolWaiterExtStore(cfg.Database)).
			WithRuns(store.NewWorkflowExtStore(cfg.Database))
		if w, ok := cfg.DaemonRouter.(toolexec.RunWaker); ok {
			runs = runs.WithWaker(poolMemberWaker{w: w})
		}
		w.RegisterActivityWithOptions(machinepool.PlaceRunActivity{Chats: placements, Projects: store.NewProjectExtStore(cfg.Database), Attached: store.NewChatProjectExtStore(cfg.Database), Placer: runs}.Execute,
			activity.RegisterOptions{Name: machinepool.PlaceRunActivityName})
	}
	if cfg.TriggerPollers != nil {
		if repo := cfg.Database; repo != nil {
			poller := triggers.NewTriggerPoller(
				triggerPollRepo{Stores: triggers.NewStoresPublishing(repo, cfg.Publisher), connections: cfg.Connections},
				cfg.TriggerPollers,
				triggers.NewIntake(triggers.NewStoresPublishing(repo, cfg.Publisher), cfg.TemporalClient, cfg.taskQueueName()).WithWorkflows(declarations).WithPoolCatalogs(machinepool.Catalogs{R: store.NewMachinePoolExtStore(repo)}),
				cfg.TriggerCredentials,
			).WithAutoPause(triggerAutoPause(cfg)).WithDeliveryInbox(cfg.TriggerPollInbox)
			w.RegisterActivityWithOptions(poller.Poll, activity.RegisterOptions{Name: triggers.PollActivityName})
		}
	}
	// Launches recorded events: the inbound fire's activity, and the run
	// events of pool-bound triggers and of workflows with a concurrency limit
	// (workflowevent.Dispatcher).
	var eventFirer *triggers.EventFirer
	if cfg.TriggerLauncher != nil && cfg.Database != nil {
		// Places pool-bound triggers' runs on a member (internal/machinepool).
		poolStore := store.NewMachinePoolExtStore(cfg.Database)
		pools := machinepool.NewPlacer(poolStore).WithQueue(store.NewMachinePoolWaiterExtStore(cfg.Database))
		if w, ok := cfg.DaemonRouter.(toolexec.RunWaker); ok {
			pools = pools.WithWaker(poolMemberWaker{w: w})
		}
		pause := triggerAutoPause(cfg)
		// A fire that records why its event cannot launch (the trigger's
		// inputs, its workflow, its daemon) is the owner's to fix and shows
		// in their run log: the SDK's line about it must not page.
		rtemporal.DeclareRecordedFailureType(triggers.FireRefusedErrorType)
		w.RegisterActivityWithOptions(
			triggers.NewFirer(triggers.NewStoresPublishing(cfg.Database, cfg.Publisher), cfg.TriggerLauncher).WithWorkflows(declarations).WithCapacityDescriptions(cfg.TemporalClient).WithCapacityWake(cfg.TemporalClient, cfg.taskQueueName()).WithPlacer(pools).WithAutoPause(pause).WithRunCanceller(cfg.TriggerRunCanceller).
				// A scheduled firing its owner cannot pay for is skipped with a notice.
				WithPayabilityCheck(drivers.LookupAvailableDrivers, rowreads.New(cfg.Database), store.NewInboxNoticeExtStore(cfg.Database)).Fire,
			activity.RegisterOptions{Name: triggers.FireActivityName},
		)
		eventFirer = triggers.NewEventFirer(triggers.NewStoresPublishing(cfg.Database, cfg.Publisher), cfg.TriggerLauncher).WithWorkflows(declarations).WithCapacityDescriptions(cfg.TemporalClient).WithCapacityWake(cfg.TemporalClient, cfg.taskQueueName()).WithPlacer(pools).WithAutoPause(pause).WithChecks(checks).WithRunCanceller(cfg.TriggerRunCanceller)
		w.RegisterActivityWithOptions(eventFirer.Fire, activity.RegisterOptions{Name: triggers.EventFireActivityName})
	} else {
		logging.Warn("no trigger launcher and database configured; this worker will not execute scheduled fires")
	}

	// A rejected org key's email to the org's owners and admins: always
	// registered, so a notice started on any worker is delivered by any.
	w.RegisterWorkflowWithOptions(OrgKeyRejectedNoticeWorkflow, workflow.RegisterOptions{
		Name: OrgKeyRejectedNoticeWorkflowName,
	})
	w.RegisterActivityWithOptions(orgKeyNotices{admins: cfg.OrgAdmins}.Notify, activity.RegisterOptions{
		Name: NotifyOrgKeyRejectedActivityName,
	})
	// An automation paused for want of an org account: the same, for its
	// org's owners and admins.
	w.RegisterWorkflowWithOptions(OrgAutomationNoOrgAccountNoticeWorkflow, workflow.RegisterOptions{
		Name: OrgAutomationNoOrgAccountNoticeWorkflowName,
	})
	var pauseAdmins pauseNotifier
	if cfg.OrgAdmins != nil {
		pauseAdmins = cfg.OrgAdmins
	}
	pauses := pauseNotices{admins: pauseAdmins}
	if cfg.Database != nil {
		pauses.store = newPauseStores(store.NewTriggerExtStore(cfg.Database), cfg.Database)
	}
	w.RegisterActivityWithOptions(pauses.Notify, activity.RegisterOptions{
		Name: NotifyOrgAutomationNoOrgAccountActivityName,
	})
	w.RegisterActivityWithOptions(pauses.Confirm, activity.RegisterOptions{
		Name: ConfirmPauseNoticeActivityName,
	})
	w.RegisterActivityWithOptions(pauses.Refuse, activity.RegisterOptions{
		Name: RefusePauseNoticeActivityName,
	})

	// Moving a project to another org: the saga is pure orchestration; its
	// steps need the control plane and the trigger service.
	w.RegisterWorkflowWithOptions(orgmove.ProjectOrgMoveWorkflow, workflow.RegisterOptions{
		Name: orgmove.WorkflowName,
	})
	if m := cfg.OrgMoves; m != nil {
		w.RegisterActivityWithOptions(m.Prepare, activity.RegisterOptions{Name: orgmove.PrepareActivityName})
		w.RegisterActivityWithOptions(m.Commit, activity.RegisterOptions{Name: orgmove.CommitActivityName})
		w.RegisterActivityWithOptions(m.Abort, activity.RegisterOptions{Name: orgmove.AbortActivityName})
		w.RegisterActivityWithOptions(m.Record, activity.RegisterOptions{Name: orgmove.RecordActivityName})
		w.RegisterActivityWithOptions(m.ResumeTriggers, activity.RegisterOptions{Name: orgmove.ResumeTriggersActivityName})
	}

	// Workflow-event triggers: same split as schedules. The dispatch workflow
	// is always registered; its activity needs the launcher.
	w.RegisterWorkflowWithOptions(workflowevent.RunEventDispatchWorkflow, workflow.RegisterOptions{
		Name: workflowevent.DispatchWorkflowName,
	})
	if cfg.TriggerLauncher != nil {
		dispatcher := workflowevent.NewDispatcher(triggers.NewStoresPublishing(cfg.Database, cfg.Publisher), dispatchTriggerReads{store.NewTriggerExtStore(cfg.Database), store.NewTriggerEventExtStore(cfg.Database)}, cfg.TriggerLauncher, nil).WithWorkflows(declarations).WithAutoPause(triggerAutoPause(cfg)).
			WithPoolCatalogs(machinepool.Catalogs{R: store.NewMachinePoolExtStore(cfg.Database)})
		if eventFirer != nil {
			dispatcher = dispatcher.WithFirer(eventFirer)
		}
		w.RegisterActivityWithOptions(
			workflowevent.NewActivity(store.NewRunEventExtStore(cfg.Database), dispatcher).Dispatch,
			activity.RegisterOptions{Name: workflowevent.DispatchActivityName},
		)
	}

	// Reliant Engine's webhooks out: the delivery workflow is always
	// registered; its activities need the stores, the vault and the guarded
	// client (cfg.WebhookDeliveries).
	w.RegisterWorkflowWithOptions(webhookdelivery.DeliveryWorkflow, workflow.RegisterOptions{
		Name: webhookdelivery.WorkflowName,
	})
	if a := cfg.WebhookDeliveries; a != nil {
		w.RegisterActivityWithOptions(a.Attempt, activity.RegisterOptions{Name: webhookdelivery.AttemptActivityName})
		w.RegisterActivityWithOptions(a.Settle, activity.RegisterOptions{Name: webhookdelivery.SettleActivityName})
	}

	out := newWorker(w, fatal)
	out.serverActions = activityDeps.ServerActions
	// Rejected org keys whose notice never started (a Temporal outage at the
	// rejection), and paused automations whose email was never delivered, are
	// started here, where the notices' workflows run.
	if sweeps := noticeSweeps(cfg, orgKeyNoticeQueueFor(cfg)); len(sweeps) > 0 {
		out.background = append(out.background, func(ctx context.Context) {
			runNoticeSweeps(ctx, OrgKeyNoticeSweepInterval, sweeps...)
		})
	}
	// Members with notices that arrived unread are nudged by email, at most
	// daily (decision D8): needs the database and a control plane.
	if cfg.Database != nil && cfg.MemberNudges != nil {
		ledger, nudger := store.NewInboxNoticeNudgeExtStore(cfg.Database), cfg.MemberNudges
		out.background = append(out.background, func(ctx context.Context) {
			runMemberNudges(ctx, MemberNudgeSweepInterval, ledger, nudger)
		})
	}
	return out, registry, nil
}

// workerOptions is the shared worker's worker.Options, gomaxprocs being the
// runtime's (a parameter so the derivation is testable).
func workerOptions(cfg *Config, onFatalError func(error), gomaxprocs int) worker.Options {
	membership := cfg.Membership
	if membership == nil {
		membership = authz.NoOrgs{}
	}
	return worker.Options{
		// Every activity's context derives from it: authz reads membership
		// there (Config.Membership).
		BackgroundActivityContext: orgpolicy.WithResolver(authz.WithMembership(context.Background(), membership), cfg.Policies),
		// How Worker.Run learns the worker died; see temporalWorker.
		OnFatalError:                 onFatalError,
		StickyScheduleToStartTimeout: 5 * time.Second,
		// Workflow tasks are capped (WorkflowTaskSlots has why); activities
		// are not, and keep the SDK's own 1000-slot budget: they are mostly
		// waiting on an LLM stream, a daemon or the DB, not burning CPU.
		MaxConcurrentWorkflowTaskExecutionSize: WorkflowTaskSlots(cfg.WorkflowTaskSlots, gomaxprocs),
		MaxConcurrentWorkflowTaskPollers:       workflowTaskPollers(cfg.WorkflowTaskPollers),
		MaxConcurrentActivityTaskPollers:       10,
		// On Stop, in-flight tasks get activityReleaseGrace to finish; then
		// activityRelease cancels the activities still running, and the rest
		// is time for them to report, so Temporal re-dispatches them at once.
		// Must fit the shutdown budget (SHUTDOWN_TIMEOUT) the Drain runs in.
		WorkerStopTimeout: activityReleaseGrace + activityReportReserve,
		// This is the SDK's heartbeat batching window: ticks from
		// ActivityWrapper's heartbeat loop (activityHeartbeatInterval,
		// workflow/runtime/registry.go) that land inside an open window are
		// swallowed locally (temporalInvoker.Heartbeat), so the server sees ONE
		// heartbeat per running activity per window. Each heartbeat is one
		// UpdateWorkflowExecution in Temporal's database, serialized on the
		// workflow's lock. Verified against SDK v1.37.0, v1.47.0 and v1.50.0
		// source; see specs/fast-cancel-briefing.md.
		//
		// It is also the heartbeat RPC's own deadline, max(value,
		// minRPCTimeout=1s) (internal_task_handlers.go internalHeartBeat). At
		// 500ms that 1s budget was blown 872 times in one day whenever the
		// Postgres behind Temporal got busy, each one cancelling a healthy
		// activity; 2s halved it but on 2026-10-30 still lost 2,609 heartbeats
		// (669 LLM streams) to the 2s deadline. A wider window widens the
		// budget too.
		//
		// It used to be held at 2s because Temporal delivers a pending
		// cancellation ONLY in a heartbeat response, which made this value the
		// cancel latency of pause and interrupt. That is no longer its job:
		// every stop request is nudged to the worker out of band
		// (internal/temporal/stopnudge), and the nudged activity asks the
		// server for its verdict at once (workflow/runtime/stop_nudge.go). So
		// this is sized for liveness alone. 15s cuts heartbeat writes 7.5x
		// against 2s — measured 13.6 of prod's 25.5 UpdateWorkflowExecution/s
		// on 2026-10-30, so roughly 46% of them — while
		// activityHeartbeatTimeout (60s) still allows four windows before a live
		// worker could be declared dead.
		//
		// Do NOT fix heartbeat RPC failures by LOWERING a timeout: the budget is
		// a max() with a 1s floor, so it only moves upward, and a shorter
		// HeartbeatTimeout only shortens the window before Temporal re-dispatches
		// a live worker's activities (ExecuteTools running the same shell
		// commands twice). spuriousHeartbeatCancel (workflow/runtime/registry.go)
		// remains the backstop that turns a failed heartbeat into a retry
		// rather than a user-visible cancellation.
		MaxHeartbeatThrottleInterval: maxHeartbeatThrottleInterval,
		// The binary's release version, so a workflow task's history event and
		// the SDK's "Workflow panic" log name the build that ran it. A constant
		// here ("reliant-worker") made every build look identical: on
		// 2026-10-23 a mid-rollout TMPRL1100 non-determinism panic — an old
		// replica replaying history the new one had written — could not be
		// told apart from a corrupt history. Versioning-based dispatch stays
		// off (UseBuildIDForVersioning unset): this only labels.
		BuildID: version.TemporalBuildID(),
		// Set explicitly rather than inherited from the client, so the identity
		// is stable no matter how the client was constructed (tests and the
		// replay harness build their own). This is the value that surfaces as
		// Temporal's LastWorkerIdentity, which is what "did the worker restart?"
		// is actually read from — see internal/instanceid for why the SDK's
		// hostname-based default cannot answer that question.
		Identity:                 instanceid.WorkerIdentity(),
		DeadlockDetectionTimeout: 30 * time.Second,
		Interceptors: append([]interceptor.WorkerInterceptor{
			temporalobs.NewMetricsWorkerInterceptor(),
			temporalobs.NewRunScopeWorkerInterceptor(chatOwners(cfg)),
			&machineFence{},
			newActivityRelease(),
			&inboxBudgets{},
			v2.NewStopOrderInterceptor(),
		}, cfg.WorkflowInterceptors...),
	}
}

// chatOwners answers whose chat an activity is working on, for the run scope
// the worker stamps on every log line (temporalobs.NewRunScopeWorkerInterceptor).
// A chat's owner never changes; it is read once per chat per hour.
func chatOwners(cfg *Config) *telemetry.ChatOwnerCache {
	if cfg.Database == nil {
		return nil
	}
	repo := cfg.Database
	return telemetry.NewChatOwnerOrgCache(func(ctx context.Context, chatID string) (telemetry.ChatOwner, error) {
		chat, err := store.GetChat(ctx, repo, chatID)
		if err != nil || chat == nil {
			return telemetry.ChatOwner{}, err
		}
		owner := telemetry.ChatOwner{UserID: chat.UserID}
		if chat.OrgID != nil {
			owner.OrgID = *chat.OrgID
		}
		return owner, nil
	}, time.Hour, 10000)
}

// triggerAutoPause pauses a trigger whose creator left its org, and its
// Temporal schedule when the worker has a client (triggers.AutoPause).
func triggerAutoPause(cfg *Config) *triggers.AutoPause {
	if cfg.Database == nil {
		return nil
	}
	var schedules triggers.ScheduleClient
	if cfg.TemporalClient != nil {
		schedules = cfg.TemporalClient.ScheduleClient()
	}
	pause := triggers.NewAutoPause(triggers.NewPauser(cfg.Database, cfg.Publisher), schedules)
	if q := orgKeyNoticeQueueFor(cfg); q.starter != nil {
		// A pause for want of an org account emails the org's admins.
		pause = pause.WithNoOrgAccountPause(noOrgAccountPauseNotifier(newPauseStores(store.NewTriggerExtStore(cfg.Database), cfg.Database), q))
	}
	return pause
}

// TaskQueueName returns the task queue name that would be used by a worker with the given config.
func TaskQueueName(suffix string) string {
	cfg := &Config{TaskQueueSuffix: suffix}
	return cfg.taskQueueName()
}

// triggerPollRepo gives the poll activity the owner-scoped connection read it
// checks a polled trigger's connection with, which lives on the connection
// store rather than the main repository.
// poolMemberWaker wakes the pool member a placement chose, on the trigger
// owner's behalf: the trigger was authorized to run on the pool when it was
// enabled, exactly as a resuming run was authorized to use its machine, so it
// goes through the same door (WakeForRun), with the trigger's delegated
// access as the fallback credential. A workflow placing its run on its
// owner's pool (machinepool.PlaceRunActivity) wakes the same way: the run is
// the owner's, started with their machines. A member already on its way is
// success.
type poolMemberWaker struct{ w toolexec.RunWaker }

func (p poolMemberWaker) WakeMember(ctx context.Context, userID, daemonID string) error {
	// No session: a fire has none, and one this process holds is another run's.
	ctx = automationcred.Allow(auth.WithRunSession(ctx, userID, ""))
	_, err := p.w.WakeForRun(ctx, userID, &toolexec.DaemonSelector{ID: daemonID})
	if toolexec.IsDaemonPending(err) {
		return nil
	}
	return err
}

// TriggerConnections is the one read of a saved login the trigger pollers make.
// credentials/connectionvault.Service satisfies it.
type TriggerConnections interface {
	GetConnection(ctx context.Context, userID, id string) (*core.Connection, error)
}

type triggerPollRepo struct {
	triggers.Stores
	connections TriggerConnections
}

func (r triggerPollRepo) GetConnection(ctx context.Context, userID, id string) (*core.Connection, error) {
	return r.connections.GetConnection(ctx, userID, id)
}
