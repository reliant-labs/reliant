// Copyright (c) 2025 Reliant Labs

package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/orm"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/agentruns"
	"github.com/reliant-labs/reliant/internal/appaudience"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/automationcred"
	"github.com/reliant-labs/reliant/internal/catalogreads"
	"github.com/reliant-labs/reliant/internal/changetools"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/chatprlinks"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/configadapter"
	"github.com/reliant-labs/reliant/internal/connectionproposer"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/credentials/automationtokens"
	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/credentials/orgaccounts"
	"github.com/reliant-labs/reliant/internal/credentials/provideraccounts"
	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/egresslimit"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/handlers/chat"
	"github.com/reliant-labs/reliant/internal/handlers/run"
	"github.com/reliant-labs/reliant/internal/handlers/trigger"
	"github.com/reliant-labs/reliant/internal/hosteduse"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/catalogindex"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/credwire"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/locks"
	reliantconfig "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/projectfacts"
	"github.com/reliant-labs/reliant/internal/secretlisting"
	"github.com/reliant-labs/reliant/internal/workflowcarry"

	// Registers go:mcp, which the boot check below proves.
	"github.com/reliant-labs/reliant/internal/config"
	_ "github.com/reliant-labs/reliant/internal/integrations/mcpaction"
	"github.com/reliant-labs/reliant/internal/integrations/webhook"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/llm/accountlimits"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/drivers/local"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/natsutil"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/orgmove"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/pipeline/pipelinestore"
	"github.com/reliant-labs/reliant/internal/pipeline/practions"
	"github.com/reliant-labs/reliant/internal/planning"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	"github.com/reliant-labs/reliant/internal/projectappdelete"
	"github.com/reliant-labs/reliant/internal/projectgroups"
	"github.com/reliant-labs/reliant/internal/projectpurge"
	"github.com/reliant-labs/reliant/internal/providerbackoff"
	"github.com/reliant-labs/reliant/internal/prrecords"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/retention"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/secretexec"
	"github.com/reliant-labs/reliant/internal/serveraction"
	"github.com/reliant-labs/reliant/internal/statusnoticetools"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/temporal/stopnudge"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/triggerowner"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/triggers/recorddue"
	"github.com/reliant-labs/reliant/internal/triggers/workflowevent"
	"github.com/reliant-labs/reliant/internal/triggertools"
	"github.com/reliant-labs/reliant/internal/vault"
	"github.com/reliant-labs/reliant/internal/videojobs"
	"github.com/reliant-labs/reliant/internal/waits"
	"github.com/reliant-labs/reliant/internal/waits/conditions"
	"github.com/reliant-labs/reliant/internal/waits/ghread"
	waitscanner "github.com/reliant-labs/reliant/internal/waits/scanner"
	webhookdelivery "github.com/reliant-labs/reliant/internal/webhookout/delivery"
	webhooksender "github.com/reliant-labs/reliant/internal/webhookout/sender"
	"github.com/reliant-labs/reliant/internal/workersetup"
	v2workflow "github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/capacitywake"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	scenariorunner "github.com/reliant-labs/reliant/internal/workflow/scenario/runner"
	"github.com/reliant-labs/reliant/internal/workflowcheck"
	"github.com/reliant-labs/reliant/internal/workflowdrafts"
	"github.com/reliant-labs/reliant/internal/worktreesweep"
	"github.com/reliant-labs/reliant/pkg/hostedhttp"
)

// The Temporal worker's providers (the worker root, roots_worker.go).
//
// A node wired differently here than in the api-server has a type of its own
// (WorkerDaemonRouter, WorkerChat, WorkerRun, WorkerTrigger,
// WorkerToolsFactory, WorkerCatalogSearch, WorkerIntegrationCredentials): the
// graph's identity is the type, so the api root can never be handed the
// worker's variant — the daemon router that may fall back to a trigger's
// delegated token above all — nor the worker the api's.

// The records both processes' routers read say which chats have an end user,
// which is what makes a router refuse them a machine (toolexec.EndUserChats).
var _ toolexec.EndUserChats = rowreads.Reads{}

// WorkerDaemonRouter is the worker's daemon router: tool execution routed to
// the run's daemon over NATS. Unlike the api-server's it may act without a
// user — an unattended trigger fire has no user JWT — so it alone falls back
// to the trigger's delegated token, and resumes a held run's machine as the
// worker.
type WorkerDaemonRouter struct {
	*toolexec.NATSDaemonRouter
	// ControlPlane is the adapter the router resumes machines through, nil
	// when self-hosted. manage_machine stops and resizes through it too.
	ControlPlane controlplane.Service
	// ControlPlaneURL is the control plane's base URL, "" when self-hosted.
	// The Forge Changes tools call it as the user (change_controller.go).
	ControlPlaneURL string
}

// A run step's retry reattaches through the worker's router
// (toolexec.RemoteExecutor.ReattachTool); losing the method would quietly
// turn every reattach back into a refusal.
var _ toolexec.ToolRequestReattacher = (*WorkerDaemonRouter)(nil)

// threads.New takes BranchSources from the repository it is given when that
// has it. The server and the worker hand it these two, and the agent tools a
// third (internal/llm/tools/repo_chats.go); without the method, a branch whose
// source chat is deleted would fail to load.
var (
	_ threads.BranchSources = rowreads.Repo{}
	_ threads.BranchSources = catalogpin.Repo{}
)

// WorkerDaemonRouterDeps is the bus the router routes over, the database the
// daemon records come from, and the control plane that wakes machines.
type WorkerDaemonRouterDeps struct {
	NATS         *NATSConn
	DB           orm.Context
	ControlPlane *configv1.ControlPlaneConfig
	// AutomationTokens holds the trigger's delegated daemon:resume tokens.
	AutomationTokens automationtokens.Service
}

// NewWorkerDaemonRouter builds the worker's router. Hosted, the control plane
// resumes a suspended managed machine; the daemon records still come from
// the repository.
//
//forge:root-only worker
func NewWorkerDaemonRouter(d WorkerDaemonRouterDeps) (*WorkerDaemonRouter, error) {
	repo := d.DB
	// A tool call that finds its machine away waits for it from when a
	// gateway dropped its stream, too (toolexec.WithStreamDropWatch).
	opts := []toolexec.NATSRouterOption{toolexec.WithDatabase(rowreads.Of(repo)), toolexec.WithStreamDropWatch()}
	var cpService controlplane.Service
	cpURL := ""
	if cp := ControlPlaneEndpoint(d.ControlPlane); cp.Hosted() {
		cpURL = cp.URL
		cpDeps := controlplane.Deps{ControlPlane: d.ControlPlane}
		if secret := cp.InternalServiceSecret; secret != "" {
			cpDeps.Sign = func() (string, error) { return auth.SignInternalServiceToken(secret) }
		}
		cpAdapter := controlplane.NewInstrumented(cpDeps)
		cpService = cpAdapter
		opts = append(opts,
			toolexec.WithDaemonResumer(cpAdapter),
			// The worker alone may fall back to a trigger's delegated
			// token: an unattended fire has no user JWT.
			toolexec.WithControlPlaneCredentials(automationcred.NewInstrumented(automationcred.Deps{Keys: d.AutomationTokens})))
		// A run that resumes after a hold wakes its machine as the worker
		// (the owner's session token may have expired meanwhile); see
		// toolexec.RunWaker. That needs the worker's internal-service
		// identity; without one, WakeForRun wakes with the owner's token.
		if cpDeps.Sign != nil {
			opts = append(opts, toolexec.WithRunResumer(cpAdapter))
		}
	}
	router := toolexec.NewNATSDaemonRouter(d.NATS.Conn, opts...)
	logging.Info("Tool execution routing via NATS")
	return &WorkerDaemonRouter{NATSDaemonRouter: router, ControlPlane: cpService, ControlPlaneURL: cpURL}, nil
}

// WorkerIntegrationCredentials is the credential source the worker's
// integration actions and polls authenticate with: saved connections, plus
// the brokers this deployment delegates to (control-plane's GitHub tokens,
// when hosted).
type WorkerIntegrationCredentials struct {
	Source httpaction.CredentialSource
	// Runs is the connection resolver under Source, which reads a run's
	// owner and org from the run record: the GTM email sender checks that a
	// send's run is the acting user's, in the acting org, with it.
	Runs *connections.Resolver
}

// WorkerIntegrationCredentialsDeps is where saved connections and their
// secrets live, and the control plane delegated credentials come from.
type WorkerIntegrationCredentialsDeps struct {
	ConnectionVault connectionvault.Service
	DB              orm.Context
	Vault           vault.Service
	Integrations    *IntegrationSettings
	ControlPlane    *configv1.ControlPlaneConfig
}

// NewWorkerIntegrationCredentials builds the source. It fails boot when a
// shipped manifest names an executor this binary did not register.
//
//forge:root-only worker
func NewWorkerIntegrationCredentials(d WorkerIntegrationCredentialsDeps) (*WorkerIntegrationCredentials, error) {
	resolver, err := newWorkerConnectionResolver(d.DB, d.ConnectionVault, d.Vault, d.Integrations.Webhooks.OAuthClients)
	if err != nil {
		return nil, err
	}
	if err := checkExecutors(); err != nil {
		return nil, err
	}
	src, err := newWorkerIntegrationCredentials(resolver, d.ControlPlane)
	if err != nil {
		return nil, err
	}
	return &WorkerIntegrationCredentials{Source: src, Runs: resolver}, nil
}

// checkExecutors fails boot when a shipped manifest names a go: executor this
// binary did not register, instead of failing that action at its first call.
// Executors register from their package's init; the integration packages are
// linked in through webhook (gmail), so a missing one is a wiring defect.
func checkExecutors() error {
	if err := httpaction.Executors().CheckManifests(catalog.MustBuiltin().Manifests()); err != nil {
		return fmt.Errorf("integrations: %w", err)
	}
	return nil
}

// newWorkerConnectionResolver builds the worker-side resolver. It shares the
// vault key with the api-server: the worker is the only process that reads
// secrets, and the only one besides the api-server that writes them (on
// refresh).
func newWorkerConnectionResolver(repo orm.Context, vaultStore connectionvault.Service, keys vault.Service, clients connections.OAuthClients) (*connections.Resolver, error) {
	providers, err := newConnectionRegistry(catalog.MustBuiltin().Manifests(), repo, keys, clients)
	if err != nil {
		return nil, err
	}
	tokens := connections.NewTokenSource(vaultStore, keys, providers, nil)
	return connections.NewResolver(connections.ResolverDeps{Owners: connections.NewOwners(repo), Runs: store.NewWorkflowExtStore(repo), Store: vaultStore, Tokens: tokens}), nil
}

// newWorkerIntegrationCredentials is the credential source integration
// actions authenticate with: saved connections plus the delegated brokers
// this deployment registers (see credwire).
func newWorkerIntegrationCredentials(resolver *connections.Resolver, cp *configv1.ControlPlaneConfig) (httpaction.CredentialSource, error) {
	return credwire.New(resolver, cp)
}

// triggerCredentials is what the poll activity resolves a polled trigger's
// credential with: the same source integration actions use, asked by trigger
// id rather than by run. nil (the poll is skipped) when the source is not one
// that can.
func triggerCredentials(creds httpaction.CredentialSource) triggers.PollCredentials {
	if cs, ok := creds.(connauth.Service); ok {
		return cs
	}
	return nil
}

// WorkerCatalogSearch is the caller-aware integration catalog search the
// search_integrations / get_integration_schema tools read on the worker.
type WorkerCatalogSearch struct{ *catalogindex.Service }

// WorkerCatalogSearchDeps is the connections it reports on and the
// credential source that decides what "connected" means here.
type WorkerCatalogSearchDeps struct {
	ConnectionVault connectionvault.Service
	DB              orm.Context
	Credentials     *WorkerIntegrationCredentials
}

// NewWorkerCatalogSearch builds the search.
//
//forge:root-only worker
func NewWorkerCatalogSearch(d WorkerCatalogSearchDeps) (*WorkerCatalogSearch, error) {
	svc, err := newWorkerCatalogSearch(d.ConnectionVault, d.Credentials.Source)
	if err != nil {
		return nil, err
	}
	return &WorkerCatalogSearch{svc}, nil
}

// newWorkerCatalogSearch is the catalog search over conns. "Connected" is
// judged against the brokers this worker ACTUALLY registered on its
// credential source, so the tool never calls an integration usable that the
// action node on this same worker could not authenticate.
func newWorkerCatalogSearch(conns catalogindex.ConnectionLister, creds httpaction.CredentialSource) (*catalogindex.Service, error) {
	idx, err := catalogindex.Builtin()
	if err != nil {
		return nil, fmt.Errorf("integration catalog index: %w", err)
	}
	cs, _ := creds.(connauth.Service)
	delegated := func(brokerID string) (bool, string) {
		if cs != nil {
			if _, ok := cs.Broker(brokerID); ok {
				return true, ""
			}
		}
		return false, "delegated broker " + brokerID + " is not registered on this worker"
	}
	return catalogindex.NewService(idx, conns, delegated), nil
}

