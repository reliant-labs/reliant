package trigger

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/projectaccess"

	"connectrpc.com/connect"
	"go.temporal.io/sdk/client"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	reliantv1connect "github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/gitcredentialclient"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/pkg/config"
)

// Deps holds dependencies for the trigger service. The composition graph
// constructs it (internal/app/compose.go), and the worker root builds its own
// for list_triggers (internal/app/providers_worker.go). The rpc methods on
// *Service are where this service's logic lives; see the forge `api` /
// `services` skill.
type Deps struct {
	Logger *slog.Logger
	Config *config.Config

	// Repo stores triggers, their firings and webhook credentials, and reads
	// the projects, chats, daemons, workflows and presets a trigger names
	// (deps.go).
	Repo Repository
	// Chats reads the chat a launch event belongs to (store.ChatExtStore).
	Chats Chats
	// Owners re-owns an orphaned trigger (deps.go).
	Owners Owners
	// Firings reads each trigger's recent firings; WebhookSecrets stores a
	// webhook trigger's sealed secret (the generated TriggerEventExtStore and
	// TriggerExtStore).
	Firings        Firings
	WebhookSecrets WebhookSecrets
	// Triggers, FiringReads and Registrations read the stored triggers, their
	// firings and their integration registrations (the generated
	// TriggerExtStore, TriggerEventExtStore and TriggerRegistrationExtStore).
	Triggers      Triggers
	FiringReads   FiringReads
	Registrations RegistrationReads
	// TriggerWrites inserts and replaces a trigger's definition (the
	// generated TriggerWritesExtStore).
	TriggerWrites TriggerWrites
	// Carries reads and resets an activation's carry (Workflow.carry; the
	// generated WorkflowCarryExtStore). Nil answers its rpcs Unavailable.
	// forge:optional-dep
	Carries ActivationCarries
	// Projects reads a project the caller may write (owner and org decided
	// together: projectaccess).
	Projects projectaccess.Service
	// Pools reads the machine pool a pool-bound trigger names.
	Pools Pools

	// OrgMoves turns the triggers a project move paused back on.
	OrgMoves OrgMoveResumer

	// Syncer converges a trigger's Temporal Schedule, and Fires starts a
	// manual fire. TemporalBackend builds both over a Temporal client.
	// Without them (a deployment with no Temporal) a schedule trigger is
	// refused rather than stored unable to fire, and FireTrigger answers
	// Unavailable.
	// forge:optional-dep
	Syncer Syncer
	// forge:optional-dep
	Fires FireStarter

	// ControlPlane mints delegated automation credentials: while a user has
	// an enabled trigger for a daemon, a daemon-bound daemon:resume token is
	// held so an unattended fire can wake exactly that daemon. Without it
	// (self-hosted) nothing is minted.
	// forge:optional-dep
	ControlPlane AutomationTokens

	// SecretAsks files the secrets an enabled workflow asks for (mint: and
	// request: in its secrets:) at control-plane. Without it (self-hosted)
	// enabling reports them as not filed.
	// forge:optional-dep
	SecretAsks SecretAskFiler

	// AutomationKeys holds each daemon's delegated token the minted one is
	// stored in (credentials/automationtokens). Required with ControlPlane.
	// forge:optional-dep
	AutomationKeys AutomationKeyStore

	// The inbound kinds (webhook, integration and workflow-event triggers).
	// Each is optional; a kind whose dependency is missing is rejected with
	// Unavailable at write time rather than stored unable to fire.
	//
	// Integrations is the shared integrations config: its public_url
	// (PUBLIC_URL) is this server's externally reachable base, used to
	// render webhook URLs. Nil, or an empty public_url, renders a bare path.
	// forge:optional-dep
	Integrations *configv1.IntegrationsConfig
	// forge:optional-dep
	Sealer WebhookSealer
	// forge:optional-dep
	Catalog IntegrationCatalog
	// forge:optional-dep
	Intake EventIntake
	// Matches and RecentEvents preview an integration trigger against its
	// source's newest events (PreviewTriggerMatches): RecentEvents reads them
	// as the caller, Matches judges them with the intake's own code. Without
	// either the preview reads no events and says so; the filter is still
	// type-checked.
	// forge:optional-dep
	Matches MatchPreviews
	// forge:optional-dep
	RecentEvents RecentEventsSource
	// Access holds the access refresher of each integration whose events
	// are access-gated, keyed by integration id. A trigger of one needs no
	// saved connection (its token may be delegated), and writing or
	// re-enabling it refreshes the owner's access so the first event
	// routes. See webhook.Event.ResourceKey. Nil gates none.
	// forge:optional-dep
	Access map[string]IntegrationAccess

	// Senders looks people up for "Only from" (ResolveTriggerSenders),
	// keyed by integration id. An integration without a directory answers
	// Unavailable.
	// forge:optional-dep
	Senders map[string]SenderDirectory

	// Options checks, at enable time, that the values picked for an
	// integration input can be reached (see OptionsChecker). Without it
	// enabling checks shapes only.
	// forge:optional-dep
	Options OptionsChecker

	// Alerting wires the control plane's alert receiver of a webhook
	// trigger declared `source: alerting`: provisioned on enable (with a
	// token the user never sees), removed on pause and delete. Nil
	// (self-hosted, no control plane) leaves such a trigger a plain webhook
	// whose token Enable shows once.
	// forge:optional-dep
	Alerting AlertingProvisioner

	// Drafter writes an automation draft from a description
	// (DraftAutomation) on the worker, where the model drivers are. Without
	// it DraftAutomation answers Unavailable and the dialog is filled by hand.
	// forge:optional-dep
	Drafter AutomationDrafter
	// Orgs says which organization a create acts in and verifies the org a
	// list names (internal/orgs). Nil, or a nil *orgs.Resolver, is a
	// deployment with no orgs: rows are created with none and lists ignore
	// org_id.
	// forge:optional-dep
	Orgs OrgResolver
	// OrgGitHubApps lists the GitHub App installations an org has linked at
	// control-plane: a GitHub trigger of the org may listen through one of
	// them (trigger_org_github.go). Nil (self-hosted) refuses such a binding.
	// forge:optional-dep
	OrgGitHubApps OrgGitHubApps

	// OrgRollout holds the org rollout gates (ApiServerConfig orgs); its
	// github_installation_triggers_enabled lets a GitHub trigger of an org be
	// bound to one of the org's linked GitHub App installations. Unset or
	// off, the default, binding is refused, so no trigger carries a binding
	// a previous release would ignore or erase.
	//
	// forge:optional-dep
	OrgRollout *configv1.OrgsConfig

	// Gate decides whether an activation's approval card names a
	// feature-gated tool (featuregate; tools.FeatureGate): only to an owner
	// entitled to its feature in the activation's org. Without it no gated
	// tool is named, exactly as if it did not exist.
	// forge:optional-dep
	Gate featuregate.Gate

	// NamedConnections checks, when an automation is enabled, the
	// connections its workflow names for agents' integration tools
	// (a call_llm node's `connections`; trigger_named_connections.go). Nil leaves
	// them to the run, which never falls back from an unusable one.
	// forge:optional-dep
	NamedConnections NamedConnections

	// DefaultDecisions records who is decided about the triggers built-in
	// workflows have on by default (default_triggers.go). Required: without
	// it a delete would not be remembered, and the trigger turned on again.
	DefaultDecisions DefaultDecisions
	// RecentProjects picks the project a default trigger is turned on in. Nil
	// turns nothing on.
	// forge:optional-dep
	RecentProjects RecentProjects
	// Notices tells a person that a workflow was turned on for them.
	// forge:optional-dep
	Notices Notices
}

