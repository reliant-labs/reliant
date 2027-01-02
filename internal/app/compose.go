// forge-scaffold (USER-OWNED, RECONCILED): forge writes this file once and then
// keeps only its projection in sync. It is the composition graph's wiring: one
// constructor method per node, holding the value expression for every field of
// that node's Deps. Those expressions are yours — change what fills a field
// here, and forge never touches it again.
//
// What forge reconciles on every `forge generate`:
//   - a node with no new<X> method (a service, worker, package or provider you
//     just added) gets one, each Deps field resolved BY TYPE;
//   - a Deps field a node gained gets its key added; a key whose field the
//     Deps struct no longer has is dropped;
//   - a key two nodes could fill is a generate error until you write it here.
//
// The memoized accessors these feed (g.<X>()), the roots and their lifecycle
// are generated in graph_gen.go. `forge project disown internal/app/compose.go`
// stops the reconciliation.

package app

import (
	"context"
	"fmt"
	"time"

	ulid "github.com/oklog/ulid/v2"

	"github.com/reliant-labs/reliant/internal/appaudience"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chatactivity"
	"github.com/reliant-labs/reliant/internal/chatprlinks"
	"github.com/reliant-labs/reliant/internal/cliupdate"
	"github.com/reliant-labs/reliant/internal/connectorgrant"
	"github.com/reliant-labs/reliant/internal/credentials/automationtokens"
	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/credentials/orgaccounts"
	"github.com/reliant-labs/reliant/internal/credentials/provideraccounts"
	"github.com/reliant-labs/reliant/internal/daemonmirror"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/engineadmission"
	"github.com/reliant-labs/reliant/internal/engineusage"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/machinecatalog"
	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/notify/pushchannel"
	"github.com/reliant-labs/reliant/internal/pipeline/pipelinestore"
	"github.com/reliant-labs/reliant/internal/projectappdelete"
	"github.com/reliant-labs/reliant/internal/projectfacts"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/retention"
	"github.com/reliant-labs/reliant/internal/runlog"
	"github.com/reliant-labs/reliant/internal/webhookout"
	"github.com/reliant-labs/reliant/internal/webpush"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
	"github.com/reliant-labs/reliant/internal/workflowcarry"
	"github.com/reliant-labs/reliant/internal/workflowcarry/pgcarry"
	"github.com/reliant-labs/reliant/internal/workflowcatalog"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/serverkit"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/accountpurge"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/agentruns"
	"github.com/reliant-labs/reliant/internal/approvalclose"
	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/daemonevents"
	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/daemonstate"
	"github.com/reliant-labs/reliant/internal/egresslimit"
	"github.com/reliant-labs/reliant/internal/endusers"
	"github.com/reliant-labs/reliant/internal/featuregate"
	grpcserver "github.com/reliant-labs/reliant/internal/grpc"
	"github.com/reliant-labs/reliant/internal/handlers/account"
	"github.com/reliant-labs/reliant/internal/handlers/approval"
	"github.com/reliant-labs/reliant/internal/handlers/attachment"
	"github.com/reliant-labs/reliant/internal/handlers/automation_takeover"
	"github.com/reliant-labs/reliant/internal/handlers/background"
	"github.com/reliant-labs/reliant/internal/handlers/catalog"
	"github.com/reliant-labs/reliant/internal/handlers/change_attribution"
	"github.com/reliant-labs/reliant/internal/handlers/chat"
	"github.com/reliant-labs/reliant/internal/handlers/chat_trace"
	"github.com/reliant-labs/reliant/internal/handlers/connection"
	"github.com/reliant-labs/reliant/internal/handlers/connector"
	"github.com/reliant-labs/reliant/internal/handlers/coverage_source"
	"github.com/reliant-labs/reliant/internal/handlers/daemon"
	"github.com/reliant-labs/reliant/internal/handlers/daemon_registry"
	"github.com/reliant-labs/reliant/internal/handlers/engine_approval"
	"github.com/reliant-labs/reliant/internal/handlers/engine_end_user"
	"github.com/reliant-labs/reliant/internal/handlers/engine_run"
	"github.com/reliant-labs/reliant/internal/handlers/engine_usage"
	"github.com/reliant-labs/reliant/internal/handlers/engine_webhook_endpoint"
	"github.com/reliant-labs/reliant/internal/handlers/engine_workflow"
	"github.com/reliant-labs/reliant/internal/handlers/file_system"
	"github.com/reliant-labs/reliant/internal/handlers/forge"
	svcGtm "github.com/reliant-labs/reliant/internal/handlers/gtm"
	"github.com/reliant-labs/reliant/internal/handlers/inbox"
	"github.com/reliant-labs/reliant/internal/handlers/light_tool"
	"github.com/reliant-labs/reliant/internal/handlers/mcp"
	"github.com/reliant-labs/reliant/internal/handlers/memories"
	"github.com/reliant-labs/reliant/internal/handlers/message"
	"github.com/reliant-labs/reliant/internal/handlers/model_endpoint"
	"github.com/reliant-labs/reliant/internal/handlers/notification"
	"github.com/reliant-labs/reliant/internal/handlers/org_policy_impact"
	"github.com/reliant-labs/reliant/internal/handlers/org_provider_account"
	"github.com/reliant-labs/reliant/internal/handlers/org_usage"
	"github.com/reliant-labs/reliant/internal/handlers/package_commands"
	"github.com/reliant-labs/reliant/internal/handlers/pipeline"
	"github.com/reliant-labs/reliant/internal/handlers/plan"
	"github.com/reliant-labs/reliant/internal/handlers/preset"
	"github.com/reliant-labs/reliant/internal/handlers/project"
	"github.com/reliant-labs/reliant/internal/handlers/project_group"
	"github.com/reliant-labs/reliant/internal/handlers/provider_account"
	"github.com/reliant-labs/reliant/internal/handlers/pull_request_record"
	"github.com/reliant-labs/reliant/internal/handlers/push"
	"github.com/reliant-labs/reliant/internal/handlers/question"
	"github.com/reliant-labs/reliant/internal/handlers/repo"
	"github.com/reliant-labs/reliant/internal/handlers/run"
	"github.com/reliant-labs/reliant/internal/handlers/scenario"
	"github.com/reliant-labs/reliant/internal/handlers/secret_exec"
	"github.com/reliant-labs/reliant/internal/handlers/settings"
	"github.com/reliant-labs/reliant/internal/handlers/sharing"
	streaminghandler "github.com/reliant-labs/reliant/internal/handlers/streaming"
	"github.com/reliant-labs/reliant/internal/handlers/system"
	"github.com/reliant-labs/reliant/internal/handlers/task"
	"github.com/reliant-labs/reliant/internal/handlers/terminal"
	"github.com/reliant-labs/reliant/internal/handlers/token"
	"github.com/reliant-labs/reliant/internal/handlers/tool_call"
	"github.com/reliant-labs/reliant/internal/handlers/tools_daemon"
	"github.com/reliant-labs/reliant/internal/handlers/trigger"
	"github.com/reliant-labs/reliant/internal/handlers/usage"
	"github.com/reliant-labs/reliant/internal/handlers/wait"
	svcWork "github.com/reliant-labs/reliant/internal/handlers/work"
	workflowhandler "github.com/reliant-labs/reliant/internal/handlers/workflow"
	"github.com/reliant-labs/reliant/internal/handlers/worktree"
	"github.com/reliant-labs/reliant/internal/handlers/worktree_reclaim"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/ghaccess"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/inputoptions"
	"github.com/reliant-labs/reliant/internal/integrations/linearaccess"
	"github.com/reliant-labs/reliant/internal/integrations/webhook"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/llm/accountlimits"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/drivers/antigravity"
	"github.com/reliant-labs/reliant/internal/llm/drivers/claude"
	"github.com/reliant-labs/reliant/internal/llm/drivers/codex"
	"github.com/reliant-labs/reliant/internal/llm/drivers/copilot"
	"github.com/reliant-labs/reliant/internal/llm/drivers/local"
	"github.com/reliant-labs/reliant/internal/llm/keyvalidate"
	"github.com/reliant-labs/reliant/internal/llm/providerusage"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/llmusage"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/notify/slackchannel"
	"github.com/reliant-labs/reliant/internal/orgfeatures"
	"github.com/reliant-labs/reliant/internal/orgmove"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/previewtunnel"
	"github.com/reliant-labs/reliant/internal/privacy"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	reliantconfig "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/projectgroups"
	"github.com/reliant-labs/reliant/internal/projectpurge"
	"github.com/reliant-labs/reliant/internal/providerbackoff"
	"github.com/reliant-labs/reliant/internal/publichealth"
	"github.com/reliant-labs/reliant/internal/queueddelivery"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runlimit"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/seatmatch"
	"github.com/reliant-labs/reliant/internal/secretexec"
	"github.com/reliant-labs/reliant/internal/servergateway"
	"github.com/reliant-labs/reliant/internal/signedin"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/claimcheck"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/triggerowner"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/triggers/recorddue"
	"github.com/reliant-labs/reliant/internal/triggers/workflowevent"
	"github.com/reliant-labs/reliant/internal/vault"
	"github.com/reliant-labs/reliant/internal/waits/ghread"
	waitscanner "github.com/reliant-labs/reliant/internal/waits/scanner"
	webhookdelivery "github.com/reliant-labs/reliant/internal/webhookout/delivery"
	"github.com/reliant-labs/reliant/internal/webhookout/sender"
	"github.com/reliant-labs/reliant/internal/workersetup"
	v2workflow "github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	"github.com/reliant-labs/reliant/internal/workflowcheck"
	"github.com/reliant-labs/reliant/internal/workflowdrafts"
	"github.com/reliant-labs/reliant/internal/worktreesweep"
)

func (g *Graph) newDBPools() (*DBPools, error) {
	return NewDBPools(DBPoolsDeps{
		Database: g.DatabaseConfig,
		DataDir:  g.ServerProcessConfig.GetDataDir(),
	})
}

func (g *Graph) newNATSConn() (*NATSConn, error) {
	return NewNATSConn(NATSConnDeps{
		Ctx:  g.Ctx,
		NATS: g.ServerProcessConfig.GetNats(),
	})
}

func (g *Graph) newJetStream() (jetstream.JetStream, error) {
	return NewJetStream(JetStreamDeps{
		NATS: g.NATSConn(),
	})
}

func (g *Graph) newUserUpdateHub() (*UserUpdateHub, error) {
	return NewUserUpdateHub(UserUpdateHubDeps{
		NATS: g.NATSConn(),
	})
}

func (g *Graph) newTokenAuthority() (tokenauthority.Authority, error) {
	return NewTokenAuthority(TokenAuthorityDeps{
		ControlPlane: g.ServerProcessConfig.GetControlPlane(),
		DB:           g.ORM(),
	})
}

func (g *Graph) newOrgResolver() (*orgs.Resolver, error) {
	return NewOrgResolver(OrgResolverDeps{
		Authority: g.TokenAuthority(),
	})
}

func (g *Graph) newOrgPolicyWatcher() (*OrgPolicyWatcher, error) {
	return NewOrgPolicyWatcher(OrgPolicyWatcherDeps{
		Policies: g.OrgPolicyResolver(),
		DB:       g.ORM(),
		Backoff:  g.Providerbackoff(),
		Temporal: g.TemporalClient(),
	})
}

func (g *Graph) newOrgPolicyResolver() (*orgpolicy.Resolver, error) {
	return NewOrgPolicyResolver(OrgPolicyResolverDeps{
		Authority:   g.TokenAuthority(),
		Enforcement: g.ServerProcessConfig.GetOrgPolicyEnforcement(),
	})
}

func (g *Graph) newTLSFiles() (*TLSFiles, error) {
	return NewTLSFiles(TLSFilesDeps{
		TLS:     g.ServerProcessConfig.GetTls(),
		DataDir: g.ServerProcessConfig.GetDataDir(),
	})
}

func (g *Graph) newPprof() (*serverkit.Pprof, error) {
	return NewPprof(PprofDeps{
		ServerCfg: g.ServerCfg,
		Logger:    g.Log,
	})
}

func (g *Graph) newToolsDaemon() (*tools_daemon.Service, error) {
	return tools_daemon.New(tools_daemon.Deps{
		Refetch:         chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
		Logger:          g.Log,
		Config:          g.Cfg,
		Repo:            rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		Projects:        store.NewProjectExtStore(g.ORM()),
		Access:          g.Projectaccess(),
		Installs:        store.NewProjectDaemonExtStore(g.ORM()),
		Catalogs:        machinecatalog.NewFromORM(g.ORM(), g.ORM()),
		Attachments:     store.NewDaemonAttachmentExtStore(g.ORM()),
		Samples:         store.NewMachineSampleExtStore(g.ORM()),
		Drives:          store.NewMachineDriveReportExtStore(g.ORM()),
		DeletedChats:    store.NewChatExtStore(g.ORM()),
		LocalModels:     store.NewDaemonExtStore(g.ORM()),
		Checkouts:       store.NewProjectDaemonDetachmentExtStore(g.ORM()),
		Dismissals:      store.NewProjectPathDismissalExtStore(g.ORM()),
		Pools:           store.NewMachinePoolExtStore(g.ORM()),
		UserUpdateHub:   g.UserUpdateHub(),
		StatePublisher:  g.DaemonStatePublisher(),
		ResultPublisher: g.ToolResultPublisher(),
		MachineStats:    machineStatsSelection(g.GatewayConfig),
		ClientVersions:  g.ServerProcessConfig.GetClientVersions(),
		Releases:        cliupdate.NewLatestCache(cliupdate.LatestOptions{Logger: g.Log}),
		Memories:        g.Memory(),
		TraceRelay:      daemonTraceRelay(),
		PreviewTunnels:  g.PreviewTunnels(),
	})
}

func (g *Graph) newPreviewTunnels() (*previewtunnel.Registry, error) {
	return NewPreviewTunnels(PreviewTunnelsDeps{
		Gateway: g.GatewayConfig,
		NATS:    g.NATSConn(),
	})
}

func (g *Graph) newPreviewTunnelListener() (*previewtunnel.Listener, error) {
	return NewPreviewTunnelListener(PreviewTunnelListenerDeps{
		Gateway: g.GatewayConfig,
		Tunnels: g.PreviewTunnels(),
	})
}

func (g *Graph) newDaemonAuth() (*grpcserver.DaemonAuth, error) {
	return NewDaemonAuth(DaemonAuthDeps{
		Tokens: g.TokenAuthority(),
	})
}

func (g *Graph) newDaemonChain() (*grpcserver.DaemonChain, error) {
	return NewDaemonChain(DaemonChainDeps{
		Auth:   g.DaemonAuth(),
		Logger: g.Log,
	})
}

func (g *Graph) newDaemonListener() (*grpcserver.DaemonListener, error) {
	// The public /healthz answers from the process's readiness: its probe
	// surface's /readyz, asked in process. Its parts, not g.Probes itself:
	// a node handed g.Probes reads to forge as the one serving the probes.
	var readiness publichealth.Check
	if g.Probes != nil {
		readiness = publichealth.ReadinessCheck(g.Probes.Drainer, g.Probes.ReadyChecks)
	}
	return NewDaemonListener(DaemonListenerDeps{
		Gateway: g.GatewayConfig,
		TLS:     g.TLSFiles(),
		Chain:   g.DaemonChain(),
		Routes:  g.DaemonRoutes(),
		Logger:  g.Log,
		// Every request's context carries membership (authz).
		Membership: g.OrgResolver(),
		// ... and the org policy resolver beside it (orgpolicy).
		Policies:  g.OrgPolicyResolver(),
		Readiness: readiness,
	})
}

func (g *Graph) newDaemonStatePublisher() (*daemonstate.Publisher, error) {
	return NewDaemonStatePublisher(DaemonStatePublisherDeps{
		NATS: g.NATSConn(),
	})
}

func (g *Graph) newToolResultPublisher() (*toolexec.ToolResultPublisher, error) {
	return NewToolResultPublisher(ToolResultPublisherDeps{
		NATS: g.NATSConn(),
	})
}

func (g *Graph) newToolsDaemonSweeper() (*ToolsDaemonSweeper, error) {
	return NewToolsDaemonSweeper(ToolsDaemonSweeperDeps{
		ToolsDaemon: g.ToolsDaemon(),
	})
}

func (g *Graph) newStateDerivation() (*StateDerivation, error) {
	return NewStateDerivation(StateDerivationDeps{
		NATS:        g.NATSConn(),
		ToolsDaemon: g.ToolsDaemon(),
		DB:          g.ORM(),
		Mirror:      g.Daemonmirror(),
	})
}

func (g *Graph) newToolBridge() (*ToolBridge, error) {
	return NewToolBridge(ToolBridgeDeps{
		NATS:        g.NATSConn(),
		JetStream:   g.JetStream(),
		ToolsDaemon: g.ToolsDaemon(),
	})
}

func (g *Graph) newDaemonEventPublisher() (*daemonevents.Publisher, error) {
	return NewDaemonEventPublisher(DaemonEventPublisherDeps{
		Ctx:       g.Ctx,
		NATS:      g.NATSConn(),
		JetStream: g.JetStream(),
	})
}

func (g *Graph) newConnectionListeners() (*ConnectionListeners, error) {
	return NewConnectionListeners(ConnectionListenersDeps{
		NATS:        g.NATSConn(),
		ToolsDaemon: g.ToolsDaemon(),
		Bridge:      g.ToolBridge(),
		Events:      g.DaemonEventPublisher(),
	})
}

func (g *Graph) newDisconnectSubscriber() (*DisconnectSubscriber, error) {
	return NewDisconnectSubscriber(DisconnectSubscriberDeps{
		NATS:        g.NATSConn(),
		ToolsDaemon: g.ToolsDaemon(),
		States:      g.DaemonStatePublisher(),
	})
}

func (g *Graph) newDaemonConnector() (*servergateway.DaemonConnector, error) {
	return NewDaemonConnector(DaemonConnectorDeps{
		ToolsDaemon: g.ToolsDaemon(),
		Events:      g.DaemonEventPublisher(),
	})
}

func (g *Graph) newManagedReconciler() (*ManagedReconciler, error) {
	return NewManagedReconciler(ManagedReconcilerDeps{
		JetStream: g.JetStream(),
		Connector: g.DaemonConnector(),
	})
}