// WriteLedgerStoreDeps is where integration writes are recorded.
type WriteLedgerStoreDeps struct {
	DB orm.Context
}

// NewWriteLedgerStore is the integration_writes table the write ledger
// (writeledger.Service, which compose.go builds) records every mutating
// integration call in, from the action node or an agent tool, before it is
// made, so the event it causes can be attributed.
func NewWriteLedgerStore(d WriteLedgerStoreDeps) (writeledger.Store, error) {
	return newWriteLedger(d.DB), nil
}

// newWriteLedger is the integration write ledger over repo's database.
func newWriteLedger(repo orm.Context) *writeledger.Ledger {
	return writeledger.NewLedger(store.NewIntegrationWriteExtStore(repo))
}

// StoredConfigProviderDeps is where project configs are stored.
type StoredConfigProviderDeps struct {
	DB orm.Context
}

// NewStoredConfigProvider is the project-config provider CallLLM resolves on
// every turn. Cached: the record can be tens of MB of skills. Each call still
// checks the record's version, so a daemon push is seen immediately on every
// worker replica.
func NewStoredConfigProvider(d StoredConfigProviderDeps) (*reliantconfig.StoredConfigProvider, error) {
	o := d.DB
	return reliantconfig.NewCachedStoredConfigProvider(configadapter.NewRepoConfigStore(configadapter.NewORMRecordReader(o)), store.NewProjectConfigExtStore(o), reliantconfig.DefaultParsedConfigCacheBytes), nil
}

// RunLifecycleDeps is what runs are recorded in and driven through.
type RunLifecycleDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher core.UpdatePublisher
	DB        catalogreads.DB
	// Locks takes a chat's run-control lock.
	Locks    locks.Service
	Backoff  providerbackoff.Service
	Temporal *TemporalClient
	Pause    *v2workflow.PauseService
}

// NewRunLifecycle is the run service: it records runs and drives their
// workflows.
func NewRunLifecycle(d RunLifecycleDeps) (*runs.Service, error) {
	return runs.New(runs.Deps{Repo: rowreads.Publishing(d.DB, d.Publisher), Locks: d.Locks, Chats: store.NewChatsWithActivityExtStore(d.DB), Resolver: questions.Publishing(d.DB, d.Publisher), Workflows: store.NewWorkflowExtStore(d.DB), Questions: store.NewQuestionExtStore(d.DB), Temporal: d.Temporal.Client, Pause: d.Pause, Waits: d.Backoff}), nil
}

// RunLauncherDeps is what a launch creates and starts.
type RunLauncherDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher core.UpdatePublisher
	Projects  projectaccess.Service
	DB        catalogreads.DB
	// Locks takes the owner's org lock in a launch's transaction.
	Locks locks.Service
	// CatalogPins is the process's workflow catalog pins (catalogpin).
	CatalogPins catalogpin.Service
	Temporal    *TemporalClient
	Runs        *runs.Service
	// Router places a run's chat on a machine before it starts, so a trigger
	// or scheduled run is pinned like an interactive one.
	Router *WorkerDaemonRouter
	// Writer saves a launch's seed messages (internal/messagewrite).
	Writer messagewrite.Service
}

// NewRunLauncher launches runs on the shared task queue: the launcher the
// run tools and scheduled trigger fires launch through.
func NewRunLauncher(d RunLauncherDeps) (*launch.Launcher, error) {
	pinner := daemonplacement.NewPinner(rowreads.Publishing(d.DB, d.Publisher), d.Router.NATSDaemonRouter)
	return launch.New(launch.Deps{
		Store:          catalogpin.Publishing(d.DB, d.CatalogPins, d.Publisher),
		Locks:          d.Locks,
		Messages:       d.Writer,
		Chats:          store.NewChatsWithActivityExtStore(d.DB),
		MachineBinding: store.NewChatExtStore(d.DB),
		Workflows:      store.NewWorkflowExtStore(d.DB),
		Worktrees:      store.NewWorktreeExtStore(d.DB),
		Installs:       daemonplacement.NewRecords(d.DB),
		ProjectRows:    store.NewProjectExtStore(d.DB),
		TriggerEvents:  triggers.NewLaunchLedger(d.DB, d.Publisher),
		Projects:       d.Projects,
		Selections:     store.NewChatSelectionExtStore(d.DB),
		Threads:        threads.New(threads.Deps{Repo: rowreads.Publishing(d.DB, d.Publisher)}),
		Temporal:       d.Temporal.Client,
		Runs:           d.Runs,
		TaskQueue:      v2workflow.SharedTaskQueue,
		Pinner:         pinner,
	}), nil
}

// WorkerChat is the chat service as the run tools reach it on the worker.
type WorkerChat struct{ *chat.Service }

// WorkerChatDeps is the chat service's wiring on the worker.
type WorkerChatDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher core.UpdatePublisher
	Logger    *slog.Logger
	Config    *config.Config
	DB        catalogreads.DB
	// Locks are the run-control and org locks the chat's runs and launches
	// take.
	Locks locks.Service
	// CatalogPins is the process's workflow catalog pins (catalogpin).
	CatalogPins catalogpin.Service
	Backoff     providerbackoff.Service
	Temporal    *TemporalClient
	Pause       *v2workflow.PauseService
	Router      *WorkerDaemonRouter
	// Projects reads a project the chat's owner may write (projectaccess).
	Projects projectaccess.Service
	// Updates writes the chat's refetch signals and publishes them to the hubs.
	Updates chatupdates.Service
	// Writer appends chat notices through the transactional message writer.
	Writer messagewrite.Service
}

// NewWorkerChat builds the chat service the run tools act through, as the
// calling chat's owner.
//
//forge:root-only worker
func NewWorkerChat(d WorkerChatDeps) (*WorkerChat, error) {
	plans, err := newToolPlanning(d.Logger, d.Config, d.DB)
	if err != nil {
		return nil, fmt.Errorf("planning: %w", err)
	}
	svc, err := chat.New(chat.Deps{
		Logger:           d.Logger,
		Config:           d.Config,
		Repo:             catalogpin.Publishing(d.DB, d.CatalogPins, d.Publisher),
		Locks:            d.Locks,
		Writer:           d.Writer,
		TriggerReads:     store.NewTriggerEventExtStore(d.DB),
		Chats:            chataccess.NewFromORM(d.DB),
		Projects:         d.Projects,
		ChatRows:         store.NewChatExtStore(d.DB),
		ChatViews:        store.NewChatsWithActivityExtStore(d.DB),
		ChatLists:        store.NewChatsWithActivityExtStore(d.DB),
		StepExecutions:   store.NewStepExecutionExtStore(d.DB),
		LastRequests:     store.NewThreadRequestSnapshotExtStore(d.DB),
		QuestionResolver: questions.Publishing(d.DB, d.Publisher),
		Workflows:        store.NewWorkflowExtStore(d.DB),
		Worktrees:        store.NewWorktreeExtStore(d.DB),
		ProjectRows:      store.NewProjectExtStore(d.DB), TriggerEvents: store.NewTriggerEventExtStore(d.DB),
		Questions:         store.NewQuestionExtStore(d.DB),
		Spawns:            store.NewToolCallExtStore(d.DB),
		ChatProjects:      store.NewChatProjectExtStore(d.DB),
		Selections:        store.NewChatSelectionExtStore(d.DB),
		Messages:          store.NewMessageExtStore(d.DB),
		ToolBlocks:        store.NewMessageContentBlockExtStore(d.DB),
		MessageReads:      store.NewMessageExtStore(d.DB),
		ContentBlockReads: store.NewMessageContentBlockExtStore(d.DB),
		Senders:           store.NewThreadExtStore(d.DB),
		Backoff:           d.Backoff,
		Temporal:          d.Temporal.Client,
		DataConverter:     d.Temporal.DataConverter,
		Pause:             d.Pause,
		Router:            d.Router,
		LocalModels:       local.NewRepoDirectory(rowreads.Of(d.DB), store.NewModelEndpointExtStore(d.DB)),
		Mailbox:           agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(d.DB), Announcer: d.Updates}),
		// A chat started on a project group, as the api's chat service.
		ProjectGroups: store.NewProjectGroupExtStore(d.DB),
		GroupMembers:  projectgroups.Resolver{ByID: store.NewProjectExtStore(d.DB), Tagged: store.NewShareEventExtStore(d.DB)},
		AgentMessages: store.NewAgentMessageExtStore(d.DB),
		Plans:         plans,
		// The worker delivers waits' results into their chats (DeliverWaitResult).
		Waits:       store.NewWaitExtStore(d.DB),
		PersonTurns: store.NewChatExtStore(d.DB),
		Attendance:  handlers.Attendance{Store: rowreads.Publishing(d.DB, d.Publisher), Triggers: handlers.NewTriggerReads(d.DB)},
	})
	if err != nil {
		return nil, fmt.Errorf("chat service: %w", err)
	}
	return &WorkerChat{svc}, nil
}

// WorkerRun is the run service as the run tools reach it on the worker.
type WorkerRun struct{ *run.Service }

// WorkerRunDeps is the run service's wiring on the worker.
type WorkerRunDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher core.UpdatePublisher
	Logger    *slog.Logger
	Config    *config.Config
	DB        catalogreads.DB
	Chats     *WorkerChat
}

// NewWorkerRun builds the run service control_run and send_to_run act
// through.
//
//forge:root-only worker
func NewWorkerRun(d WorkerRunDeps) (*WorkerRun, error) {
	svc, err := run.New(run.Deps{
		Logger:    d.Logger,
		Config:    d.Config,
		Repo:      rowreads.Publishing(d.DB, d.Publisher),
		RunLists:  store.NewRunListExtStore(d.DB),
		Workflows: store.NewWorkflowExtStore(d.DB),
		ChatRows:  store.NewChatExtStore(d.DB),
		ChatViews: store.NewChatsWithActivityExtStore(d.DB),
		Chats:     d.Chats.Service,
		CarryRuns: store.NewWorkflowCarryExtStore(d.DB),
		StartKeys: runstart.New(runstart.Deps{Store: store.NewRunStartKeyExtStore(d.DB)}),
	})
	if err != nil {
		return nil, fmt.Errorf("run service: %w", err)
	}
	return &WorkerRun{svc}, nil
}

// AgentRunsDeps is the launcher and the run service the run tools use, and
// the database start_run checks a machine it names against.
type AgentRunsDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher core.UpdatePublisher
	Launcher  *launch.Launcher
	Runs      *WorkerRun
	DB        catalogreads.DB
}

// NewAgentRuns is what start_run, control_run and send_to_run execute
// through, as the calling chat's owner: the same launcher and run service
// the api-server uses.
//
//forge:root-only worker
func NewAgentRuns(d AgentRunsDeps) (*agentruns.Runs, error) {
	return agentruns.New(d.Launcher, d.Runs.Service).WithMachines(rowreads.Publishing(d.DB, d.Publisher)).WithStoppedAgents(store.NewToolCallExtStore(d.DB)), nil
}

// WorkerTrigger is the trigger service as list_triggers reaches it on the
// worker.
type WorkerTrigger struct{ *trigger.Service }

// WorkerTriggerDeps is the trigger service's wiring on the worker: its
// inbound half needs the provider registry and the vault (signed webhooks),
// and the control plane, which hosts the GitHub App and mints the tokens an
// unattended fire wakes its machine with.
type WorkerTriggerDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher       core.UpdatePublisher
	ConnectionVault connectionvault.Service
	// CatalogPins is the process's workflow catalog pins (catalogpin).
	CatalogPins  catalogpin.Service
	Logger       *slog.Logger
	Config       *config.Config
	DB           catalogreads.DB
	Temporal     *TemporalClient
	Vault        vault.Service
	Pollers      *webhook.Registry
	Integrations *IntegrationSettings
	ControlPlane *configv1.ControlPlaneConfig
	// AutomationKeys holds each daemon's delegated automation token;
	// trigger.New requires it whenever ControlPlane is set (hosted).
	AutomationKeys automationtokens.Service
	// Owners re-owns an orphaned trigger; trigger.New requires it.
	Owners triggerowner.Service
	// Gate decides which feature-gated tools an activation's approval card
	// names (trigger.Deps.Gate): the same gate the API server's trigger
	// service gets, so both roots answer one activation alike. Nil names no
	// gated tool.
	// forge:optional-dep
	Gate featuregate.Gate
	// Alerting connects an activation an agent turns on to its org's alerts,
	// and disconnects one it pauses, at once, as the api-server's does. Nil
	// (no control plane) leaves such a trigger a plain webhook.
	// forge:optional-dep
	Alerting *triggers.Alerting
}