// OrgGitHubApps names an org's linked GitHub App installations.
// gitcredentialclient's client satisfies it.
type OrgGitHubApps interface {
	ListOrgGitHubInstallations(ctx context.Context, orgID string) ([]gitcredentialclient.OrgInstallation, error)
}

// Syncer is the schedule backend the handlers converge onto. Declared here,
// at the consumer, so the handlers can be tested without Temporal.
type Syncer interface {
	Sync(ctx context.Context, triggerID string) error
	Delete(ctx context.Context, triggerID string) error
	NextFireAt(ctx context.Context, triggerID string) (*time.Time, error)
}

// FireStarter starts a manual fire. Separate from Syncer because it needs a
// workflow client rather than a schedule client, and because a deployment
// could in principle converge schedules without allowing run-now.
type FireStarter interface {
	StartManualFire(ctx context.Context, triggerID string, opts triggers.ManualFireOptions) (string, error)
}

// AutomationTokens mints and revokes the delegated daemon:resume tokens of
// automationGrants. controlplane.Service implements it.
type AutomationTokens interface {
	MintDaemonResumeToken(ctx context.Context, jwt, daemonID, name string) (controlplane.DaemonResumeToken, error)
	RevokeDaemonResumeTokens(ctx context.Context, jwt, daemonID string) error
}