// newFlowHealth serves /flow-health on the root's probe surface, beside
// /health and /ready.
func (g *Graph) newFlowHealth() (*FlowHealth, error) {
	fh, err := NewFlowHealth(FlowHealthDeps{
		ToolsDaemon: g.ToolsDaemon(),
		DB:          g.ORM(),
	})
	if err != nil {
		return nil, err
	}
	if g.Probes != nil {
		if err := g.Probes.Handle("/flow-health", fh.Handler); err != nil {
			return nil, fmt.Errorf("flow health: %w", err)
		}
	}
	return fh, nil
}

// newCatalog constructs the catalog handler (internal/handlers/catalog).
func (g *Graph) newCatalog() (*catalog.Service, error) {
	return catalog.New(catalog.Deps{
		Logger:             g.Log,
		Config:             g.Cfg,
		Tools:              g.APIToolsFactory(),
		TagPrefs:           rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		LocalModels:        local.NewRepoDirectory(rowreads.Of(g.ORM()), store.NewModelEndpointExtStore(g.ORM())),
		Search:             g.APICatalogSearch(),
		InputOptions:       g.InputOptions(),
		IntegrationMethods: catalog.IntegrationMethodsFrom(g.APIConnections().Service),
		Orgs:               g.OrgResolver(),
		Gate:               g.FeatureGate(),
	})
}

// newDaemon constructs the daemon handler (internal/handlers/daemon).
func (g *Graph) newDaemon() (*daemon.Service, error) {
	return daemon.New(daemon.Deps{
		Logger: g.Log,
		Config: g.Cfg,
		Router: g.APIDaemonRouter().NATSDaemonRouter,
	})
}

// newSystem constructs the system handler (internal/handlers/system).
func (g *Graph) newSystem() (*system.Service, error) {
	return system.New(system.Deps{
		Logger:         g.Log,
		Config:         g.Cfg,
		Repo:           g.DBPools(),
		Temporal:       g.TemporalClient().Client,
		NATSConnected:  g.NATSConn().Conn.IsConnected,
		StreamingHub:   g.StreamingHub().Hub,
		OAuthProvider:  g.APISettings().OAuthProvider,
		ClientVersions: g.ServerProcessConfig.GetClientVersions(),
	})
}

func (g *Graph) newDebugServer() (*DebugServer, error) {
	return NewDebugServer(DebugServerDeps{
		Port: g.WorkerConfig.GetPprofPort(),
	})
}

func (g *Graph) newIntegrationSettings() (*IntegrationSettings, error) {
	return NewIntegrationSettings(IntegrationSettingsDeps{
		Integrations: g.ServerProcessConfig.GetIntegrations(),
	})
}

func (g *Graph) newProcessSettings() (*ProcessSettings, error) {
	return NewProcessSettings(ProcessSettingsDeps{
		LLM:          g.ServerProcessConfig.GetLlm(),
		Preview:      g.ServerProcessConfig.GetPreview(),
		Integrations: g.IntegrationSettings(),
	})
}

func (g *Graph) newProcessRuntime() (*ProcessRuntime, error) {
	return NewProcessRuntime(ProcessRuntimeDeps{
		Settings:         g.ProcessSettings(),
		ControlPlane:     g.ServerProcessConfig.GetControlPlane(),
		Network:          g.ServerProcessConfig.GetNetwork(),
		Analytics:        g.ServerProcessConfig.GetAnalytics(),
		DB:               g.ORM(),
		ProviderAccounts: g.CredentialsProvideraccounts(),
		Locks:            g.Locks(),
		Privacy:          g.Privacy(),
	})
}

func (g *Graph) newPayloadStore() (*claimcheck.PostgresStore, error) {
	return NewPayloadStore(PayloadStoreDeps{
		DB: g.ORM(),
	})
}

func (g *Graph) newTemporalClient() (*TemporalClient, error) {
	return NewTemporalClient(TemporalClientDeps{
		Ctx:          g.Ctx,
		Temporal:     g.ServerProcessConfig.GetTemporal(),
		PayloadStore: g.PayloadStore(),
		NATS:         g.NATSConn(),
	})
}

func (g *Graph) newStreamingHub() (*StreamingHub, error) {
	return NewStreamingHub(StreamingHubDeps{
		Ctx:    g.Ctx,
		NATS:   g.NATSConn(),
		Server: g.ServerProcessConfig.GetNats(),
		Driver: g.ServerProcessConfig.GetStreamingDriver(),
	})
}

func (g *Graph) newChatUpdateHub() (*ChatUpdateHub, error) {
	return NewChatUpdateHub(ChatUpdateHubDeps{
		NATS: g.NATSConn(),
	})
}

func (g *Graph) newUpdatePublisher() (core.UpdatePublisher, error) {
	return NewUpdatePublisher(UpdatePublisherDeps{
		Users: g.UserUpdateHub(),
		Chats: g.ChatUpdateHub(),
	})
}

func (g *Graph) newVault() (vault.Service, error) {
	return NewVault(VaultDeps{
		Ctx:          g.Ctx,
		ControlPlane: g.ServerProcessConfig.GetControlPlane(),
		DataDir:      g.ServerProcessConfig.GetDataDir(),
		Integrations: g.IntegrationSettings(),
		DB:           g.ORM(),
	})
}

func (g *Graph) newPauseService() (*v2workflow.PauseService, error) {
	return NewPauseService(PauseServiceDeps{
		Temporal:  g.TemporalClient(),
		DB:        g.ORM(),
		Updates:   chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
		Publisher: g.UpdatePublisher(),
	})
}

func (g *Graph) newTriggerPollers() (*webhook.Registry, error) {
	return NewTriggerPollers(TriggerPollersDeps{
		Integrations: g.IntegrationSettings(),
	})
}

func (g *Graph) newWorkerDaemonRouter() (*WorkerDaemonRouter, error) {
	return NewWorkerDaemonRouter(WorkerDaemonRouterDeps{
		NATS:             g.NATSConn(),
		ControlPlane:     g.ServerProcessConfig.GetControlPlane(),
		DB:               g.ORM(),
		AutomationTokens: g.CredentialsAutomationtokens(),
	})
}

func (g *Graph) newWorkerIntegrationCredentials() (*WorkerIntegrationCredentials, error) {
	return NewWorkerIntegrationCredentials(WorkerIntegrationCredentialsDeps{
		ConnectionVault: g.CredentialsConnectionvault(),
		Vault:           g.Vault(),
		Integrations:    g.IntegrationSettings(),
		ControlPlane:    g.ServerProcessConfig.GetControlPlane(),
		DB:              g.ORM(),
	})
}

func (g *Graph) newWorkerCatalogSearch() (*WorkerCatalogSearch, error) {
	return NewWorkerCatalogSearch(WorkerCatalogSearchDeps{
		ConnectionVault: g.CredentialsConnectionvault(),
		Credentials:     g.WorkerIntegrationCredentials(),
		DB:              g.ORM(),
	})
}

func (g *Graph) newStoredConfigProvider() (*reliantconfig.StoredConfigProvider, error) {
	return NewStoredConfigProvider(StoredConfigProviderDeps{
		DB: g.ORM(),
	})
}

func (g *Graph) newRunLifecycle() (*runs.Service, error) {
	return NewRunLifecycle(RunLifecycleDeps{
		Temporal:  g.TemporalClient(),
		Pause:     g.PauseService(),
		DB:        g.ORM(),
		Locks:     g.Locks(),
		Backoff:   g.Providerbackoff(),
		Publisher: g.UpdatePublisher(),
	})
}

func (g *Graph) newRunLauncher() (*launch.Launcher, error) {
	return NewRunLauncher(RunLauncherDeps{
		CatalogPins: g.WorkflowCatalogpin(),
		Temporal:    g.TemporalClient(),
		Runs:        g.RunLifecycle(),
		DB:          g.ORM(),
		Locks:       g.Locks(),
		Router:      g.WorkerDaemonRouter(),
		Projects:    g.Projectaccess(),
		Writer:      g.Messagewrite(),
		Publisher:   g.UpdatePublisher(),
	})
}

func (g *Graph) newWorkerChat() (*WorkerChat, error) {
	return NewWorkerChat(WorkerChatDeps{
		CatalogPins: g.WorkflowCatalogpin(),
		Logger:      g.Log,
		Config:      g.Cfg,
		Temporal:    g.TemporalClient(),
		Pause:       g.PauseService(),
		Router:      g.WorkerDaemonRouter(),
		DB:          g.ORM(),
		Locks:       g.Locks(),
		Projects:    g.Projectaccess(),
		Updates:     chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
		Backoff:     g.Providerbackoff(),
		Writer:      g.Messagewrite(),
		Publisher:   g.UpdatePublisher(),
	})
}

func (g *Graph) newWorkerRun() (*WorkerRun, error) {
	return NewWorkerRun(WorkerRunDeps{
		Logger:    g.Log,
		Config:    g.Cfg,
		Chats:     g.WorkerChat(),
		DB:        g.ORM(),
		Publisher: g.UpdatePublisher(),
	})
}

func (g *Graph) newAgentRuns() (*agentruns.Runs, error) {
	return NewAgentRuns(AgentRunsDeps{
		Launcher:  g.RunLauncher(),
		Runs:      g.WorkerRun(),
		DB:        g.ORM(),
		Publisher: g.UpdatePublisher(),
	})
}

func (g *Graph) newWorkerTrigger() (*WorkerTrigger, error) {
	return NewWorkerTrigger(WorkerTriggerDeps{
		CatalogPins:     g.WorkflowCatalogpin(),
		ConnectionVault: g.CredentialsConnectionvault(),
		Logger:          g.Log,
		Config:          g.Cfg,
		Temporal:        g.TemporalClient(),
		Vault:           g.Vault(),
		Pollers:         g.TriggerPollers(),
		Integrations:    g.IntegrationSettings(),
		DB:              g.ORM(),
		ControlPlane:    g.ServerProcessConfig.GetControlPlane(),
		AutomationKeys:  g.CredentialsAutomationtokens(),
		Owners:          g.Triggerowner(),
		Gate:            g.FeatureGate(),
		Publisher:       g.UpdatePublisher(),
		Alerting:        g.TriggerAlerting(),
	})
}

func (g *Graph) newWorkerToolsFactory() (*WorkerToolsFactory, error) {
	return NewWorkerToolsFactory(WorkerToolsFactoryDeps{
		CatalogPins:            g.WorkflowCatalogpin(),
		Updates:                chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
		ConnectionVault:        g.CredentialsConnectionvault(),
		Network:                g.ServerProcessConfig.GetNetwork(),
		Integrations:           g.ServerProcessConfig.GetIntegrations(),
		Temporal:               g.TemporalClient(),
		AgentRuns:              g.AgentRuns(),
		Triggers:               g.WorkerTrigger(),
		Credentials:            g.WorkerIntegrationCredentials(),
		WriteLedger:            g.IntegrationsWriteledger(),
		CatalogSearch:          g.WorkerCatalogSearch(),
		Router:                 g.WorkerDaemonRouter(),
		DB:                     g.ORM(),
		Membership:             g.OrgResolver(),
		Logger:                 g.Log,
		Config:                 g.Cfg,
		Backoff:                g.Providerbackoff(),
		ChangeController:       g.ChangeController(),
		StatusNoticeController: g.StatusNoticeController(),
		MachineController:      g.MachineController(),
		WorkflowDrafts:         g.Workflowdrafts(),
		GTM:                    g.WorkerGtmDomain(),
		Memory:                 g.Memory(),
		SecretLister:           g.SecretLister(),
		SecretExecResolver:     g.SecretExecResolver(),
		ControlPlane:           g.ServerProcessConfig.GetControlPlane(),
		Publisher:              g.UpdatePublisher(),
		WaitGitHub:             g.WaitReader(),
		WaitLimits:             WaitLimits(g.WorkerConfig),
		Work:                   g.WorkDomain(),
	})
}

func (g *Graph) newMachineController() (tools.MachineController, error) {
	return NewMachineController(MachineControllerDeps{
		DB:        g.ORM(),
		Router:    g.WorkerDaemonRouter(),
		Mirror:    g.Daemonmirror(),
		Logger:    g.Log,
		Config:    g.Cfg,
		Publisher: g.UpdatePublisher(),
	})
}

func (g *Graph) newOrgMoves() (orgmove.Service, error) {
	return NewOrgMoves(OrgMovesDeps{
		DB:           g.ORM(),
		Router:       g.WorkerDaemonRouter(),
		ControlPlane: g.ServerProcessConfig.GetControlPlane(),
		Triggers:     g.WorkerTrigger(),
		Membership:   g.OrgResolver(),
		Updates:      chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
	})
}

func (g *Graph) newRemoteExecutor() (*toolexec.RemoteExecutor, error) {
	return NewRemoteExecutor(RemoteExecutorDeps{
		Router: g.WorkerDaemonRouter(),
		Tools:  g.WorkerToolsFactory(),
		// Read here, not in the provider, so the worker root's config reach
		// names them (internal/config Roots).
		Egress: egresslimit.Limits{
			Replicas:          int(g.WorkerConfig.GetEgressReplicas()),
			UserPerMinute:     int(g.WorkerConfig.GetEgressUserPerMinute()),
			UserBurst:         int(g.WorkerConfig.GetEgressUserBurst()),
			UserRateMaxWait:   egresslimit.ServerUserRateMaxWait,
			UserMaxConcurrent: int(g.WorkerConfig.GetEgressUserMaxConcurrent()),
			HostMaxConcurrent: int(g.WorkerConfig.GetEgressHostMaxConcurrent()),
			TurnMaxParallel:   int(g.WorkerConfig.GetEgressTurnMaxParallel()),
		},
	})
}

func (g *Graph) newAccountRecorder() (*AccountRecorder, error) {
	return NewAccountRecorder(AccountRecorderDeps{
		Accounts: g.CredentialsProvideraccounts(),
	})
}

func (g *Graph) newTemporalWorker() (*workersetup.Worker, error) {
	return NewTemporalWorker(TemporalWorkerDeps{
		CatalogPins:        g.WorkflowCatalogpin(),
		Checks:             g.RecordOnlyChecks(),
		Carries:            g.Workflowcarry(),
		ConnectionVault:    g.CredentialsConnectionvault(),
		Updates:            chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
		TransitionMessages: g.Messagewrite(),
		ProviderAccounts:   g.CredentialsProvideraccounts(),
		OrgAccounts:        g.CredentialsOrgaccounts(),
		Temporal:           g.TemporalClient(),
		Streaming:          g.StreamingHub(),
		Tools:              g.WorkerToolsFactory(),
		Executor:           g.RemoteExecutor(),
		Router:             g.WorkerDaemonRouter(),
		ConfigProvider:     g.StoredConfigProvider(),
		Launcher:           g.RunLauncher(),
		Runs:               g.RunLifecycle(),
		Credentials:        g.WorkerIntegrationCredentials(),
		WriteLedger:        g.IntegrationsWriteledger(),
		PRLinks:            g.Chatprlinks(),
		Pollers:            g.TriggerPollers(),
		ControlPlane:       g.ServerProcessConfig.GetControlPlane(),
		Network:            g.ServerProcessConfig.GetNetwork(),
		Pipeline:           g.ServerProcessConfig.GetPipeline(),
		Recorder:           g.AccountRecorder(),
		DB:                 g.ORM(),
		Vault:              g.Vault(),
		// Read here, not in workersetup, so the worker root's config reach
		// names them (internal/config Roots).
		WorkflowTaskSlots:   g.WorkerConfig.GetMaxConcurrentWorkflowTasks(),
		WorkflowTaskPollers: g.WorkerConfig.GetWorkflowTaskPollers(),
		Worker:              g.WorkerConfig,
		NATS:                g.NATSConn(),
		// Every activity's context carries membership (authz).
		Membership: g.OrgResolver(),
		// ... and the org policy resolver beside it (orgpolicy).
		Policies: g.OrgPolicyResolver(),
		// ... and the feature gate call_llm decides gated tools with.
		Gate:     g.FeatureGate(),
		OrgMoves: g.OrgMoves(),
		// ... and the memory store call_llm reads its core memory block from,
		// which also binds the memory group's server actions (the daily
		// brief's consolidation step).
		Memory: g.Memory(),
		// ... and the token authority whose grants say which orgs' runs
		// are metered as Engine runs.
		Authority: g.TokenAuthority(),
		// ... and the webhook delivery activities' one outbound boundary.
		WebhookSender: g.WebhookoutSender(),
		Publisher:     g.UpdatePublisher(),
	})
}

func (g *Graph) newWorkflowEventRelay() (*workflowevent.Relay, error) {
	return NewWorkflowEventRelay(WorkflowEventRelayDeps{
		Temporal: g.TemporalClient(),
		DB:       g.ORM(),
	})
}

func (g *Graph) newWebhookRelay() (*webhookdelivery.Relay, error) {
	return NewWebhookRelay(WebhookRelayDeps{
		Temporal: g.TemporalClient(),
		DB:       g.ORM(),
	})
}

func (g *Graph) newTriggerDeliveryRelay() (*TriggerDeliveryRelay, error) {
	return NewTriggerDeliveryRelay(TriggerDeliveryRelayDeps{
		CatalogPins:     g.WorkflowCatalogpin(),
		ConnectionVault: g.CredentialsConnectionvault(),
		DB:              g.ORM(), Temporal: g.TemporalClient(), Integrations: g.IntegrationSettings(),
		Membership: g.OrgResolver(), Policies: g.OrgPolicyResolver(),
		Pipeline:     g.ServerProcessConfig.GetPipeline(),
		ControlPlane: g.ServerProcessConfig.GetControlPlane(),
		Publisher:    g.UpdatePublisher(),
	})
}

func (g *Graph) newRecordDueScanner() (recorddue.Service, error) {
	return NewRecordDueScanner(RecordDueScannerDeps{
		CatalogPins: g.WorkflowCatalogpin(),
		DB:          g.ORM(), Temporal: g.TemporalClient(), Pipeline: g.ServerProcessConfig.GetPipeline(),
		Membership: g.OrgResolver(), Policies: g.OrgPolicyResolver(),
		Publisher: g.UpdatePublisher(),
	})
}