// NewWorkerTrigger builds the trigger service list_triggers reads through and
// the activation tools (create_trigger_activation, …) write through. Those
// writes must validate as the api-server's TriggerService does, so the
// control plane and GitHub's access gate are wired here as there: without
// them every GitHub activation was refused ("connect github first" — hosted
// GitHub has no saved connection) or could not act as the App. The access
// refresh loop and the input-option reachability check stay api-only.
// PUBLIC_URL is used when the worker has it; without it a webhook's URL is
// reported as a bare path.
//
//forge:root-only worker
func NewWorkerTrigger(d WorkerTriggerDeps) (*WorkerTrigger, error) {
	repo, temporalClient := d.DB, d.Temporal.Client
	stores := triggers.NewStoresPublishing(repo, d.Publisher)
	syncer, fires := trigger.TemporalBackend(temporalClient, stores, v2workflow.SharedTaskQueue, d.Pollers, stores)
	githubAccess, err := wireGitHubAccess(repo, d.ConnectionVault, d.Vault, d.ControlPlane, d.Integrations.Webhooks)
	if err != nil {
		return nil, fmt.Errorf("trigger service: %w", err)
	}
	linearAccess, err := wireLinearAccess(repo, d.ConnectionVault, d.Vault, d.Integrations.Webhooks)
	if err != nil {
		return nil, fmt.Errorf("trigger service: %w", err)
	}
	var access map[string]trigger.IntegrationAccess
	for id, a := range integrationAccess(githubAccess, linearAccess) {
		if access == nil {
			access = map[string]trigger.IntegrationAccess{}
		}
		access[id] = a
	}
	// An org's linked GitHub App installations: a moved trigger bound to
	// one resumes only when its new org has it linked (ResumeAfterOrgMove).
	apps, err := gitTokens(d.ControlPlane)
	if err != nil {
		return nil, fmt.Errorf("trigger service: %w", err)
	}
	// The connections a workflow names for its agents are checked on enable
	// by the rule a run's call applies, as the api-server's service does.
	named, err := newWorkerConnectionResolver(repo, d.ConnectionVault, d.Vault, d.Integrations.Webhooks.OAuthClients)
	if err != nil {
		return nil, fmt.Errorf("trigger service: %w", err)
	}
	svc, err := trigger.New(trigger.Deps{
		NamedConnections: named,
		OrgGitHubApps:    apps,
		Gate:             d.Gate,
		Alerting:         alertingProvisioner(d.Alerting),
		// A delete from an agent's tools is remembered for default triggers.
		DefaultDecisions: store.NewSettingExtStore(repo),
		Logger:           d.Logger,
		Config:           d.Config,
		Repo:             catalogpin.Publishing(repo, d.CatalogPins, d.Publisher),
		Chats:            store.NewChatExtStore(repo),
		Firings:          store.NewTriggerEventExtStore(repo),
		WebhookSecrets:   store.NewTriggerExtStore(repo), TriggerWrites: triggers.NewOwnerWrites(repo, d.Publisher), Carries: store.NewWorkflowCarryExtStore(repo), Triggers: triggers.NewOwnerTriggers(repo, d.Publisher), FiringReads: store.NewTriggerEventExtStore(repo), Registrations: store.NewTriggerRegistrationExtStore(repo),
		Owners:         d.Owners,
		Projects:       projectaccess.NewFromORM(repo),
		OrgMoves:       store.NewProjectOrgMoveExtStore(repo),
		Pools:          store.NewMachinePoolExtStore(repo),
		Syncer:         syncer,
		Fires:          fires,
		ControlPlane:   hostedControlPlane(d.ControlPlane),
		AutomationKeys: d.AutomationKeys,
		Access:         access,
		Integrations:   d.Integrations.Config,
		Sealer:         d.Vault,
		Catalog:        d.Pollers,
		Intake: triggers.NewIntake(triggers.NewStoresPublishing(repo, d.Publisher), temporalClient, v2workflow.SharedTaskQueue).
			WithWorkflows(launchWorkflows(repo, d.Publisher, d.CatalogPins)).
			WithPoolCatalogs(machinepool.Catalogs{R: store.NewMachinePoolExtStore(repo)}).
			WithEnrichers(triggers.NewOriginEnricher(newWriteLedger(repo), store.NewTriggerEventExtStore(repo), d.Integrations.GitHubAppSlug)),
	})
	if err != nil {
		return nil, fmt.Errorf("trigger service: %w", err)
	}
	return &WorkerTrigger{svc}, nil
}

// WorkerToolsFactory is the tools factory the worker EXECUTES tools with.
// (The api-server's reads only the catalog.)
type WorkerToolsFactory struct{ *tools.ToolsFactory }

// WorkerToolsFactoryDeps is everything a tool executing on the worker
// reaches.
type WorkerToolsFactoryDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher       core.UpdatePublisher
	ConnectionVault connectionvault.Service
	DB              *orm.Client
	// CatalogPins is the process's workflow catalog pins (catalogpin).
	CatalogPins catalogpin.Service
	// Updates writes the plan, task and worktree refetches the tools announce.
	Updates chatupdates.Service
	Backoff providerbackoff.Service
	Network *configv1.NetworkConfig
	// Integrations holds websearch's Brave key.
	Integrations  *configv1.IntegrationsConfig
	Temporal      *TemporalClient
	AgentRuns     *agentruns.Runs
	Triggers      *WorkerTrigger
	Credentials   *WorkerIntegrationCredentials
	WriteLedger   writeledger.Service
	CatalogSearch *WorkerCatalogSearch
	Router        *WorkerDaemonRouter
	// WorkflowDrafts is the saved workflows the workflow and scenario tools
	// read and write.
	WorkflowDrafts workflowdrafts.Service
	// Membership names a person's org role for propose_connection, which
	// offers an org-wide connection only to an org owner or admin.
	Membership *orgs.Resolver
	// Logger and Config build the daemon registry service the machine label
	// and pool tools write through (machinePoolAdmin).
	Logger *slog.Logger
	Config *config.Config
	// ChangeController runs Forge Changes for list_changes / get_change /
	// manage_change; nil when self-hosted.
	// forge:optional-dep
	ChangeController tools.ChangeController
	// StatusNoticeController lists and drafts status page notices for
	// manage_status_notice; nil when self-hosted.
	// forge:optional-dep
	StatusNoticeController tools.StatusNoticeController
	// MachineController acts on the user's machines for list_machines /
	// manage_machine; nil when self-hosted.
	// forge:optional-dep
	MachineController tools.MachineController
	// SecretLister lists the hosted secrets the run's owner may use, by
	// name, for list_secrets; nil when self-hosted, and then the tool is not
	// offered.
	// forge:optional-dep
	SecretLister tools.SecretLister
	// SecretExecResolver mints run_with_secrets' one-use tickets and
	// resolves their values sealed to the machine; nil when self-hosted,
	// and then the tool refuses.
	// forge:optional-dep
	SecretExecResolver secretexec.Resolver
	// GTM is the worker's GTM domain the GTM tools act on, and the approver
	// send_gtm_email sends through.
	GTM *WorkerGtmDomain
	// Work is the tasks-and-goals domain the work tools act on; nil leaves
	// them reporting that tasks are unavailable.
	// forge:optional-dep
	Work *WorkDomain
	// Memory is the memory store recall, remember and revise_memory act
	// on, as an agent for the chat's owner.
	Memory memory.Service
	// ControlPlane is where request_credential files its request; nil
	// when self-hosted, and the tool says secret requests are unavailable.
	ControlPlane *configv1.ControlPlaneConfig
	// WaitGitHub reads GitHub as a wait's owner when wait_for registers one;
	// WaitLimits are the caps it registers under.
	WaitGitHub *ghread.Reader
	WaitLimits waits.Limits
}

// ChangeControllerDeps are what NewChangeController reads.
type ChangeControllerDeps struct {
	DB           orm.Context
	ControlPlane *configv1.ControlPlaneConfig
}

// NewChangeController is nil when self-hosted: Changes live in the control
// plane, and the tools say so.
//
//forge:optional-component: Changes live in the control plane; a self-hosted worker has none
//forge:root-only worker
func NewChangeController(d ChangeControllerDeps) tools.ChangeController {
	if !ControlPlaneEndpoint(d.ControlPlane).Hosted() {
		return nil
	}
	return changetools.NewInstrumented(changetools.Deps{
		Projects:     projectfacts.NewAppReads(d.DB),
		ControlPlane: d.ControlPlane,
	})
}

// StatusNoticeControllerDeps are what NewStatusNoticeController reads.
type StatusNoticeControllerDeps struct {
	DB           orm.Context
	ControlPlane *configv1.ControlPlaneConfig
}

// NewStatusNoticeController is nil when self-hosted: status pages live in the
// control plane, and the tool says so.
//
//forge:optional-component: status pages live in the control plane; a self-hosted worker has none
//forge:root-only worker
func NewStatusNoticeController(d StatusNoticeControllerDeps) tools.StatusNoticeController {
	if !ControlPlaneEndpoint(d.ControlPlane).Hosted() {
		return nil
	}
	return statusnoticetools.NewInstrumented(statusnoticetools.Deps{
		Projects:     store.NewProjectExtStore(d.DB),
		ControlPlane: d.ControlPlane,
	})
}

// SecretListerDeps are what NewSecretLister reads.
type SecretListerDeps struct {
	ControlPlane *configv1.ControlPlaneConfig
}

// NewSecretLister is nil when self-hosted: hosted secrets live in the
// control plane, and without one list_secrets is not offered.
//
//forge:optional-component: hosted secrets live in the control plane; a self-hosted worker has none
//forge:root-only worker
func NewSecretLister(d SecretListerDeps) tools.SecretLister {
	if !ControlPlaneEndpoint(d.ControlPlane).Hosted() {
		return nil
	}
	return secretlisting.New(secretlisting.Deps{ControlPlane: d.ControlPlane})
}