// TemporalBackend is the Syncer and FireStarter over a Temporal client:
// schedules converge onto its Schedules and fires start on taskQueue, and an
// integration pollers has gets a poll schedule (nil polls none), polled at
// once while the trigger has no cursor in state to resume from.
//
// A nil client, a deployment without Temporal, returns nil interfaces. That
// is the point of building them here: a nil *triggers.Backend assigned to
// Deps.Syncer is a non-nil interface holding a nil pointer, which passes
// the handlers' nil checks and panics on the first write. New does not
// unwrap one, so every composition builds Syncer and Fires through here.
func TemporalBackend(temporalClient client.Client, repo triggers.Repo, taskQueue string, pollers triggers.Pollers, state triggers.PollState) (Syncer, FireStarter) {
	if temporalClient == nil {
		return nil, nil
	}
	backend := triggers.NewBackend(temporalClient.ScheduleClient(), temporalClient, repo, taskQueue)
	if pollers != nil {
		backend.WithPollers(pollers, state)
	}
	return backend, backend
}

// validateDeps returns an error if any required Deps field is nil. The
// gate runs once at construction so handlers need no per-RPC nil-checks.
func (d Deps) validateDeps() error {
	if d.Logger == nil {
		return fmt.Errorf("trigger: Deps.Logger is required")
	}
	if d.Config == nil {
		return fmt.Errorf("trigger: Deps.Config is required")
	}
	if d.Repo == nil {
		return fmt.Errorf("trigger: Deps.Repo is required")
	}
	if d.Chats == nil {
		return fmt.Errorf("trigger: Deps.Chats is required")
	}
	if d.Owners == nil {
		return fmt.Errorf("trigger: Deps.Owners is required")
	}
	if d.ControlPlane != nil && d.AutomationKeys == nil {
		return fmt.Errorf("trigger: Deps.AutomationKeys is required with Deps.ControlPlane")
	}
	if d.Firings == nil || d.WebhookSecrets == nil || d.TriggerWrites == nil || d.Triggers == nil || d.FiringReads == nil || d.Registrations == nil {
		return fmt.Errorf("trigger: Deps.Firings, WebhookSecrets, TriggerWrites, Triggers, FiringReads and Registrations are required")
	}
	if d.Projects == nil {
		return fmt.Errorf("trigger: Deps.Projects is required")
	}
	if d.OrgMoves == nil {
		return fmt.Errorf("trigger: Deps.OrgMoves is required")
	}
	if d.Pools == nil {
		return fmt.Errorf("trigger: Deps.Pools is required")
	}
	if d.DefaultDecisions == nil {
		return fmt.Errorf("trigger: Deps.DefaultDecisions is required")
	}
	return nil
}

// Service implements the trigger Connect RPC service.
type Service struct {
	reliantv1connect.UnimplementedTriggerServiceHandler
	deps Deps
	// publicURL is Deps.Integrations' public_url, trimmed; empty when there
	// is none.
	publicURL string

	// grants holds delegated automation credentials; nil (no control
	// plane) makes it a no-op.
	grants *automationGrants

	// sources reads the accounts a trigger's runs may spend, for the funding
	// warning (fundingWarning); nil is drivers.LookupAvailableDrivers.
	sources driverSources

	// defaults lists the triggers that are on by default: the built-in
	// workflows' (builtinDefaultTriggers).
	defaults func() ([]defaultTrigger, error)
}

// New creates a new trigger service instance with the supplied Deps.
// Returns an error when validateDeps rejects a nil required field.
func New(deps Deps) (*Service, error) {
	if err := deps.validateDeps(); err != nil {
		return nil, err
	}
	s := &Service{deps: deps, defaults: builtinDefaultTriggers}
	if deps.Integrations != nil {
		s.publicURL = strings.TrimSpace(deps.Integrations.GetPublicUrl())
	}
	if deps.ControlPlane != nil {
		s.grants = &automationGrants{client: deps.ControlPlane, keys: deps.AutomationKeys, triggers: deps.Triggers}
	}
	return s, nil
}

// Name returns the service name for logging and registry.
func (s *Service) Name() string {
	return "trigger"
}

// Register registers the service handlers with the HTTP mux.
func (s *Service) Register(mux *http.ServeMux, opts ...connect.HandlerOption) {
	path, handler := reliantv1connect.NewTriggerServiceHandler(s, opts...)
	mux.Handle(path, handler)
}

// RegisterHTTP registers plain HTTP handlers (callbacks, REST endpoints)
// outside Connect RPC. The stack provides recovery/logging/audit; auth is
// per-route. Override to add endpoints — forge.yaml webhooks are wired
// automatically (do not call RegisterWebhookRoutes here). See the forge
// `api` skill.
func (s *Service) RegisterHTTP(_ *http.ServeMux, _ func(http.Handler) http.Handler) {
	// No HTTP endpoints by default. Example:
	//   mux.Handle("POST /api/callbacks/oauth", stack(http.HandlerFunc(s.HandleOAuthCallback)))
}

// Ensure the generated protobuf package import remains referenced even before methods exist.
var _ = pb.File_reliant_v1_trigger_proto