func (g *Graph) newWaitReader() (*ghread.Reader, error) {
	return NewWaitReader(WaitReaderDeps{
		ConnectionVault: g.CredentialsConnectionvault(),
		Vault:           g.Vault(),
		ControlPlane:    g.ServerProcessConfig.GetControlPlane(),
		Integrations:    g.IntegrationSettings(),
		DB:              g.ORM(),
	})
}

func (g *Graph) newWaitScanner() (waitscanner.Service, error) {
	return NewWaitScanner(WaitScannerDeps{
		DB: g.ORM(), GitHub: g.WaitReader(), Chats: g.WorkerChat(),
		Membership: g.OrgResolver(), Policies: g.OrgPolicyResolver(),
		ControlPlane: g.InternalControlPlane(),
	})
}

func (g *Graph) newMergeQueue() (*MergeQueue, error) {
	return NewMergeQueue(MergeQueueDeps{
		DB:     g.ORM(),
		Router: g.WorkerDaemonRouter(),
		// Read here, not in the provider, so the worker root's config reach
		// names them (internal/config Roots).
		Pipeline:     g.ServerProcessConfig.GetPipeline(),
		ControlPlane: g.ServerProcessConfig.GetControlPlane(),
		Publisher:    g.UpdatePublisher(),
		Locks:        g.DBLocks(),
	})
}

func (g *Graph) newPipelineConfigRefresh() (*PipelineConfigRefresh, error) {
	return NewPipelineConfigRefresh(PipelineConfigRefreshDeps{
		DB:       g.ORM(),
		Router:   g.WorkerDaemonRouter(),
		Pipeline: g.ServerProcessConfig.GetPipeline(),
	})
}

func (g *Graph) newAccountUsagePoller() (*accountlimits.Poller, error) {
	return NewAccountUsagePoller(AccountUsagePollerDeps{
		DB:       g.ORM(),
		Accounts: g.CredentialsProvideraccounts(),
		Temporal: g.TemporalClient(),
		Backoff:  g.Providerbackoff(),
	})
}

func (g *Graph) newWriteLedgerPrune() (*WriteLedgerPrune, error) {
	return NewWriteLedgerPrune(WriteLedgerPruneDeps{
		Ledger: g.IntegrationsWriteledger(),
		DB:     g.ORM(),
	})
}

func (g *Graph) newProjectPurge() (*ProjectPurge, error) {
	return NewProjectPurge(ProjectPurgeDeps{Purges: g.Projectpurge()})
}

func (g *Graph) newProjectAppDeletions() (*ProjectAppDeletions, error) {
	return NewProjectAppDeletions(ProjectAppDeletionsDeps{Deletions: g.Projectappdelete()})
}

func (g *Graph) newAppAudiences() (*AppAudiences, error) {
	return NewAppAudiences(AppAudiencesDeps{Audiences: g.Appaudience()})
}

func (g *Graph) newLedgerRetention() (*LedgerRetention, error) {
	return NewLedgerRetention(LedgerRetentionDeps{
		Retention:              g.Retention(),
		Turns:                  store.NewLedgerRetentionTurnExtStore(g.ORM()),
		RowsPerHour:            int(g.WorkerConfig.GetLedgerRetentionRowsPerHour()),
		ChatUpdateRetention:    g.WorkerConfig.GetChatUpdateRetention().AsDuration(),
		StepExecutionRetention: g.WorkerConfig.GetStepExecutionRetention().AsDuration(),
		ObservationRetention:   g.WorkerConfig.GetNodeObservationRetention().AsDuration(),
		StartDelay:             g.WorkerConfig.GetLedgerRetentionStartDelay().AsDuration(),
	})
}

func (g *Graph) newMachineMonitor() (*MachineMonitor, error) {
	return NewMachineMonitor(MachineMonitorDeps{
		DB:      g.ORM(),
		Updates: g.UpdatePublisher(),
		Locks:   g.DBLocks(),
	})
}

func (g *Graph) newRunRetention() (*RunRetention, error) {
	return NewRunRetention(RunRetentionDeps{
		Retention:            g.Retention(),
		RunEventLogRetention: g.WorkerConfig.GetRunEventLogRetention().AsDuration(),
	})
}

// newRetention constructs the ledger and run retention passes over the
// generated stores.
func (g *Graph) newRetention() (retention.Service, error) {
	o := g.ORM()
	return retention.New(retention.Deps{
		ChatUpdates:  store.NewChatUpdateExtStore(o),
		Steps:        store.NewStepExecutionExtStore(o),
		Observations: store.NewNodeObservationExtStore(o),
		Cursors:      store.NewLedgerRetentionCursorExtStore(o),
		RunLogs:      store.NewRunEventLogExtStore(o),
		StartKeys:    store.NewRunStartKeyExtStore(o),
	})
}

// newDaemonRoutes constructs the daemon-audience route set (routes_gen.go).
func (g *Graph) newDaemonRoutes() (*DaemonRoutes, error) {
	return NewDaemonRoutes(DaemonRoutesDeps{
		ToolsDaemon: g.ToolsDaemon(),
		Logger:      g.Log,
		Options:     MountOptions{}, // per-service mountkit options on top of the listener's chain — yours
	})
}

// The api root (roots_api.go): its providers (providers_api.go), then its 35
// user-audience handlers, each Deps value what the api-server has always
// handed it. A Router is always the api's own (g.APIDaemonRouter()), spelled
// out: the worker's router is a type of its own, and never the api's.

func (g *Graph) newAPISettings() (*APISettings, error) {
	return NewAPISettings(APISettingsDeps{
		API: g.ApiServerConfig,
	})
}

func (g *Graph) newUserAuth() (*grpcserver.UserAuth, error) {
	return NewUserAuth(UserAuthDeps{
		Settings: g.APISettings(),
		Tokens:   g.TokenAuthority(),
		Sessions: g.SignInSessions(),
	})
}

func (g *Graph) newSignInSessions() (*SignInSessions, error) {
	return NewSignInSessions(SignInSessionsDeps{
		API:    g.ApiServerConfig,
		DB:     g.ORM(),
		Logger: g.Log,
	})
}

func (g *Graph) newControlPlaneAccounts() (*ControlPlaneAccounts, error) {
	return NewControlPlaneAccounts(ControlPlaneAccountsDeps{
		ControlPlane: g.ServerProcessConfig.GetControlPlane(),
	})
}

func (g *Graph) newUserChain() (*grpcserver.UserChain, error) {
	return NewUserChain(UserChainDeps{
		Auth:                g.UserAuth(),
		AllowedEmailDomains: g.ApiServerConfig.GetAllowedEmailDomains(),
		Logger:              g.Log,
		ClientVersions:      g.ServerProcessConfig.GetClientVersions(),
		SignedIn:            g.SignedIn(),
	})
}

func (g *Graph) newTimezones() (*triggers.Timezones, error) {
	return NewTimezones(TimezonesDeps{
		DB:     g.ORM(),
		Syncer: g.ScheduleSyncer(),
	})
}

func (g *Graph) newSignedIn() (*signedin.Observer, error) {
	return NewSignedIn(SignedInDeps{
		Timezones: g.Timezones(),
		Trigger:   g.Trigger(),
		Accounts:  g.ControlPlaneAccounts(),
		Logger:    g.Log,
	})
}

func (g *Graph) newHTTPRoutes() (*grpcserver.APIHTTPRoutes, error) {
	return NewHTTPRoutes(HTTPRoutesDeps{
		Settings:     g.APISettings(),
		Auth:         g.UserAuth(),
		Router:       g.APIDaemonRouter(),
		Connections:  g.APIConnections(),
		Inbound:      g.TriggerInbound(),
		Grants:       g.ConnectorGrants(),
		Tokens:       g.TokenAuthority(),
		Integrations: g.IntegrationSettings(),
		OAuthIssuers: g.ApiServerConfig.GetMcpOauthIssuers(),
		OAuthScopes:  g.ApiServerConfig.GetMcpOauthScopes(),
		ControlPlane: g.ServerProcessConfig.GetControlPlane(),
		DB:           g.ORM(),
		Membership:   g.OrgResolver(),
		GtmAssets:    g.GtmAssets(),

		InternalServiceKeys: g.InternalServiceKeys(),
		Gate:                g.FeatureGate(),
		Temporal:            g.TemporalClient(),
		Publisher:           g.UpdatePublisher(),
		Schedules:           g.ScheduleSyncer(),

		TriggerSources: g.ApiServerConfig.GetControlPlaneTriggerSources(),

		ProviderAccounts: g.CredentialsProvideraccounts(),
		OrgAccounts:      g.CredentialsOrgaccounts(),
		Recorder:         g.AccountRecorder(),
		Usage:            g.Llmusage(),
	})
}

func (g *Graph) newAPIListener() (*grpcserver.APIListener, error) {
	return NewAPIListener(APIListenerDeps{
		API:    g.ApiServerConfig,
		TLS:    g.TLSFiles(),
		Chain:  g.UserChain(),
		Routes: g.UserRoutes(),
		HTTP:   g.HTTPRoutes(),
		Logger: g.Log,
		// Every request's context carries membership (authz).
		Membership: g.OrgResolver(),
		// ... and the org policy resolver beside it (orgpolicy).
		Policies:       g.OrgPolicyResolver(),
		ClientVersions: g.ServerProcessConfig.GetClientVersions(),
		// Native sign-in (/auth/*), only with a configured identity.
		SignIn:   g.SignInSessions(),
		Accounts: g.ControlPlaneAccounts(),
		SignedIn: g.SignedIn(),
		Auth:     g.UserAuth(),

		InternalServiceKeys: g.InternalServiceKeys(),
	})
}

func (g *Graph) newInternalServiceKeys() (*auth.InternalServiceKeys, error) {
	return NewInternalServiceKeys(InternalServiceKeysDeps{
		ControlPlane: g.ServerProcessConfig.GetControlPlane(),
	})
}

func (g *Graph) newAPIDebugServer() (*APIDebugServer, error) {
	return NewAPIDebugServer(APIDebugServerDeps{
		Port: g.ApiServerConfig.GetPprofPort(),
	})
}

func (g *Graph) newAPIDaemonRouter() (*APIDaemonRouter, error) {
	return NewAPIDaemonRouter(APIDaemonRouterDeps{
		NATS:         g.NATSConn(),
		ControlPlane: g.ServerProcessConfig.GetControlPlane(),
		DB:           g.ORM(),
	})
}

func (g *Graph) newAPIToolsFactory() (*tools.ToolsFactory, error) {
	return NewAPIToolsFactory(APIToolsFactoryDeps{
		Network:   g.ServerProcessConfig.GetNetwork(),
		Temporal:  g.TemporalClient(),
		DB:        g.ORM(),
		Publisher: g.UpdatePublisher(),
	})
}

func (g *Graph) newAPIConnections() (*APIConnections, error) {
	return NewAPIConnections(APIConnectionsDeps{
		ConnectionVault: g.CredentialsConnectionvault(),
		Vault:           g.Vault(),
		Integrations:    g.IntegrationSettings(),
		AppOrigins:      g.ApiServerConfig.GetCorsAllowedOrigins(),
		ControlPlane:    g.ServerProcessConfig.GetControlPlane(),
		DB:              g.ORM(),
		// Off until every replica and the rollback target read org
		// connections (org-sharing.md §9, D13).
		OrgConnections:      APIOrgConnections(g.ApiServerConfig),
		Tokens:              g.TokenAuthority(),
		AuthorizationServer: g.APISettings().AuthorizationServer,
	})
}

func (g *Graph) newAPICatalogSearch() (*APICatalogSearch, error) {
	return NewAPICatalogSearch(APICatalogSearchDeps{
		ConnectionVault: g.CredentialsConnectionvault(),
		ControlPlane:    g.ServerProcessConfig.GetControlPlane(),
		DB:              g.ORM(),
	})
}

func (g *Graph) newInputOptions() (inputoptions.Service, error) {
	return NewInputOptions(InputOptionsDeps{
		ConnectionVault: g.CredentialsConnectionvault(),
		Connections:     g.APIConnections(),
		ControlPlane:    g.ServerProcessConfig.GetControlPlane(),
		DB:              g.ORM(),
	})
}

func (g *Graph) newGitHubAccess() (*ghaccess.Refresher, error) {
	return NewGitHubAccess(GitHubAccessDeps{
		ConnectionVault: g.CredentialsConnectionvault(),
		Vault:           g.Vault(),
		ControlPlane:    g.ServerProcessConfig.GetControlPlane(),
		Integrations:    g.IntegrationSettings(),
		DB:              g.ORM(),
	})
}

func (g *Graph) newTriggerSenders() (TriggerSenders, error) {
	return NewTriggerSenders(TriggerSendersDeps{
		ConnectionVault: g.CredentialsConnectionvault(),
		Vault:           g.Vault(),
		ControlPlane:    g.ServerProcessConfig.GetControlPlane(),
		Integrations:    g.IntegrationSettings(),
		DB:              g.ORM(),
	})
}

func (g *Graph) newGitHubAccessLoop() (*GitHubAccessLoop, error) {
	return NewGitHubAccessLoop(GitHubAccessLoopDeps{
		Access: g.GitHubAccess(),
	})
}

func (g *Graph) newTriggerAlerting() (*triggers.Alerting, error) {
	return NewTriggerAlerting(TriggerAlertingDeps{
		ControlPlane: g.ServerProcessConfig.GetControlPlane(),
		Integrations: g.IntegrationSettings(),
		DB:           g.ORM(),
		Vault:        g.Vault(),
		Publisher:    g.UpdatePublisher(),
		Locks:        g.DBLocks(),
	})
}

func (g *Graph) newTriggerInbound() (*webhook.Inbound, error) {
	return NewTriggerInbound(TriggerInboundDeps{
		CatalogPins:  g.WorkflowCatalogpin(),
		Temporal:     g.TemporalClient(),
		Pollers:      g.TriggerPollers(),
		Vault:        g.Vault(),
		Integrations: g.IntegrationSettings(),
		Connections:  g.APIConnections(),
		GitHubAccess: g.GitHubAccess(),
		DB:           g.ORM(),
		Publisher:    g.UpdatePublisher(),
		LinearAccess: g.LinearAccess(),
	})
}

func (g *Graph) newResetGuard() (*v2workflow.ResetAttemptGuard, error) {
	return NewResetGuard(ResetGuardDeps{
		Pause: g.PauseService(),
	})
}

func (g *Graph) newQueuedDeliverer() (queueddelivery.Service, error) {
	return NewQueuedDeliverer(QueuedDelivererDeps{
		Router:   g.APIDaemonRouter(),
		Chat:     g.Chat(),
		Temporal: g.TemporalClient(),
		DB:       g.ORM(),
	})
}

func (g *Graph) newQueuedDelivery() (*QueuedDelivery, error) {
	return NewQueuedDelivery(QueuedDeliveryDeps{
		Deliverer: g.QueuedDeliverer(),
		NATS:      g.NATSConn(),
	})
}

func (g *Graph) newDaemonEventsConsumer() (*DaemonEventsConsumer, error) {
	return NewDaemonEventsConsumer(DaemonEventsConsumerDeps{
		Projects: g.Project(),
		NATS:     g.NATSConn(),
	})
}

func (g *Graph) newWorktreeSweep() (*worktreesweep.Sweeper, error) {
	return NewWorktreeSweep(WorktreeSweepDeps{
		Updates:      chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
		ControlPlane: g.ServerProcessConfig.GetControlPlane(),
		Router:       g.APIDaemonRouter(),
		Settings:     g.APISettings(),
		DB:           g.ORM(),
		Publisher:    g.UpdatePublisher(),
		Locks:        g.DBLocks(),
	})
}

func (g *Graph) newWorktreeSweeper() (*WorktreeSweeper, error) {
	return NewWorktreeSweeper(WorktreeSweeperDeps{
		Sweep: g.WorktreeSweep(),
	})
}

func (g *Graph) newScheduleSyncer() (*triggers.Syncer, error) {
	return NewScheduleSyncer(ScheduleSyncerDeps{
		Temporal:  g.TemporalClient(),
		Pollers:   g.TriggerPollers(),
		DB:        g.ORM(),
		Publisher: g.UpdatePublisher(),
	})
}

func (g *Graph) newTriggerScheduleSync() (*TriggerScheduleSync, error) {
	return NewTriggerScheduleSync(TriggerScheduleSyncDeps{
		Syncer: g.ScheduleSyncer(),
	})
}

func (g *Graph) newTriggerReconciler() (*TriggerReconciler, error) {
	return NewTriggerReconciler(TriggerReconcilerDeps{
		CatalogPins: g.WorkflowCatalogpin(),
		Syncer:      g.ScheduleSyncer(),
		Alerting:    g.TriggerAlerting(),
		DB:          g.ORM(),
		Publisher:   g.UpdatePublisher(),
		Tokens:      g.TokenAuthority(),
	})
}

func (g *Graph) newTriggerRedriver() (*TriggerRedriver, error) {
	return NewTriggerRedriver(TriggerRedriverDeps{
		Temporal:  g.TemporalClient(),
		DB:        g.ORM(),
		Publisher: g.UpdatePublisher(),
	})
}

func (g *Graph) newWorkflowReconciler() (*WorkflowReconciler, error) {
	return NewWorkflowReconciler(WorkflowReconcilerDeps{
		CatalogPins: g.WorkflowCatalogpin(),
		Temporal:    g.TemporalClient(),
		Namespace:   g.ServerProcessConfig.GetTemporal().GetNamespace(),
		ResetGuard:  g.ResetGuard(),
		Queued:      g.QueuedDeliverer(),
		Router:      g.APIDaemonRouter(),
		DB:          g.ORM(),
		Messages:    g.Messagewrite(),
		Activity:    g.DaemonStatePublisher(),
		Reconciler:  g.ServerProcessConfig.GetReconciler(),
		Runs:        g.RunLifecycle(),
		Locks:       g.Locks(),
		Publisher:   g.UpdatePublisher(),
		Answers:     g.Question(),
		Decisions:   g.Approval(),
		PRLinks:     g.Chatprlinks(),
	})
}

func (g *Graph) newReliantKeySweep() (*ReliantKeySweep, error) {
	return NewReliantKeySweep(ReliantKeySweepDeps{
		Runtime: g.ProcessRuntime(),
	})
}

func (g *Graph) newLLMUsageRetention() (*LLMUsageRetention, error) {
	return NewLLMUsageRetention(LLMUsageRetentionDeps{
		Ledger: g.Llmusage(),
	})
}