// NewWorkerToolsFactory builds the factory.
//
//forge:root-only worker
func NewWorkerToolsFactory(d WorkerToolsFactoryDeps) (*WorkerToolsFactory, error) {
	repo, temporalClient := d.DB, d.Temporal.Client
	runMachine := toolexec.NewRunMachine(d.Router)
	planner, err := newToolPlanning(d.Logger, d.Config, repo)
	if err != nil {
		return nil, err
	}
	// A nil *ghread.Reader would pass waits.New's own check inside its
	// interface, and fail at the first wait.
	if d.WaitGitHub == nil {
		return nil, errors.New("worker tools: WaitGitHub is required")
	}
	waitService, err := waits.NewInstrumented(waits.Deps{
		Store:   store.NewWaitExtStore(repo),
		Chats:   store.NewChatsWithActivityExtStore(repo),
		Threads: store.NewThreadExtStore(repo),
		GitHub:  d.WaitGitHub,
		Limits:  d.WaitLimits,
	})
	if err != nil {
		return nil, fmt.Errorf("worker tools: %w", err)
	}
	// Without the GTM domain the GTM tools report GTM unavailable (nil
	// interfaces, never a nil pointer inside one).
	var gtmService tools.GTMService
	var gtmEmail tools.GTMEmailSender
	if d.GTM != nil {
		gtmService, gtmEmail = d.GTM.Service, d.GTM.Email
	}
	var workService tools.WorkService
	if d.Work != nil {
		workService = d.Work.Service
	}
	return &WorkerToolsFactory{tools.NewToolsFactory(&tools.ToolsOptions{
		Repo:               repo,
		Publisher:          d.Publisher,
		SpawnQuestions:     store.NewQuestionExtStore(repo),
		SpawnTree:          store.NewToolCallExtStore(repo),
		SpawnMailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo), Announcer: updatesOver(repo, d.Publisher)}),
		Scenarios:          store.NewWorkflowScenarioExtStore(repo),
		LaunchedRuns:       store.NewTriggerEventExtStore(repo),
		WorktreeChats:      store.NewChatExtStore(repo),
		WorkflowSlugs:      store.NewWorkflowDraftExtStore(repo),
		Placement:          daemonplacement.NewRecords(repo),
		Workflows:          store.NewWorkflowExtStore(repo),
		InboxNotices:       store.NewInboxNoticeExtStore(repo),
		Planning:           planner,
		Refetch:            d.Updates,
		AllowPrivateEgress: AllowPrivateEgress(d.Network),
		BraveSearchAPIKey:  BraveSearchAPIKey(d.Integrations),
		// The worker is where spawn_send actually executes (inside the
		// ExecuteTools activity), so this is the wiring that matters most for
		// agent-to-agent delivery.
		AgentMessageNotifier: temporal.NewAgentMessageNotifier(temporalClient, workersetup.ChatWorkflowLookup(tools.ChatsPublishing(repo, d.Publisher))),
		// spawn_status reads which sub-agents are parked on a usage limit.
		ProviderBackoff: d.Backoff,
		// spawn_stop executes here too, and the stop is NOT best-effort: with
		// no stopper the tool reports that it cannot stop anything rather than
		// claiming a cancellation that never left the process.
		SpawnStopper: temporal.NewSpawnStopper(temporalClient, workersetup.ChatWorkflowLookup(tools.ChatsPublishing(repo, d.Publisher)), rowreads.WorkflowsPublishing(repo, d.Publisher)),
		// generate_image executes here, inside the ExecuteTools activity, so
		// this is the wiring that actually decides whether the tool works.
		ImageGeneratorResolver: resolveImageGenerator,
		// generate_video executes in the worker; the api-server only reads its
		// catalog metadata. The job store is what makes a render resumable.
		VideoGeneratorResolver: resolveVideoGenerator,
		VideoJobs:              videojobs.NewSQLStore(repo),
		// run_scenario / write_scenario execute on the real runtime via the
		// scenario runner; injected because the runner imports this package's
		// dependents.
		WorkflowDrafts: d.WorkflowDrafts,
		ScenarioRunner: scenariorunner.RunScenario,
		// start_run / control_run / send_to_run execute here, inside the
		// ExecuteTools activity.
		RunStarter:   d.AgentRuns,
		RunLifecycle: d.AgentRuns,
		RunMessenger: d.AgentRuns,
		// Trigger tools execute here through the owner-authorized service.
		TriggerLister:      triggertools.New(d.Triggers.Service),
		TriggerFirer:       triggertools.New(d.Triggers.Service),
		TriggerEventLister: triggertools.New(d.Triggers.Service),
		ActivationManager:  d.Triggers.Service,
		// list_machines / manage_machine act on the user's machines as the
		// user, through the router's control-plane adapter.
		MachineController: d.MachineController,
		// list_changes / get_change / manage_change run Forge Changes as the
		// user, through the control plane's ChangesService.
		ChangeController: d.ChangeController,
		// manage_status_notice lists and drafts status page notices as the
		// user, through the control plane's StatusService.
		StatusNoticeController: d.StatusNoticeController,
		// list_secrets lists hosted secret names as the user, through the
		// control plane's ListUsableSecrets.
		SecretLister: d.SecretLister,
		// propose_connection raises its card and reads back the connection
		// the person made (metadata only, never the credential).
		ConnectionProposer: connectionproposer.New(connectionproposer.Deps{
			Approvals: store.NewApprovalExtStore(repo), Connections: d.ConnectionVault, Roles: d.Membership,
		}),
		// run_with_secrets runs one approved command on the run's own
		// machine, pinned by id, with values sealed to it.
		SecretExecMachines: secretExecMachines{router: d.Router.NATSDaemonRouter, daemons: store.NewDaemonExtStore(repo)},
		SecretExecResolver: d.SecretExecResolver,
		// http__request executes here, inside the ExecuteTools activity, and
		// resolves its `connection` for the run's owner through the same
		// source the action node uses: saved connections, plus GitHub tokens
		// delegated by control-plane when one is configured.
		IntegrationCredentials: d.Credentials.Source,
		WriteLedger:            d.WriteLedger,
		// search_integrations / get_integration_schema execute here too, and
		// read the run owner's connections to report what is connected.
		CatalogSearch: d.CatalogSearch.Service,
		// The worktree tool executes here, on a worker with no access to the
		// user's files: its git work goes to the run's machine instead.
		RunMachine:      runMachine,
		MachineObserver: runMachine,
		// wait_for, list_waits and cancel_wait execute here; the waits
		// scanner checks what they register.
		Waits: waitService,
		// delete archives here and asks for one immediate settle, as the UI's
		// archive does; the api-server's periodic sweep catches the rest.
		WorktreeSettler: worktreesweep.New(worktreesweep.NewStores(rowreads.Publishing(repo, d.Publisher), store.NewWorktreeExtStore(repo)), d.Router.NATSDaemonRouter).
			WithKeepFiles(worktreesweep.KeepSetting{R: rowreads.Publishing(repo, d.Publisher)}),
		// The GTM tools execute here, as an agent for the calling chat's
		// user and org; they are feature-gated, and the domain re-checks
		// the gate on every call.
		GTM:      gtmService,
		GTMEmail: gtmEmail,
		// The work tools act as an agent for the calling chat's user, org
		// and root run; feature-gated, and re-checked by the domain.
		Work: workService,
		// The memory tools execute here, for the chat's owner; remember
		// reads the thread's tool calls to tell whether outside text may
		// have reached it.
		Memory:            d.Memory,
		MemoryToolHistory: store.NewToolCallExtStore(repo),
		// write and move_code check a file against the thread's last read of
		// it, which another worker may have answered.
		FileHistory: store.NewToolCallExtStore(repo),
		// request_credential files a control-plane credential request as the
		// chat's owner; an owner or admin of the org decides it, as a person.
		SecretRequester: toolSecretRequester(workerSecretRequests(repo, d.Publisher, d.CatalogPins, d.ControlPlane, routerControlPlane(d.Router))),
	})}, nil
}

// routerControlPlane is the worker's control-plane client (signed as the
// internal service), nil when self-hosted.
func routerControlPlane(r *WorkerDaemonRouter) controlplane.Service {
	if r == nil {
		return nil
	}
	return r.ControlPlane
}

// resolveImageGenerator adapts the driver layer's image-model selection to the
// narrow interface the generate_image tool declares. The selector arrives from
// the tool's bound `model` parameter — tags:[image-gen] unless a human bound
// something else — and ResolveImageGenerator pins the image output modality on
// top of it, so no selector can degrade into a text model.
func resolveImageGenerator(ctx context.Context, userID string, selector models.ModelSelector) (tools.ImageGenerator, error) {
	return drivers.ResolveImageGenerator(ctx, userID, selector)
}

// resolveVideoGenerator adapts the driver layer's video-model selection to the
// narrow interface the generate_video tool declares.
func resolveVideoGenerator(ctx context.Context, userID string, selector models.ModelSelector) (tools.VideoGenerator, error) {
	return drivers.ResolveVideoGenerator(ctx, userID, selector)
}

// RemoteExecutorDeps is where tools execute: the run's daemon, or this
// process.
type RemoteExecutorDeps struct {
	Router *WorkerDaemonRouter
	Tools  *WorkerToolsFactory
	// Egress bounds the egress tools the executor runs in this process.
	// compose.go builds it from WorkerConfig's RELIANT_WORKER_EGRESS_*.
	Egress egresslimit.Limits
}

// NewRemoteExecutor is the worker's tool executor: daemon-placed tools go to
// the run's daemon through the router; PlacementServer / PlacementAny tools
// execute in this process without a daemon round-trip; and a server-side
// tool that still needs the daemon's filesystem or exec gets a per-request
// daemon client bound to the run's machine.
//
//forge:root-only worker
func NewRemoteExecutor(d RemoteExecutorDeps) (*toolexec.RemoteExecutor, error) {
	executor := toolexec.NewRemoteExecutor(d.Router)
	server := toolexec.NewLocalToolExecutor(d.Tools.ToolsFactory)
	server.SetMCPContextBinder(toolexec.NewDaemonMCPContextBinder(d.Router))
	executor.SetServerExecutor(server)
	executor.SetDaemonClientFactory(toolexec.RemoteDaemonClients(d.Router))
	// Fetch, websearch, sourcegraph and the integration actions leave through
	// one shared NAT address; bound what one user, org, host and turn may
	// push through it. In-process state, budgets divided by Replicas: see
	// internal/egresslimit.
	limiter, err := egresslimit.NewInstrumented(egresslimit.Deps{Logger: slog.Default(), Limits: d.Egress})
	if err != nil {
		return nil, fmt.Errorf("egress limiter: %w", err)
	}
	executor.SetEgressLimiter(limiter)
	return executor, nil
}

// AccountRecorder is the account recorder of a process that calls providers
// (the worker, and the API for voice replies): it folds every response's
// rate-limit headers into the account that served it, and benches an account
// the provider refused. One per process.
type AccountRecorder struct{ Recorder *accountlimits.Recorder }

// AccountRecorderDeps is where account state is kept.
type AccountRecorderDeps struct {
	Accounts provideraccounts.Service
}

// NewAccountRecorder builds the recorder.
//
//forge:root-only api,worker
func NewAccountRecorder(d AccountRecorderDeps) (*AccountRecorder, error) {
	return &AccountRecorder{Recorder: accountlimits.NewRecorder(d.Accounts, nil)}, nil
}

// Close flushes the rate-limit state the activities recorded, after every
// node that records into it has stopped.
func (a *AccountRecorder) Close(context.Context) error {
	a.Recorder.Close()
	return nil
}

// TemporalWorkerDeps is everything the worker's workflows and activities
// reach.
type TemporalWorkerDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher core.UpdatePublisher
	// CatalogPins is the process's workflow catalog pins (catalogpin).
	CatalogPins catalogpin.Service
	// Checks is the record-only workflowcheck the fire and run activities
	// report to; the WorkflowCheckSyncer writes GitHub.
	Checks *RecordOnlyChecks
	// Carries reads and saves workflows' activation carry (workflowcarry).
	Carries         workflowcarry.Service
	ConnectionVault connectionvault.Service
	DB              *orm.Client
	// Updates writes refetch signals and publishes them to the hubs.
	Updates chatupdates.Service
	// TransitionMessages writes workflow transition notes.
	TransitionMessages messagewrite.Service
	ProviderAccounts   provideraccounts.Service
	OrgAccounts        orgaccounts.Service
	Temporal           *TemporalClient
	Streaming          *StreamingHub
	Tools              *WorkerToolsFactory
	Executor           *toolexec.RemoteExecutor
	Router             *WorkerDaemonRouter
	ConfigProvider     *reliantconfig.StoredConfigProvider
	Launcher           *launch.Launcher
	// Runs stops the run a trigger firing supersedes under
	// concurrency.cancel_running, the way a user's stop does.
	Runs        *runs.Service
	Credentials *WorkerIntegrationCredentials
	WriteLedger writeledger.Service
	// PRLinks links chats to the pull requests their shell commands open.
	PRLinks      chatprlinks.Service
	Pollers      *webhook.Registry
	ControlPlane *configv1.ControlPlaneConfig
	Network      *configv1.NetworkConfig
	// Pipeline is ServerProcessConfig.pipeline: its enabled switch turns the
	// Reliant server actions (uses: reliant/...) on for this worker.
	Pipeline *configv1.PipelineConfig
	Recorder *AccountRecorder
	// WorkflowTaskSlots and WorkflowTaskPollers are WorkerConfig's
	// RELIANT_WORKER_MAX_CONCURRENT_WORKFLOW_TASKS and
	// RELIANT_WORKER_WORKFLOW_TASK_POLLERS (0: workersetup's default).
	WorkflowTaskSlots   int32
	WorkflowTaskPollers int32
	// Worker carries the hosted-action controller's endpoint and trust
	// bundle (hosted_actions_url, hosted_actions_ca_file); see HostedActions.
	Worker *configv1.WorkerConfig
	// NATS delivers the stop nudges the activities on this worker watch.
	NATS *NATSConn
	// Membership decides org resources in every activity (authz); the org
	// resolver.
	Membership *orgs.Resolver
	// Policies is the org policy resolver every activity carries
	// (orgpolicy).
	Policies *orgpolicy.Resolver
	// Gate decides which feature-gated tools call_llm offers a run's owner
	// (NewFeatureGate).
	Gate featuregate.Gate
	// Memory builds call_llm's core memory block (CallLLMActivity.WithCoreMemory)
	// and implements the memory group's server actions (a workflow's
	// consolidation step, memory.ServerActions); nil injects no block and
	// leaves the actions unbound, so the dispatcher refuses them as
	// unavailable on this worker.
	// forge:optional-dep
	Memory memory.Service
	// Authority is the token authority: control-plane's
	// AccessTokenInternalService on a hosted deployment, whose
	// ResolveEntitledOrgs says which orgs hold Reliant Engine, so their runs
	// are metered (workerEngineSwitch). Nil, or a self-hosted store, meters
	// nothing.
	// forge:optional-dep
	Authority tokenauthority.Authority
	// OrgMoves is the steps of a project's move to another org; nil, so
	// the activities are not registered, where NewOrgMoves says.
	// forge:optional-dep
	OrgMoves orgmove.Service
	// Vault opens webhook endpoints' signing secrets for the webhook delivery
	// activities; nil registers the delivery workflow without them (a worker
	// built for a test).
	// forge:optional-dep
	Vault vault.Service
	// WebhookSender POSTs the webhook delivery activities' attempts through
	// the SSRF guard http/request@1 uses (internal/webhookout/sender).
	WebhookSender webhooksender.Service
}

// webhookDeliveryActivities are the webhook delivery workflow's activities:
// the delivery log, the run event log and the endpoints' secrets, sending
// through d.WebhookSender, the SSRF guard http/request@1 uses (netguard.New:
// no private, loopback, link-local or metadata destination, whatever the
// deployment's allow_private_egress says, as for http/request@1).
func webhookDeliveryActivities(d TemporalWorkerDeps) (*webhookdelivery.Activities, error) {
	if d.Vault == nil || d.DB == nil || d.WebhookSender == nil {
		return nil, nil
	}
	orm := d.DB
	return webhookdelivery.NewActivities(webhookdelivery.ActivityDeps{
		Endpoints:  store.NewWebhookEndpointExtStore(orm),
		Secrets:    store.NewWebhookEndpointSecretExtStore(orm),
		Deliveries: store.NewWebhookDeliveryExtStore(orm),
		Events:     store.NewRunEventLogExtStore(orm),
		Vault:      d.Vault,
		Sender:     d.WebhookSender,
	})
}

// orgAdminNotifier is the control plane as the worker's notifier of an org's
// admins, nil without one (a nil interface, never a nil client in one).
// memberNudger is the control plane as the daily unread-notices nudge's
// sender, nil without one.
func memberNudger(d TemporalWorkerDeps) workersetup.MemberNudger {
	if d.Router == nil || d.Router.ControlPlane == nil {
		return nil
	}
	return d.Router.ControlPlane
}

func orgAdminNotifier(d TemporalWorkerDeps) workersetup.OrgAdminNotifier {
	if d.Router == nil || d.Router.ControlPlane == nil {
		return nil
	}
	return d.Router.ControlPlane
}

// projectMoveAnnouncer is orgmove's Announcer: one refetch for the project's
// owner, written in the commit's own transaction (the ctx it is called with).
type projectMoveAnnouncer struct{ updates chatupdates.Service }

func (a projectMoveAnnouncer) AnnounceProjectMoved(ctx context.Context, ownerUserID, projectID string) error {
	return a.updates.EmitUserRefetch(ctx, ownerUserID, core.RefetchProjectOrgMoved, core.RefetchOpts{ProjectID: &projectID})
}

// orgMembers is the resolver as orgmove's Members, nil for a deployment with
// no orgs (a nil *orgs.Resolver would be a non-nil interface).
func orgMembers(r *orgs.Resolver) orgmove.Members {
	if r == nil {
		return nil
	}
	return r
}

// OrgMovesDeps are what NewOrgMoves reads.
type OrgMovesDeps struct {
	DB           orm.Context
	Router       *WorkerDaemonRouter
	ControlPlane *configv1.ControlPlaneConfig
	// Triggers turns a moved project's triggers back on in their new org
	// (orgmove's ResumeTriggers step).
	Triggers   *WorkerTrigger
	Membership *orgs.Resolver
	// Updates announces the move to the owner's clients.
	Updates chatupdates.Service
}

// NewOrgMoves is the steps of a project's move to another org on this
// worker: nil, so the activities are not registered, without a control plane
// signed as the internal service (it cannot Prepare, Abort or Record) or the
// trigger service.
//
//forge:optional-component: a worker without a control plane signed as the internal service cannot move a project
//forge:root-only worker
func NewOrgMoves(d OrgMovesDeps) (orgmove.Service, error) {
	if d.Router == nil || d.Router.ControlPlane == nil || d.Triggers == nil || d.Triggers.Service == nil {
		return nil, nil
	}
	if ControlPlaneEndpoint(d.ControlPlane).InternalServiceSecret == "" {
		return nil, nil
	}
	o := d.DB
	svc, err := orgmove.New(orgmove.Deps{
		Logger:       slog.Default(),
		Store:        store.NewProjectOrgMoveExtStore(o),
		Projects:     store.NewProjectExtStore(o),
		Announcer:    projectMoveAnnouncer{updates: d.Updates},
		ControlPlane: d.Router.ControlPlane,
		Triggers:     d.Triggers.Service,
		Members:      orgMembers(d.Membership),
	})
	if err != nil {
		return nil, err
	}
	return orgmove.NewServiceWithForgeMiddleware(svc), nil
}

// HostedActions is the worker's hosted HTTP action executor: a separate
// fixed-node execution path, never installed in WorkerIntegrationCredentials
// or the tool factory. nil when there is no control plane (each hosted action
// fails closed with "hosted HTTP execution is not configured").
//
// The dedicated hosted-action URL requires verified TLS outside loopback.
// It never falls back to the unrelated general control-plane API URL. A bad
// optional executor degrades explicitly without stopping ordinary chats.
func HostedActions(log *slog.Logger, store hosteduse.Store, cfg *configv1.ControlPlaneConfig, worker *configv1.WorkerConfig) handlers.HostedActionExecutor {
	if worker.GetHostedActionsUrl() == "" {
		return nil
	}
	cp := ControlPlaneEndpoint(cfg)
	if cp.InternalServiceSecret == "" {
		log.Warn("hosted HTTP actions are DISABLED: internal service signer is missing")
		return disabledHostedActions{reason: "internal service signer is missing"}
	}
	secret := cp.InternalServiceSecret
	client, err := hosteduse.NewInstrumented(hosteduse.Deps{
		Store: store, Worker: worker,
		Sign: func() (string, error) { return auth.SignInternalServiceToken(secret) },
	})
	if err != nil {
		reason := "control-plane URL is refused: " + err.Error()
		log.Warn("hosted HTTP actions are DISABLED on this worker; every hosted action will fail until the control-plane URL is accepted", "reason", reason, "error", err)
		return disabledHostedActions{reason: reason}
	}
	return client
}

// SecretResolver is the worker's resolver for declared secrets: the same private
// controller hop and trust as hosted actions, a different route. nil when there
// is no control plane (a step that uses a secret then fails with a clear
// reason rather than running with the placeholder).
func SecretResolver(log *slog.Logger, store hosteduse.Store, cfg *configv1.ControlPlaneConfig, worker *configv1.WorkerConfig) handlers.SecretResolver {
	if worker.GetHostedActionsUrl() == "" {
		return nil
	}
	cp := ControlPlaneEndpoint(cfg)
	if cp.InternalServiceSecret == "" {
		log.Warn("declared secrets are DISABLED: internal service signer is missing")
		return nil
	}
	secret := cp.InternalServiceSecret
	client, err := hosteduse.NewResolver(hosteduse.Deps{
		Store: store, Worker: worker,
		Sign: func() (string, error) { return auth.SignInternalServiceToken(secret) },
	})
	if err != nil {
		log.Warn("declared secrets are DISABLED on this worker until the control-plane URL is accepted", "error", err)
		return nil
	}
	return client
}

// disabledHostedActions refuses every hosted action with its configuration
// reason, which executeHosted publishes as the action's error.
type disabledHostedActions struct{ reason string }

func (d disabledHostedActions) ExecuteAction(context.Context, string, string, string, hostedhttp.Request) (*hostedhttp.Result, error) {
	return nil, &handlers.HostedDisabledError{Reason: d.reason}
}

// WorkerServerActions is the worker's Reliant server actions, as
// NewTemporalWorker hands them to workersetup: the pipeline's groups are on
// only when the pipeline switch is. Its handlers are bound by
// NewTemporalWorker (workerServerActionHandlers); the dispatcher refuses
// every call in a group that is off, bound or not. A group outside the
// pipeline is switched on its own here, in Config.Groups: memory's
// (serveraction.DefaultGroups) is on for everyone. The dispatcher's resolver
// is workersetup's, over the worker's database.
func WorkerServerActions(pipeline *configv1.PipelineConfig) serveraction.Config {
	enabled := pipeline.GetEnabled()
	if enabled {
		slog.Default().Info("Reliant server actions are ON (pipeline.enabled)")
	}
	return serveraction.Config{Enabled: enabled, Groups: serveraction.DefaultGroups()}
}

// workerServerActionHandlers binds the server actions this worker
// implements: memory's (memory.ServerActions, when the worker has memory),
// and the pipeline's: the pr.* actions (internal/pipeline/practions), with
// pr.verdict's approve check and reliant/pipeline.request_grant@1 over the
// capability grants (internal/pipeline/grants), over
// the worker's database, GitHub through the integration catalog with the
// run's credentials (metadata only; writes recorded in the write ledger, as
// an action node's are), a PR's changed files from a daemon of its gate pool
// (pipelineFiles), and the Inbox as async questions.
func workerServerActionHandlers(d TemporalWorkerDeps, creds httpaction.CredentialSource) (map[string]serveraction.Handler, error) {
	var runner writeledger.Runner = httpaction.NewRunner(netguard.New())
	if d.WriteLedger != nil {
		runner = d.WriteLedger.Wrap(runner)
	}
	capabilityGrants, err := pipelineGrants(d.DB, d.Publisher)
	if err != nil {
		return nil, err
	}
	files, err := pipelineFiles(d.DB, d.Router)
	if err != nil {
		return nil, err
	}
	actions, err := practions.New(practions.Deps{
		Store:     pipelinestore.Publishing(d.DB, d.Publisher),
		PRs:       store.NewPipelinePrExtStore(d.DB),
		Reads:     store.NewPipelineActionExtStore(d.DB),
		Decisions: store.NewPipelineDecisionExtStore(d.DB),
		OpenPRs:   store.NewPipelineSweepExtStore(d.DB),
		Records:   store.NewPrRecordExtStore(d.DB),
		GitHub:    &practions.CatalogGitHub{Catalog: catalog.MustBuiltin(), Runner: runner, Credentials: creds},
		Files:     files,
		Inbox: practions.QuestionInbox{
			Writer: questions.Publishing(d.DB, d.Publisher), Reader: store.NewQuestionExtStore(d.DB), Refetch: updatesOver(d.DB, d.Publisher),
		},
		Grants: capabilityGrants,
		Logger: slog.Default(),
	})
	if err != nil {
		return nil, err
	}
	handlers := actions.Handlers()
	for name, h := range capabilityGrants.Handlers() {
		handlers[name] = h
	}
	if d.Memory != nil {
		for name, h := range memory.ServerActions(d.Memory) {
			handlers[name] = h
		}
	}
	return handlers, nil
}

// NewTemporalWorker is the Temporal worker on the shared task queue
// (workersetup.Worker: its Drain releases in-flight activities, its Ready is
// "polling"). A scheduled trigger fire launches through the same launcher
// the run tools use.
//
//forge:root-only worker
func NewTemporalWorker(d TemporalWorkerDeps) (*workersetup.Worker, error) {
	creds := d.Credentials.Source
	hostedActions := HostedActions(slog.Default(), store.NewHostedHttpActionTicketExtStore(d.DB), d.ControlPlane, d.Worker)
	secretResolver := SecretResolver(slog.Default(), store.NewHostedHttpActionTicketExtStore(d.DB), d.ControlPlane, d.Worker)
	// Stop nudges reach this worker's activities over NATS (stopnudge). If
	// the subscription cannot be made, stops still arrive on the regular
	// heartbeat, one throttle window later: degrade, never refuse to run.
	nudges := stopnudge.NewHub()
	if _, err := natsutil.SubscribeWithRecovery(d.NATS.Conn, stopnudge.Subject, func(m *nats.Msg) { nudges.HandleMessage(m.Data) }); err != nil {
		slog.Default().Warn("stop nudges are DISABLED on this worker: pause and interrupt reach running activities on their next heartbeat",
			"subject", stopnudge.Subject, "error", err)
	}
	serverActions := WorkerServerActions(d.Pipeline)
	handlers, err := workerServerActionHandlers(d, creds)
	if err != nil {
		return nil, fmt.Errorf("server actions: %w", err)
	}
	serverActions.Handlers = handlers
	webhookActivities, err := webhookDeliveryActivities(d)
	if err != nil {
		return nil, fmt.Errorf("webhook deliveries: %w", err)
	}
	worker, _, err := workersetup.NewWorker(&workersetup.Config{
		Publisher:              d.Publisher,
		CatalogPins:            d.CatalogPins,
		OrgMoves:               d.OrgMoves,
		StopNudges:             nudges,
		AccountLimits:          d.Recorder.Recorder,
		OrgAdmins:              orgAdminNotifier(d),
		MemberNudges:           memberNudger(d),
		TemporalClient:         d.Temporal.Client,
		Database:               d.DB,
		TransitionMessages:     d.TransitionMessages,
		GreenfieldMessages:     d.TransitionMessages,
		FailureMessages:        d.TransitionMessages,
		Checks:                 d.Checks,
		Carries:                d.Carries,
		ProviderAccounts:       d.ProviderAccounts,
		Connections:            d.ConnectionVault,
		OrgAccounts:            d.OrgAccounts,
		StreamingHub:           d.Streaming.Hub,
		ToolsFactory:           d.Tools.ToolsFactory,
		ToolExecutor:           d.Executor,
		DaemonRouter:           d.Executor.DaemonRouter(),
		MCPBinder:              toolexec.NewDaemonMCPContextBinder(d.Router),
		ConfigProvider:         d.ConfigProvider,
		TriggerLauncher:        d.Launcher,
		TriggerRunCanceller:    triggerRunCanceller(d.Runs),
		Membership:             d.Membership,
		Policies:               d.Policies,
		IntegrationCredentials: creds,
		HostedActions:          hostedActions,
		SecretResolver:         secretResolver,
		// A step refused a secret because its workflow is not on the access
		// list files a request the org's owners and admins decide.
		SecretRequests:      workerSecretRequestFiler(workerSecretRequests(d.DB, d.Publisher, d.CatalogPins, d.ControlPlane, routerControlPlane(d.Router))),
		ServerActions:       serverActions,
		WriteLedger:         d.WriteLedger,
		ShellPRLinks:        d.PRLinks,
		FeatureGate:         d.Gate,
		CoreMemory:          coreMemory(d.Memory),
		TriggerPollers:      d.Pollers,
		TriggerPollInbox:    webhook.PollInbox{Store: store.NewTriggerDeliveryExtStore(d.DB)},
		TriggerCredentials:  triggerCredentials(creds),
		AllowPrivateEgress:  AllowPrivateEgress(d.Network),
		WorkflowTaskSlots:   int(d.WorkflowTaskSlots),
		WorkflowTaskPollers: int(d.WorkflowTaskPollers),
		EngineSwitch:        workerEngineSwitch(d),
		NodeExecutions:      engineNodeExecutions(d),
		WebhookDeliveries:   webhookActivities,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create worker: %w", err)
	}
	return worker, nil
}

// triggerRunCanceller is the run service as the trigger firers' canceller,
// or nil (no canceller, rather than a nil *runs.Service inside an interface).
func triggerRunCanceller(r *runs.Service) triggers.RunCanceller {
	if r == nil {
		return nil
	}
	return r
}

// WorkflowEventRelayDeps is the outbox and the workflows it dispatches to.
type WorkflowEventRelayDeps struct {
	DB       orm.Context
	Temporal *TemporalClient
}

// NewWorkflowEventRelay moves run-event outbox rows into the workflow-event
// triggers' dispatch workflows. Every worker runs a relay; rows are leased
// with SKIP LOCKED, so they share the queue rather than duplicating it.
//
//forge:root-only worker
func NewWorkflowEventRelay(d WorkflowEventRelayDeps) (*workflowevent.Relay, error) {
	return workflowevent.NewRelay(store.NewRunEventExtStore(d.DB), d.Temporal.Client, v2workflow.SharedTaskQueue).
		WithRoutes(store.NewTriggerExtStore(d.DB)), nil
}

// WebhookRelayDeps is the webhook outbox and the workflows it fans out to.
type WebhookRelayDeps struct {
	DB       orm.Context
	Temporal *TemporalClient
}

// NewWebhookRelay fans run events out of the webhook outbox into their
// endpoints' delivery workflows (internal/webhookout/delivery). Every worker
// runs a relay; rows are leased with SKIP LOCKED, so they share the queue.
//
//forge:root-only worker
func NewWebhookRelay(d WebhookRelayDeps) (*webhookdelivery.Relay, error) {
	orm := d.DB
	return webhookdelivery.NewRelay(store.NewWebhookOutboxExtStore(orm), store.NewWebhookEndpointExtStore(orm),
		store.NewWebhookDeliveryExtStore(orm), d.Temporal.Client, v2workflow.SharedTaskQueue), nil
}

type TriggerDeliveryRelayDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher       core.UpdatePublisher
	ConnectionVault connectionvault.Service
	// CatalogPins is the process's workflow catalog pins (catalogpin).
	CatalogPins  catalogpin.Service
	DB           catalogreads.DB
	Temporal     *TemporalClient
	Integrations *IntegrationSettings
	Membership   *orgs.Resolver
	Policies     *orgpolicy.Resolver
	// Pipeline is the pipeline.enabled switch: on, the PR-record projector
	// also projects the PR pipeline's enrolled repositories (prrecords
	// Deps.Pipeline). Off, it is exactly the records projector.
	Pipeline *configv1.PipelineConfig
	// ControlPlane is where the projector mints the GitHub App token it
	// reads a repository's .reliant/pipeline.yaml with; none means no App.
	ControlPlane *configv1.ControlPlaneConfig
}