func (g *Graph) newConnectionEventRetention() (*ConnectionEventRetention, error) {
	return NewConnectionEventRetention(ConnectionEventRetentionDeps{
		ConnectionVault: g.CredentialsConnectionvault(),
		Locks:           g.DBLocks(),
	})
}

func (g *Graph) newNotifications() (*Notifications, error) {
	return NewNotifications(NotificationsDeps{
		DB:     g.ORM(),
		Inbox:  g.Inbox(),
		Orgs:   g.OrgResolver(),
		Slack:  g.NotifySlackchannel(),
		Push:   g.NotifyPushchannel(),
		Config: g.ApiServerConfig.GetNotifications(),
	})
}

// newNotifySlackchannel constructs the Slack notification channel
// (internal/notify/slackchannel) over people's saved connections, every message
// recorded in the write ledger.
func (g *Graph) newNotifySlackchannel() (slackchannel.Service, error) {
	resolver := connections.NewResolver(connections.ResolverDeps{
		Owners: connections.NewOwners(g.ORM()), Runs: store.NewWorkflowExtStore(g.ORM()),
		Store: g.CredentialsConnectionvault(), Tokens: g.APIConnections().Tokens,
	})
	svc, err := slackchannel.New(slackchannel.Deps{
		Connections: g.APIConnections().Service,
		Runner:      g.IntegrationsWriteledger().Wrap(httpaction.NewRunner(netguard.New())),
		Members: func(userID, orgID string) httpaction.CredentialSource {
			return connauth.NewMemberSource(resolver, userID, orgID)
		},
		Actions: nil, // optional — no provider
	})
	if err != nil {
		return nil, err
	}
	return slackchannel.NewServiceWithForgeMiddleware(svc), nil
}

// newNotification constructs the notification handler
// (internal/handlers/notification).
func (g *Graph) newNotification() (*notification.Service, error) {
	return notification.New(notification.Deps{
		Logger:        g.Log,
		Config:        g.Cfg,
		Settings:      store.NewNotificationChannelExtStore(g.ORM()),
		Connections:   g.APIConnections().Service,
		Slack:         g.NotifySlackchannel(),
		Push:          g.NotifyPushchannel(),
		Notifications: g.ApiServerConfig.GetNotifications(),
		Now:           nil, // optional — no provider
	})
}

func (g *Graph) newPayloadGC() (*PayloadGC, error) {
	return NewPayloadGC(PayloadGCDeps{
		Store:    g.PayloadStore(),
		Settings: g.APISettings(),
	})
}

// newUserRoutes constructs the user-audience route set (routes_gen.go): every
// service the API listener mounts, with each one's mount options.
func (g *Graph) newUserRoutes() (*UserRoutes, error) {
	return NewUserRoutes(UserRoutesDeps{
		Account:               g.Account(),
		Approval:              g.Approval(),
		Attachment:            g.Attachment(),
		Background:            g.Background(),
		Connection:            g.Connection(),
		Worktree:              g.Worktree(),
		Chat:                  g.Chat(),
		Run:                   g.Run(),
		Trigger:               g.Trigger(),
		Catalog:               g.Catalog(),
		Connector:             g.Connector(),
		Daemon:                g.Daemon(),
		DaemonRegistry:        g.DaemonRegistry(),
		FileSystem:            g.FileSystem(),
		Forge:                 g.Forge(),
		Inbox:                 g.Inbox(),
		MCP:                   g.MCP(),
		Message:               g.Message(),
		ModelEndpoint:         g.ModelEndpoint(),
		PackageCommands:       g.PackageCommands(),
		Task:                  g.Task(),
		Plan:                  g.Plan(),
		Preset:                g.Preset(),
		Project:               g.Project(),
		ProviderAccount:       g.ProviderAccount(),
		Question:              g.Question(),
		Repo:                  g.Repo(),
		Scenario:              g.Scenario(),
		Settings:              g.Settings(),
		Streaming:             g.Streaming(),
		System:                g.System(),
		Terminal:              g.Terminal(),
		Token:                 g.Token(),
		ToolCall:              g.ToolCall(),
		Workflow:              g.Workflow(),
		Logger:                g.Log,
		Options:               apiMountOptions(g.ApiServerConfig.GetDisableForgeApi()),
		Usage:                 g.Usage(),
		WorktreeReclaim:       g.WorktreeReclaim(),
		Sharing:               g.Sharing(),
		AutomationTakeover:    g.AutomationTakeover(),
		OrgProviderAccount:    g.OrgProviderAccount(),
		OrgUsage:              g.OrgUsage(),
		OrgPolicyImpact:       g.OrgPolicyImpact(),
		CoverageSource:        g.CoverageSource(),
		PullRequestRecord:     g.PullRequestRecord(),
		ChatTrace:             g.ChatTrace(),
		ChangeAttribution:     g.ChangeAttribution(),
		Pipeline:              g.Pipeline(),
		SvcGtm:                g.SvcGtm(),
		ProjectGroup:          g.ProjectGroup(),
		EngineRun:             g.EngineRun(),
		EngineEndUser:         g.EngineEndUser(),
		EngineApproval:        g.EngineApproval(),
		SecretExec:            g.SecretExec(),
		EngineWorkflow:        g.EngineWorkflow(),
		EngineWebhookEndpoint: g.EngineWebhookEndpoint(),
		EngineUsage:           g.EngineUsage(),
		Wait:                  g.Wait(),
		Memories:              g.Memories(),
		Notification:          g.Notification(),
		LightTool:             g.LightTool(),
		Push:                  g.Push(),
		SvcWork:               g.SvcWork(),
	})
}

// newAccount constructs the account handler (internal/handlers/account). Its
// purge is an ordered multi-statement transaction across every user-owned
// table, with each credential package deleting its own rows inside it. The
// control plane is wired only when this deployment HAS one: self-hosted
// reliant has no platform account to delete.
func (g *Graph) newAccount() (*account.Service, error) {
	purger, err := accountpurge.New(accountpurge.Deps{
		DB:                g.ORM(),
		Automation:        g.CredentialsAutomationtokens(),
		Accounts:          g.CredentialsProvideraccounts(),
		Connections:       g.CredentialsConnectionvault(),
		ConnectionHistory: g.CredentialsConnectionvault(),
	})
	if err != nil {
		return nil, err
	}
	return account.New(account.Deps{
		Logger:       g.Log,
		Config:       g.Cfg,
		Purger:       purger,
		ControlPlane: g.CallerControlPlane().Client(),
	})
}

// newApproval constructs the approval handler (internal/handlers/approval).
func (g *Graph) newApproval() (*approval.Service, error) {
	capabilityGrants, err := pipelineGrants(g.ORM(), g.UpdatePublisher())
	if err != nil {
		return nil, err
	}
	grants, err := connectionGrants(g.ORM(), g.UpdatePublisher(), g.WorkflowCatalogpin())
	if err != nil {
		return nil, err
	}
	return approval.New(approval.Deps{
		Logger:         g.Log,
		Config:         g.Cfg,
		Repo:           rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		Approvals:      store.NewApprovalExtStore(g.ORM()),
		ApprovalWrites: g.Approvalwrite(),
		Chats:          store.NewChatExtStore(g.ORM()),
		Signals:        g.PauseService(),
		Deliveries:     store.NewApprovalDecisionDeliveryExtStore(g.ORM()),
		Connections:    g.APIConnections().Service,
		Grants:         capabilityGrants,
		Deciders:       store.NewWorkflowExtStore(g.ORM()),
		// An access request's card is decided as the connection's
		// administrator, through the grants service.
		ConnectionGrants: connectionGrantCards{grants},
		// A secret request's card records what an owner or admin of its
		// organization decided at control-plane, read back from there.
		SecretRequests: approvalSecretRequests(secretRequests(g.ORM(), g.UpdatePublisher(), g.WorkflowCatalogpin(), g.TokenAuthority(), g.InternalControlPlane().Client())),
	})
}

// newAttachment constructs the attachment handler (internal/handlers/attachment).
func (g *Graph) newAttachment() (*attachment.Service, error) {
	return attachment.New(attachment.Deps{
		Logger:      g.Log,
		Config:      g.Cfg,
		Attachments: store.NewAttachmentExtStore(g.ORM()),
		API:         g.ApiServerConfig,
		DB:          g.ORM(),
		Orgs:        g.OrgResolver(),
	})
}

// newBackground constructs the background handler
// (internal/handlers/background): a proxy that forwards each request through
// the daemon router to the connected daemon, which holds the processes.
func (g *Graph) newBackground() (*background.Service, error) {
	return background.New(background.Deps{
		Logger: g.Log,
		Config: g.Cfg,
		Router: g.APIDaemonRouter().NATSDaemonRouter,
	})
}

// newConnection constructs the connection handler (internal/handlers/connection).
func (g *Graph) newConnection() (*connection.Service, error) {
	deps := connection.Deps{
		Logger:        g.Log,
		Config:        g.Cfg,
		Connections:   g.APIConnections().Service,
		Chats:         store.NewChatExtStore(g.ORM()),
		OrgGitHubApps: nil, // optional — no provider
		Grants:        nil, // optional — no provider
		Gate:          g.FeatureGate(),
	}
	grants, err := connectionGrants(g.ORM(), g.UpdatePublisher(), g.WorkflowCatalogpin())
	if err != nil {
		return nil, err
	}
	deps.Grants = grants
	// The org's linked GitHub App installations, from control-plane: none
	// when self-hosted.
	apps, err := gitTokens(g.ServerProcessConfig.GetControlPlane())
	if err != nil {
		return nil, err
	}
	if apps != nil {
		deps.OrgGitHubApps = apps
	}
	return connection.New(deps)
}

// newWorktree constructs the worktree handler (internal/handlers/worktree).
func (g *Graph) newWorktree() (*worktree.Service, error) {
	credentials, err := gitTokens(g.ServerProcessConfig.GetControlPlane())
	if err != nil {
		return nil, err
	}
	return worktree.New(worktree.Deps{
		Refetch:        chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
		GitCredentials: recoveryCredentials{client: credentials},
		Logger:         g.Log,
		Config:         g.Cfg,
		Repo:           rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		Locks:          g.Locks(),
		Chats:          store.NewChatsWithActivityExtStore(g.ORM()),
		Rows:           store.NewWorktreeExtStore(g.ORM()),
		Projects:       projectaccess.NewFromORM(g.ORM()),
		ProjectRows:    store.NewProjectExtStore(g.ORM()),
		Repos:          store.NewRepoExtStore(g.ORM()),
		Daemons:        store.NewDaemonExtStore(g.ORM()),
		Recoveries:     worktreesweep.NewInboxRecoveries(g.ORM(), g.UpdatePublisher()),
		Router:         g.APIDaemonRouter().NATSDaemonRouter,
		Temporal:       g.TemporalClient().Client,
		Settler:        g.WorktreeSweep(),
		PRLinks:        g.Chatprlinks(),
	})
}

// newChat constructs the chat handler (internal/handlers/chat).
func (g *Graph) newChat() (*chat.Service, error) {
	plans, err := newToolPlanning(g.Log, g.Cfg, g.ORM())
	if err != nil {
		return nil, fmt.Errorf("planning: %w", err)
	}
	return chat.New(chat.Deps{
		Logger:           g.Log,
		Config:           g.Cfg,
		Repo:             catalogpin.Publishing(g.ORM(), g.WorkflowCatalogpin(), g.UpdatePublisher()),
		Locks:            g.Locks(),
		Writer:           g.Messagewrite(),
		TriggerReads:     store.NewTriggerEventExtStore(g.ORM()),
		Chats:            chataccess.NewFromORM(g.ORM()),
		Projects:         g.Projectaccess(),
		ChatRows:         store.NewChatExtStore(g.ORM()),
		ChatViews:        store.NewChatsWithActivityExtStore(g.ORM()),
		ChatLists:        store.NewChatsWithActivityExtStore(g.ORM()),
		StepExecutions:   store.NewStepExecutionExtStore(g.ORM()),
		LastRequests:     store.NewThreadRequestSnapshotExtStore(g.ORM()),
		QuestionResolver: questions.Publishing(g.ORM(), g.UpdatePublisher()),
		Workflows:        store.NewWorkflowExtStore(g.ORM()),
		Worktrees:        store.NewWorktreeExtStore(g.ORM()),
		ProjectRows:      store.NewProjectExtStore(g.ORM()), TriggerEvents: store.NewTriggerEventExtStore(g.ORM()),
		Questions:         store.NewQuestionExtStore(g.ORM()),
		Spawns:            store.NewToolCallExtStore(g.ORM()),
		ChatProjects:      store.NewChatProjectExtStore(g.ORM()),
		Selections:        store.NewChatSelectionExtStore(g.ORM()),
		Messages:          store.NewMessageExtStore(g.ORM()),
		ToolBlocks:        store.NewMessageContentBlockExtStore(g.ORM()),
		MessageReads:      store.NewMessageExtStore(g.ORM()),
		ContentBlockReads: store.NewMessageContentBlockExtStore(g.ORM()),
		Senders:           store.NewThreadExtStore(g.ORM()),
		Backoff:           g.Providerbackoff(),
		Temporal:          g.TemporalClient().Client,
		DataConverter:     g.TemporalClient().DataConverter,
		Pause:             g.PauseService(),
		Router:            g.APIDaemonRouter().NATSDaemonRouter,
		LocalModels:       local.NewRepoDirectory(rowreads.Of(g.ORM()), store.NewModelEndpointExtStore(g.ORM())),
		Orgs:              g.OrgResolver(),
		Mailbox:           agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(g.ORM()), Announcer: chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher())}),
		AgentMessages:     store.NewAgentMessageExtStore(g.ORM()),
		// A chat started on a project group (StartChatRequest.project_group_id).
		ProjectGroups: store.NewProjectGroupExtStore(g.ORM()),
		GroupMembers:  g.projectGroupResolver(),
		Plans:         plans,
		// A run started for a wait's result acts as the run that waited.
		Waits:       store.NewWaitExtStore(g.ORM()),
		PersonTurns: store.NewChatExtStore(g.ORM()),
		Attendance:  g.OrgPolicyAttendance(),
		// A chat's reply members send only with chat_collaboration.enabled.
		Collaboration: g.ApiServerConfig.GetChatCollaboration(),
		Members:       g.OrgResolver(),
		PRLinks:       g.Chatprlinks(),
		// A start may follow its project only with chat_follow.enabled.
		ChatFollow: g.ApiServerConfig.GetChatFollow(),
		Follow:     store.NewShareEventExtStore(g.ORM()),
	})
}

// newRun constructs the run handler (internal/handlers/run): the engine's
// execution API. It delegates to the chat handler rather than reimplementing
// anything, so mounting it adds surface without adding behavior.
func (g *Graph) newRun() (*run.Service, error) {
	return run.New(run.Deps{
		Logger:    g.Log,
		Config:    g.Cfg,
		Repo:      rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		RunLists:  store.NewRunListExtStore(g.ORM()),
		Workflows: store.NewWorkflowExtStore(g.ORM()),
		ChatRows:  store.NewChatExtStore(g.ORM()),
		ChatViews: store.NewChatsWithActivityExtStore(g.ORM()),
		Chats:     g.Chat(),
		CarryRuns: store.NewWorkflowCarryExtStore(g.ORM()),
		StartKeys: runstart.New(runstart.Deps{Store: store.NewRunStartKeyExtStore(g.ORM())}),
		// Read here, not in a provider, so the API root's config reach names
		// them. Zero is runlimit's built-in default.
		StartLimits: runlimit.New(runlimit.Deps{
			Store: store.NewRunStartLimitExtStore(g.ORM()),
			Limits: store.RunStartLimits{
				KeyStartsPerMinute: int(g.ApiServerConfig.GetServiceAccountKeyStartsPerMinute()),
				KeyMaxActiveRuns:   int(g.ApiServerConfig.GetServiceAccountKeyMaxActiveRuns()),
				OrgStartsPerMinute: int(g.ApiServerConfig.GetServiceAccountOrgStartsPerMinute()),
				OrgMaxActiveRuns:   int(g.ApiServerConfig.GetServiceAccountOrgMaxActiveRuns()),
			},
		}),
		Orgs: g.OrgResolver(),
	})
}