// TriggerDeliveryRelay gives the inbox live membership and policy context.
type TriggerDeliveryRelay struct {
	relay      *webhook.Relay
	membership authz.Membership
	policies   *orgpolicy.Resolver
}

// NewTriggerDeliveryRelay routes authenticated receipts on the worker.
//
//forge:root-only worker
func NewTriggerDeliveryRelay(d TriggerDeliveryRelayDeps) (*TriggerDeliveryRelay, error) {
	repo := d.DB
	intake := triggers.NewIntake(triggers.NewStoresPublishing(repo, d.Publisher), d.Temporal.Client, v2workflow.SharedTaskQueue).
		WithWorkflows(launchWorkflows(repo, d.Publisher, d.CatalogPins)).
		WithPoolCatalogs(machinepool.Catalogs{R: store.NewMachinePoolExtStore(repo)}).
		WithEnrichers(triggers.NewOriginEnricher(newWriteLedger(repo), store.NewTriggerEventExtStore(repo), d.Integrations.GitHubAppSlug))
	var membership authz.Membership
	if d.Membership != nil {
		membership = d.Membership
	}
	relay := webhook.NewRelay(webhook.NewStores(repo), intake, d.ConnectionVault, triggers.NewAutoPause(triggers.NewPauser(repo, d.Publisher), nil))
	records := prrecords.Deps{Store: store.NewPrRecordExtStore(repo), Scope: prrecords.NewScope(d.Integrations.PRRecordRepositories)}
	if d.Pipeline.GetEnabled() {
		// A base-branch push only leaves pipeline.yaml pending here: the
		// worker's PipelineConfigRefresh reads it on a gate pool daemon,
		// which webhook delivery never waits on.
		records.Pipeline, records.PRPipelines = pipelinestore.Publishing(repo, d.Publisher), store.NewPipelinePrExtStore(repo)
	}
	var prRecords webhook.DeliveryConsumer
	if !records.Scope.Empty() || records.Pipeline != nil {
		prRecords = webhook.PRRecordConsumer(prrecords.NewInstrumented(records))
	}
	// Waits' nudges always run, PR records or not: an event about a
	// repository makes the waits watching it due now (waits.Consumer). They
	// never fail a delivery, so they never retry the PR records' work.
	relay.WithDeliveryConsumer(webhook.Consumers(prRecords,
		webhook.WaitsConsumer(waits.NewConsumer(store.NewWaitExtStore(repo)))))
	return &TriggerDeliveryRelay{relay: relay, membership: membership, policies: d.Policies}, nil
}

func (r *TriggerDeliveryRelay) Run(ctx context.Context) error {
	return r.relay.Run(orgpolicy.WithResolver(authz.WithMembership(ctx, r.membership), r.policies))
}

// RecordDueScannerDeps is what the record_due due scan needs.
type RecordDueScannerDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher core.UpdatePublisher
	DB        catalogreads.DB
	// CatalogPins is the process's workflow catalog pins (catalogpin).
	CatalogPins catalogpin.Service
	Temporal    *TemporalClient
	// Pipeline is the pipeline.enabled switch: off, there is no scanner.
	Pipeline   *configv1.PipelineConfig
	Membership *orgs.Resolver
	Policies   *orgpolicy.Resolver
}

// NewRecordDueScanner is the worker's due scan for record_due triggers
// (recorddue): every worker runs one while pipeline.enabled is on, and the
// scans split the due rows (SKIP LOCKED). Off, nil: no scanner runs and no
// record_due trigger fires.
//
//forge:root-only worker
func NewRecordDueScanner(d RecordDueScannerDeps) (recorddue.Service, error) {
	if !d.Pipeline.GetEnabled() {
		return nil, nil
	}
	repo := d.DB
	intake := triggers.NewIntake(triggers.NewStoresPublishing(repo, d.Publisher), d.Temporal.Client, v2workflow.SharedTaskQueue).
		WithWorkflows(launchWorkflows(repo, d.Publisher, d.CatalogPins)).
		WithPoolCatalogs(machinepool.Catalogs{R: store.NewMachinePoolExtStore(repo)})
	var membership authz.Membership = authz.NoOrgs{}
	if d.Membership != nil {
		membership = d.Membership
	}
	policies := d.Policies
	return recorddue.NewInstrumented(recorddue.Deps{
		Store:  store.NewRecordDueExtStore(repo),
		Events: rowreads.Publishing(repo, d.Publisher),
		Intake: intake,
		Scope: func(ctx context.Context) context.Context {
			return orgpolicy.WithResolver(authz.WithMembership(ctx, membership), policies)
		},
	}), nil
}

// WaitReaderDeps is where a wait owner's GitHub token comes from, as for
// GitHubAccessDeps: the control plane when hosted, the owner's saved
// connection otherwise.
type WaitReaderDeps struct {
	ConnectionVault connectionvault.Service
	DB              orm.Context
	Vault           vault.Service
	ControlPlane    *configv1.ControlPlaneConfig
	Integrations    *IntegrationSettings
}

// NewWaitReader builds the read-only GitHub reader waits' conditions are
// evaluated through (internal/waits/ghread), every read as the wait's owner
// with their own GitHub App user token. A control-plane URL without
// INTERNAL_SERVICE_SECRET is a boot error, as for NewGitHubAccess.
//
//forge:root-only worker
func NewWaitReader(d WaitReaderDeps) (*ghread.Reader, error) {
	tokens, err := gitHubTokenSource(d.DB, d.ConnectionVault, d.Vault, d.ControlPlane, d.Integrations.Webhooks.OAuthClients)
	if err != nil {
		return nil, fmt.Errorf("waits: %w", err)
	}
	return ghread.New(tokens, ghread.Options{})
}

// WaitScannerDeps is what the waits' due scan needs.
type WaitScannerDeps struct {
	DB     orm.Context
	GitHub *ghread.Reader
	// Chats delivers a resolved wait's result into its chat
	// (chat.Service.DeliverWaitResult).
	Chats      *WorkerChat
	Membership *orgs.Resolver
	Policies   *orgpolicy.Resolver
	// ControlPlane reads an environment's current release for
	// release.contains, signed as the internal service; nil (self-hosted,
	// or no internal-service secret) fails those conditions as unsupported.
	// forge:optional-dep
	ControlPlane *InternalControlPlane
}

// NewWaitScanner is the worker's due scan of waits (internal/waits/scanner):
// every worker runs one, and the scans split the due waits (SKIP LOCKED).
// It runs whether or not the wait tools are offered: waits already open keep
// being checked and delivered when the feature gate is turned off.
//
//forge:root-only worker
func NewWaitScanner(d WaitScannerDeps) (waitscanner.Service, error) {
	var membership authz.Membership = authz.NoOrgs{}
	if d.Membership != nil {
		membership = d.Membership
	}
	policies := d.Policies
	var releases conditions.ReleaseReader
	if cp := d.ControlPlane.Client(); cp != nil {
		releases = waitReleases{ControlPlane: cp}
	}
	return waitscanner.NewInstrumented(waitscanner.Deps{
		Store:     store.NewWaitExtStore(d.DB),
		GitHub:    d.GitHub,
		Releases:  releases,
		Deliverer: waitDeliverer{d.Chats.Service},
		WithScan:  ghread.WithScan,
		Scope: func(ctx context.Context) context.Context {
			return orgpolicy.WithResolver(authz.WithMembership(ctx, membership), policies)
		},
	}), nil
}

// waitDeliverer is the worker's chat service as the waits scanner's
// Deliverer: a result delivered, or already read, is delivered; nothing
// owed, or a chat archived meanwhile, is not.
type waitDeliverer struct{ chats *chat.Service }

func (d waitDeliverer) DeliverWaitResult(ctx context.Context, waitID string) (bool, error) {
	got, err := d.chats.DeliverWaitResult(ctx, waitID)
	return got != chat.WaitNothingOwed && got != chat.WaitCancelledArchived, err
}

// currentReleases is the control-plane read release.contains needs.
// controlplane.Service satisfies it.
type currentReleases interface {
	GetCurrentRelease(ctx context.Context, orgID, project, environment string) (*controlplane.CurrentRelease, error)
}

// waitReleases is the internal-service control-plane client as the waits'
// release read (conditions.ReleaseReader): control-plane's
// DeployInternalService.GetCurrentRelease, confined there to the wait's
// org.
type waitReleases struct{ ControlPlane currentReleases }

// CurrentRelease implements conditions.ReleaseReader.
func (r waitReleases) CurrentRelease(ctx context.Context, orgID, app, env string) (*conditions.Release, error) {
	cr, err := r.ControlPlane.GetCurrentRelease(ctx, orgID, app, env)
	switch {
	case errors.Is(err, controlplane.ErrCurrentReleaseUnsupported):
		return nil, fmt.Errorf("%w: the control plane cannot read releases", conditions.ErrUnsupported)
	case errors.Is(err, controlplane.ErrEnvironmentNotFound):
		return nil, conditions.ErrEnvNotFound
	case err != nil:
		return nil, err
	case cr == nil:
		return nil, nil
	}
	component := func(name string, c controlplane.ReleaseCommit) conditions.ReleaseComponent {
		state := conditions.ReleaseCommitUnknown
		switch c.State {
		case controlplane.ReleaseCommitClean:
			state = conditions.ReleaseCommitClean
		case controlplane.ReleaseCommitDirty:
			state = conditions.ReleaseCommitDirty
		}
		return conditions.ReleaseComponent{Name: name, Repo: c.Repo, Commit: c.Commit, State: state}
	}
	rel := &conditions.Release{ID: cr.ReleaseID, Version: cr.Version, PromotedAt: cr.PromotedAt, Targets: cr.Targets}
	for _, gate := range cr.RecordedGates {
		rel.RecordedGates = append(rel.RecordedGates, conditions.ReleaseRecordedGate{
			Name: gate.Name, Status: gate.Status, Summary: gate.Summary, FinishedAt: gate.FinishedAt,
		})
	}
	rel.Components = append(rel.Components, component(conditions.ComponentHead, cr.Head))
	for _, c := range cr.Components {
		rel.Components = append(rel.Components, component(c.Name, c.ReleaseCommit))
	}
	rel.Components = append(rel.Components, component(conditions.ComponentForge, cr.Forge))
	return rel, nil
}

// WaitLimits are the caps the wait_for tool admits waits under, from the
// worker's config; a zero field is waits.DefaultLimits()'.
func WaitLimits(c *configv1.WorkerConfig) waits.Limits {
	return waits.Limits{
		PerChat:       int(c.GetWaitMaxOpenPerChat()),
		PerOrg:        int(c.GetWaitMaxOpenPerOrg()),
		MaxConditions: int(c.GetWaitMaxConditions()),
		MaxTimeout:    c.GetWaitMaxTimeout().AsDuration(),
	}
}

// WorkflowCheckSyncerDeps is the GitHub-writing checks configuration and the
// org policies a write is judged by.
type WorkflowCheckSyncerDeps struct {
	Checks   *SyncingChecks
	Policies *orgpolicy.Resolver
	// Membership answers whether a check's owner is still a member of its
	// trigger's org, asked before every write (workflowcheck.ownerMayWrite);
	// nil is a deployment with no orgs.
	Membership *orgs.Resolver
}

// NewWorkflowCheckSyncer writes the GitHub check runs workflows' `check:`
// blocks declare (workflowcheck): every worker runs one; checks are leased
// with SKIP LOCKED, so they share the queue. What it writes with, and why a
// deployment with no control plane writes nothing, is SyncingChecks.
//
//forge:root-only worker
func NewWorkflowCheckSyncer(d WorkflowCheckSyncerDeps) (*workflowcheck.Syncer, error) {
	policies := d.Policies
	var membership authz.Membership = authz.NoOrgs{}
	if d.Membership != nil {
		membership = d.Membership
	}
	return workflowcheck.NewSyncer(d.Checks.Service, func(ctx context.Context) context.Context {
		return orgpolicy.WithResolver(authz.WithMembership(ctx, membership), policies)
	}), nil
}

// AccountUsagePollerDeps is where the polled accounts are kept, and the
// Temporal client that wakes a user's blocked chats when a poll finds an
// account serves again.
type AccountUsagePollerDeps struct {
	DB       orm.Context
	Accounts provideraccounts.Service
	Backoff  providerbackoff.Service
	Temporal *TemporalClient
}

// NewAccountUsagePoller polls the providers' usage APIs for accounts the
// rate-limit headers do not cover. Every worker runs a poller; accounts are
// leased with SKIP LOCKED, so they share the queue. An expired access token
// is refreshed through the same per-account coordinator the LLM drivers use,
// so a poll never consumes a refresh token a live request is about to
// consume.
//
//forge:root-only worker
func NewAccountUsagePoller(d AccountUsagePollerDeps) (*accountlimits.Poller, error) {
	return &accountlimits.Poller{
		Store: d.Accounts,
		Fetcher: &accountlimits.Fetcher{
			Store:  d.Accounts,
			Tokens: drivers.RefreshingTokens{Store: d.Accounts},
			// A poll that lifts a bench wakes the user's blocked chats, so their
			// threads re-route onto the account now rather than at a reset.
			OnCapacity: func(ctx context.Context, userID, _ string) {
				capacitywake.WakeUser(ctx, d.Backoff, d.Temporal.Client, userID, "a usage poll found a limited account serving again")
			},
		},
	}, nil
}

// WriteLedgerPrune prunes the integration-write ledger until its context
// ends.
type WriteLedgerPrune struct {
	ledger writeledger.Service
	writes writeledger.Pruner
}

// WriteLedgerPruneDeps is the ledger and the rows it prunes.
type WriteLedgerPruneDeps struct {
	Ledger writeledger.Service
	DB     orm.Context
}

// NewWriteLedgerPrune builds the prune loop.
//
//forge:root-only worker
func NewWriteLedgerPrune(d WriteLedgerPruneDeps) (*WriteLedgerPrune, error) {
	return &WriteLedgerPrune{ledger: d.Ledger, writes: newWriteLedger(d.DB)}, nil
}

// Run prunes until ctx ends.
func (p *WriteLedgerPrune) Run(ctx context.Context) error {
	p.ledger.PruneLoop(ctx, p.writes)
	return nil
}

const (
	// ledgerRetentionInterval is the wait after a pass that left nothing due.
	// Each pass covers only what aged out since the last one, so an hour
	// keeps it small once the first passes have worked off the backlog.
	ledgerRetentionInterval = time.Hour
	// ledgerRetentionShare is how long a pass spends on one table before it
	// goes on to the next, so a backlog of days in one does not hold up the
	// others. A pass that ran out of it is followed by another at once.
	ledgerRetentionShare = 20 * time.Minute
	// ledgerRetentionLease is how long a turn lasts without a renewal, which
	// comes before every batch and during a long wait (retention.Pace.Held): a
	// worker that died is replaced after it. A worker that may not have the
	// turn asks again as often.
	ledgerRetentionLease = 5 * time.Minute
	// ledgerRetentionBatchLimit is the longest one batch may take. Well inside
	// the lease, which is renewed before the batch: however slow the database,
	// a batch is over before another worker can have the turn.
	ledgerRetentionBatchLimit = 2 * time.Minute
)

// runRetentionPause paces a run retention pass's batches (retention.Pause).
const runRetentionPause = retention.Pause(20 * time.Millisecond)

// LedgerRetention compacts chat update logs and prunes finished runs' internal
// steps and node observations past their retention (internal/retention),
// hourly. One worker at a time runs it, the one that has the turn
// (ledger_retention_turns), at no more than rowsPerHour rows an hour; a person
// stops it with `reliant db retention stop`.
type LedgerRetention struct {
	passes       retention.Service
	turns        store.LedgerRetentionTurnExtStore
	holder       string
	rowsPerHour  int
	batchLimit   time.Duration
	chatUpdates  time.Duration
	steps        time.Duration
	observations time.Duration
	startDelay   time.Duration
	deleted      metric.Int64Counter

	// after and runPass are time.After and pass; a test replaces them.
	after   func(time.Duration) <-chan time.Time
	runPass func(ctx context.Context, now time.Time) (wait time.Duration)
}

// LedgerRetentionDeps is the retention passes and the turn to run them, the
// three retention periods (0: off), the most rows an hour (0: no limit) and
// how long after start the first pass waits (0: at once).
type LedgerRetentionDeps struct {
	Retention              retention.Service
	Turns                  store.LedgerRetentionTurnExtStore
	RowsPerHour            int
	ChatUpdateRetention    time.Duration
	StepExecutionRetention time.Duration
	// ObservationRetention is node_observations' period (worker config
	// node_observation_retention).
	ObservationRetention time.Duration
	StartDelay           time.Duration
}

// NewLedgerRetention builds the retention loop.
//
//forge:root-only worker
func NewLedgerRetention(d LedgerRetentionDeps) (*LedgerRetention, error) {
	deleted, err := otel.Meter("github.com/reliant-labs/reliant/internal/app/ledger_retention").Int64Counter(
		"reliant.ledger_retention.rows_deleted",
		metric.WithUnit("{row}"),
		metric.WithDescription("Rows the ledger retention pass deleted, by table."))
	// An instrument the SDK refuses still comes back usable (a no-op).
	otel.Handle(err)
	// The host names the worker for a person; the uuid makes it one process.
	host, err := os.Hostname()
	if err != nil {
		host = "unknown-host"
	}
	l := &LedgerRetention{
		passes: d.Retention, turns: d.Turns, holder: host + "/" + uuid.NewString(), rowsPerHour: d.RowsPerHour, batchLimit: ledgerRetentionBatchLimit,
		chatUpdates: d.ChatUpdateRetention, steps: d.StepExecutionRetention,
		observations: d.ObservationRetention, startDelay: d.StartDelay, deleted: deleted, after: time.After,
	}
	l.runPass = l.pass
	return l, nil
}

// Run waits out the start delay, then runs a pass, then the next after the
// wait each pass asks for, until ctx ends.
//
// The delay is what keeps compaction from racing a rollout. An api-server
// of a release before the compaction watermark existed does not read it, so
// it would replay a stale reconnect straight through compacted rows. A worker
// that starts in the same rollout deletes nothing until the delay is over, by
// which time the api-servers are on a release that reads the watermark. A
// rollout longer than the delay re-opens that window, and only the rollout
// that introduces the watermark has such servers at all: every later release
// reads it.
func (l *LedgerRetention) Run(ctx context.Context) error {
	if l.chatUpdates <= 0 && l.steps <= 0 && l.observations <= 0 {
		logging.InfoContext(ctx, "ledger retention is off: every retention period is 0")
		return nil
	}
	if l.startDelay > 0 {
		logging.InfoContext(ctx, "ledger retention: first pass waits out the start delay", "delay", l.startDelay)
	}
	for wait := l.startDelay; ; wait = l.runPass(ctx, time.Now()) {
		if wait > 0 {
			select {
			case <-ctx.Done():
			case <-l.after(wait):
			}
		}
		if ctx.Err() != nil {
			return nil
		}
	}
}

// pass is one retention pass at now, if this worker may have the turn, and
// returns how long to wait before the next. A failure is logged and retried by
// the next pass: everything it records (watermarks, the step cursor) is
// recorded only for work that is done.
func (l *LedgerRetention) pass(ctx context.Context, now time.Time) time.Duration {
	if err := l.turn(ctx); err != nil {
		l.logNoTurn(ctx, err)
		return ledgerRetentionLease
	}
	defer func() {
		endCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := l.turns.EndLedgerRetentionTurn(endCtx, l.holder); err != nil {
			logging.WarnContext(ctx, "ledger retention: giving the turn up failed; it runs out by itself", "error", err)
		}
	}()

	wait := ledgerRetentionInterval
	for _, t := range []struct {
		name   string
		period time.Duration
		run    func(ctx context.Context, cutoff time.Time, pace retention.Pace) (ledgerPassResult, error)
	}{
		{"chat_updates", l.chatUpdates, func(ctx context.Context, cutoff time.Time, pace retention.Pace) (ledgerPassResult, error) {
			res, err := l.passes.CompactChatUpdates(ctx, cutoff, pace)
			return ledgerPassResult{res.Deleted, res.Chats > 0, []any{"chats", res.Chats, "examined", res.Examined}}, err
		}},
		{"step_executions", l.steps, func(ctx context.Context, cutoff time.Time, pace retention.Pace) (ledgerPassResult, error) {
			res, err := l.passes.PruneStepExecutions(ctx, cutoff, pace)
			return ledgerPassResult{res.Deleted, res.Runs > 0, []any{"runs", res.Runs}}, err
		}},
		{"node_observations", l.observations, func(ctx context.Context, cutoff time.Time, pace retention.Pace) (ledgerPassResult, error) {
			res, err := l.passes.PruneNodeObservations(ctx, cutoff, pace)
			return ledgerPassResult{res.Deleted, res.Runs > 0, []any{"runs", res.Runs}}, err
		}},
	} {
		if t.period <= 0 {
			continue
		}
		cutoff := now.Add(-t.period)
		pace := retention.Pace{
			RowsPerHour: l.rowsPerHour, Busy: true, Held: l.turn, BatchLimit: l.batchLimit,
			Until: time.Now().Add(ledgerRetentionShare),
		}
		var res ledgerPassResult
		var ended error // how the pass ended early without failing
		err := observe.RunRoot(ctx, "worker.ledger_retention."+t.name, func(ctx context.Context) error {
			var err error
			res, err = t.run(ctx, cutoff, pace)
			if errors.Is(err, retention.ErrPassOver) || noLedgerRetentionTurn(err) {
				ended, err = err, nil
			}
			return err
		})
		l.deleted.Add(context.WithoutCancel(ctx), res.deleted, metric.WithAttributes(attribute.String("table", t.name)))
		attrs := append(res.attrs, "table", t.name, "deleted", res.deleted, "cutoff", cutoff)
		switch {
		case err != nil && ctx.Err() == nil:
			logging.WarnContext(ctx, "ledger retention: a table's pass failed", append(attrs, "error", err)...)
		case res.worked:
			logging.InfoContext(ctx, "ledger retention: covered a table", append(attrs, "more_due", ended != nil)...)
		}
		switch {
		case ctx.Err() != nil:
			return 0
		case noLedgerRetentionTurn(ended):
			l.logNoTurn(ctx, ended)
			return ledgerRetentionLease
		case ended != nil:
			wait = 0
		}
	}
	return wait
}

// ledgerPassResult is what a pass did to one table: the rows it deleted,
// whether it did anything, and its log fields.
type ledgerPassResult struct {
	deleted int64
	worked  bool
	attrs   []any
}