// newTrigger constructs the trigger handler (internal/handlers/trigger). It
// converges Temporal Schedules onto the triggers table
// (trigger.TemporalBackend, which also polls the integrations the inbound
// registry polls), and writes webhook and integration triggers against the
// inbound receivers.
func (g *Graph) newTrigger() (*trigger.Service, error) {
	in := g.TriggerInbound()
	stores := triggers.NewStoresPublishing(g.ORM(), g.UpdatePublisher())
	syncer, fires := trigger.TemporalBackend(g.TemporalClient().Client, stores, v2workflow.SharedTaskQueue, in.Registry, stores)
	// An org's linked GitHub App installations, from control-plane: nil when
	// self-hosted, which refuses binding a trigger to one.
	apps, err := gitTokens(g.ServerProcessConfig.GetControlPlane())
	if err != nil {
		return nil, err
	}
	// A trigger's match preview reads its source's recent events as the
	// caller, and judges them with the receivers' own intake.
	recent, err := newTriggerRecentEvents(in.Registry, g.ORM(), g.CredentialsConnectionvault(), g.APIConnections().Tokens, g.ServerProcessConfig.GetControlPlane())
	if err != nil {
		return nil, err
	}
	return trigger.New(trigger.Deps{
		Projects:       g.Projectaccess(),
		Logger:         g.Log,
		Config:         g.Cfg,
		Repo:           catalogpin.Publishing(g.ORM(), g.WorkflowCatalogpin(), g.UpdatePublisher()),
		Chats:          store.NewChatExtStore(g.ORM()),
		Owners:         g.Triggerowner(),
		Firings:        store.NewTriggerEventExtStore(g.ORM()),
		WebhookSecrets: store.NewTriggerExtStore(g.ORM()), TriggerWrites: triggers.NewOwnerWrites(g.ORM(), g.UpdatePublisher()), Carries: store.NewWorkflowCarryExtStore(g.ORM()), Triggers: triggers.NewOwnerTriggers(g.ORM(), g.UpdatePublisher()), FiringReads: store.NewTriggerEventExtStore(g.ORM()), Registrations: store.NewTriggerRegistrationExtStore(g.ORM()),
		OrgMoves:       store.NewProjectOrgMoveExtStore(g.ORM()),
		Pools:          store.NewMachinePoolExtStore(g.ORM()),
		Syncer:         syncer,
		Fires:          fires,
		ControlPlane:   g.CallerControlPlane().Client(),
		AutomationKeys: g.CredentialsAutomationtokens(),
		SecretAsks:     triggerSecretAsks(secretRequests(g.ORM(), g.UpdatePublisher(), g.WorkflowCatalogpin(), g.TokenAuthority(), g.InternalControlPlane().Client())),
		Integrations:   g.IntegrationSettings().Config,
		Sealer:         in.Vault,
		Catalog:        in.Registry,
		Intake:         in.Intake,
		Matches:        triggerMatches(in),
		RecentEvents:   recent,
		Access:         triggerAccess(in),
		Senders:        g.TriggerSenders(),
		Options:        optionsChecker{svc: g.InputOptions()},
		Alerting:       alertingProvisioner(g.TriggerAlerting()),
		Drafter:        automationDrafter(g.TemporalClient().Client, v2workflow.SharedTaskQueue),
		Orgs:           g.OrgResolver(),
		// A nil gitcredentialclient.Service converts to a nil interface.
		OrgGitHubApps: apps,
		// Binding is off until every replica and the rollback target honour it.
		OrgRollout: TriggerOrgRollout(g.ApiServerConfig),
		Gate:       g.FeatureGate(),
		// The triggers built-in workflows have on by default.
		DefaultDecisions: store.NewSettingExtStore(g.ORM()),
		RecentProjects:   store.NewProjectExtStore(g.ORM()),
		Notices:          store.NewInboxNoticeExtStore(g.ORM()),
		// The connections a workflow names for its agents are checked on
		// enable by the rule a run's call applies.
		NamedConnections: connections.NewResolver(connections.ResolverDeps{
			Owners: connections.NewOwners(g.ORM()), Runs: store.NewWorkflowExtStore(g.ORM()),
			Store: g.CredentialsConnectionvault(), Tokens: g.APIConnections().Tokens,
		}),
	})
}

// newConnector constructs the connector handler (internal/handlers/connector):
// grants for third-party MCP clients, in the same store the /mcp endpoint
// redeems them from.
func (g *Graph) newConnector() (*connector.Service, error) {
	return connector.New(connector.Deps{
		Logger:       g.Log,
		Config:       g.Cfg,
		Grants:       g.ConnectorGrants(),
		Tokens:       g.TokenAuthority(),
		Integrations: g.IntegrationSettings().Config,
	})
}

// newDaemonRegistry constructs the daemon_registry handler
// (internal/handlers/daemon_registry): browser-driven list/get/resolve/resume.
// The ToolsDaemonService stream is the daemon-gateway's.
func (g *Graph) newDaemonRegistry() (*daemon_registry.Service, error) {
	return daemon_registry.New(daemon_registry.Deps{
		Logger:       g.Log,
		Config:       g.Cfg,
		Repo:         rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		Pools:        store.NewMachinePoolExtStore(g.ORM()),
		Queues:       store.NewMachinePoolWaiterExtStore(g.ORM()),
		Samples:      store.NewMachineSampleExtStore(g.ORM()),
		Alerts:       store.NewMachineAlertExtStore(g.ORM()),
		Drives:       store.NewMachineDriveReportExtStore(g.ORM()),
		Mirror:       g.Daemonmirror(),
		Router:       g.APIDaemonRouter().NATSDaemonRouter,
		IdleTimeouts: g.CallerControlPlane().Client(),
		Names:        g.CallerControlPlane().Client(),
		Releases:     cliupdate.NewLatestCache(cliupdate.LatestOptions{Logger: g.Log}),
	})
}

// newFileSystem constructs the file_system handler
// (internal/handlers/file_system): a proxy to the connected daemon, which
// holds the files.
func (g *Graph) newFileSystem() (*file_system.Service, error) {
	return file_system.New(file_system.Deps{
		Logger:    g.Log,
		Config:    g.Cfg,
		Router:    g.APIDaemonRouter().NATSDaemonRouter,
		Repo:      store.NewChatsWithActivityExtStore(g.ORM()),
		Placement: daemonplacement.NewRecords(g.ORM()),
		API:       g.ApiServerConfig,
	})
}

// newForge constructs the forge handler (internal/handlers/forge): a forge
// project's release/env/secret state, read off the DAEMON's filesystem
// through the router. Always mounted; RELIANT_DISABLE_FORGE_API is its mount
// option (apiMountOptions).
func (g *Graph) newForge() (*forge.Service, error) {
	return forge.New(forge.Deps{
		Projects: g.Projectaccess(),
		Logger:   g.Log,
		Config:   g.Cfg,
		Router:   g.APIDaemonRouter().NATSDaemonRouter,
		Repo:     rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
	})
}

// newInbox constructs the inbox handler (internal/handlers/inbox).
func (g *Graph) newInbox() (*inbox.Service, error) {
	return inbox.New(inbox.Deps{
		Logger:        g.Log,
		Config:        g.Cfg,
		Repo:          catalogpin.Publishing(g.ORM(), g.WorkflowCatalogpin(), g.UpdatePublisher()),
		Chats:         store.NewChatsWithActivityExtStore(g.ORM()),
		ProjectRows:   store.NewProjectExtStore(g.ORM()),
		Machines:      store.NewDaemonExtStore(g.ORM()),
		OrgKeys:       g.CredentialsOrgaccounts(),
		Items:         inbox.NewItems(store.NewInboxDismissalExtStore(g.ORM()), chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher())),
		Firings:       store.NewTriggerEventExtStore(g.ORM()),
		Notices:       store.NewTriggerExtStore(g.ORM()),
		InboxNotices:  store.NewInboxNoticeExtStore(g.ORM()),
		MachineAlerts: store.NewMachineAlertExtStore(g.ORM()),
		Registrations: store.NewTriggerRegistrationExtStore(g.ORM()),
		Recoveries:    store.NewWorktreeRecoveryExtStore(g.ORM()),
		Marks:         worktreesweep.NewInboxMarks(g.ORM(), g.UpdatePublisher()),
		Storage:       worktreesweep.NewStores(rowreads.Publishing(g.ORM(), g.UpdatePublisher()), store.NewWorktreeExtStore(g.ORM())),
		Sweeper:       g.WorktreeSweep(),
		Orgs:          g.OrgResolver(),
		// The caller's live orgs, asked of the control plane as the caller;
		// nil when self-hosted. A nil Service converts to a nil OrgLister.
		MyOrgs: g.CallerControlPlane().Client(),
		// The ML remediation proposals of the caller's orgs, asked of the
		// control plane as the caller; nil when self-hosted.
		MlRemediations: g.CallerControlPlane().Client(),
		// The admin action approvals the caller may decide in their orgs,
		// asked of the control plane as the caller; nil when self-hosted.
		AdminActionApprovals: g.CallerControlPlane().Client(),
		// Which of the caller's orgs are teams, for the notice of their
		// automations still on their own accounts; nil without orgs.
		Members: inboxMembers(g.OrgResolver()),
		// The person's Inbox filters (inbox.show_*).
		Preferences: store.NewSettingExtStore(g.ORM()),
		// The pending access requests of host-pinned connections.
		GrantRequests: store.NewConnectionGrantRequestExtStore(g.ORM()),
		// The pending secret requests of the orgs the caller administers.
		SecretRequests: inboxSecretRequests(secretRequests(g.ORM(), g.UpdatePublisher(), g.WorkflowCatalogpin(), g.TokenAuthority(), g.InternalControlPlane().Client())),
		// The GTM work waiting on the caller, by org.
		GtmOrgs:    store.NewGtmItemExtStore(g.ORM()),
		GtmReviews: g.GtmDomain(),
	})
}

// newMCP constructs the mcp handler (internal/handlers/mcp).
func (g *Graph) newMCP() (*mcp.Service, error) {
	rows := rowreads.Publishing(g.ORM(), g.UpdatePublisher())
	return mcp.New(mcp.Deps{
		SetUserSetting: func(ctx context.Context, userID, key, value string) error {
			return rows.SetString(ctx, userID, nil, key, value)
		},
		Refetch:        chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
		Projects:       g.Projectaccess(),
		ProjectConfigs: store.NewProjectConfigExtStore(g.ORM()),
		Logger:         g.Log,
		Config:         g.Cfg,
		Repo:           rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		ProjectRows:    store.NewProjectExtStore(g.ORM()),
		Router:         g.APIDaemonRouter().NATSDaemonRouter,
	})
}

// newMessage constructs the message handler (internal/handlers/message).
func (g *Graph) newMessage() (*message.Service, error) {
	return message.New(message.Deps{
		Logger:  g.Log,
		Config:  g.Cfg,
		Repo:    rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		Chats:   store.NewChatExtStore(g.ORM()),
		Senders: store.NewThreadExtStore(g.ORM()),
	})
}

// newModelEndpoint constructs the model_endpoint handler
// (internal/handlers/model_endpoint). Credentials stays nil: endpoint API keys
// have one home, the sealed connection store, and no
// modelendpoints.EndpointCredentials over it exists yet, so storing a key
// answers ErrCredentialStoreUnavailable.
func (g *Graph) newModelEndpoint() (*model_endpoint.Service, error) {
	return model_endpoint.New(model_endpoint.Deps{
		Logger:      g.Log,
		Config:      g.Cfg,
		Endpoints:   store.NewModelEndpointExtStore(g.ORM()),
		Machines:    rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		Router:      g.APIDaemonRouter().NATSDaemonRouter,
		Credentials: nil,
		Network:     g.ServerProcessConfig.GetNetwork(),
	})
}

// newPackageCommands constructs the package_commands handler
// (internal/handlers/package_commands): a browser-facing workspace service
// whose command discovery runs on the daemon's filesystem, through the router
// (run against the api-server's, it silently returned an empty command list).
func (g *Graph) newPackageCommands() (*package_commands.Service, error) {
	return package_commands.New(package_commands.Deps{
		Projects:  g.Projectaccess(),
		Logger:    g.Log,
		Config:    g.Cfg,
		Router:    g.APIDaemonRouter().NATSDaemonRouter,
		Repo:      rowreads.Of(g.ORM()),
		Favorites: store.NewCommandFavoriteExtStore(g.ORM()),
		Placement: daemonplacement.NewRecords(g.ORM()),
	})
}

// newTask constructs the task handler (internal/handlers/task).
func (g *Graph) newTask() (*task.Service, error) {
	repo := g.ORM()
	return task.New(task.Deps{
		Logger:  g.Log,
		Config:  g.Cfg,
		Plans:   store.NewPlanExtStore(repo),
		Threads: store.NewThreadExtStore(repo),
		Chats:   store.NewChatExtStore(repo),
		Refetch: chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
		DB:      g.ORM(),
	})
}

// newPlan constructs the plan handler (internal/handlers/plan).
func (g *Graph) newPlan() (*plan.Service, error) {
	repo := g.ORM()
	return plan.New(plan.Deps{
		Logger:  g.Log,
		Config:  g.Cfg,
		Plans:   store.NewPlanExtStore(repo),
		Tasks:   store.NewTaskExtStore(repo),
		Threads: store.NewThreadExtStore(repo),
		Chats:   store.NewChatExtStore(repo),
		Refetch: chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
		DB:      g.ORM(),
	})
}

// newPreset constructs the preset handler (internal/handlers/preset).
func (g *Graph) newPreset() (*preset.Service, error) {
	return preset.New(preset.Deps{
		Projects: g.Projectaccess(),
		Logger:   g.Log,
		Config:   g.Cfg,
		Repo:     rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		Drafts:   g.Workflowdrafts(),
	})
}

// newProject constructs the project handler (internal/handlers/project). Only
// a deployment WITH a control plane can clone from GitHub on the user's
// behalf; self-hosted leaves ControlPlane nil.
func (g *Graph) newProject() (*project.Service, error) {
	o := g.ORM()
	return project.New(project.Deps{
		Projects:       g.Projectaccess(),
		Purges:         g.Projectpurge(),
		ProjectConfigs: store.NewProjectConfigExtStore(o),
		ProjectRows:    store.NewProjectExtStore(o),
		Machines:       store.NewDaemonExtStore(o),
		Repos:          store.NewRepoExtStore(o),
		Logger:         g.Log,
		Config:         g.Cfg,
		Repo:           rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		Lookups:        store.NewProjectExtStore(o),
		Installs:       store.NewProjectDaemonExtStore(o),
		Detachments:    store.NewProjectDaemonDetachmentExtStore(o),
		Ledger:         store.NewProjectOrgMoveExtStore(o),
		Shared:         store.NewShareEventExtStore(o),
		// Project tags (SetProjectTags, ListProjectTags).
		Tags:         store.NewProjectExtStore(o),
		TagCounts:    g.projectGroupResolver(),
		Merges:       store.NewProjectMergeExtStore(o),
		AppLinks:     store.NewProjectHostedAppLinkExtStore(o),
		Router:       g.APIDaemonRouter().NATSDaemonRouter,
		ControlPlane: g.CallerControlPlane().Client(),
		// The Projects list reads the org's hosted apps as the caller; nil
		// self-hosted, where it lists them as unavailable.
		Apps: g.CallerControlPlane().Client(),
		// A project's delete, restore and purge take its hosted apps along.
		AppDeletions: g.Projectappdelete(),
		Orgs:         g.OrgResolver(),
		// Moving a project is off until control-plane's half is in prod and
		// in the rollback target (orgs.project_moves_enabled).
		OrgRollout: ProjectOrgRollout(g.ApiServerConfig),
		Moves:      projectOrgMoveStarter{c: g.TemporalClient().Client},
		// The preview's control-plane facts; nil shows them as unknown.
		MoveFacts: g.InternalControlPlane().Client(),
		// A project delete pauses its triggers' schedules, a restore
		// resumes them, and a purge removes them.
		Schedules: g.ScheduleSyncer(),
		Now:       nil, // optional — no provider
		// Project.new_chats_can_follow.
		ChatFollow: g.ApiServerConfig.GetChatFollow(),
	})
}

// newProviderAccount constructs the provider_account handler
// (internal/handlers/provider_account). Its usage refresher is the same
// refreshing token source the worker's poller uses, so a refresh never races
// a live request.
func (g *Graph) newProviderAccount() (*provider_account.Service, error) {
	return provider_account.New(provider_account.Deps{
		Refetch:     chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
		Logger:      g.Log,
		Config:      g.Cfg,
		Store:       rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		Chats:       chataccess.NewFromORM(g.ORM()),
		Accounts:    g.CredentialsProvideraccounts(),
		Funding:     store.NewChatPersonalFundingExtStore(g.ORM()),
		ValidateKey: keyvalidate.Validate,
		UsageRefresher: &accountlimits.Fetcher{
			Store:  g.CredentialsProvideraccounts(),
			Tokens: drivers.RefreshingTokens{Store: g.CredentialsProvideraccounts()},
			// A refresh that lifts a bench wakes the user's blocked chats.
			OnCapacity: func(ctx context.Context, userID, _ string) {
				g.Chat().WakeUserChats(ctx, userID, "a usage refresh found a limited account serving again")
			},
		},
		ChatWaker: g.Chat(),
	})
}

// newQuestion constructs the question handler (internal/handlers/question).
func (g *Graph) newQuestion() (*question.Service, error) {
	return question.New(question.Deps{
		Writer:     g.Messagewrite(),
		Refetch:    chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
		Logger:     g.Log,
		Config:     g.Cfg,
		Repo:       rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		ChatRows:   store.NewChatExtStore(g.ORM()),
		ChatViews:  store.NewChatsWithActivityExtStore(g.ORM()),
		Attendance: g.OrgPolicyAttendance(),
		Resolver:   questions.Publishing(g.ORM(), g.UpdatePublisher()), Questions: store.NewQuestionExtStore(g.ORM()),
		Mailbox:  agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(g.ORM()), Announcer: chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher())}),
		Signals:  g.PauseService(),
		Messages: g.Chat(),
		// A chat's reply members answer only with chat_collaboration.enabled.
		Collaboration: g.ApiServerConfig.GetChatCollaboration(),
		Replies:       g.Chat(),
	})
}

// newSecretExec constructs the secret_exec handler (internal/handlers/secret_exec).
func (g *Graph) newSecretExec() (*secret_exec.Service, error) {
	return secret_exec.New(secret_exec.Deps{
		Logger:         g.Log,
		Config:         g.Cfg,
		Repo:           rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		ApprovalWrites: g.Approvalwrite(),
		Approvals:      store.NewApprovalExtStore(g.ORM()),
		Chats:          store.NewChatExtStore(g.ORM()),
		Threads:        store.NewThreadExtStore(g.ORM()),
		Daemons:        store.NewDaemonExtStore(g.ORM()),
		Closer:         approvalclose.Publishing(g.ORM(), g.UpdatePublisher()),
		Tickets:        store.NewSecretExecTicketExtStore(g.ORM()),
		Catalogs:       secretExecCatalogs(g.ServerProcessConfig.GetControlPlane()),
		Resolver:       apiSecretExecResolver(g.ORM(), g.ServerProcessConfig.GetControlPlane(), g.ApiServerConfig, g.Log),
	})
}

// newRepo constructs the repo handler (internal/handlers/repo).
func (g *Graph) newRepo() (*repo.Service, error) {
	return repo.New(repo.Deps{
		Projects: g.Projectaccess(),
		Repos:    store.NewRepoExtStore(g.ORM()),
		Logger:   g.Log,
		Config:   g.Cfg,
		Repo:     rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		Router:   g.APIDaemonRouter().NATSDaemonRouter,
	})
}

// newScenario constructs the scenario handler (internal/handlers/scenario).
func (g *Graph) newScenario() (*scenario.Service, error) {
	return scenario.New(scenario.Deps{
		Projects:       g.Projectaccess(),
		Logger:         g.Log,
		Config:         g.Cfg,
		Repo:           rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		Scenarios:      store.NewWorkflowScenarioExtStore(g.ORM()),
		Drafts:         g.Workflowdrafts(),
		ProjectConfigs: store.NewProjectConfigExtStore(g.ORM()),
		ProjectRows:    store.NewProjectExtStore(g.ORM()),
		Router:         g.APIDaemonRouter().NATSDaemonRouter,
	})
}

// newSettings constructs the settings handler (internal/handlers/settings).
func (g *Graph) newSettings() (*settings.Service, error) {
	return settings.New(settings.Deps{
		Refetch:                 chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
		Logger:                  g.Log,
		Config:                  g.Cfg,
		Repo:                    rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		Accounts:                g.CredentialsProvideraccounts(),
		Privacy:                 g.Privacy(),
		Timezones:               g.Timezones(),
		ControlPlane:            controlPlaneClient(g.ServerProcessConfig.GetControlPlane()),
		ExchangeClaudeCode:      claude.ExchangeClaudeAuthorizationCode,
		ExchangeCodexCode:       codex.ExchangeCodexAuthorizationCode,
		ExchangeAntigravityCode: antigravity.ExchangeAntigravityAuthorizationCode,
		ValidateKey:             keyvalidate.Validate,
		PollCopilotDevice:       copilot.PollDeviceAuthOnce,
		ClaudeProfile: func(ctx context.Context, accessToken string) (providerusage.ClaudeAccountProfile, error) {
			return providerusage.ClaudeProfile(ctx, nil, accessToken)
		},
		GitHubIdentity: settings.FetchGitHubUser,
		ChatWaker:      g.Chat(),
		Seats:          g.Seatmatch(),
	})
}

// newStreaming constructs the streaming handler (internal/handlers/streaming).
func (g *Graph) newStreaming() (*streaminghandler.Service, error) {
	return streaminghandler.New(streaminghandler.Deps{
		Logger:       g.Log,
		Config:       g.Cfg,
		Repo:         rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		TriggerReads: store.NewTriggerEventExtStore(g.ORM()),
		ChatRows:     store.NewChatExtStore(g.ORM()),
		Senders:      store.NewThreadExtStore(g.ORM()),
		Projects:     store.NewProjectExtStore(g.ORM()),
		SpawnCalls:   store.NewToolCallExtStore(g.ORM()),
		Heads:        store.NewChatUpdateExtStore(g.ORM()),
		UserLog:      store.NewUserUpdateExtStore(g.ORM()),
		OrgFeed:      store.NewOrgUpdateExtStore(g.ORM()),
		Siblings:     store.NewMessageExtStore(g.ORM()),
		Deltas:       g.StreamingHub().Hub,
		UserUpdates:  g.UserUpdateHub(),
		ChatUpdates:  g.ChatUpdateHub(),
		Orgs:         g.OrgResolver(),
		// A chat's reply members follow its activity only with
		// chat_collaboration.enabled.
		Collaboration: g.ApiServerConfig.GetChatCollaboration(),
		ChatActivity:  store.NewChatsWithActivityExtStore(g.ORM()),
	})
}

// newTerminal constructs the terminal handler (internal/handlers/terminal): a
// proxy to the connected daemon, which holds the sessions.
func (g *Graph) newTerminal() (*terminal.Service, error) {
	return terminal.New(terminal.Deps{
		Logger: g.Log,
		Config: g.Cfg,
		Router: g.APIDaemonRouter().NATSDaemonRouter,
	})
}

// newToken constructs the token handler (internal/handlers/token): the ONE
// token surface (daemon credentials and API tokens), a facade over the token
// authority. A control-plane authority clips grants itself.
func (g *Graph) newToken() (*token.Service, error) {
	cp := g.ServerProcessConfig.GetControlPlane()
	git, err := gitTokens(cp)
	if err != nil {
		return nil, err
	}
	return token.New(token.Deps{
		Logger:    g.Log,
		Config:    g.Cfg,
		Authority: g.TokenAuthority(),
		ControlPlane: token.TokenControlPlane{
			Issuer: g.APISettings().AuthorizationServer,
		},
		GitTokens:    git,
		GitBotTokens: git,
	})
}

// newToolCall constructs the tool_call handler (internal/handlers/tool_call).
func (g *Graph) newToolCall() (*tool_call.Service, error) {
	return tool_call.New(tool_call.Deps{
		Logger:    g.Log,
		Config:    g.Cfg,
		Repo:      rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		Workflows: store.NewWorkflowExtStore(g.ORM()),
		Chats:     store.NewChatExtStore(g.ORM()),
		Temporal:  g.TemporalClient().Client,
		Router:    g.APIDaemonRouter().NATSDaemonRouter,
	})
}

// newOrgfeatures constructs the orgfeatures package (internal/orgfeatures):
// each org's own switch for a self-serve feature, which the FeatureGate asks
// (with GTM_ALL_ORGS) and GtmService's org switch rpcs read and write. One
// per process, so a switch set in the api is seen by its gate at once.
func (g *Graph) newOrgfeatures() (orgfeatures.Service, error) {
	s := store.NewStore(g.ORM())
	return orgfeatures.NewInstrumented(orgfeatures.Deps{
		Logger: g.Log,
		Config: g.Cfg,
		Rows:   s.OrgFeatureOptIns(),
		Writes: s.OrgFeatureOptInsExt(),
		Now:    time.Now, // framework clock
	})
}

// newWorkflowCatalogpin constructs the catalogpin package (internal/workflow/catalogpin):
// the process's one pinned-catalog cache, so every run, fire and resolution
// in the process reads a pin it has read before from memory.
func (g *Graph) newWorkflowCatalogpin() (catalogpin.Service, error) {
	svc, err := catalogpin.NewInstrumented(catalogpin.Deps{DB: g.ORM()})
	if err != nil {
		return nil, err
	}
	return catalogpin.NewServiceWithForgeMiddleware(svc), nil
}

// newWorkflowdrafts constructs the workflowdrafts package
// (internal/workflowdrafts): the one writer of saved workflows, which reads
// them scoped to what a caller may see. The app's ORM client is its
// transaction runner, at the policy workflowdrafts sets (the retry budget the
// deleted facade gave it); its org
// lock is the locks package's; its user updates publish to the hubs (UpdatePublisher).
func (g *Graph) newWorkflowdrafts() (workflowdrafts.Service, error) {
	repo := g.ORM()
	return workflowdrafts.NewInstrumented(workflowdrafts.Deps{
		Logger:  g.Log,
		Config:  g.Cfg,
		Tx:      repo,
		Locks:   g.Locks(),
		Updates: chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
		Drafts:  store.NewWorkflowDraftExtStore(repo),
	})
}

// newWorkflow constructs the workflow handler (internal/handlers/workflow).
// The trigger handler stops the schedules of automations deleted with a
// workflow.
func (g *Graph) newWorkflow() (*workflowhandler.Service, error) {
	return workflowhandler.New(workflowhandler.Deps{
		Projects:    g.Projectaccess(),
		Logger:      g.Log,
		Config:      g.Cfg,
		Repo:        rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		Triggers:    triggers.NewOwnerTriggers(g.ORM(), g.UpdatePublisher()),
		ProjectRows: store.NewProjectExtStore(g.ORM()),
		Pools:       store.NewMachinePoolExtStore(g.ORM()),
		Drafts:      g.Workflowdrafts(),
		Router:      g.APIDaemonRouter().NATSDaemonRouter,
		Automations: g.Trigger(),
		Orgs:        g.OrgResolver(),
	})
}

// newUsage constructs the usage handler (internal/handlers/usage).
func (g *Graph) newUsage() (*usage.Service, error) {
	repo := g.ORM()
	return usage.New(usage.Deps{
		Logger:   g.Log,
		Config:   g.Cfg,
		Usage:    store.NewLlmCallUsageExtStore(repo),
		Accounts: g.CredentialsProvideraccounts(),
		Now:      nil, // optional — no provider
	})
}

// newWorktreeReclaim constructs the worktree-reclaim handler (internal/handlers/worktree_reclaim).
func (g *Graph) newWorktreeReclaim() (*worktree_reclaim.Service, error) {
	return worktree_reclaim.New(worktree_reclaim.Deps{
		Logger:  g.Log,
		Config:  g.Cfg,
		Repo:    rowreads.Of(g.ORM()),
		Chats:   store.NewChatExtStore(g.ORM()),
		Daemons: store.NewDaemonExtStore(g.ORM()),
		Sender:  g.APIDaemonRouter().NATSDaemonRouter,
	})
}

// newChatUpdateHeadsBackfill constructs the ChatUpdateHeadsBackfill provider (NewChatUpdateHeadsBackfill, internal/app/providers_api.go).
func (g *Graph) newChatUpdateHeadsBackfill() (*ChatUpdateHeadsBackfill, error) {
	return NewChatUpdateHeadsBackfill(ChatUpdateHeadsBackfillDeps{
		Updates: chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
		Locks:   g.DBLocks(),
	})
}

// newSharing constructs the sharing handler (internal/handlers/sharing):
// read-only sharing of chats, projects and saved workflows with their org's
// live members.
func (g *Graph) newSharing() (*sharing.Service, error) {
	o := g.ORM()
	return sharing.New(sharing.Deps{
		Logger:         g.Log,
		Config:         g.Cfg,
		Chats:          store.NewChatsWithActivityExtStore(o),
		Projects:       store.NewProjectExtStore(o),
		WorkflowDrafts: g.Workflowdrafts(),
		Shares:         store.NewShareEventExtStore(o),
		Members:        store.NewChatMemberExtStore(o),
		Tx:             o,
		Orgs:           g.OrgResolver(),
		// SetChatMember grants only with chat_collaboration.enabled.
		Collaboration: g.ApiServerConfig.GetChatCollaboration(),
		// SetChatAccess sets a chat to follow only with chat_follow.enabled.
		ChatFollow: g.ApiServerConfig.GetChatFollow(),
	})
}

// newAutomationTakeover constructs the automation-takeover handler
// (internal/handlers/automation_takeover): an org admin's takeover of a
// departed member's automations. It decides who may take a trigger; the
// trigger handler does the adopting, re-validating it as its new owner.
func (g *Graph) newAutomationTakeover() (*automation_takeover.Service, error) {
	return automation_takeover.New(automation_takeover.Deps{
		Logger:       g.Log,
		Config:       g.Cfg,
		TriggerReads: store.NewTriggerExtStore(g.ORM()),
		Offers:       g.Triggerowner(),
		Triggers:     g.Trigger(),
		Now:          nil, // optional — no provider
	})
}

// newOrgProviderAccount constructs the org-provider-account handler
// (internal/handlers/org_provider_account). Adding an org account or binding a
// workspace is gated by ApiServerConfig orgs.provider_accounts_enabled
// (NewOrgProviderAccount); nothing else it does is.
func (g *Graph) newOrgProviderAccount() (*org_provider_account.Service, error) {
	return NewOrgProviderAccount(g.ApiServerConfig, org_provider_account.Deps{
		Logger:      g.Log,
		Config:      g.Cfg,
		Accounts:    g.CredentialsProvideraccounts(),
		OrgAccounts: g.CredentialsOrgaccounts(),
		ValidateKey: keyvalidate.Validate,
		OrgRollout:  g.ApiServerConfig.GetOrgs(), // NewOrgProviderAccount sets the same, from the config it is given
		Seats:       g.Seatmatch(),
		ChatWaker:   orgAccountChatWaker(g.Providerbackoff(), g.TemporalClient()),
	})
}

// newOrgCredentialSweep constructs the OrgCredentialSweep provider (NewOrgCredentialSweep, internal/app/org_credentials_sweep.go).
func (g *Graph) newOrgCredentialSweep() (*OrgCredentialSweep, error) {
	return NewOrgCredentialSweep(OrgCredentialSweepDeps{
		OrgAccounts: g.CredentialsOrgaccounts(),
		Authority:   g.TokenAuthority(),
	})
}

// newPrivacy constructs the privacy package (internal/privacy): each user's
// analytics and crash-reporting choices, kept as user-level settings.
func (g *Graph) newPrivacy() (privacy.Service, error) {
	svc, err := privacy.New(privacy.Deps{
		Logger:   g.Log,
		Config:   g.Cfg,
		Settings: store.NewSettingExtStore(g.ORM()),
	})
	if err != nil {
		return nil, err
	}
	return privacy.NewServiceWithForgeMiddleware(svc), nil
}

// newProviderbackoff constructs the providerbackoff package
// (internal/providerbackoff): the markers a thread parked on a provider leaves.
func (g *Graph) newProviderbackoff() (providerbackoff.Service, error) {
	svc, err := providerbackoff.New(providerbackoff.Deps{
		Logger:   g.Log,
		Config:   g.Cfg,
		Markers:  store.NewProviderBackoffExtStore(g.ORM()),
		Tx:       g.ORM(),
		Activity: chatactivity.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
	})
	if err != nil {
		return nil, err
	}
	return providerbackoff.NewServiceWithForgeMiddleware(svc), nil
}

// newLlmusage constructs the llmusage package (internal/llmusage): the
// per-call usage ledger and its retention.
func (g *Graph) newLlmusage() (llmusage.Service, error) {
	svc, err := llmusage.New(llmusage.Deps{
		Logger:        g.Log,
		Config:        g.Cfg,
		Ledger:        store.NewLlmCallUsageExtStore(g.ORM()),
		Tools:         store.NewToolCallUsageExtStore(g.ORM()),
		Contributions: store.NewChangeContributionExtStore(g.ORM()),
		Tx:            g.ORM(),
	})
	if err != nil {
		return nil, err
	}
	return llmusage.NewServiceWithForgeMiddleware(svc), nil
}

// newDaemonmirror constructs the daemonmirror package (internal/daemonmirror):
// the registry replica of the control plane's daemon set.
func (g *Graph) newDaemonmirror() (daemonmirror.Service, error) {
	o := g.ORM()
	svc, err := daemonmirror.New(daemonmirror.Deps{
		Logger:    g.Log,
		Config:    g.Cfg,
		Daemons:   daemonmirror.NewStores(o),
		Tx:        g.ORM(),
		Lifecycle: rowreads.Of(g.ORM()),
		Updates:   chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
	})
	if err != nil {
		return nil, err
	}
	return daemonmirror.NewServiceWithForgeMiddleware(svc), nil
}

// newSeatmatch constructs the seatmatch package (internal/seatmatch).
func (g *Graph) newSeatmatch() (seatmatch.Service, error) {
	svc, err := seatmatch.New(seatmatch.Deps{
		Logger:  g.Log,
		Config:  g.Cfg,
		Store:   seatmatchStore{g.CredentialsProvideraccounts(), g.CredentialsOrgaccounts()},
		Members: g.OrgResolver(),
		// Attributing seats is off until every replica and the rollback target honour a
		// seat's org (orgs.provider_workspace_seats_enabled).
		Rollout: g.ApiServerConfig.GetOrgs(),
	})
	if err != nil {
		return nil, err
	}
	return seatmatch.NewServiceWithForgeMiddleware(svc), nil
}

// newTriggerowner constructs the triggerowner package (internal/triggerowner):
// the one writer of a trigger's owner after it is created (the takeover).
func (g *Graph) newTriggerowner() (triggerowner.Service, error) {
	o := g.ORM()
	owned, trigs := store.NewTriggerOwnerExtStore(o), store.NewTriggerExtStore(o)
	svc, err := triggerowner.New(triggerowner.Deps{
		Logger:    g.Log,
		Config:    g.Cfg,
		Tx:        o,
		Locks:     owned,
		Triggers:  trigs,
		Adoptions: owned,
		Offers:    owned,
		OrgReads:  owned,
		Now:       nil, // optional — no provider
	})
	if err != nil {
		return nil, err
	}
	return triggerowner.NewServiceWithForgeMiddleware(svc), nil
}

// newOrgUsage constructs the org-usage handler (internal/handlers/org_usage):
// an org's billing:read holders read its org-funded usage, priced at list
// through control-plane (InternalControlPlane; nil shows no estimates).
func (g *Graph) newOrgUsage() (*org_usage.Service, error) {
	repo := g.ORM()
	return org_usage.New(org_usage.Deps{
		Logger:   g.Log,
		Config:   g.Cfg,
		Usage:    store.NewLlmOrgUsageDailyExtStore(repo),
		Accounts: g.CredentialsProvideraccounts(),
		Prices:   g.InternalControlPlane().Client(),
		Now:      nil, // optional — no provider
	})
}

// newOrgPolicyImpact constructs the org-policy-impact handler (internal/handlers/org_policy_impact).
func (g *Graph) newOrgPolicyImpact() (*org_policy_impact.Service, error) {
	repo := g.ORM()
	return org_policy_impact.New(org_policy_impact.Deps{
		Logger:     g.Log,
		Config:     g.Cfg,
		Calls:      store.NewLlmCallUsageExtStore(repo),
		Chats:      store.NewChatsWithActivityExtStore(repo),
		Now:        nil, // optional — no provider
		Attendance: g.OrgPolicyAttendance(),
	})
}

// newOrgPolicyAttendance constructs the OrgPolicyAttendance provider (NewOrgPolicyAttendance, internal/app/providers_api.go).
func (g *Graph) newOrgPolicyAttendance() (handlers.Attendance, error) {
	return NewOrgPolicyAttendance(OrgPolicyAttendanceDeps{
		Store:     g.ORM(),
		Publisher: g.UpdatePublisher(),
	})
}

// newWorkflowCheckSyncer constructs the WorkflowCheckSyncer provider (NewWorkflowCheckSyncer, internal/app/providers_worker.go).
func (g *Graph) newWorkflowCheckSyncer() (*workflowcheck.Syncer, error) {
	return NewWorkflowCheckSyncer(WorkflowCheckSyncerDeps{
		Checks:     g.SyncingChecks(),
		Policies:   g.OrgPolicyResolver(),
		Membership: g.OrgResolver(),
	})
}

// newCoverageSource constructs the coverage-source handler
// (internal/handlers/coverage_source): a covered file's source, read from
// GitHub with the viewer's own token once control-plane confirms a retained
// coverage report names it. Without a control plane, or without a way to
// read GitHub as the viewer, every read is NOT_YET_AVAILABLE. A read, never
// a checkout or a build: the owner allowed it on the API server
// (2026-11-27), bounded in memory (ghblobs.MaxBytes per blob, a bounded
// number in flight, the handler's capped cache).
func (g *Graph) newCoverageSource() (*coverage_source.Service, error) {
	blobs, err := CoverageSourceBlobs(g.ORM(), g.CredentialsConnectionvault(), g.Vault(), g.ServerProcessConfig.GetControlPlane(), g.IntegrationSettings())
	if err != nil {
		return nil, err
	}
	return coverage_source.New(coverage_source.Deps{
		Logger:   g.Log,
		Config:   g.Cfg,
		Projects: rowreads.Publishing(g.ORM(), g.UpdatePublisher()),
		Orgs:     g.OrgResolver(),
		Reports:  g.CallerControlPlane().Client(),
		Blobs:    blobs,
		Now:      nil, // optional — no provider
	})
}