// turn takes or renews this worker's turn.
func (l *LedgerRetention) turn(ctx context.Context) error {
	return l.turns.TakeLedgerRetentionTurn(ctx, l.holder, ledgerRetentionLease)
}

// noLedgerRetentionTurn reports whether err is a refused turn rather than a
// failure.
func noLedgerRetentionTurn(err error) bool {
	return errors.Is(err, store.ErrLedgerRetentionStopped) || errors.Is(err, store.ErrLedgerRetentionTurnTaken)
}

// logNoTurn logs why this worker does not run ledger retention now.
func (l *LedgerRetention) logNoTurn(ctx context.Context, err error) {
	switch {
	case ctx.Err() != nil:
	case errors.Is(err, store.ErrLedgerRetentionStopped):
		logging.InfoContext(ctx, "ledger retention is stopped; `reliant db retention start` lets it go on")
	case errors.Is(err, store.ErrLedgerRetentionTurnTaken):
		logging.DebugContext(ctx, "ledger retention: another worker has the turn")
	default:
		logging.WarnContext(ctx, "ledger retention: taking the turn failed", "error", err)
	}
}

// runRetentionInterval is how often the run retention pass runs: like ledger
// retention, each pass covers what aged out since the last.
const runRetentionInterval = time.Hour

// RunRetention deletes Reliant Engine's run rows past their retention
// (internal/retention), hourly: the event logs of runs that
// finished more than the run event log retention ago (worker config
// run_event_log_retention; 0 turns it off) and the run-start idempotency keys
// past their window (runstart.TTL). Every replica runs it: the work is
// idempotent and skips what another replica is deleting.
//
// It is on by default, unlike ledger retention, which deletes the chat
// ledger itself and so waits on a rollout and an environment's choice. The
// run log is a projection of that ledger, the keys are dead past their
// window, and neither has a reader of an older release to protect, so the
// first pass runs at start.
type RunRetention struct {
	passes   retention.Service
	eventLog time.Duration
	deleted  metric.Int64Counter

	// batches sizes the pass's statements; a test shrinks them.
	batches retention.RunBatches
	// tick and runPass are the hourly ticker's channel and pass; a test
	// replaces them.
	tick    func() (<-chan time.Time, func())
	runPass func(ctx context.Context, now time.Time)
}

// RunRetentionDeps is the retention passes and the run event log's retention
// period (0: the log is kept; the keys are pruned regardless).
type RunRetentionDeps struct {
	Retention            retention.Service
	RunEventLogRetention time.Duration
}

// NewRunRetention builds the run retention loop.
//
//forge:root-only worker
func NewRunRetention(d RunRetentionDeps) (*RunRetention, error) {
	deleted, err := otel.Meter("github.com/reliant-labs/reliant/internal/app/run_retention").Int64Counter(
		"reliant.run_retention.rows_deleted",
		metric.WithUnit("{row}"),
		metric.WithDescription("Rows the run retention pass deleted, by table."))
	// An instrument the SDK refuses still comes back usable (a no-op).
	otel.Handle(err)
	r := &RunRetention{
		passes: d.Retention, eventLog: d.RunEventLogRetention, deleted: deleted,
		tick: func() (<-chan time.Time, func()) {
			t := time.NewTicker(runRetentionInterval)
			return t.C, t.Stop
		},
	}
	r.runPass = r.pass
	return r, nil
}

// Run runs a pass, then one an hour, until ctx ends.
func (r *RunRetention) Run(ctx context.Context) error {
	logging.InfoContext(ctx, "run retention: running", "interval", runRetentionInterval,
		"run_event_log_retention", r.eventLog, "run_start_key_ttl", runstart.TTL)
	tick, stop := r.tick()
	defer stop()
	for {
		r.runPass(ctx, time.Now())
		select {
		case <-ctx.Done():
			return nil
		case <-tick:
		}
	}
}

// pass is one retention pass at now. A failure is logged and retried by the
// next pass: neither prune records anything, so what is left is still due.
func (r *RunRetention) pass(ctx context.Context, now time.Time) {
	{
		cutoff := now.Add(-runstart.TTL)
		var deleted int64
		err := observe.RunRoot(ctx, "worker.run_retention.run_start_keys", func(ctx context.Context) error {
			var err error
			deleted, err = r.passes.PruneRunStartKeys(ctx, cutoff, now, r.batches, runRetentionPause)
			return err
		})
		r.deleted.Add(context.WithoutCancel(ctx), deleted, metric.WithAttributes(attribute.String("table", "run_start_idempotency_keys")))
		attrs := []any{"deleted", deleted, "cutoff", cutoff}
		switch {
		case err != nil && ctx.Err() == nil:
			logging.WarnContext(ctx, "run retention: pruning run start keys failed", append(attrs, "error", err)...)
		case deleted > 0:
			logging.InfoContext(ctx, "run retention: pruned run start keys", attrs...)
		}
	}
	if r.eventLog > 0 {
		cutoff := now.Add(-r.eventLog)
		var res retention.RunLogRetentionResult
		err := observe.RunRoot(ctx, "worker.run_retention.run_event_log", func(ctx context.Context) error {
			var err error
			res, err = r.passes.PruneRunEventLogs(ctx, cutoff, r.batches, runRetentionPause)
			return err
		})
		r.deleted.Add(context.WithoutCancel(ctx), res.Deleted, metric.WithAttributes(attribute.String("table", "run_event_log")))
		attrs := []any{"runs", res.Runs, "deleted", res.Deleted, "cutoff", cutoff}
		switch {
		case err != nil && ctx.Err() == nil:
			logging.WarnContext(ctx, "run retention: pruning run event logs failed", append(attrs, "error", err)...)
		case res.Runs > 0:
			logging.InfoContext(ctx, "run retention: pruned run event logs", attrs...)
		}
	}
}

// The project purge (internal/db/project_schedule.go): a deleted project is
// hidden at once and purged once its restore window (core.ProjectDeleteWindow)
// has passed. Every replica runs it: each project is claimed for
// projectPurgeLease before its batches run, so replicas do not purge the same
// one at once, and a claim a crashed replica left is taken again after it.
const (
	// projectPurgeInterval is how often a pass runs: a project is purged at
	// most this long after its window ends.
	projectPurgeInterval = 15 * time.Minute
	// projectPurgeLease is how long a claim holds a project: the one
	// projectpurge.Lease names, which an immediate purge's detached batches
	// stay inside (internal/handlers/project).
	projectPurgeLease = projectpurge.Lease
	// projectPurgeBatch bounds the projects a pass purges, and the orphaned
	// rows per table it sweeps.
	projectPurgeBatch = 50
)

// ProjectPurge purges the projects whose scheduled deletion is due, every
// projectPurgeInterval, until its context ends.
type ProjectPurge struct {
	purges projectpurge.Service
}

// ProjectPurgeDeps is the purge service.
type ProjectPurgeDeps struct {
	Purges projectpurge.Service
}

// NewProjectPurge builds the purge loop.
//
//forge:root-only worker
func NewProjectPurge(d ProjectPurgeDeps) (*ProjectPurge, error) {
	return &ProjectPurge{purges: d.Purges}, nil
}

// Run runs a pass, then one every projectPurgeInterval, until ctx ends. A
// purged project's trigger rows go with it; their schedules (paused when the
// delete paused the triggers) are dropped by the API's startup sync, which
// removes every schedule whose row is gone.
func (p *ProjectPurge) Run(ctx context.Context) error {
	// The line dev-docs/project-delete-rollout.md checks for after a deploy.
	logging.InfoContext(ctx, "project purge: running", "interval", projectPurgeInterval, "lease", projectPurgeLease)
	ticker := time.NewTicker(projectPurgeInterval)
	defer ticker.Stop()
	for {
		err := observe.RunRoot(ctx, "worker.project_purge", func(ctx context.Context) error {
			res, err := p.purges.PurgeDueProjects(ctx, time.Now(), projectPurgeLease, projectPurgeBatch)
			if res.Purged > 0 || res.Failed > 0 || res.OrphansSwept > 0 {
				logging.InfoContext(ctx, "project purge: pass done", "purged", res.Purged, "failed", res.Failed, "orphans_swept", res.OrphansSwept)
			}
			return err
		})
		if err != nil && ctx.Err() == nil {
			logging.WarnContext(ctx, "project purge: the pass could not list the projects due; the next pass retries", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// The deletion of a deleted project's hosted apps (internal/projectappdelete):
// a project's delete, restore or immediate purge records what it wants for
// each app and tries it once; this retries what the control plane did not
// answer, until it does, and prunes rows answered long ago.
const (
	// projectAppDeletionInterval is how often a pass runs.
	projectAppDeletionInterval = time.Minute
	// projectAppDeletionBatch bounds the rows a pass attempts.
	projectAppDeletionBatch = 50
)

// ProjectAppDeletions retries the app deletions of deleted projects every
// projectAppDeletionInterval, until its context ends.
type ProjectAppDeletions struct {
	deletions projectappdelete.Service
}

// ProjectAppDeletionsDeps is the app-deletion service.
type ProjectAppDeletionsDeps struct {
	Deletions projectappdelete.Service
}

// NewProjectAppDeletions builds the retry loop.
//
//forge:root-only worker
func NewProjectAppDeletions(d ProjectAppDeletionsDeps) (*ProjectAppDeletions, error) {
	return &ProjectAppDeletions{deletions: d.Deletions}, nil
}

// Run runs a pass, then one every projectAppDeletionInterval, until ctx ends.
// Each row is claimed before its call, so replicas do not make one call at
// once.
func (p *ProjectAppDeletions) Run(ctx context.Context) error {
	ticker := time.NewTicker(projectAppDeletionInterval)
	defer ticker.Stop()
	for {
		err := observe.RunRoot(ctx, "worker.project_app_deletions", func(ctx context.Context) error {
			pass, err := p.deletions.Converge(ctx, time.Now(), projectAppDeletionBatch)
			if pass.Attempted > 0 || pass.Pruned > 0 {
				logging.InfoContext(ctx, "project app deletions: pass done", "attempted", pass.Attempted,
					"still_pending", pass.StillPending, "pruned", pass.Pruned)
			}
			return err
		})
		if err != nil && ctx.Err() == nil {
			logging.WarnContext(ctx, "project app deletions: the pass failed; the next pass retries", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// Who can open each hosted app's project, as the control plane keeps it
// (internal/appaudience): database triggers mark an app due at every change,
// and this sends it. Until then the control plane decides from the old copy,
// so a pass is frequent.
const (
	// appAudienceInterval is how often a pass runs.
	appAudienceInterval = 5 * time.Second
	// appAudienceBatch bounds the apps a pass sends.
	appAudienceBatch = 200
	// appAudienceReportInterval is how often the unsent changes are logged:
	// an alert reads the line, and treats an hour without one as a stopped
	// sender.
	appAudienceReportInterval = 10 * time.Minute
)

// AppAudiences sends the due apps every appAudienceInterval, until its context
// ends.
type AppAudiences struct {
	audiences appaudience.Service
}

// AppAudiencesDeps is the sender.
type AppAudiencesDeps struct {
	Audiences appaudience.Service
}

// NewAppAudiences builds the send loop.
//
//forge:root-only worker
func NewAppAudiences(d AppAudiencesDeps) (*AppAudiences, error) {
	return &AppAudiences{audiences: d.Audiences}, nil
}

// Run runs a pass, then one every appAudienceInterval, until ctx ends. Each app
// is claimed before its call, so replicas do not send one app at once.
func (a *AppAudiences) Run(ctx context.Context) error {
	ticker := time.NewTicker(appAudienceInterval)
	defer ticker.Stop()
	var reported time.Time
	for {
		err := observe.RunRoot(ctx, "worker.app_audience", func(ctx context.Context) error {
			// Reported first, so a slow pass never holds the line back.
			var reportErr error
			if time.Since(reported) >= appAudienceReportInterval {
				if reportErr = a.audiences.ReportBacklog(ctx); reportErr == nil {
					reported = time.Now()
				}
			}
			_, err := a.audiences.Converge(ctx, appAudienceBatch)
			return errors.Join(reportErr, err)
		})
		if err != nil && ctx.Err() == nil {
			logging.WarnContext(ctx, "app audience: the pass failed; the next pass retries", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// newToolPlanning is the plan, task and dependency store the planning tools
// write through.
func newToolPlanning(logger *slog.Logger, cfg *config.Config, repo orm.Context) (planning.Service, error) {
	return planning.NewInstrumented(planning.Deps{
		Logger:       logger,
		Config:       cfg,
		Plans:        store.NewPlanExtStore(repo),
		Tasks:        store.NewTaskExtStore(repo),
		Dependencies: store.NewTaskDependencyExtStore(repo),
	})
}

// coreMemory is the memory service as call_llm's core memory builder; a nil
// service stays a nil interface, so the worker injects no block.
func coreMemory(m memory.Service) handlers.CoreMemory {
	if m == nil {
		return nil
	}
	return m
}