// newPullRequestRecord constructs the pull-request-record handler (internal/handlers/pull_request_record).
func (g *Graph) newPullRequestRecord() (*pull_request_record.Service, error) {
	return pull_request_record.New(pull_request_record.Deps{
		Logger: g.Log,
		Config: g.Cfg,
		Store:  store.NewPrRecordExtStore(g.ORM()),
		Now:    nil, // optional — no provider
	})
}

// newORM constructs the ORM provider (NewORM, internal/app/providers.go).
func (g *Graph) newORM() (*orm.Client, error) {
	return NewORM(ORMDeps{
		Pools: g.DBPools(),
	})
}

// newIntegrationsWriteledger constructs the integrations/writeledger package (internal/integrations/writeledger).
func (g *Graph) newIntegrationsWriteledger() (writeledger.Service, error) {
	return writeledger.NewServiceWithForgeMiddleware(writeledger.New(writeledger.Deps{
		Store:     g.WriteLedgerStore(),
		Runs:      writeledger.NewRuns(g.ORM()),
		Workflows: store.NewWorkflowExtStore(g.ORM()),
		PRLinks:   g.Chatprlinks(),
		Now:       time.Now, // framework clock
	})), nil
}

// newWriteLedgerStore constructs the WriteLedgerStore provider (NewWriteLedgerStore, internal/app/providers_worker.go).
func (g *Graph) newWriteLedgerStore() (writeledger.Store, error) {
	return NewWriteLedgerStore(WriteLedgerStoreDeps{
		DB: g.ORM(),
	})
}

// newProjectaccess constructs the projectaccess package (internal/projectaccess).
func (g *Graph) newProjectaccess() (projectaccess.Service, error) {
	return projectaccess.NewServiceWithForgeMiddleware(projectaccess.New(projectaccess.Deps{
		Store: store.NewProjectExtStore(g.ORM()),
	})), nil
}

func (g *Graph) newCredentialsAutomationtokens() (automationtokens.Service, error) {
	svc, err := automationtokens.New(automationtokens.Deps{DB: g.ORM(), Sealer: g.Vault()})
	if err != nil {
		return nil, err
	}
	return automationtokens.NewServiceWithForgeMiddleware(svc), nil
}

func (g *Graph) newCredentialsProvideraccounts() (provideraccounts.Service, error) {
	svc, err := provideraccounts.New(provideraccounts.Deps{DB: g.ORM(), Sealer: g.Vault()})
	if err != nil {
		return nil, err
	}
	return provideraccounts.NewServiceWithForgeMiddleware(svc), nil
}

func (g *Graph) newCredentialsConnectionvault() (connectionvault.Service, error) {
	svc, err := connectionvault.New(connectionvault.Deps{DB: g.ORM()})
	if err != nil {
		return nil, err
	}
	return connectionvault.NewServiceWithForgeMiddleware(svc), nil
}

func (g *Graph) newCredentialsOrgaccounts() (orgaccounts.Service, error) {
	svc, err := orgaccounts.New(orgaccounts.Deps{DB: g.ORM(), Sealer: g.Vault()})
	if err != nil {
		return nil, err
	}
	return orgaccounts.NewServiceWithForgeMiddleware(svc), nil
}

func (g *Graph) newConnectorGrants() (connectorgrant.Store, error) {
	return NewConnectorGrants(ConnectorGrantsDeps{
		DB: g.ORM(),
	})
}

// newChangeController constructs the ChangeController provider (NewChangeController, internal/app/providers_worker.go).
func (g *Graph) newChangeController() (tools.ChangeController, error) {
	return NewChangeController(ChangeControllerDeps{
		DB:           g.ORM(),
		ControlPlane: g.ServerProcessConfig.GetControlPlane(),
	}), nil
}

// newStatusNoticeController constructs the StatusNoticeController provider (NewStatusNoticeController, internal/app/providers_worker.go).
func (g *Graph) newStatusNoticeController() (tools.StatusNoticeController, error) {
	return NewStatusNoticeController(StatusNoticeControllerDeps{
		DB:           g.ORM(),
		ControlPlane: g.ServerProcessConfig.GetControlPlane(),
	}), nil
}

// newSecretLister constructs the SecretLister provider (NewSecretLister, internal/app/providers_worker.go).
func (g *Graph) newSecretLister() (tools.SecretLister, error) {
	return NewSecretLister(SecretListerDeps{
		ControlPlane: g.ServerProcessConfig.GetControlPlane(),
	}), nil
}

// newSecretExecResolver constructs the SecretExecResolver provider (NewSecretExecResolver, internal/app/providers_secret_exec.go).
func (g *Graph) newSecretExecResolver() (secretexec.Resolver, error) {
	return NewSecretExecResolver(SecretExecResolverDeps{
		DB:           g.ORM(),
		ControlPlane: g.ServerProcessConfig.GetControlPlane(),
		Worker:       g.WorkerConfig,
		Logger:       g.Log,
	}), nil
}

// newRecordOnlyChecks constructs the RecordOnlyChecks provider (NewRecordOnlyChecks, internal/app/variant_record_only_checks.go).
func (g *Graph) newRecordOnlyChecks() (*RecordOnlyChecks, error) {
	return NewRecordOnlyChecks(RecordOnlyChecksDeps{
		DB: g.ORM(),
	})
}

// newSyncingChecks constructs the SyncingChecks provider (NewSyncingChecks, internal/app/variant_syncing_checks.go).
func (g *Graph) newSyncingChecks() (*SyncingChecks, error) {
	return NewSyncingChecks(SyncingChecksDeps{
		DB:          g.ORM(),
		Credentials: g.WorkerIntegrationCredentials(),
	})
}

// newAppaudience tells the control plane who can open each hosted app's
// project, signed as this process (its internal service). Self-hosted (no
// control plane) sends nothing.
func (g *Graph) newAppaudience() (appaudience.Service, error) {
	d := appaudience.Deps{
		DB:           g.ORM(),
		ControlPlane: nil, // set below when this process can sign as the internal service
	}
	if cp := g.InternalControlPlane().Client(); cp != nil {
		d.ControlPlane = cp
	}
	return appaudience.NewServiceWithForgeMiddleware(appaudience.New(d)), nil
}

// newProjectappdelete is the deletion of a deleted project's hosted apps,
// over the control plane signed as this process (its internal service): the
// control plane re-checks the acting person's role itself. Self-hosted (no
// control plane) deletes no apps.
func (g *Graph) newProjectappdelete() (projectappdelete.Service, error) {
	d := projectappdelete.Deps{
		DB:           g.ORM(),
		ControlPlane: nil, // set below when this process can sign as the internal service
		Now:          nil, // optional — no provider
	}
	if cp := g.InternalControlPlane().Client(); cp != nil {
		d.ControlPlane = cp
	}
	return projectappdelete.NewServiceWithForgeMiddleware(projectappdelete.New(d)), nil
}

// newProjectpurge constructs the projectpurge package (internal/projectpurge).
func (g *Graph) newProjectpurge() (projectpurge.Service, error) {
	return projectpurge.NewServiceWithForgeMiddleware(projectpurge.New(projectpurge.Deps{
		DB:   g.ORM(), // the project's ORM client
		Runs: g.RunLifecycle(),
		Now:  nil, // optional — no provider
	})), nil
}

// newChatTrace constructs the chat-trace handler (internal/handlers/chat_trace):
// a chat's Trace/Cost tab, its spans read through control-plane
// (ChatTraceSpans; nil answers every trace without spans, PARTIAL).
func (g *Graph) newChatTrace() (*chat_trace.Service, error) {
	return chat_trace.New(chat_trace.Deps{
		Logger: g.Log,
		Config: g.Cfg,
		Store:  store.NewLlmCallUsageExtStore(g.ORM()),
		Chats:  store.NewChatExtStore(g.ORM()),
		Spans:  ChatTraceSpans(g.ServerProcessConfig.GetControlPlane()),
		Now:    nil, // optional — no provider
	})
}

// newChangeAttribution constructs the change-attribution handler
// (internal/handlers/change_attribution): a release's "Made by" column. It
// reads the access snapshots and never writes them (ChangeAttributionGitHub).
func (g *Graph) newChangeAttribution() (*change_attribution.Service, error) {
	return change_attribution.New(change_attribution.Deps{
		Logger:  g.Log,
		Config:  g.Cfg,
		Changes: store.NewChangeAttributionExtStore(g.ORM()),
		Grants:  store.NewPipelineStatusExtStore(g.ORM()),
		GitHub:  ChangeAttributionGitHub(g.GitHubAccess()),
		Now:     nil, // optional — no provider
	})
}

// newChatprlinks constructs the chatprlinks package (internal/chatprlinks).
func (g *Graph) newChatprlinks() (chatprlinks.Service, error) {
	svc, err := chatprlinks.New(chatprlinks.Deps{
		Store:  store.NewChatPrLinkExtStore(g.ORM()),
		Chats:  store.NewChatsWithActivityExtStore(g.ORM()),
		Now:    time.Now,               // framework clock
		Config: g.Cfg.GetChatPrLinks(), // defaults off until safe readers are the supported rollback baseline
	})
	if err != nil {
		return nil, err
	}
	return chatprlinks.NewServiceWithForgeMiddleware(svc), nil
}

// newApprovalwrite constructs the approval card writer (internal/approvalwrite):
// the approval rows, and the chat activity each card changes.
func (g *Graph) newApprovalwrite() (approvalwrite.Service, error) {
	svc, err := approvalwrite.New(approvalwrite.Deps{
		Logger:    g.Log,
		Config:    g.Cfg,
		Approvals: store.NewApprovalExtStore(g.ORM()),
		Activity:  chatactivity.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
	})
	if err != nil {
		return nil, err
	}
	return approvalwrite.NewServiceWithForgeMiddleware(svc), nil
}

// newMessagewrite constructs the transactional message writer
// (internal/messagewrite) over the generated stores. Tx is the repository,
// whose RunTx keeps the retry classification; Updates and Publisher publish to the hubs (UpdatePublisher) after the commit of the
// context they are handed.
func (g *Graph) newMessagewrite() (messagewrite.Service, error) {
	o := g.ORM()
	svc, err := messagewrite.New(messagewrite.Deps{
		Tx:          g.ORM(),
		Order:       store.NewMessageOrderCounterExtStore(o),
		Messages:    store.NewMessageExtStore(o),
		Windows:     store.NewContextWindowExtStore(o),
		Threads:     store.NewThreadExtStore(o),
		Workflows:   store.NewWorkflowExtStore(o),
		Blocks:      store.NewMessageContentBlockExtStore(o),
		Attachments: store.NewAttachmentExtStore(o),
		Updates:     chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
		Publisher:   g.UpdatePublisher(),
	})
	if err != nil {
		return nil, err
	}
	return messagewrite.NewServiceWithForgeMiddleware(svc), nil
}

func (g *Graph) newCallerControlPlane() (*CallerControlPlane, error) {
	return NewCallerControlPlane(CallerControlPlaneDeps{
		ControlPlane: g.ServerProcessConfig.GetControlPlane(),
	})
}

func (g *Graph) newInternalControlPlane() (*InternalControlPlane, error) {
	return NewInternalControlPlane(InternalControlPlaneDeps{
		ControlPlane: g.ServerProcessConfig.GetControlPlane(),
	})
}

// newFeatureGate constructs the FeatureGate provider (NewFeatureGate,
// internal/app/providers_gtm.go): one Gate for every GTM surface of the
// process, over the org resolver authz decides with.
func (g *Graph) newFeatureGate() (featuregate.Gate, error) {
	return NewFeatureGate(FeatureGateDeps{
		Gtm:        g.ServerProcessConfig.GetGtm(),
		Work:       g.ServerProcessConfig.GetWork(),
		OptIns:     g.Orgfeatures(),
		Membership: g.OrgResolver(),
		Logger:     g.Log,
		Authority:  g.TokenAuthority(),
	})
}

// newGtmDomain constructs the GtmDomain provider (NewGtmDomain,
// internal/app/providers_gtm.go).
func (g *Graph) newGtmDomain() (*GtmDomain, error) {
	return NewGtmDomain(GtmDomainDeps{
		DB:              g.ORM(),
		Gate:            g.FeatureGate(),
		ConnectionVault: g.CredentialsConnectionvault(),
		Assets:          g.GtmAssets(),
		Connections:     g.APIConnections(),
		ControlPlane:    g.ServerProcessConfig.GetControlPlane(),
		WorkflowDrafts:  g.Workflowdrafts(),
		Gtm:             g.ServerProcessConfig.GetGtm(),
		Network:         g.ServerProcessConfig.GetNetwork(),
		WriteLedger:     g.IntegrationsWriteledger(),
		Orgs:            g.OrgResolver(),
		Inbox:           chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
	})
}

// newGtmAssets constructs the GtmAssets provider (NewGtmAssets,
// internal/app/providers_gtm.go): the GTM assets bucket, or none.
func (g *Graph) newGtmAssets() (*GtmAssets, error) {
	return NewGtmAssets(GtmAssetsDeps{
		Ctx:    g.Ctx,
		Assets: g.ServerProcessConfig.GetGtmAssets(),
		Logger: g.Log,
	})
}

// newGtmAssetSweep constructs the GtmAssetSweep provider (NewGtmAssetSweep,
// internal/app/providers_gtm.go).
func (g *Graph) newGtmAssetSweep() (*GtmAssetSweep, error) {
	return NewGtmAssetSweep(GtmAssetSweepDeps{
		DB:     g.ORM(),
		Assets: g.GtmAssets(),
		Locks:  g.DBLocks(),
	})
}

// newWorkerGtmDomain constructs the WorkerGtmDomain provider
// (NewWorkerGtmDomain, internal/app/providers_gtm.go).
func (g *Graph) newWorkerGtmDomain() (*WorkerGtmDomain, error) {
	// Where the worker's GTM domain stores assets: through the API server's
	// relay when RELIANT_WORKER_GTM_ASSETS_API_URL is set (the worker then
	// never opens the bucket, so it holds no bucket identity), else the
	// GTM_ASSETS_* bucket itself (GtmAssets), as before.
	var assets *GtmAssets
	if g.WorkerConfig.GetGtmAssetsApiUrl() != "" {
		relay, err := buildWorkerGtmAssetRelay(WorkerGtmAssetRelayDeps{
			Worker:       g.WorkerConfig,
			ControlPlane: g.ServerProcessConfig.GetControlPlane(),
			Logger:       g.Log,
		})
		if err != nil {
			return nil, err
		}
		assets = relay
	} else {
		assets = g.GtmAssets()
	}
	return NewWorkerGtmDomain(WorkerGtmDomainDeps{
		DB:              g.ORM(),
		Gate:            g.FeatureGate(),
		ConnectionVault: g.CredentialsConnectionvault(),
		Credentials:     g.WorkerIntegrationCredentials(),
		WriteLedger:     g.IntegrationsWriteledger(),
		ControlPlane:    g.ServerProcessConfig.GetControlPlane(),
		Tokens:          g.TokenAuthority(),
		Gtm:             g.ServerProcessConfig.GetGtm(),
		Logger:          g.Log,
		Assets:          assets,
		WorkflowDrafts:  g.Workflowdrafts(),
		Network:         g.ServerProcessConfig.GetNetwork(),
		Orgs:            g.OrgResolver(),
		Inbox:           chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
	})
}

// newPipeline constructs the pipeline handler (internal/handlers/pipeline).
// pipeline.enabled reaches the API server here (G4): off, every rpc refuses.
func (g *Graph) newPipeline() (*pipeline.Service, error) {
	capabilityGrants, err := pipelineGrants(g.ORM(), g.UpdatePublisher())
	if err != nil {
		return nil, err
	}
	return pipeline.New(pipeline.Deps{
		Logger: g.Log,
		Config: g.Cfg,
		// Only the switch, never the whole pipeline block: the block also
		// holds the worker's merge-queue caller secret
		// (pipeline.github_queue_app_caller_secret), and the API root's
		// config reach must not include it.
		Pipeline: &configv1.PipelineConfig{Enabled: g.ServerProcessConfig.GetPipeline().GetEnabled()},
		Store:    pipelinestore.Publishing(g.ORM(), g.UpdatePublisher()),
		Queue:    store.NewPipelineQueueExtStore(g.ORM()),
		Now:      nil, // optional — no provider
		Grants:   capabilityGrants,
	})
}

// newSvcGtm constructs the gtm handler (internal/handlers/gtm).
func (g *Graph) newSvcGtm() (*svcGtm.Service, error) {
	return svcGtm.New(svcGtm.Deps{
		Logger:      g.Log,
		Config:      g.Cfg,
		Service:     g.GtmDomain().Service,
		SharePage:   g.GtmSharePage(),
		OrgFeatures: g.Orgfeatures(),
		Gtm:         g.ServerProcessConfig.GetGtm(),
	})
}

// newGtmSharePage constructs the GtmSharePage provider (NewGtmSharePage,
// internal/app/providers_gtm.go): the public share-link page.
func (g *Graph) newGtmSharePage() (*GtmSharePage, error) {
	return NewGtmSharePage(GtmSharePageDeps{
		Domain: g.GtmDomain(),
		Gtm:    g.ServerProcessConfig.GetGtm(),
		API:    g.ApiServerConfig,
		Logger: g.Log,
	})
}

// newProjectGroup constructs the project-group handler
// (internal/handlers/project_group): named groups of projects, resolved per
// caller.
func (g *Graph) newProjectGroup() (*project_group.Service, error) {
	o := g.ORM()
	return project_group.New(project_group.Deps{
		Logger:  g.Log,
		Config:  g.Cfg,
		Groups:  store.NewProjectGroupExtStore(o),
		Members: g.projectGroupResolver(),
		Shares:  store.NewShareEventExtStore(o),
		Tx:      o,
		Orgs:    g.OrgResolver(),
	})
}

// projectGroupResolver resolves a project group's members, and an org's
// tags, for one caller (internal/projectgroups): over the projects they may
// read, never more.
func (g *Graph) projectGroupResolver() projectgroups.Resolver {
	o := g.ORM()
	return projectgroups.Resolver{ByID: store.NewProjectExtStore(o), Tagged: store.NewShareEventExtStore(o)}
}

// newRunlog constructs the runlog package (internal/runlog): the run event
// log's read, which Engine's StreamRunEvents will serve.
func (g *Graph) newRunlog() (runlog.Service, error) {
	svc, err := runlog.New(runlog.Deps{
		Logger: g.Log,
		Config: g.Cfg,
		Events: store.NewRunEventLogExtStore(g.ORM()),
		Runs:   store.NewWorkflowExtStore(g.ORM()),
		Chats:  store.NewChatExtStore(g.ORM()),
	})
	if err != nil {
		return nil, err
	}
	return runlog.NewServiceWithForgeMiddleware(svc), nil
}

// newWebhookout constructs the webhookout package (internal/webhookout): the
// management of Reliant Engine's webhook endpoints, their secrets and their
// delivery log. An endpoint URL is checked against the guard delivery dials
// through (netguard's hosted policy, as http/request@1's guard is, whatever
// allow_private_egress says). Principals is auth's: an org's service account
// (an Engine app key) manages its org's endpoints, as do its owners and
// admins.
func (g *Graph) newWebhookout() (webhookout.Service, error) {
	orm := g.ORM()
	svc, err := webhookout.New(webhookout.Deps{
		Endpoints:  store.NewWebhookEndpointExtStore(orm),
		Secrets:    store.NewWebhookEndpointSecretExtStore(orm),
		Deliveries: store.NewWebhookDeliveryExtStore(orm),
		Attempts:   store.NewWebhookDeliveryAttemptExtStore(orm),
		Vault:      g.Vault(),
		Starter:    webhookdelivery.Starter{Client: g.TemporalClient().Client, TaskQueue: v2workflow.SharedTaskQueue},
		URLs:       netguard.Policy{},
		Principals: webhookout.AuthPrincipals{},
		Now:        nil, // optional — no provider
	})
	if err != nil {
		return nil, err
	}
	return webhookout.NewServiceWithForgeMiddleware(svc), nil
}

// newWebhookoutSender constructs the webhookout/sender package (internal/webhookout/sender).
func (g *Graph) newWebhookoutSender() (sender.Service, error) {
	svc, err := sender.New(sender.Deps{
		Guard: nil, // optional — no provider
	})
	if err != nil {
		return nil, err
	}
	return sender.NewServiceWithForgeMiddleware(svc), nil
}

// newEngineRun constructs the engine-run handler (internal/handlers/engine_run).
func (g *Graph) newEngineRun() (*engine_run.Service, error) {
	return engine_run.New(engine_run.Deps{
		Logger:    g.Log,
		Config:    g.Cfg,
		Runs:      g.Run(),
		Records:   store.NewEngineRunExtStore(g.ORM()),
		Events:    g.Runlog(),
		Gate:      g.EngineGate(),
		Orgs:      engineOrgs(g.OrgResolver()),
		EndUsers:  g.Endusers(),
		Admission: g.Engineadmission(),
		Catalog:   g.Workflowcatalog(),
		// The app's hidden app project, created on its first run.
		AppProjects: store.NewEngineAppProjectExtStore(g.ORM()),
	})
}

// newEngineGate constructs the EngineGate provider (NewEngineGate,
// internal/app/providers_engine.go).
func (g *Graph) newEngineGate() (*EngineGate, error) {
	return NewEngineGate(EngineGateDeps{
		Authority:  g.TokenAuthority(),
		Membership: g.OrgResolver(),
		Logger:     g.Log,
	})
}

// newEngineEndUser constructs the engine-end-user handler (internal/handlers/engine_end_user).
func (g *Graph) newEngineEndUser() (*engine_end_user.Service, error) {
	return engine_end_user.New(engine_end_user.Deps{
		Logger:    g.Log,
		Config:    g.Cfg,
		EndUsers:  g.Endusers(),
		Tokens:    g.TokenAuthority(),
		Lifecycle: store.NewEngineEndUserExtStore(g.ORM()),
		// Slice 1 seals nothing per end user; slice 2's vault TenantEndUser
		// replaces it (engine design §4.2).
		Shredder: endusers.NoShred{},
		Gate:     g.EngineGate(),
	})
}

// newEndusers constructs Reliant Engine's end users (internal/endusers) over
// the ORM store: what the engine handlers resolve, manage and delete them
// through.
func (g *Graph) newEndusers() (endusers.Service, error) {
	return endusers.NewServiceWithForgeMiddleware(endusers.NewInstrumented(endusers.Deps{Store: store.NewEngineEndUserExtStore(g.ORM()),
		NewID: func() string { return ulid.Make().String() }, // framework id generator
	})), nil
}

// newEngineApproval constructs the engine-approval handler (internal/handlers/engine_approval).
func (g *Graph) newEngineApproval() (*engine_approval.Service, error) {
	return engine_approval.New(engine_approval.Deps{
		Logger:    g.Log,
		Config:    g.Cfg,
		Approvals: g.Approval(),
		Questions: g.Question(),
		Pending:   store.NewEngineRunExtStore(g.ORM()),
		Gate:      g.EngineGate(),
		Orgs:      engineOrgs(g.OrgResolver()),
	})
}

// newEngineWorkflow constructs the engine-workflow handler (internal/handlers/engine_workflow).
func (g *Graph) newEngineWorkflow() (*engine_workflow.Service, error) {
	return engine_workflow.New(engine_workflow.Deps{
		Logger:  g.Log,
		Config:  g.Cfg,
		Catalog: g.Workflowcatalog(),
		Gate:    g.EngineGate(),
		Orgs:    engineOrgs(g.OrgResolver()),
	})
}

// newWorkflowcatalog constructs the published workflow catalog
// (internal/workflowcatalog): Engine's publish, list and resolve, and the
// resolver an engine run start pins a published version with.
func (g *Graph) newWorkflowcatalog() (workflowcatalog.Service, error) {
	orm := g.ORM()
	// An org's linked GitHub App installations, from control-plane: nil when
	// self-hosted, which refuses publishing a workflow that names one.
	apps, err := gitTokens(g.ServerProcessConfig.GetControlPlane())
	if err != nil {
		return nil, err
	}
	deps := workflowcatalog.Deps{
		Logger:    g.Log,
		Config:    g.Cfg,
		Workflows: store.NewPublishedWorkflowExtStore(orm),
		Versions:  store.NewPublishedWorkflowVersionExtStore(orm),
		Labels:    store.NewPublishedWorkflowLabelExtStore(orm),
		Tx:        orm,
		// A deployment with no orgs leaves Orgs a nil interface (every
		// method is then refused), never a nil *orgs.Resolver.
		Orgs: catalogOrgs(g.OrgResolver()),
		// The connections a bundle names for its agents are checked at
		// publish by the rule a run's call applies.
		OrgConnections: connections.NewResolver(connections.ResolverDeps{
			Owners: connections.NewOwners(orm), Runs: store.NewWorkflowExtStore(orm),
			Store: g.CredentialsConnectionvault(), Tokens: g.APIConnections().Tokens,
		}),
		// A nil gitcredentialclient.Service converts to a nil interface.
		OrgGitHubApps: apps,
	}
	svc, err := workflowcatalog.New(deps)
	if err != nil {
		return nil, err
	}
	return workflowcatalog.NewServiceWithForgeMiddleware(svc), nil
}

// newEngineWebhookEndpoint constructs the engine-webhook-endpoint handler (internal/handlers/engine_webhook_endpoint).
func (g *Graph) newEngineWebhookEndpoint() (*engine_webhook_endpoint.Service, error) {
	return engine_webhook_endpoint.New(engine_webhook_endpoint.Deps{
		Logger:   g.Log,
		Config:   g.Cfg,
		Webhooks: g.Webhookout(),
		Orgs:     engineOrgs(g.OrgResolver()),
		Gate:     g.EngineGate(),
	})
}

// newEngineadmission constructs the engineadmission package
// (internal/engineadmission): Engine's StartRun admission check, asked of
// control-plane as the internal service.
func (g *Graph) newEngineadmission() (engineadmission.Service, error) {
	svc, err := engineadmission.New(engineadmission.Deps{
		Logger:       g.Log,
		Config:       g.Cfg,
		ControlPlane: g.engineAdmitter(),
	})
	if err != nil {
		return nil, err
	}
	return engineadmission.NewServiceWithForgeMiddleware(svc), nil
}

// newEngineusage constructs the engineusage package (internal/engineusage):
// Engine's usage read, control-plane's run-attributed figures (read as the
// internal service; nil when self-hosted) named by this database's runs.
func (g *Graph) newEngineusage() (engineusage.Service, error) {
	svc, err := engineusage.New(engineusage.Deps{
		Logger: g.Log,
		Config: g.Cfg,
		Usage:  g.InternalControlPlane().Client(),
		Runs:   store.NewWorkflowExtStore(g.ORM()),
		Orgs:   g.OrgResolver(),
	})
	if err != nil {
		return nil, err
	}
	return engineusage.NewServiceWithForgeMiddleware(svc), nil
}

// newEngineUsage constructs the engine-usage handler (internal/handlers/engine_usage).
func (g *Graph) newEngineUsage() (*engine_usage.Service, error) {
	return engine_usage.New(engine_usage.Deps{
		Logger: g.Log,
		Config: g.Cfg,
		Usage:  g.Engineusage(),
	})
}

// newMemory constructs the memory package (internal/memory): Reliant's
// scoped memory store. The worker's call_llm reads its core memory block
// from it and the worker binds its server actions (a workflow's
// consolidation step); the memory RPC, agent tools and daemon gateway's
// import of agents' memory files bind to it.
func (g *Graph) newMemory() (memory.Service, error) {
	svc, err := memory.New(memory.Deps{
		Logger: g.Log,
		Config: g.Cfg,
		DB:     g.ORM(),
		Now:    time.Now,                                      // framework clock
		NewID:  func() string { return ulid.Make().String() }, // framework id generator
	})
	if err != nil {
		return nil, err
	}
	return memory.NewServiceWithForgeMiddleware(svc), nil
}

// newWorkflowcarry constructs the workflowcarry package (internal/workflowcarry).
func (g *Graph) newWorkflowcarry() (workflowcarry.Service, error) {
	return workflowcarry.NewServiceWithForgeMiddleware(workflowcarry.New(workflowcarry.Deps{
		Store: g.WorkflowcarryPgcarry(),
	})), nil
}

// newWorkflowcarryPgcarry constructs the workflowcarry/pgcarry package (internal/workflowcarry/pgcarry).
func (g *Graph) newWorkflowcarryPgcarry() (pgcarry.Service, error) {
	return pgcarry.NewServiceWithForgeMiddleware(pgcarry.New(pgcarry.Deps{
		DB: g.ORM(),
	})), nil
}

// newWait constructs the wait handler (internal/handlers/wait).
func (g *Graph) newWait() (*wait.Service, error) {
	return wait.New(wait.Deps{
		Logger:   g.Log,
		Config:   g.Cfg,
		Waits:    store.NewWaitExtStore(g.ORM()),
		ChatRows: store.NewChatExtStore(g.ORM()),
		Refetch:  chatupdates.NewFromORM(g.ORM(), g.ORM(), g.UpdatePublisher()),
	})
}

// newMemories constructs the memories handler (internal/handlers/memories):
// reliant.v1.MemoryService over the memory store.
func (g *Graph) newMemories() (*memories.Service, error) {
	return memories.New(memories.Deps{
		Logger:  g.Log,
		Config:  g.Cfg,
		Memory:  g.Memory(),
		Chats:   store.NewChatExtStore(g.ORM()),
		Threads: store.NewThreadExtStore(g.ORM()),
	})
}

// newLocks constructs the locks package (internal/locks): the named database
// locks, taken in the Repo's database.
func (g *Graph) newLocks() (locks.Service, error) {
	svc, err := locks.New(locks.Deps{
		Logger: g.Log,
		Config: g.Cfg,
		DB:     g.ORM(),
	})
	if err != nil {
		return nil, err
	}
	return locks.NewServiceWithForgeMiddleware(svc), nil
}

// newDBLocks constructs the DBLocks provider (NewDBLocks, internal/app/providers.go).
func (g *Graph) newDBLocks() (dblock.Service, error) {
	return NewDBLocks(DBLocksDeps{
		Sessions: g.Sessions(),
	})
}

// newSessions constructs the Sessions provider (NewSessions, internal/app/providers.go).
func (g *Graph) newSessions() (*Sessions, error) {
	return NewSessions(SessionsDeps{
		Pools: g.DBPools(),
	})
}

// newLinearAccess constructs the LinearAccess provider (NewLinearAccess, internal/app/providers_api.go).
func (g *Graph) newLinearAccess() (*linearaccess.Refresher, error) {
	return NewLinearAccess(LinearAccessDeps{
		ConnectionVault: g.CredentialsConnectionvault(),
		DB:              g.ORM(),
		Vault:           g.Vault(),
		Integrations:    g.IntegrationSettings(),
	})
}

// newLinearAccessLoop constructs the LinearAccessLoop provider (NewLinearAccessLoop, internal/app/providers_api.go).
func (g *Graph) newLinearAccessLoop() (*LinearAccessLoop, error) {
	return NewLinearAccessLoop(LinearAccessLoopDeps{
		Access: g.LinearAccess(),
	})
}

// newLightTool constructs the light-tool handler (internal/handlers/light_tool).
func (g *Graph) newLightTool() (*light_tool.Service, error) {
	lt := g.LightTools()
	deps := light_tool.Deps{
		Logger:        g.Log,
		Config:        g.Cfg,
		Chats:         store.NewChatExtStore(g.ORM()),
		Rows:          projectfacts.NewAppReads(g.ORM()),
		AmbientMemory: rowreads.Of(g.ORM()),
		Projects:      g.Projectaccess(),
		Orgs:          g.OrgResolver(),
		ChatAudience:  store.NewMemoryScopeExtStore(g.ORM()),
		RuleFiles:     store.NewProjectConfigExtStore(g.ORM()),
		Memory:        g.Memory(),
		Executor:      lt.Executor,
		Connections:   lt.Factory,
		Forge:         nil, // optional — no provider
	}
	if lt.Forge != nil {
		// Assigned only when there is one: a nil pointer in the interface
		// would read as a control plane.
		deps.Forge = lt.Forge
	}
	return light_tool.New(deps)
}

func (g *Graph) newLightTools() (*LightTools, error) {
	return NewLightTools(LightToolsDeps{
		ConnectionVault: g.CredentialsConnectionvault(),
		Connections:     g.APIConnections(),
		ControlPlane:    g.ServerProcessConfig.GetControlPlane(),
		Network:         g.ServerProcessConfig.GetNetwork(),
		Integrations:    g.ServerProcessConfig.GetIntegrations(),
		DB:              g.ORM(),
	})
}

// newWebpush constructs the Web Push sender (internal/webpush). With no VAPID
// key it reports push notifications unavailable and sends nothing.
func (g *Graph) newWebpush() (webpush.Service, error) {
	svc, err := webpush.New(webpush.Deps{
		Config: g.ServerProcessConfig.GetWebPush(),
		Guard:  nil, // optional — no provider
		TLS:    nil, // optional — no provider
		Now:    nil, // optional — no provider
	})
	if err != nil {
		return nil, err
	}
	return webpush.NewServiceWithForgeMiddleware(svc), nil
}

// newNotifyPushchannel constructs the push notification channel
// (internal/notify/pushchannel) over the devices people registered.
func (g *Graph) newNotifyPushchannel() (pushchannel.Service, error) {
	svc, err := pushchannel.New(pushchannel.Deps{
		Logger:  g.Log,
		Devices: store.NewPushSubscriptionExtStore(g.ORM()),
		Sender:  g.Webpush(),
		Now:     nil, // optional — no provider
	})
	if err != nil {
		return nil, err
	}
	return pushchannel.NewServiceWithForgeMiddleware(svc), nil
}

// newPush constructs the push handler (internal/handlers/push).
func (g *Graph) newPush() (*push.Service, error) {
	deps := push.Deps{
		Logger:        g.Log,
		Config:        g.Cfg,
		Devices:       store.NewPushSubscriptionExtStore(g.ORM()),
		Sender:        g.Webpush(),
		Channel:       g.NotifyPushchannel(),
		Settings:      store.NewNotificationChannelExtStore(g.ORM()),
		Notifications: g.ApiServerConfig.GetNotifications(),
		Sessions:      nil, // optional — no provider
		Now:           nil, // optional — no provider
	}
	if sessions := g.SignInSessions(); sessions != nil {
		// Assigned only when there is one: a nil pointer in the interface
		// would read as a session store.
		deps.Sessions = sessions.Manager
	}
	return push.New(deps)
}

// newSvcWork constructs the work handler (internal/handlers/work).
func (g *Graph) newSvcWork() (*svcWork.Service, error) {
	return svcWork.New(svcWork.Deps{
		Logger:        g.Log,
		Config:        g.Cfg,
		Domain:        g.WorkDomain().Service,
		Notifications: g.ApiServerConfig.GetNotifications(),
	})
}

// newWorkDomain constructs the WorkDomain provider (NewWorkDomain, internal/app/providers_work.go).
func (g *Graph) newWorkDomain() (*WorkDomain, error) {
	return NewWorkDomain(WorkDomainDeps{
		Work:       g.ServerProcessConfig.GetWork(),
		DB:         g.ORM(),
		Authority:  g.TokenAuthority(),
		Membership: g.OrgResolver(),
		Logger:     g.Log,
	})
}

// newWorkClaimSweep constructs the WorkClaimSweep provider (NewWorkClaimSweep, internal/app/work_claim_sweep.go).
func (g *Graph) newWorkClaimSweep() (*WorkClaimSweep, error) {
	return NewWorkClaimSweep(WorkClaimSweepDeps{
		DB:    g.ORM(),
		Work:  g.WorkDomain(),
		Locks: g.DBLocks(),
	})
}
