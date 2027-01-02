// Copyright (c) 2025 Reliant Labs

package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/catalogreads"
	"github.com/reliant-labs/reliant/internal/chatprlinks"
	"github.com/reliant-labs/reliant/internal/controlplaneroutes"
	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/featuregate"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/messagewrite"

	"connectrpc.com/connect"
	forgeauth "github.com/reliant-labs/forge/pkg/auth"
	"github.com/reliant-labs/forge/pkg/mountkit"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/serverkit"
	"github.com/reliant-labs/forge/pkg/session"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/agentmailbox"
	"github.com/reliant-labs/reliant/internal/approvalclose"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/connectorgrant"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/credentials/orgaccounts"
	"github.com/reliant-labs/reliant/internal/credentials/provideraccounts"
	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/daemonstate"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/gitcredentialclient"
	grpcserver "github.com/reliant-labs/reliant/internal/grpc"
	"github.com/reliant-labs/reliant/internal/handlers/approval"
	"github.com/reliant-labs/reliant/internal/handlers/change_attribution"
	"github.com/reliant-labs/reliant/internal/handlers/chat"
	"github.com/reliant-labs/reliant/internal/handlers/chat_trace"
	"github.com/reliant-labs/reliant/internal/handlers/coverage_source"
	"github.com/reliant-labs/reliant/internal/handlers/inbox"
	"github.com/reliant-labs/reliant/internal/handlers/org_provider_account"
	"github.com/reliant-labs/reliant/internal/handlers/project"
	"github.com/reliant-labs/reliant/internal/handlers/question"
	"github.com/reliant-labs/reliant/internal/handlers/trigger"
	"github.com/reliant-labs/reliant/internal/integrations/accessrefresh"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/catalogindex"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/credwire"
	"github.com/reliant-labs/reliant/internal/integrations/ghaccess"
	"github.com/reliant-labs/reliant/internal/integrations/ghblobs"
	"github.com/reliant-labs/reliant/internal/integrations/ghdelegated"
	"github.com/reliant-labs/reliant/internal/integrations/ghusers"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/inputoptions"
	"github.com/reliant-labs/reliant/internal/integrations/linearaccess"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
	"github.com/reliant-labs/reliant/internal/integrations/webhook"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/llmusage"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/internal/machinewake"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/orgmove"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/publichealth"
	"github.com/reliant-labs/reliant/internal/queueddelivery"
	"github.com/reliant-labs/reliant/internal/readguard"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/runenv"
	"github.com/reliant-labs/reliant/internal/runs"
	"github.com/reliant-labs/reliant/internal/signedin"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal"
	"github.com/reliant-labs/reliant/internal/temporal/claimcheck"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/reliant-labs/reliant/internal/toolexec"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/triggers/runevents"
	"github.com/reliant-labs/reliant/internal/vault"
	"github.com/reliant-labs/reliant/internal/videojobs"
	"github.com/reliant-labs/reliant/internal/workersetup"
	v2workflow "github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
	"github.com/reliant-labs/reliant/internal/workflow/reconciliation"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	scenariorunner "github.com/reliant-labs/reliant/internal/workflow/scenario/runner"
	"github.com/reliant-labs/reliant/internal/worktreesweep"
)

// The api-server's providers (the api root, roots_api.go).
//
// The api-server is stateless: it serves every reliant.v1 service a browser,
// the CLI or an `rlat_` token calls, and runs the loops that converge what
// those services wrote (triggers, worktrees, queued messages, stuck runs). It
// executes no tools and holds no daemon stream: it reaches daemons through
// its own router, over NATS, and the daemon-gateway holds the streams.
//
// A node wired differently here than in the worker has a type of its own
// (APIDaemonRouter, APIToolsFactory, APICatalogSearch, APIDebugServer), and
// every node only this root may build is //forge:root-only api: the graph's
// identity is the type, so the worker can never be handed the api-server's
// variant, nor start a loop that runs only here.

// APISettings is the api-server's own config (ApiServerConfig) in the shapes
// its nodes take, read once. The api root lists it as its LAST field, so the
// JWT key file it reads is read before anything is dialled.
type APISettings struct {
	// Auth is how callers authenticate: the auth mode, the shared API key or
	// the JWT key (PEM — given directly or read from its file — else JWKS
	// URL), and the email_verified switch.
	Auth auth.Settings
	// AuthorizationServer is the control plane that issues this
	// deployment's rlat_ tokens (RELIANT_AUTHORIZATION_SERVER): the issuer
	// TokenService names, and what CLI login discovery (RFC 8414)
	// advertises. Empty on a self-hosted server with no control plane.
	AuthorizationServer string
	// OAuthProvider is the provider the desktop sign-in
	// (SystemService.StartOAuthSignIn) logs in through.
	OAuthProvider auth.Provider
	// WorktreeAutoArchive is what the worktree sweep does with finished
	// worktrees (RELIANT_WORKTREE_AUTO_ARCHIVE); see worktreesweep.
	WorktreeAutoArchive worktreesweep.AutoArchiveMode
	// WorktreeLandedIdle is how long a landed worktree's chats must be quiet
	// before the sweep archives it (RELIANT_WORKTREE_LANDED_IDLE); zero is
	// off. See worktreesweep.WithLandedIdle.
	WorktreeLandedIdle time.Duration
	// WorktreeLiveShedIdle is the whole recoverable-worktree idle floor
	// (configuration name retained); no live-file shedding is performed.
	// auto-archive on is required; 0 disables idle retirement.
	WorktreeLiveShedIdle time.Duration
	// WorktreeReclaimQuiet and WorktreeReclaimGrace are the two phases of an
	// automatic reclaim (RELIANT_WORKTREE_RECLAIM_QUIET / _GRACE): quiet
	// before a worktree is marked, then the mark's standing before it is
	// reclaimed. Both floored at 24h (worktreesweep.WithReclaimMarks).
	WorktreeReclaimQuiet time.Duration
	WorktreeReclaimGrace time.Duration
	// PayloadGCHorizon is how long an unreferenced Temporal payload blob is
	// kept (RELIANT_PAYLOAD_BLOB_GC_HORIZON).
	PayloadGCHorizon time.Duration
}

// APISettingsDeps is the api-server's command config.
type APISettingsDeps struct {
	API *config.ApiServerConfig
}

// NewAPISettings reads the api-server's config. A value it cannot serve with
// never gets here: api_server_config.proto's rules refuse it as the config
// loads, before the process binds a port or applies a migration.
//
//forge:root-only api
func NewAPISettings(d APISettingsDeps) (*APISettings, error) {
	api := d.API
	// JWT public key: explicit value > file.
	jwtPublicKey := api.GetJwtPublicKey()
	if file := api.GetJwtPublicKeyFile(); jwtPublicKey == "" && file != "" {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("failed to read JWT_PUBLIC_KEY_FILE %s: %w", file, err)
		}
		jwtPublicKey = string(data)
	}
	s := &APISettings{
		Auth: auth.Settings{
			Mode:                      api.GetAuthMode(),
			APIKey:                    api.GetAuthApiKey(),
			PublicKeyPEM:              jwtPublicKey,
			JWKSURL:                   api.GetJwksUrl(),
			RequireEmailVerifiedClaim: api.GetRequireEmailVerifiedClaim(),
			DevJWTSecret:              api.GetAuthDevJwtSecret(),
			SupabaseIssuer:            api.GetSupabaseJwtIssuer(),
			SupabaseAudience:          api.GetSupabaseJwtAudience(),
			Identity: auth.IdentitySettings{
				Issuer:        api.GetJwtIssuer(),
				Audience:      api.GetJwtAudience(),
				JWKSURL:       api.GetJwtJwksUrl(),
				SigningMethod: api.GetJwtSigningMethod(),
				RolesClaim:    api.GetJwtRolesClaim(),
				Snapshot: forgeauth.JWKSSnapshot{
					File:   api.GetJwtJwksSnapshotFile(),
					Inline: api.GetJwtJwksSnapshot(),
					MaxAge: api.GetJwtJwksSnapshotMaxAge().AsDuration(),
				},
			},
		},
		AuthorizationServer:  strings.TrimSpace(api.GetAuthorizationServer()),
		OAuthProvider:        auth.Provider{URL: api.GetAuthProviderUrl(), Key: api.GetAuthProviderKey()},
		WorktreeAutoArchive:  worktreesweep.ParseAutoArchiveMode(api.GetWorktreeAutoArchive()),
		WorktreeLandedIdle:   api.GetWorktreeLandedIdle().AsDuration(),
		WorktreeLiveShedIdle: api.GetWorktreeLiveShedIdle().AsDuration(),
		WorktreeReclaimQuiet: api.GetWorktreeReclaimQuiet().AsDuration(),
		WorktreeReclaimGrace: api.GetWorktreeReclaimGrace().AsDuration(),
		PayloadGCHorizon:     api.GetPayloadBlobGcHorizon().AsDuration(),
	}
	// A dev signer outside the dev tier stops the process here, before it
	// binds a port (auth.WithDevSigner refuses it again at every validator).
	if err := auth.CheckDevSigner(s.Auth); err != nil {
		return nil, err
	}
	logging.Info("Starting Reliant API server (stateless)",
		"grpc_port", api.GetGrpcPort(),
		"auth_mode", s.Auth.ModeName(),
		"managed_identity", s.Auth.Identity.Issuer,
	)
	return s, nil
}

// SignInSessions keeps the managed identity's sign-in sessions SERVER-SIDE
// (forge/pkg/session): the browser's cookie holds an opaque id, the
// identity's tokens stay in auth_sessions sealed under a key derived from that
// id, and the access token is renewed before it expires. The login broker
// creates them (login_broker.go, WithSessions) and UserAuth resolves them
// (auth.Settings.Sessions), so the cookie is a browser session — the one
// credential that decides an approval (auth.RequireApprovalDecider).
//
// nil — the node is absent — until the broker is configured (an identity's
// oidc_client_id and broker token: LoginBrokerConfigured).
type SignInSessions struct{ *session.Manager }

// SignInSessionsDeps is the database the sessions live in and the config the
// broker reads.
type SignInSessionsDeps struct {
	API    *config.ApiServerConfig
	DB     *orm.Client
	Logger *slog.Logger
}

// NewSignInSessions is the session Manager over reliant's database, or
// nothing without a configured login broker.
//
//forge:root-only api
func NewSignInSessions(d SignInSessionsDeps) (*SignInSessions, error) {
	if LoginBrokerConfigured(d.API) != nil {
		return nil, nil
	}
	m, err := session.NewManager(session.Config{
		Store:     session.NewPostgresStore(d.DB.DB()),
		Refresher: SessionRefresher(d.API),
		Logger:    d.Logger,
	})
	if err != nil {
		return nil, fmt.Errorf("sign-in sessions: %w", err)
	}
	return &SignInSessions{m}, nil
}

// Run deletes ended sessions hourly until ctx ends.
func (s *SignInSessions) Run(ctx context.Context) error { return s.Manager.Run(ctx) }

// UserAuthDeps is how callers authenticate, and the authority `rlat_` access
// tokens are resolved against.
type UserAuthDeps struct {
	Settings *APISettings
	Tokens   tokenauthority.Authority
	// Sessions resolves the sign-in cookie's session ids; nil without a
	// login broker, when the cookie is refused.
	//
	// forge:optional-dep
	Sessions *SignInSessions
}

// NewUserAuth authenticates the user audience: a JWT or the shared API key,
// and `rlat_` access tokens through the deployment's ONE token authority
// (control-plane when hosted, reliant's own store when self-hosted — never
// both) behind a CacheTTL-bounded cache. It admits the user audience, which
// every service the API mounts declares by declaring none: `forge lint
// --graph` and the listener's boot check prove the API listener serves
// nothing else.
//
//forge:audience user
//forge:root-only api
func NewUserAuth(d UserAuthDeps) (*grpcserver.UserAuth, error) {
	settings := d.Settings.Auth
	if d.Sessions != nil {
		settings.Sessions = d.Sessions.Manager
		// The plain-named cookie only in local development, where the
		// broker cannot set a __Host- one (plain http).
		settings.DevSessionCookie = runenv.IsDev()
	}
	return grpcserver.NewUserAuth(settings, d.Tokens)
}

// UserChainDeps is the user chain's authenticator and the email domains it
// admits.
type UserChainDeps struct {
	Auth                *grpcserver.UserAuth
	AllowedEmailDomains []string
	Logger              *slog.Logger
	// ClientVersions is the client version policy the chain judges callers
	// by (ServerProcessConfig.client_versions).
	ClientVersions *configv1.ClientVersionPolicy
	// SignedIn records a person's time zone and turns on the default
	// workflows, on their authenticated calls (signedin); nil looks at nobody.
	//
	// forge:optional-dep
	SignedIn *signedin.Observer
}

// NewUserChain is the API listener's interceptor chain (grpcserver.NewUserChain).
//
//forge:root-only api
func NewUserChain(d UserChainDeps) (*grpcserver.UserChain, error) {
	var afterAuth []connect.Interceptor
	if d.SignedIn != nil {
		afterAuth = append(afterAuth, d.SignedIn.Interceptor())
	}
	return grpcserver.NewUserChain(grpcserver.UserChainDeps{
		Auth:                d.Auth,
		AllowedEmailDomains: d.AllowedEmailDomains,
		Logger:              d.Logger,
		ClientVersions:      d.ClientVersions,
		AfterAuth:           afterAuth,
	})
}

// TimezonesDeps is the settings and triggers a person's time zone moves, and
// the schedule backend it moves them on.
type TimezonesDeps struct {
	DB catalogreads.DB
	// forge:optional-dep
	Syncer *triggers.Syncer
}

// NewTimezones keeps a person's `timezone: owner` schedules in their time
// zone (triggers.Timezones): the settings rpcs and the sign-in observer.
//
//forge:root-only api
func NewTimezones(d TimezonesDeps) (*triggers.Timezones, error) {
	// A nil *triggers.Syncer must stay a nil interface.
	var syncer triggers.ProjectionSyncer
	if d.Syncer != nil {
		syncer = d.Syncer
	}
	return triggers.NewTimezones(store.NewSettingExtStore(d.DB), store.NewTriggerExtStore(d.DB), syncer), nil
}

// SignedInDeps is what a look at a signed-in person does, and the accounts it
// reads.
type SignedInDeps struct {
	Timezones *triggers.Timezones
	Trigger   *trigger.Service
	// Accounts reads the person's control-plane account: whether they
	// onboarded. Nil (self-hosted, no onboarding) turns no workflow on.
	//
	// forge:optional-dep
	Accounts *ControlPlaneAccounts
	Logger   *slog.Logger
}

// NewSignedIn is the sign-in observer, on the paths every signed-in person
// hits: the user chain and /auth/session.
//
//forge:root-only api
func NewSignedIn(d SignedInDeps) (*signedin.Observer, error) {
	deps := signedin.Deps{Timezones: d.Timezones, Defaults: d.Trigger, Logger: d.Logger}
	if d.Accounts != nil {
		deps.Accounts = d.Accounts
	}
	return signedin.New(deps), nil
}

// HTTPRoutesDeps is what the API's plain-HTTP routes serve and
// authenticate with.
type HTTPRoutesDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher    core.UpdatePublisher
	Settings     *APISettings
	Auth         *grpcserver.UserAuth
	DB           catalogreads.DB
	Router       *APIDaemonRouter
	Connections  *APIConnections
	Inbound      *webhook.Inbound
	Grants       connectorgrant.Store
	Tokens       tokenauthority.Authority
	Integrations *IntegrationSettings
	OAuthIssuers []string
	// OAuthScopes are the scopes the connector endpoints advertise
	// (MCP_OAUTH_SCOPES); empty advertises "openid".
	OAuthScopes  []string
	ControlPlane *configv1.ControlPlaneConfig
	// Membership checks the user control-plane names on an internal
	// ensure-for-app or link-app call; nil on a deployment with no orgs.
	Membership *orgs.Resolver
	// GtmAssets is this process's GTM assets bucket, which the worker's
	// asset relay writes through (nil or no bucket: the relay answers 503).
	GtmAssets *GtmAssets
	// Gate is the GTM entitlement a relayed write's uploader must hold.
	Gate featuregate.Gate
	// Temporal is what /health/workflows checks; nil answers 503.
	Temporal *TemporalClient
	// Schedules asks a polled trigger for an early poll: control-plane's
	// platform-event doorbell rings through it.
	Schedules *triggers.Syncer
	// TriggerSources are the webhook triggers control-plane may deliver its
	// event sources to (ApiServerConfig.control_plane_trigger_sources).
	TriggerSources []string
	// ProviderAccounts, OrgAccounts, Recorder and Usage are what a voice
	// call's reply is made and recorded with (voiceReplyHandler).
	ProviderAccounts provideraccounts.Service
	OrgAccounts      orgaccounts.Service
	Recorder         *AccountRecorder
	Usage            llmusage.Service
	// InternalServiceKeys is what the /internal/* routes accept calls with.
	InternalServiceKeys *auth.InternalServiceKeys
}

// InternalServiceKeysDeps is where the values internal-service calls are
// verified with are configured.
type InternalServiceKeysDeps struct {
	ControlPlane *configv1.ControlPlaneConfig
}

// NewInternalServiceKeys is what the api-server's /internal/* routes accept
// calls with: INTERNAL_SERVICE_SECRET and, optionally,
// INTERNAL_SERVICE_SECRET_SECONDARY. A pair it refuses fails the boot.
//
//forge:root-only api
func NewInternalServiceKeys(d InternalServiceKeysDeps) (*auth.InternalServiceKeys, error) {
	// Both as configured: with a second value set, white space around
	// either is refused, which the trimmed endpoint would hide.
	return auth.NewInternalServiceKeys(d.ControlPlane.GetInternalServiceSecret(),
		d.ControlPlane.GetInternalServiceSecretSecondary())
}

// NewHTTPRoutes is the API's plain-HTTP routes (grpcserver.APIHTTPRoutes):
// the terminal websocket, attachment bytes, the OAuth broker's callbacks, the
// inbound-trigger receivers, the connector MCP endpoint (PUBLIC_URL is where
// a user points a third-party MCP client; MCP_OAUTH_ISSUERS the authorization
// servers whose tokens it accepts), CLI login discovery and the JSON /health
// the web client reads the auth mode from.
//
//forge:root-only api
func NewHTTPRoutes(d HTTPRoutesDeps) (*grpcserver.APIHTTPRoutes, error) {
	cp := ControlPlaneEndpoint(d.ControlPlane)
	keys := d.InternalServiceKeys
	voiceReply, err := voiceReplyHandler(d, keys)
	if err != nil {
		return nil, err
	}
	triggerDeliver, err := triggerDeliverHandler(d, keys)
	if err != nil {
		return nil, err
	}
	return grpcserver.NewAPIHTTPRoutes(grpcserver.APIHTTPRoutesDeps{
		VoiceReply:          voiceReply,
		Auth:                d.Auth,
		Repo:                rowreads.Publishing(d.DB, d.Publisher),
		Placement:           daemonplacement.NewRecords(d.DB),
		Router:              d.Router.NATSDaemonRouter,
		OAuth:               d.Connections.OAuth,
		Inbound:             d.Inbound,
		Grants:              d.Grants,
		Tokens:              d.Tokens,
		PublicURL:           d.Integrations.PublicURL,
		OAuthIssuers:        d.OAuthIssuers,
		OAuthScopes:         d.OAuthScopes,
		AuthorizationServer: d.Settings.AuthorizationServer,
		ControlPlaneURL:     cp.URL,
		HostedHTTPRedeem:    controlplaneroutes.NewHostedHTTPRedeemHandler(store.NewHostedHttpActionTicketExtStore(d.DB), keys),
		SecretExecRedeem:    controlplaneroutes.NewSecretExecRedeemHandler(store.NewSecretExecTicketExtStore(d.DB), keys),
		OrgKeyUsage:         controlplaneroutes.NewOrgKeyUsageHandler(store.NewLlmOrgUsageDailyExtStore(d.DB), keys),
		ChatCounts:          controlplaneroutes.NewChatCountsHandler(store.NewChatExtStore(d.DB), keys),
		GenAIJudgeChatCall: controlplaneroutes.NewGenAIJudgeChatCallHandler(controlplaneroutes.GenAIJudgeStores{
			Chats: store.NewChatExtStore(d.DB), Threads: store.NewThreadExtStore(d.DB),
			Messages: store.NewMessageExtStore(d.DB), Blocks: store.NewMessageContentBlockExtStore(d.DB),
		}, keys),
		EnsureProjectForApp:        controlplaneroutes.NewEnsureProjectForAppHandler(store.NewProjectAppEnsureExtStore(d.DB), httpRoutesMembership(d.Membership), keys),
		LinkAppToProject:           controlplaneroutes.NewLinkAppToProjectHandler(store.NewProjectHostedAppLinkExtStore(d.DB), httpRoutesMembership(d.Membership), keys),
		GtmAssetRelay:              gtmAssetRelayHandler(d, keys),
		DeleteProjectCreatedForApp: controlplaneroutes.NewDeleteProjectCreatedForAppHandler(store.NewProjectHostedAppLinkExtStore(d.DB), keys),
		WorkflowHealth:             workflowHealthHandler(d.Temporal),
		PlatformEventsNotify:       platformEventsNotifyHandler(d, keys),
		TriggerDeliver:             triggerDeliver,
	})
}

// platformEventsNotifyHandler is control-plane's platform-event doorbell
// (controlplaneroutes.PlatformEventsNotifyPath): a ring polls the org's reliant_cloud
// platform-event triggers now (reliantcloud.Doorbell). Not mounted without
// the internal-service secret or the schedules it rings.
func platformEventsNotifyHandler(d HTTPRoutesDeps, keys *auth.InternalServiceKeys) http.Handler {
	if !keys.Configured() || d.Schedules == nil || d.DB == nil {
		return nil
	}
	bell := reliantcloud.NewDoorbell(store.NewTriggerExtStore(d.DB), d.Schedules)
	return controlplaneroutes.NewPlatformEventsNotifyHandler(bell, keys)
}

// triggerDeliverHandler delivers control-plane's event sources to the webhook
// triggers this deployment binds them to (controlplaneroutes.TriggerDeliverPath).
// Not mounted without the internal-service secret or a bound source.
func triggerDeliverHandler(d HTTPRoutesDeps, keys *auth.InternalServiceKeys) (http.Handler, error) {
	sources, err := controlplaneroutes.ParseTriggerSources(d.TriggerSources)
	if err != nil {
		return nil, err
	}
	if !keys.Configured() || len(sources) == 0 || d.Inbound == nil {
		return nil, nil
	}
	return controlplaneroutes.NewTriggerDeliverHandler(d.Inbound, sources, keys), nil
}

// voiceReplyHandler makes a live voice call's replies for control-plane
// (controlplaneroutes.VoiceReplyPath), on the accounts, routing and ledger the
// worker's model calls use. Not mounted without the internal-service secret.
func voiceReplyHandler(d HTTPRoutesDeps, keys *auth.InternalServiceKeys) (http.Handler, error) {
	if !keys.Configured() || d.Recorder == nil {
		return nil, nil
	}
	replier, err := workersetup.NewVoiceReplier(workersetup.VoiceReplierDeps{
		Accounts: d.ProviderAccounts, OrgAccounts: d.OrgAccounts,
		Settings: rowreads.Publishing(d.DB, d.Publisher), DB: d.DB,
		Recorder: d.Recorder.Recorder, Usage: d.Usage,
	})
	if err != nil {
		return nil, fmt.Errorf("voice replies: %w", err)
	}
	return controlplaneroutes.NewVoiceReplyHandler(replier, httpRoutesMembership(d.Membership), keys), nil
}

// workflowHealthHandler is the status page's /health/workflows: healthy when
// the Temporal frontend answers and a worker polls the shared task queue the
// workers serve (v2workflow.SharedTaskQueue; no production worker sets a
// suffix) for workflow and activity tasks. No Temporal client answers 503.
func workflowHealthHandler(t *TemporalClient) http.Handler {
	var c temporal.QueueHealthChecker
	if t != nil && t.Client != nil {
		c = t.Client
	}
	return publichealth.New(publichealth.WorkflowsConfig(c, v2workflow.SharedTaskQueue))
}

// gtmAssetRelayHandler is the API server's half of the worker's GTM asset
// relay (controlplaneroutes.NewGtmAssetRelayHandler, internal/gtm/assetrelay): writes
// and deletes of asset objects through this process's bucket, for a worker
// that holds no bucket identity (RELIANT_WORKER_GTM_ASSETS_API_URL).
// Internal-service authenticated, and each call checked against the asset's
// row in its org. With no gate it is not mounted; with no bucket it answers
// 503.
func gtmAssetRelayHandler(d HTTPRoutesDeps, keys *auth.InternalServiceKeys) http.Handler {
	if d.Gate == nil || d.DB == nil {
		return nil
	}
	var objects controlplaneroutes.GtmAssetObjects
	if s := d.GtmAssets.store(); s != nil {
		objects = s
	}
	return controlplaneroutes.NewGtmAssetRelayHandler(controlplaneroutes.GtmAssetRelayDeps{
		Assets: objects,
		Rows:   gtmsvc.NewStore(d.DB),
		Mutate: func(ctx context.Context, orgID, id string, fn func(context.Context, *store.GtmAsset) error) error {
			return gtmsvc.WithAssetMutation(ctx, d.DB, orgID, id, fn)
		},
		Gate: d.Gate,
		Keys: keys,
	})
}

// httpRoutesMembership keeps a nil resolver a nil interface (a nil
// *orgs.Resolver would be a non-nil one), so the handler fails closed.
func httpRoutesMembership(r *orgs.Resolver) controlplaneroutes.OrgMembership {
	if r == nil {
		return nil
	}
	return r
}

// APIListenerDeps is where the API listens and what it serves there.
type APIListenerDeps struct {
	API    *config.ApiServerConfig
	TLS    *TLSFiles
	Chain  *grpcserver.UserChain
	Routes *UserRoutes
	HTTP   *grpcserver.APIHTTPRoutes
	Logger *slog.Logger
	// Membership decides org resources (authz); the org resolver.
	Membership *orgs.Resolver
	// Policies is the org policy resolver every request carries (orgpolicy).
	Policies *orgpolicy.Resolver
	// ClientVersions is the client version policy, whose legacy switches
	// the listener's edge applies (ServerProcessConfig.client_versions).
	ClientVersions *configv1.ClientVersionPolicy
	// SignIn is the login broker's session store: with it the native
	// sign-in routes (/auth/*, login_broker.go) are mounted; nil without a
	// configured identity, when they are not.
	//
	// forge:optional-dep
	SignIn *SignInSessions
	// Accounts reads the signed-in person's control-plane account for
	// /auth/session; nil without a control plane.
	//
	// forge:optional-dep
	Accounts *ControlPlaneAccounts
	// SignedIn is told of each /auth/session that read an account, so a
	// cookie session's person is looked at too.
	//
	// forge:optional-dep
	SignedIn *signedin.Observer
	// Auth verifies the tokens the session resolver hands out (the managed
	// identity's validator).
	Auth *grpcserver.UserAuth
	// InternalServiceKeys is what the session resolver accepts
	// control-plane's calls with.
	InternalServiceKeys *auth.InternalServiceKeys
}

// NewAPIListener is the address browsers, the CLI and `rlat_` tokens call
// (GRPC_PORT on BIND_ADDRESS): the user-audience route set through the user
// chain, and the plain-HTTP routes beside it. Its drain ends every long-lived
// stream as it begins and waits for the unary calls in flight
// (grpcserver.NewAPIListener).
//
//forge:root-only api
func NewAPIListener(d APIListenerDeps) (*grpcserver.APIListener, error) {
	return grpcserver.NewAPIListener(grpcserver.APIListenerDeps{
		Port:               int(d.API.GetGrpcPort()),
		BindAddress:        d.API.GetBindAddress(),
		TLSCertFile:        d.TLS.CertFile,
		TLSKeyFile:         d.TLS.KeyFile,
		CORSAllowedOrigins: d.API.GetCorsAllowedOrigins(),
		Chain:              d.Chain,
		Membership:         d.Membership,
		Policies:           d.Policies,
		ClientVersions:     d.ClientVersions,
		Routes: serverkit.RoutesFunc(func(mux *http.ServeMux, opts ...connect.HandlerOption) []string {
			services := d.Routes.Register(mux, opts...)
			d.HTTP.Register(mux)
			if d.SignIn != nil {
				// NATIVE SIGN-IN, only with a configured identity: the /auth/*
				// routes login_broker.go mounts.
				opts := []BrokerOption{WithSessions(d.SignIn.Manager)}
				if d.Accounts != nil {
					opts = append(opts, WithAccounts(d.Accounts.GetCurrentAccount))
				}
				if d.SignedIn != nil {
					opts = append(opts, WithSessionSeen(d.SignedIn.Seen))
				}
				RegisterLoginBroker(mux, d.API, d.Logger, opts...)
				d.Logger.Info("native sign-in enabled", "routes", "/auth/* (internal/app/login_broker.go)")
				// The service-only session resolver, for control-plane to
				// honour this sign-in's cookie on its own routes. Only with
				// a control plane to share the internal-service secret with.
				if d.InternalServiceKeys.Configured() {
					mux.Handle(controlplaneroutes.SessionResolvePath,
						controlplaneroutes.NewSessionResolveHandler(d.SignIn.Manager, d.Auth.Authenticator(), d.InternalServiceKeys))
				}
			}
			return services
		}),
		Logger: d.Logger,
	})
}

// ControlPlaneAccounts reads a signed-in person's control-plane account with
// their own token (controlplane.Service.GetCurrentAccount): what the sign-in
// session reports for onboarding.
type ControlPlaneAccounts struct{ controlplane.Service }

// ControlPlaneAccountsDeps is the control plane the accounts are read from.
type ControlPlaneAccountsDeps struct {
	ControlPlane *configv1.ControlPlaneConfig
}

// NewControlPlaneAccounts is the account reader, or nothing (nil) without a
// control plane: a self-hosted deployment has no accounts beside the
// identity's.
//
//forge:root-only api
func NewControlPlaneAccounts(d ControlPlaneAccountsDeps) (*ControlPlaneAccounts, error) {
	svc := hostedControlPlane(d.ControlPlane)
	if svc == nil {
		return nil, nil
	}
	return &ControlPlaneAccounts{svc}, nil
}

// APIDebugServer is the api-server's localhost-only diagnostics listener on
// PPROF_PORT (DebugServer), the worker's twin with the api's own port.
type APIDebugServer struct{ *DebugServer }

// APIDebugServerDeps is the diagnostics port (PPROF_PORT).
type APIDebugServerDeps struct {
	Port int32
}

// NewAPIDebugServer serves pprof, the DB write-queue gauges and metrics on
// 127.0.0.1:PPROF_PORT. PPROF_PORT=0 serves none: the node is absent.
//
//forge:root-only api
func NewAPIDebugServer(d APIDebugServerDeps) (*APIDebugServer, error) {
	s, err := NewDebugServer(DebugServerDeps(d))
	if err != nil || s == nil {
		return nil, err
	}
	return &APIDebugServer{s}, nil
}

// APIDaemonRouter is the api-server's daemon router: the browser-facing
// workspace services, the connector MCP endpoint and the loops reach the
// user's daemons through it, over NATS. Unlike the worker's it never acts
// without a user: it has no delegated-credential fallback.
type APIDaemonRouter struct{ *toolexec.NATSDaemonRouter }

// APIDaemonRouterDeps is the bus the router routes over, the database the
// daemon records come from, and the control plane that wakes machines.
type APIDaemonRouterDeps struct {
	NATS         *NATSConn
	DB           orm.Context
	ControlPlane *configv1.ControlPlaneConfig
}

// NewAPIDaemonRouter builds the api-server's router (daemonRouterOptions).
//
//forge:root-only api
func NewAPIDaemonRouter(d APIDaemonRouterDeps) (*APIDaemonRouter, error) {
	router := toolexec.NewNATSDaemonRouter(d.NATS.Conn, daemonRouterOptions(rowreads.Of(d.DB), d.ControlPlane)...)
	logging.Info("Using NATS daemon router — daemon services run in separate daemon-gateway process")
	return &APIDaemonRouter{router}, nil
}

// Close closes the router, after every node that routes through it.
func (r *APIDaemonRouter) Close(context.Context) error { return r.NATSDaemonRouter.Close() }

// daemonRouterOptions is the api-server's daemon-router wiring.
//
// Daemon records are this process's own: the router resolves them — including
// the "provisioning" / "suspended" lifecycle that makes ErrDaemonPending — from
// repo, the same tables DaemonRegistryService serves
// (docs/design/one-daemon-list.md). It never asks the control plane for them;
// control-plane deleted its reliant.v1.DaemonRegistryService adapter so that
// exactly one host answers that path.
//
// The control plane is wired only for what it alone can do: resume a
// suspended managed machine, via controlplane.v1.DaemonService/ResumeDaemon,
// authenticated as the signed-in user. cp names no url when no control plane
// is configured, and then a suspended daemon is reported pending, never woken.
func daemonRouterOptions(repo toolexec.DaemonRecords, cp *configv1.ControlPlaneConfig) []toolexec.NATSRouterOption {
	opts := []toolexec.NATSRouterOption{toolexec.WithDatabase(repo), toolexec.WithStreamDropWatch()}
	if ControlPlaneEndpoint(cp).Hosted() {
		opts = append(opts, toolexec.WithDaemonResumer(controlplane.NewInstrumented(controlplane.Deps{ControlPlane: cp})))
	}
	return opts
}

// APIToolsFactoryDeps is what the catalog's tool metadata reads.
type APIToolsFactoryDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher core.UpdatePublisher
	DB        *orm.Client
	Network   *configv1.NetworkConfig
	Temporal  *TemporalClient
}

// NewAPIToolsFactory is the tools factory CatalogService lists tools from:
// catalog metadata only. The api-server executes no agent's tools; the few
// reads LightToolService runs have a factory of their own (NewLightTools).
//
//forge:root-only api
func NewAPIToolsFactory(d APIToolsFactoryDeps) (*tools.ToolsFactory, error) {
	repo, temporalClient := d.DB, d.Temporal.Client
	return tools.NewToolsFactory(&tools.ToolsOptions{
		Repo:               repo,
		Publisher:          d.Publisher,
		SpawnQuestions:     store.NewQuestionExtStore(repo),
		SpawnTree:          store.NewToolCallExtStore(repo),
		SpawnMailbox:       agentmailbox.New(agentmailbox.Deps{Store: store.NewAgentMessageExtStore(repo), Announcer: updatesOver(repo, d.Publisher)}),
		AllowPrivateEgress: AllowPrivateEgress(d.Network),
		// Lets spawn_send wake a parent parked on its sub-agents instead of
		// leaving the message queued until one of them finishes.
		AgentMessageNotifier: temporal.NewAgentMessageNotifier(temporalClient, workersetup.ChatWorkflowLookup(tools.ChatsPublishing(repo, d.Publisher))),
		// Lets spawn_stop reach the root workflow running a sub-agent. Shares
		// the one implementation the UI's cancel path uses.
		SpawnStopper: temporal.NewSpawnStopper(temporalClient, workersetup.ChatWorkflowLookup(tools.ChatsPublishing(repo, d.Publisher)), rowreads.WorkflowsPublishing(repo, d.Publisher)),
		// Binds generate_image to the driver layer's image-model selection.
		// Injected rather than imported: internal/llm/drivers already imports
		// internal/llm/tools, so the tool cannot reach drivers directly.
		ImageGeneratorResolver: resolveImageGenerator,
		// generate_video executes in the worker; the api-server only reads its
		// catalog metadata. The job store is what makes a render resumable.
		VideoGeneratorResolver: resolveVideoGenerator,
		VideoJobs:              videojobs.NewSQLStore(repo),
		// run_scenario / write_scenario execute on the real runtime via the
		// scenario runner; injected because the runner imports this package's
		// dependents.
		ScenarioRunner: scenariorunner.RunScenario,
	}), nil
}

// APIConnections is what the api-server serves connections with.
type APIConnections struct {
	// Service backs ConnectionService.
	Service *connections.Service
	// OAuth is the OAuth broker's browser callback.
	OAuth *connections.OAuthHTTP
	// Tokens opens a connection's stored credential for its owner. The
	// inbound receiver verifies Twilio deliveries with it (each account
	// signs with its own Auth Token), and the input-option service resolves
	// a caller's connection through it.
	Tokens *connections.TokenSource
}

// APIConnectionsDeps is where connections and their secrets live, which
// OAuth clients this deployment has, and the origins a browser OAuth flow is
// relayed back to.
type APIConnectionsDeps struct {
	ConnectionVault connectionvault.Service
	DB              orm.Context
	Vault           vault.Service
	Integrations    *IntegrationSettings
	AppOrigins      []string
	ControlPlane    *configv1.ControlPlaneConfig
	// OrgConnections lets org owners and admins create org-owned connections
	// (ApiServerConfig orgs.connections_enabled; off by default).
	OrgConnections bool
	// Tokens mints the Reliant access tokens a connection's credential can
	// be (an api_key method with reliant_token: Reliant Cloud), and revokes
	// them when the connection is deleted. Used only with a control plane.
	//
	// forge:optional-dep
	Tokens tokenauthority.Authority
	// AuthorizationServer is the PUBLIC origin of the control plane that
	// issues Tokens' tokens (RELIANT_AUTHORIZATION_SERVER, APISettings). A
	// token is minted for an integration only when this is the integration's
	// fixed origin: production's control plane for reliant_cloud's
	// https://admin.reliantapi.com, never a dev or staging one.
	AuthorizationServer string
}

// NewAPIConnections builds the connection service, the token source and the
// OAuth broker's HTTP callback. A provider whose client credentials are unset
// is listed as unavailable; it never fails boot.
//
// AppOrigins is the deployment's CORS allow-list: the origins the web app is
// served from, which are the only ones (besides PUBLIC_URL's and loopback) a
// browser OAuth flow is relayed back to.
//
//forge:root-only api
func NewAPIConnections(d APIConnectionsDeps) (*APIConnections, error) {
	return buildAPIConnections(d, catalog.MustBuiltin().Manifests())
}

// buildAPIConnections is NewAPIConnections over the catalog ms.
func buildAPIConnections(d APIConnectionsDeps, ms []*reliantv1.IntegrationManifest) (*APIConnections, error) {
	providers, err := newConnectionRegistry(ms, d.DB, d.Vault, d.Integrations.Webhooks.OAuthClients)
	if err != nil {
		return nil, err
	}
	store := d.ConnectionVault
	tokens := connections.NewTokenSource(store, d.Vault, providers, nil)
	broker := connections.NewBroker(store, d.Vault, providers, nil, d.Integrations.PublicURL).WithAppOrigins(d.AppOrigins)
	hosted := ControlPlaneEndpoint(d.ControlPlane).Hosted()
	svc := connections.NewService(store, d.Vault, providers, tokens, broker, nil).
		WithDelegated(delegatedAvailable(d.ControlPlane)).
		WithOrgConnections(d.OrgConnections)
	if hosted && d.Tokens != nil {
		// A self-hosted store's tokens are valid only on this deployment,
		// never at Reliant Cloud's fixed origin: minting one there would
		// make a connection that fails at its first use. A control plane's
		// are valid at its public origin, so the service mints only for an
		// integration whose fixed origin that is (connections.mintsFor).
		svc = svc.WithTokenMinter(d.Tokens, d.AuthorizationServer)
	}
	for _, in := range svc.ListIntegrations() {
		for _, m := range in.Methods {
			if !m.Available {
				logging.Info("connection method unavailable", "integration", in.ID, "method", m.Kind, "reason", m.Reason)
			}
		}
	}
	return &APIConnections{Service: svc, OAuth: connections.NewOAuthHTTP(broker), Tokens: tokens}, nil
}

// APICatalogSearch is the integration catalog search CatalogService answers
// SearchCatalog / GetCatalogEntry from.
type APICatalogSearch struct{ *catalogindex.Service }

// APICatalogSearchDeps is the connections it reports on, and whether a
// control plane hosts this deployment.
type APICatalogSearchDeps struct {
	ConnectionVault connectionvault.Service
	DB              orm.Context
	ControlPlane    *configv1.ControlPlaneConfig
}

// NewAPICatalogSearch builds the search: the embedded catalog's index (built
// once, shared) plus each caller's connections, with delegated brokers judged
// by the same rule ListIntegrations uses.
//
//forge:root-only api
func NewAPICatalogSearch(d APICatalogSearchDeps) (*APICatalogSearch, error) {
	idx, err := catalogindex.Builtin()
	if err != nil {
		return nil, fmt.Errorf("integration catalog index: %w", err)
	}
	delegated := delegatedAvailable(d.ControlPlane)
	return &APICatalogSearch{catalogindex.NewService(idx, d.ConnectionVault, catalogindex.DelegatedAvailable(delegated))}, nil
}

// delegatedAvailable reports which delegated brokers the worker registers.
// The api-server holds no brokers (credentials resolve on the worker), so it
// mirrors the worker's rules (credwire): the control-plane GitHub broker
// exists exactly when a control plane is configured, and the Reliant Cloud
// broker when, besides, its URL and secret let it mint and send tokens
// (reliantcloud.BrokerAvailable).
func delegatedAvailable(cp *configv1.ControlPlaneConfig) connections.DelegatedAvailable {
	hosted := ControlPlaneEndpoint(cp).Hosted()
	return func(brokerID string) (bool, string) {
		switch brokerID {
		case ghdelegated.BrokerID:
			if hosted {
				return true, ""
			}
			return false, "no control plane is configured (RELIANT_CONTROL_PLANE_URL), so GitHub cannot be delegated to it"
		case reliantcloud.BrokerID:
			if !hosted {
				return false, "no control plane is configured (RELIANT_CONTROL_PLANE_URL), so Reliant Cloud reads cannot be delegated to it"
			}
			e := ControlPlaneEndpoint(cp)
			return reliantcloud.BrokerAvailable(e.URL, e.InternalServiceSecret)
		}
		return false, "delegated broker " + brokerID + " is not registered on this deployment"
	}
}

// InputOptionsDeps is the database, the connection secrets a caller's
// connection is opened with, and the control plane credentials are delegated
// to.
type InputOptionsDeps struct {
	ConnectionVault connectionvault.Service
	DB              orm.Context
	Connections     *APIConnections
	ControlPlane    *configv1.ControlPlaneConfig
}

// NewInputOptions builds the service behind CatalogService.ListInputOptions
// and enable-time reachability checks: an integration type's list action run
// as the signed-in user, through the same credential rules a run's actions
// follow (credwire), with the shipped catalog's types.
//
// The API server resolves the user's connection itself rather than asking the
// worker: a picker is a read the user is waiting on, and the resolver only
// needs the database and the vault key this process already holds.
//
//forge:root-only api
func NewInputOptions(d InputOptionsDeps) (inputoptions.Service, error) {
	idx, err := catalogindex.Builtin()
	if err != nil {
		return nil, fmt.Errorf("input options: %w", err)
	}
	repo := d.DB
	creds, err := credwire.New(connections.NewResolver(connections.ResolverDeps{Owners: connections.NewOwners(repo), Runs: store.NewWorkflowExtStore(repo), Store: d.ConnectionVault, Tokens: d.Connections.Tokens}), d.ControlPlane)
	if err != nil {
		return nil, err
	}
	return inputoptions.NewInstrumented(inputoptions.Deps{
		Types:       idx,
		Runner:      httpaction.NewRunner(netguard.New()),
		Credentials: creds,
	})
}

// optionsChecker answers trigger.OptionsChecker from the option service, so
// enabling an automation asks the integration the same question its picker did.
//
// Only a definite answer refuses an enable. A value the integration cannot
// reach for this owner is Unreachable; one the acting identity cannot write to
// is a warning. Anything that stops the question being answered (the provider
// down or rate limited, no usable connection) is an error, which the trigger
// service turns into a warning: a check that cannot be made is not evidence
// about the value.
type optionsChecker struct{ svc inputoptions.Service }

// triggerMatches is the inbound receivers' intake as the trigger service's
// match preview: the same *triggers.Intake (its enrichers, workflow and pool
// catalogs) that records every delivered event judges the previewed ones.
// nil when the intake is some other kind, which leaves the preview without
// events rather than judged by a different code path.
func triggerMatches(in *webhook.Inbound) trigger.MatchPreviews {
	if m, ok := in.Intake.(trigger.MatchPreviews); ok {
		return m
	}
	return nil
}

// triggerRecentEvents reads an integration's newest events as a person, for
// the trigger service's match preview: the integration's poller, when it can
// read its source's history (triggers.RecentEventsReader), authenticated by
// the person's own connection through connauth's ForUser (their own
// connection only, reads only, server-placed).
type triggerRecentEvents struct {
	pollers triggers.Pollers
	creds   connauth.Service
}

// newTriggerRecentEvents builds it over the saved connections' resolver, as
// the input-option service authenticates a person's picker reads.
func newTriggerRecentEvents(pollers triggers.Pollers, repo orm.Context, vaultStore connectionvault.Service, tokens *connections.TokenSource, cp *configv1.ControlPlaneConfig) (trigger.RecentEventsSource, error) {
	creds, err := credwire.New(connections.NewResolver(connections.ResolverDeps{Owners: connections.NewOwners(repo), Runs: store.NewWorkflowExtStore(repo), Store: vaultStore, Tokens: tokens}), cp)
	if err != nil {
		return nil, fmt.Errorf("trigger recent events: %w", err)
	}
	return triggerRecentEvents{pollers: pollers, creds: creds}, nil
}

func (r triggerRecentEvents) RecentEvents(ctx context.Context, userID, connectionID string, cfg core.IntegrationConfig, limit int) (*triggers.RecentEventsResult, error) {
	poller, ok := r.pollers.Poller(cfg.Integration)
	if !ok {
		return nil, fmt.Errorf("%w (%s is not polled on this server)", triggers.ErrRecentEventsUnsupported, cfg.Integration)
	}
	reader, ok := poller.(triggers.RecentEventsReader)
	if !ok {
		return nil, fmt.Errorf("%w (%s keeps none)", triggers.ErrRecentEventsUnsupported, cfg.Integration)
	}
	cred, err := r.creds.ForUser(userID).Credential(ctx, httpaction.CredentialRequest{
		IntegrationID: cfg.Integration, ConnectionID: connectionID, ServerPlaced: true,
	})
	if err != nil {
		return nil, err
	}
	res, err := reader.RecentEvents(ctx, triggers.RecentEventsRequest{Credential: cred, Config: cfg, Limit: limit})
	var ce *httpaction.CredentialError
	switch {
	case err == nil:
		return res, nil
	case errors.As(err, &ce), errors.Is(err, triggers.ErrRecentEventsUnsupported):
		return nil, err
	default:
		// A provider error body can echo the request, credential included.
		return nil, errors.New(cred.Scrub(err.Error()))
	}
}

func (c optionsChecker) CheckValues(ctx context.Context, check trigger.ValueCheck) (trigger.ValueCheckResult, error) {
	res, err := c.svc.Resolve(ctx, inputoptions.ResolveRequest{
		UserID: check.UserID, Type: check.Type, ConnectionID: check.ConnectionID, Scope: check.Scope,
		Values: check.Values, ActingIdentity: string(check.ActingIdentity), OrgID: check.OrgID,
	})
	if err != nil {
		var upstream *inputoptions.UpstreamError
		switch {
		case errors.As(err, &upstream):
			return trigger.ValueCheckResult{}, errors.New(upstream.Message)
		case errors.Is(err, inputoptions.ErrUnknownType), errors.Is(err, inputoptions.ErrNoOptions):
			// A type with nothing to check against has nothing to refuse.
			return trigger.ValueCheckResult{}, nil
		}
		return trigger.ValueCheckResult{}, errors.New(inputoptions.Message(err))
	}
	if res.State == inputoptions.StateNeedsConnection {
		return trigger.ValueCheckResult{}, errors.New("no usable connection to check against")
	}
	out := trigger.ValueCheckResult{Unreachable: res.Unreachable}
	for _, o := range res.Options {
		for _, w := range o.Warnings {
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s: %s", o.Label, strings.TrimSpace(w)))
		}
	}
	return out, nil
}

// ConnectorGrantsDeps is the database connector grants live in.
type ConnectorGrantsDeps struct {
	DB orm.Context
}

// NewConnectorGrants stores connector grants, their audit log and the OAuth
// client bindings: ConnectorService manages them and the /mcp endpoint
// resolves every call through them.
//
//forge:root-only api
func NewConnectorGrants(d ConnectorGrantsDeps) (connectorgrant.Store, error) {
	return connectorgrant.NewSQLStore(connectorgrant.Deps{DB: d.DB}), nil
}

// GitHubAccessDeps is where an owner's GitHub token comes from: the control
// plane when hosted, the owner's saved connection otherwise.
type GitHubAccessDeps struct {
	ConnectionVault connectionvault.Service
	DB              orm.Context
	Vault           vault.Service
	ControlPlane    *configv1.ControlPlaneConfig
	Integrations    *IntegrationSettings
}

// NewGitHubAccess builds the refresher that keeps GitHub trigger owners'
// repository access fresh — GitHub events are access-gated — or nothing
// (nil) when this deployment receives no GitHub webhooks
// (RELIANT_GITHUB_WEBHOOK_SECRET unset), since nothing routes then.
//
// The user's token comes from control-plane when one is configured (hosted:
// the one GitHub App's user tokens live there), and from the user's saved
// GitHub connection otherwise (self-hosted, reliant's own App). A
// control-plane URL without INTERNAL_SERVICE_SECRET is a boot error, never a
// silent fall-back: hosted users have no saved connection, so falling back
// would refuse every GitHub trigger as "not connected".
//
//forge:root-only api
func NewGitHubAccess(d GitHubAccessDeps) (*ghaccess.Refresher, error) {
	return wireGitHubAccess(d.DB, d.ConnectionVault, d.Vault, d.ControlPlane, d.Integrations.Webhooks)
}

// gitHubAccess adapts *ghaccess.Refresher to trigger.IntegrationAccess.
type gitHubAccess struct{ *ghaccess.Refresher }

func (gitHubAccess) IsPermanent(err error) bool { return ghaccess.IsPermanent(err) }

// AccessNoun implements trigger.AccessNoun: GitHub access is per repository.
func (gitHubAccess) AccessNoun() string { return "repositories" }

// TriggerSenders is the people lookup behind a trigger's "Only from", keyed by
// integration id ("github"): who a user id or a login is, as the caller.
type TriggerSenders map[string]trigger.SenderDirectory

// TriggerSendersDeps is where a caller's GitHub token comes from, as for
// GitHubAccessDeps.
type TriggerSendersDeps struct {
	ConnectionVault connectionvault.Service
	DB              orm.Context
	Vault           vault.Service
	ControlPlane    *configv1.ControlPlaneConfig
	Integrations    *IntegrationSettings
}

// NewTriggerSenders builds the GitHub people lookup, or none under the same
// condition as NewGitHubAccess: a deployment that receives no GitHub webhooks
// has no GitHub triggers to restrict.
//
//forge:root-only api
func NewTriggerSenders(d TriggerSendersDeps) (TriggerSenders, error) {
	return wireGitHubSenders(d.DB, d.ConnectionVault, d.Vault, d.ControlPlane, d.Integrations.Webhooks)
}

// gitHubSenders adapts ghusers.Service to trigger.SenderDirectory. It
// asks GitHub with the same token source the access refresher uses: the
// caller's own GitHub token, delegated by control-plane when hosted.
type gitHubSenders struct{ dir ghusers.Service }

func (g gitHubSenders) Resolve(ctx context.Context, userID string, handles, ids []string) ([]trigger.ResolvedSender, error) {
	found, err := g.dir.Resolve(ctx, userID, handles, ids)
	if err != nil {
		return nil, err
	}
	out := make([]trigger.ResolvedSender, 0, len(found))
	for _, f := range found {
		out = append(out, trigger.ResolvedSender{Query: f.Query, ID: f.User.ID, DisplayName: f.User.Login})
	}
	return out, nil
}

func (gitHubSenders) IsPermanent(err error) bool {
	return ghaccess.IsPermanent(err) || errors.Is(err, ghusers.ErrTokenRejected)
}

func (gitHubSenders) IsInvalid(err error) bool { return errors.Is(err, ghusers.ErrTooManyQueries) }

// wireGitHubSenders is NewTriggerSenders over its parts.
func wireGitHubSenders(repo orm.Context, conns connectionvault.Service, keys vault.Service, cp *configv1.ControlPlaneConfig, hooks webhook.RegistryConfig) (TriggerSenders, error) {
	if strings.TrimSpace(hooks.GitHubWebhookSecret) == "" {
		return nil, nil
	}
	tokens, err := gitHubTokenSource(repo, conns, keys, cp, hooks.OAuthClients)
	if err != nil {
		return nil, err
	}
	return TriggerSenders{
		ghusers.IntegrationID: gitHubSenders{dir: ghusers.NewInstrumented(ghusers.Deps{Tokens: tokens})},
	}, nil
}

// wireGitHubAccess is NewGitHubAccess over its parts.
func wireGitHubAccess(repo orm.Context, conns connectionvault.Service, keys vault.Service, cp *configv1.ControlPlaneConfig, hooks webhook.RegistryConfig) (*ghaccess.Refresher, error) {
	if strings.TrimSpace(hooks.GitHubWebhookSecret) == "" {
		return nil, nil
	}
	tokens, err := gitHubTokenSource(repo, conns, keys, cp, hooks.OAuthClients)
	if err != nil {
		return nil, err
	}
	var grants accessrefresh.Grants
	var refreshes accessrefresh.Refreshes
	if repo != nil {
		grants = store.NewIntegrationEventAccessExtStore(repo)
		refreshes = store.NewIntegrationAccessRefreshExtStore(repo)
	}
	return ghaccess.New(grants, refreshes, tokens, ghaccess.Options{
		Logger: slog.Default().With("component", "ghaccess"),
	}), nil
}

func gitHubTokenSource(repo orm.Context, conns connectionvault.Service, keys vault.Service, cfg *configv1.ControlPlaneConfig, clients connections.OAuthClients) (ghaccess.TokenSource, error) {
	if cp := ControlPlaneEndpoint(cfg); cp.Hosted() {
		secret := cp.InternalServiceSecret
		if secret == "" {
			return nil, errors.New("github triggers: RELIANT_CONTROL_PLANE_URL is set but INTERNAL_SERVICE_SECRET is not; " +
				"hosted GitHub tokens come from control-plane and cannot be fetched unauthenticated")
		}
		return ghaccess.NewDelegatedTokens(gitcredentialclient.NewInstrumented(gitcredentialclient.Deps{
			ControlPlane: cfg,
			Sign:         func() (string, error) { return auth.SignInternalServiceToken(secret) },
		})), nil
	}
	if repo == nil {
		return nil, errors.New("github triggers: no database for saved GitHub connections")
	}
	providers, err := connections.ProvidersFromCatalog(catalog.MustBuiltin().Manifests(), clients)
	if err != nil {
		return nil, fmt.Errorf("github triggers: %w", err)
	}
	store := conns
	return ghaccess.NewSavedTokens(store, connections.NewTokenSource(store, keys, providers, nil)), nil
}

// GitHubAccessLoop refreshes each GitHub trigger owner's repository access
// while a trigger exists. Every replica runs it; leases share the work.
type GitHubAccessLoop struct{ refresher *ghaccess.Refresher }

// GitHubAccessLoopDeps is the refresher the loop runs.
type GitHubAccessLoopDeps struct {
	// nil without RELIANT_GITHUB_WEBHOOK_SECRET.
	// forge:optional-dep
	Access *ghaccess.Refresher
}

// NewGitHubAccessLoop is the refresh loop, or nothing (nil) when this
// deployment receives no GitHub events.
//
//forge:root-only api
func NewGitHubAccessLoop(d GitHubAccessLoopDeps) (*GitHubAccessLoop, error) {
	if d.Access == nil {
		return nil, nil
	}
	return &GitHubAccessLoop{refresher: d.Access}, nil
}

// Run refreshes until ctx ends.
func (l *GitHubAccessLoop) Run(ctx context.Context) error {
	l.refresher.Run(ctx)
	return nil
}

// LinearAccessDeps is where an owner's Linear connections and their tokens
// live.
type LinearAccessDeps struct {
	ConnectionVault connectionvault.Service
	DB              orm.Context
	Vault           vault.Service
	Integrations    *IntegrationSettings
}

// NewLinearAccess builds the refresher that keeps Linear trigger owners' team
// access fresh — Linear events are access-gated by team, and also need the
// trigger's own connection to the event's workspace — or nothing (nil) when
// this deployment receives no Linear events (RELIANT_LINEAR_WEBHOOK_SECRET
// unset) or has no Linear OAuth client (RELIANT_OAUTH_LINEAR_CLIENT_ID and
// _CLIENT_SECRET), since nobody can hold a Linear connection then.
//
//forge:root-only api
func NewLinearAccess(d LinearAccessDeps) (*linearaccess.Refresher, error) {
	return wireLinearAccess(d.DB, d.ConnectionVault, d.Vault, d.Integrations.Webhooks)
}

// linearAccess adapts *linearaccess.Refresher to trigger.IntegrationAccess.
type linearAccess struct{ *linearaccess.Refresher }

func (linearAccess) IsPermanent(err error) bool { return linearaccess.IsPermanent(err) }

// AccessNoun implements trigger.AccessNoun: Linear access is per team.
func (linearAccess) AccessNoun() string { return "teams" }

// wireLinearAccess is NewLinearAccess over its parts.
func wireLinearAccess(repo orm.Context, conns connectionvault.Service, keys vault.Service, hooks webhook.RegistryConfig) (*linearaccess.Refresher, error) {
	// No webhook secret, no Linear events: nothing routes by this access.
	if hooks.OAuthClients == nil || strings.TrimSpace(hooks.LinearWebhookSecret) == "" {
		return nil, nil
	}
	if id, secret := hooks.OAuthClients(linearaccess.IntegrationID); strings.TrimSpace(id) == "" || strings.TrimSpace(secret) == "" {
		return nil, nil
	}
	if repo == nil || conns == nil {
		return nil, errors.New("linear triggers: no database for saved Linear connections")
	}
	providers, err := connections.ProvidersFromCatalog(catalog.MustBuiltin().Manifests(), hooks.OAuthClients)
	if err != nil {
		return nil, fmt.Errorf("linear triggers: %w", err)
	}
	return linearaccess.New(store.NewIntegrationEventAccessExtStore(repo), store.NewIntegrationAccessRefreshExtStore(repo),
		conns, connections.NewTokenSource(conns, keys, providers, nil), linearaccess.Options{
			Logger: slog.Default().With("component", "linearaccess"),
		}), nil
}

// LinearAccessLoop refreshes each Linear trigger owner's team access while a
// trigger exists. Every replica runs it; leases share the work.
type LinearAccessLoop struct{ refresher *linearaccess.Refresher }

// LinearAccessLoopDeps is the refresher the loop runs.
type LinearAccessLoopDeps struct {
	// nil without a Linear OAuth client and webhook secret.
	// forge:optional-dep
	Access *linearaccess.Refresher
}

// NewLinearAccessLoop is the refresh loop, or nothing (nil) when this
// deployment has no Linear OAuth client or webhook secret.
//
//forge:root-only api
func NewLinearAccessLoop(d LinearAccessLoopDeps) (*LinearAccessLoop, error) {
	if d.Access == nil {
		return nil, nil
	}
	return &LinearAccessLoop{refresher: d.Access}, nil
}

// Run refreshes until ctx ends.
func (l *LinearAccessLoop) Run(ctx context.Context) error {
	l.refresher.Run(ctx)
	return nil
}

// TriggerAlertingDeps is the control plane that provisions alert receivers,
// the URL its Alertmanager delivers to, and the vault that seals a token
// handed to it until it is promoted.
type TriggerAlertingDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher    core.UpdatePublisher
	DB           orm.Context
	ControlPlane *configv1.ControlPlaneConfig
	Integrations *IntegrationSettings
	Vault        vault.Service
	// Locks elects the replica that reconciles the receivers.
	Locks dblock.Service
}

// NewTriggerAlerting builds the provisioner of `source: alerting` webhook
// triggers' alert receivers, or nothing (nil) without a control plane: those
// triggers are then plain webhooks. Webhook triggers declared `source:
// alerting` are delivered to by the control plane's alerting: TriggerService
// provisions their receivers and the trigger reconciler sweeps them. The calls
// are internal-service signed: the sweep runs with no caller, and a resumed
// trigger's owner may have no live session.
//
// The worker has one too: there an agent's tools turn activations on and off.
func NewTriggerAlerting(d TriggerAlertingDeps) (*triggers.Alerting, error) {
	return wireTriggerAlerting(d.DB, d.Publisher, d.ControlPlane, d.Integrations.PublicURL, d.Vault, d.Locks)
}

// wireTriggerAlerting is NewTriggerAlerting over its parts.
func wireTriggerAlerting(repo orm.Context, pub core.UpdatePublisher, cfg *configv1.ControlPlaneConfig, publicURL string, sealer vault.Service, locker dblock.Service) (*triggers.Alerting, error) {
	cp := ControlPlaneEndpoint(cfg)
	if !cp.Hosted() {
		return nil, nil
	}
	secret := cp.InternalServiceSecret
	if secret == "" {
		logging.Warn("on-call automations are plain webhooks here: RELIANT_CONTROL_PLANE_URL is set but INTERNAL_SERVICE_SECRET is not")
		return nil, nil
	}
	if strings.TrimSpace(publicURL) == "" {
		// The control plane's Alertmanager needs an absolute URL to post to;
		// a bare /hooks path would be refused at every enable.
		logging.Warn("on-call automations are plain webhooks here: PUBLIC_URL is not set, so Alertmanager has no URL to deliver to")
		return nil, nil
	}
	if sealer == nil {
		logging.Warn("on-call automations are plain webhooks here: there is no vault to seal their tokens with")
		return nil, nil
	}
	receivers := controlplane.NewInstrumented(controlplane.Deps{
		ControlPlane: cfg,
		Sign:         func() (string, error) { return auth.SignInternalServiceToken(secret) },
	})
	return triggers.NewAlerting(triggers.AlertingDeps{Receivers: receivers, Store: triggers.NewStoresPublishing(repo, pub), Sealer: sealer,
		Locker: locker, PublicURL: publicURL}), nil
}

// TriggerInboundDeps is what the inbound receivers record events in, start
// fires through, and verify deliveries with.
type TriggerInboundDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher core.UpdatePublisher
	DB        catalogreads.DB
	// CatalogPins is the process's workflow catalog pins (catalogpin).
	CatalogPins  catalogpin.Service
	Temporal     *TemporalClient
	Pollers      *webhook.Registry
	Vault        vault.Service
	Integrations *IntegrationSettings
	Connections  *APIConnections
	// nil without RELIANT_GITHUB_WEBHOOK_SECRET.
	// forge:optional-dep
	GitHubAccess *ghaccess.Refresher
	// nil without a Linear OAuth client and webhook secret.
	// forge:optional-dep
	LinearAccess *linearaccess.Refresher
}

// NewTriggerInbound builds the inbound-trigger receivers: they record an
// event and start its fire on the worker; launching never happens here. Who
// caused an event is resolved against the write ledger before any filter
// reads it. GitHub events are access-gated: each owner's repository access is
// refreshed when a trigger is activated (and by GitHubAccessLoop while one
// exists).
//
//forge:root-only api
func NewTriggerInbound(d TriggerInboundDeps) (*webhook.Inbound, error) {
	repo := d.DB
	ws := webhook.NewStores(repo)
	in := webhook.NewInbound(ws,
		triggers.NewIntake(triggers.NewStoresPublishing(repo, d.Publisher), d.Temporal.Client, v2workflow.SharedTaskQueue).
			WithWorkflows(launchWorkflows(repo, d.Publisher, d.CatalogPins)).
			WithPoolCatalogs(machinepool.Catalogs{R: store.NewMachinePoolExtStore(repo)}).
			WithEnrichers(triggers.NewOriginEnricher(newWriteLedger(repo), store.NewTriggerEventExtStore(repo), d.Integrations.GitHubAppSlug)),
		d.Pollers, d.Vault, d.Integrations.PublicURL).
		WithDeliveryInbox(ws).
		WithConnectionSecrets(d.Connections.Tokens).
		// A trigger whose org's policy does not allow its integration is
		// paused (org-policies §4.3). The API holds no schedule client, and an
		// integration trigger's events have no schedule to pause.
		WithAutoPause(triggers.NewAutoPause(triggers.NewPauser(repo, d.Publisher), nil))
	in.Access = integrationAccess(d.GitHubAccess, d.LinearAccess)
	return in, nil
}

// ResetGuardDeps is the pause service whose resumes count against the guard.
type ResetGuardDeps struct {
	Pause *v2workflow.PauseService
}

// NewResetGuard is the shared reset-attempt guard: it bounds reset-and-replay
// attempts per workflow so a deterministically-failing run is not reset
// forever. The user-driven resume path (the pause service, on which it is
// installed here) and the reconciler's automatic stuck-task recovery share
// it, so both count against one per-workflow bound. The worker's pause
// service has none: it resets nothing the reconciler also resets.
//
//forge:root-only api
func NewResetGuard(d ResetGuardDeps) (*v2workflow.ResetAttemptGuard, error) {
	guard := v2workflow.NewResetAttemptGuard(v2workflow.DefaultMaxResetAttempts)
	d.Pause.SetResetGuard(guard)
	return guard, nil
}

// QueuedDelivererDeps is where queued messages are kept, the machines they
// wait for, and what delivers and wakes them.
type QueuedDelivererDeps struct {
	DB       orm.Context
	Router   *APIDaemonRouter
	Chat     *chat.Service
	Temporal *TemporalClient
}

// NewQueuedDeliverer delivers messages sent while a chat's machine was down:
// it wakes the runs waiting for it when one of the user's machines connects,
// and delivers the ones whose run already ended. The reconciler sweeps for
// connects it misses and continues the message of a run it ends as wedged.
//
//forge:root-only api
func NewQueuedDeliverer(d QueuedDelivererDeps) (queueddelivery.Service, error) {
	return queueddelivery.NewInstrumented(queueddelivery.Deps{
		Store:     store.NewChatExtStore(d.DB),
		Machines:  d.Router.NATSDaemonRouter,
		Deliverer: d.Chat,
		Signaler:  d.Temporal.Client,
	}), nil
}

// QueuedDelivery consumes machine connects for the queued deliverer.
type QueuedDelivery struct {
	deliverer queueddelivery.Service
	nats      *NATSConn
}

// QueuedDeliveryDeps is the deliverer and the bus connects arrive on.
type QueuedDeliveryDeps struct {
	Deliverer queueddelivery.Service
	NATS      *NATSConn
}

// NewQueuedDelivery is the queued-delivery consumer.
//
//forge:root-only api
func NewQueuedDelivery(d QueuedDeliveryDeps) (*QueuedDelivery, error) {
	return &QueuedDelivery{deliverer: d.Deliverer, nats: d.NATS}, nil
}

// Run consumes until ctx ends. A consumer that exits early is logged, not
// fatal: the reconciler's sweep still delivers.
func (q *QueuedDelivery) Run(ctx context.Context) error {
	if err := q.deliverer.Run(ctx, q.nats.Conn); err != nil && ctx.Err() == nil {
		logging.WarnContext(ctx, "queued-delivery consumer exited with error; the reconciler's sweep still delivers", "error", err)
	}
	return nil
}

// DaemonEventsConsumer heals each user's project directories the moment
// their workspace daemon comes online, from daemon.v1.events.connected on the
// DAEMON_EVENTS JetStream stream. The api-server never sees daemon
// connections itself — daemons connect to the daemon-gateway, which publishes
// the events.
type DaemonEventsConsumer struct {
	projects *project.Service
	nats     *NATSConn
}

// DaemonEventsConsumerDeps is the project service and the bus.
type DaemonEventsConsumerDeps struct {
	Projects *project.Service
	NATS     *NATSConn
}

// NewDaemonEventsConsumer is the consumer.
//
//forge:root-only api
func NewDaemonEventsConsumer(d DaemonEventsConsumerDeps) (*DaemonEventsConsumer, error) {
	return &DaemonEventsConsumer{projects: d.Projects, nats: d.NATS}, nil
}

// Run consumes until ctx ends; an early exit is logged, not fatal.
func (c *DaemonEventsConsumer) Run(ctx context.Context) error {
	if err := c.projects.StartDaemonEventConsumer(ctx, c.nats.Conn); err != nil && ctx.Err() == nil {
		logging.WarnContext(ctx, "daemon-events consumer exited with error", "error", err)
	}
	return nil
}

// WorktreeSweepDeps is the database, the router the daemons are asked
// through, and what the sweep does with finished worktrees.
type WorktreeSweepDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher    core.UpdatePublisher
	ControlPlane *configv1.ControlPlaneConfig
	DB           catalogreads.DB
	Router       *APIDaemonRouter
	Settings     *APISettings
	// Updates tells the user's clients a worktree changed.
	Updates chatupdates.Service
	// Locks elects the replica that sweeps.
	Locks dblock.Service
}

// The sweep records the use a daemon reports through the optional UseStore;
// a Repo that lost the method would silently stop recording it.
var (
	_ worktreesweep.UseStore  = store.WorktreeExtStore(nil)
	_ worktreesweep.MarkStore = store.WorktreeExtStore(nil)
)

// worktreeSweepStore is what the sweep's auto-archive reads and writes: the
// worktree queries and the two chat queries that say whether a chat, or a
// sub-agent's live run, is bound. Only the methods AutoArchiveStore names are
// called through it.
type worktreeSweepStore struct {
	store.WorktreeExtStore
	chats interface {
		GetLiveChatIDForWorktree(ctx context.Context, worktreeID string) (string, error)
		GetLiveBoundThreadRunForWorktree(ctx context.Context, worktreeID string) (*core.BoundThreadRun, error)
	}
}

func (s worktreeSweepStore) GetLiveChatIDForWorktree(ctx context.Context, worktreeID string) (string, error) {
	return s.chats.GetLiveChatIDForWorktree(ctx, worktreeID)
}

func (s worktreeSweepStore) GetLiveBoundThreadRunForWorktree(ctx context.Context, worktreeID string) (*core.BoundThreadRun, error) {
	return s.chats.GetLiveBoundThreadRunForWorktree(ctx, worktreeID)
}

// idleRetirementStore is what idle retirement reads (which worktrees a chat
// is running in) and writes (the archive).
type idleRetirementStore struct {
	store.ChatExtStore
	store.WorktreeExtStore
}

func (s idleRetirementStore) ListWorktreeIDsWithRunningChat(ctx context.Context, ids []string) (map[string]bool, error) {
	return s.ChatExtStore.ListWorktreeIDsWithRunningChat(ctx, ids)
}

func (s idleRetirementStore) ArchiveRecoverableIdleWorktree(ctx context.Context, id string, quietSince time.Time) (bool, error) {
	return s.WorktreeExtStore.ArchiveRecoverableIdleWorktree(ctx, id, quietSince)
}

// NewWorktreeSweep settles archived worktrees' directories through their
// daemons: WorktreeService and InboxService settle one at a time through it,
// and the WorktreeSweeper loop sweeps them all.
//
// RELIANT_WORKTREE_AUTO_ARCHIVE: "dry-run" (default) observes candidates but
// does not enroll dirty/unpushed work in Git recovery; "on" admits the Git-only
// preservation/finalization pipeline after seven days of complete inactivity
// evidence. Every capture still requires its own eligibility/secret gates and
// independent remote proof. "off" disables automatic enrollment.
//
// The same mode governs reclaim on merge (RELIANT_WORKTREE_LANDED_IDLE): a
// live worktree whose work has landed has its rebuildable files shed ("on")
// and is archived once its chats have been quiet that long, leaving the chats
// live; dry-run only logs the candidates.
//
//forge:root-only api
func NewWorktreeSweep(d WorktreeSweepDeps) (*worktreesweep.Sweeper, error) {
	database := d.DB
	credentials, err := gitTokens(d.ControlPlane)
	if err != nil {
		return nil, err
	}
	o := database
	// Every write that marks a worktree, or archives a marked one, tells its
	// owner's Inbox.
	worktrees := worktreesweep.NewInboxMarks(o, d.Publisher)
	chats := store.NewChatExtStore(o)
	return worktreesweep.New(worktreesweep.NewStores(rowreads.Publishing(database, d.Publisher), worktrees), d.Router.NATSDaemonRouter).
		// The existing explicit rollout setting gates Git recovery too. The
		// gate does not bypass any per-workspace or remote verification check.
		WithGitRecovery(worktreesweep.NewInboxRecoveries(o, d.Publisher), recoveryCredentials{client: credentials}, d.Settings.WorktreeAutoArchive == worktreesweep.AutoArchiveOn).
		WithKeepFiles(worktreesweep.KeepSetting{R: rowreads.Publishing(database, d.Publisher)}).
		WithUseStore(worktrees).
		WithMachineSessions(rowreads.Publishing(database, d.Publisher)).
		WithIdleRetirement(d.Settings.WorktreeLiveShedIdle, idleRetirementStore{ChatExtStore: chats, WorktreeExtStore: worktrees}).
		WithAutoArchive(d.Settings.WorktreeAutoArchive, worktreeSweepStore{WorktreeExtStore: worktrees, chats: chats},
			func(ctx context.Context, userID, projectID, worktreeID string) {
				if err := d.Updates.EmitUserRefetch(ctx, userID, core.RefetchWorktreeChanges, core.RefetchOpts{ProjectID: &projectID, WorktreeID: &worktreeID}); err != nil {
					logging.WarnContext(ctx, "worktree sweep: could not emit worktree refetch", "worktreeID", worktreeID, "error", err)
				}
			}).
		WithLandedIdle(d.Settings.WorktreeLandedIdle).
		WithReclaimMarks(worktrees, d.Settings.WorktreeReclaimQuiet, d.Settings.WorktreeReclaimGrace).
		WithLeaderLock(d.Locks), nil
}

// worktreeSweepInterval is how often the server asks each daemon to settle its
// archived worktrees. Archiving already attempts removal immediately, so this
// only catches worktrees the daemon was offline or busy for.
const worktreeSweepInterval = 10 * time.Minute

// WorktreeSweeper settles archived worktrees' directories on their daemons
// every worktreeSweepInterval: removes what is provably safe, records what is
// held, and locks live worktrees as reliant-owned. Every replica runs it; a
// daemon's answers are idempotent.
type WorktreeSweeper struct{ sweep *worktreesweep.Sweeper }

// WorktreeSweeperDeps is the sweep the loop runs.
type WorktreeSweeperDeps struct {
	Sweep *worktreesweep.Sweeper
}

// NewWorktreeSweeper is the loop.
//
//forge:root-only api
func NewWorktreeSweeper(d WorktreeSweeperDeps) (*WorktreeSweeper, error) {
	return &WorktreeSweeper{sweep: d.Sweep}, nil
}

// Run sweeps until ctx ends.
func (w *WorktreeSweeper) Run(ctx context.Context) error {
	w.sweep.Run(ctx, worktreeSweepInterval)
	return nil
}

// ScheduleSyncerDeps is the Temporal schedules, the triggers table, and the
// integrations polled on a schedule.
type ScheduleSyncerDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher core.UpdatePublisher
	Temporal  *TemporalClient
	DB        orm.Context
	Pollers   *webhook.Registry
}

// NewScheduleSyncer converges a trigger's Temporal Schedule onto its row.
//
//forge:root-only api
func NewScheduleSyncer(d ScheduleSyncerDeps) (*triggers.Syncer, error) {
	stores := triggers.NewStoresPublishing(d.DB, d.Publisher)
	return triggers.NewSyncer(d.Temporal.Client.ScheduleClient(), stores, v2workflow.SharedTaskQueue).
		WithPollers(d.Pollers, stores), nil
}

// TriggerScheduleSync converges every trigger's Temporal Schedule onto its
// row once, at startup, and drops schedules whose row is gone. The DB is the
// truth, so this repairs drift left by a write that landed while Temporal was
// unreachable — and an orphan schedule keeps firing for a trigger nobody can
// see or stop. Once, with backoff, beside the listener: it races a cold
// Temporal, and refusing to serve until schedules converge would turn an
// ordering problem into an outage.
type TriggerScheduleSync struct{ syncer *triggers.Syncer }

// TriggerScheduleSyncDeps is the syncer.
type TriggerScheduleSyncDeps struct {
	Syncer *triggers.Syncer
}

// NewTriggerScheduleSync is the startup sync.
//
//forge:root-only api
func NewTriggerScheduleSync(d TriggerScheduleSyncDeps) (*TriggerScheduleSync, error) {
	return &TriggerScheduleSync{syncer: d.Syncer}, nil
}

// Run syncs once.
func (s *TriggerScheduleSync) Run(ctx context.Context) error {
	triggers.SyncAllOnStartup(ctx, s.syncer)
	return nil
}

// TriggerReconciler keeps activations of workflow-declared triggers projected
// from their workflows: an edited cron reconverges its schedule, an edited
// source re-routes. Fires read the declaration themselves, so this bounds
// only routing lag.
type TriggerReconciler struct{ reconciler *triggers.Reconciler }

// TriggerReconcilerDeps is the triggers table, the syncer, and the alert
// receivers it sweeps.
type TriggerReconcilerDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher core.UpdatePublisher
	DB        catalogreads.DB
	// CatalogPins is the process's workflow catalog pins (catalogpin).
	CatalogPins catalogpin.Service
	Syncer      *triggers.Syncer
	// nil without a control plane.
	// forge:optional-dep
	Alerting *triggers.Alerting
	// Tokens lists a person's access tokens, which is how a reliant_cloud
	// connection is verified to read the events an activation of a
	// deprecated trigger would move onto (triggers.Upgrader). Nil moves
	// none onto reliant_cloud.
	// forge:optional-dep
	Tokens tokenauthority.Authority
}

// NewTriggerReconciler is the reconciler loop.
//
//forge:root-only api
func NewTriggerReconciler(d TriggerReconcilerDeps) (*TriggerReconciler, error) {
	repo := d.DB
	stores := triggers.NewStoresPublishing(repo, d.Publisher)
	workflows := launchWorkflows(repo, d.Publisher, d.CatalogPins)
	reach := map[string]triggers.IntegrationReach{}
	if d.Tokens != nil {
		reach[reliantcloud.ID] = reliantCloudReach{tokens: d.Tokens}
	}
	return &TriggerReconciler{triggers.NewReconciler(stores, workflows, d.Syncer).
		WithAlerting(d.Alerting).
		WithUpgrader(triggers.NewUpgrader(stores, workflows, d.Syncer, reach))}, nil
}

// reliantCloudReach verifies a reliant_cloud connection for the Upgrader: a
// connection whose token Reliant minted (Connection.MintedTokenID), still
// live, bound to no single environment, and carrying a read scope of every
// event family the trigger follows. The control plane leaves out, without an
// error, a family the token cannot read, so a pasted token (whose scopes
// Reliant never learns) is never moved onto.
type reliantCloudReach struct{ tokens tokenauthority.Authority }

func (r reliantCloudReach) Reaches(ctx context.Context, userID string, conn *core.Connection, cfg core.IntegrationConfig) (bool, error) {
	if conn == nil || conn.MintedTokenID == nil || *conn.MintedTokenID == "" {
		return false, nil
	}
	infos, err := r.tokens.ListForUser(ctx, userID, "")
	if err != nil {
		return false, err
	}
	for _, info := range infos {
		if info.ID == *conn.MintedTokenID {
			return info.Resource == nil && reliantcloud.ScopesReadEvents(info.Scopes, cfg.Events), nil
		}
	}
	return false, nil // revoked or expired: the connection reads nothing
}

// Run reconciles until ctx ends.
func (r *TriggerReconciler) Run(ctx context.Context) error {
	r.reconciler.Run(ctx)
	return nil
}

// TriggerRedriver restarts the fire of any inbound trigger event left
// pending — the receiver recorded it and its start was lost. The receivers
// live here, so the redrive does too.
type TriggerRedriver struct{ redriver *triggers.Redriver }

// TriggerRedriverDeps is the events table and the Temporal client fires
// start on.
type TriggerRedriverDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher core.UpdatePublisher
	DB        orm.Context
	Temporal  *TemporalClient
}

// NewTriggerRedriver is the redrive loop.
//
//forge:root-only api
func NewTriggerRedriver(d TriggerRedriverDeps) (*TriggerRedriver, error) {
	// The pool wake fires the firings a freed machine-pool slot is owed to,
	// in the pool's queue order (internal/machinepool queue.go).
	pools := machinepool.NewPlacer(store.NewMachinePoolExtStore(d.DB)).WithQueue(store.NewMachinePoolWaiterExtStore(d.DB))
	return &TriggerRedriver{triggers.NewRedriver(triggers.NewStoresPublishing(d.DB, d.Publisher), d.Temporal.Client, v2workflow.SharedTaskQueue).WithPoolWake(pools)}, nil
}

// Run redrives until ctx ends.
func (r *TriggerRedriver) Run(ctx context.Context) error {
	r.redriver.Run(ctx)
	return nil
}

// backgroundProcessLeaseWindow is how fresh a daemon_attachment lease must be
// for the daemon to count as connected. Six missed 15s heartbeats, the same
// window the daemon router uses to decide a daemon is routable.
const backgroundProcessLeaseWindow = 90 * time.Second

// backgroundProcessDaemons adapts the daemon router and the attachment table
// to reconciliation.BackgroundProcessDaemons: the reconciler asks a daemon
// about its processes through the router, and learns which daemons are
// connected from the attachment leases the gateway renews on every heartbeat.
type backgroundProcessDaemons struct {
	router toolexec.DaemonRouter
	repo   attachedDaemons
}

// attachedDaemons is the attachment-lease read backgroundProcessDaemons makes.
type attachedDaemons interface {
	ListAttachedDaemonIDsForUser(ctx context.Context, userID string, cutoff time.Time) ([]string, error)
}

func (d backgroundProcessDaemons) SendDaemonCommandToDaemon(ctx context.Context, userID, daemonID, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	return d.router.SendDaemonCommandToDaemon(ctx, userID, daemonID, commandType, payload, timeoutMs)
}

func (d backgroundProcessDaemons) ConnectedDaemonIDs(ctx context.Context, userID string) ([]string, error) {
	if userID == "" {
		return nil, fmt.Errorf("user ID cannot be empty")
	}
	return d.repo.ListAttachedDaemonIDsForUser(ctx, userID, time.Now().UTC().Add(-backgroundProcessLeaseWindow))
}

// WorkflowReconciler is background workflow reconciliation: stuck-task
// recovery, wedged runs, queued messages whose connect the consumer missed.
type WorkflowReconciler struct{ reconciler *reconciliation.Reconciler }

// WorkflowReconcilerDeps is everything a pass reads and repairs through.
type WorkflowReconcilerDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher core.UpdatePublisher
	DB        catalogreads.DB
	// CatalogPins is the process's workflow catalog pins (catalogpin).
	CatalogPins catalogpin.Service
	// Messages is the transactional writer for reconciler recovery notes.
	Messages   messagewrite.Service
	Temporal   *TemporalClient
	Namespace  string
	ResetGuard *v2workflow.ResetAttemptGuard
	Queued     queueddelivery.Service
	Router     *APIDaemonRouter
	// Activity is where a held run's still-running background work is
	// published as machine activity, so a suspend does not kill it.
	Activity *daemonstate.Publisher
	// Reconciler is ServerProcessConfig.reconciler: its stall_watchdog
	// switch (off, report, enforce).
	Reconciler *configv1.ReconcilerConfig
	// Runs is the run lifecycle the stall watchdog's enforce mode stops a
	// stalled execution through (TerminateExecution).
	Runs *runs.Service
	// Locks holds the run-control lock the orphaned-mailbox sweep marks mail
	// under.
	Locks locks.Service
	// Answers sends the recorded answers to workflows' questions that are
	// still owed.
	Answers *question.Service
	// Decisions sends the saved approval decisions that are still owed.
	Decisions *approval.Service
	// PRLinks links chats to the pull requests their background commands
	// opened, when the commands end.
	PRLinks chatprlinks.Service
}

// ReconcilerStallWatchdog is the reconciler's stall watchdog mode, as
// NewWorkflowReconciler hands it on: reconciler.stall_watchdog, off when
// unset. The config's allowed values already refuse anything else; a value
// that still does not parse stays off.
func ReconcilerStallWatchdog(cfg *configv1.ReconcilerConfig) reconciliation.StallWatchdogMode {
	mode, err := reconciliation.ParseStallWatchdogMode(cfg.GetStallWatchdog())
	if err != nil {
		slog.Default().Error("Invalid reconciler.stall_watchdog; the stall watchdog stays off", "error", err)
		return reconciliation.StallWatchdogOff
	}
	return mode
}

// approvalSweepStore is what the reconciler's approval sweep reads (the ext
// store) and closes through (the closer, which announces on the chat feed).
type approvalSweepStore struct {
	reads  store.ApprovalExtStore
	closer *approvalclose.Closer
}

func (s approvalSweepStore) ListStaleApprovals(ctx context.Context, limit int) ([]store.StaleApproval, error) {
	return s.reads.ListStaleApprovals(ctx, limit)
}

func (s approvalSweepStore) ListUnannouncedApprovalResolutions(ctx context.Context, limit int) ([]*db.Approval, error) {
	return s.reads.ListUnannouncedApprovalResolutions(ctx, limit)
}

func (s approvalSweepStore) ResolvePendingApproval(ctx context.Context, id string, status int32, reason, actionTaken string) (bool, error) {
	return s.closer.ResolvePendingApproval(ctx, id, status, reason, actionTaken)
}

func (s approvalSweepStore) AnnounceApprovalResolution(ctx context.Context, a *db.Approval) error {
	return s.closer.AnnounceApprovalResolution(ctx, a)
}

// orphanedMail is the reconciler's view of mail whose thread has ended: found
// in the store, and marked undelivered through the Mailbox, which tells the
// chat's clients.
type orphanedMail struct {
	store.AgentMessageExtStore
	mailbox *agentmailbox.Mailbox
}

func newOrphanedMail(repo orm.Context, pub core.UpdatePublisher) orphanedMail {
	rows := store.NewAgentMessageExtStore(repo)
	return orphanedMail{AgentMessageExtStore: rows, mailbox: agentmailbox.New(agentmailbox.Deps{Store: rows, Announcer: updatesOver(repo, pub)})}
}

func (o orphanedMail) MarkQueuedAgentMessagesUndeliveredForThread(ctx context.Context, toThreadID string) (int64, error) {
	return o.mailbox.MarkQueuedAgentMessagesUndeliveredForThread(ctx, toThreadID)
}

// NewWorkflowReconciler builds the reconciler. Its namespace must match the
// Temporal client's so reset (stuck-task recovery) requests land in the right
// namespace; the task queue defaults to the shared worker queue. Backgrounded
// tool calls end when their process does, and only the daemon running the
// process can say so: the reconciler asks it on every pass.
//
//forge:root-only api
func NewWorkflowReconciler(d WorkflowReconcilerDeps) (*WorkflowReconciler, error) {
	cfg := reconciliation.DefaultConfig()
	cfg.Namespace = d.Namespace
	cfg.StallWatchdog = ReconcilerStallWatchdog(d.Reconciler)
	var terminator reconciliation.RunTerminator
	if d.Runs != nil {
		terminator = d.Runs
	}
	mail := newOrphanedMail(d.DB, d.Publisher)
	r := reconciliation.New(reconciliation.Deps{
		Store:            catalogpin.Publishing(d.DB, d.CatalogPins, d.Publisher),
		Messages:         d.Messages,
		Chats:            store.NewChatsWithActivityExtStore(d.DB),
		PendingApprovals: store.NewApprovalExtStore(d.DB),
		ToolCalls:        store.NewToolCallExtStore(d.DB),
		RunEvents:        runevents.NewStore(d.DB),
		Questions:        store.NewQuestionExtStore(d.DB),
		Mailbox:          mail.mailbox,
		Orphans:          mail,
		Temporal:         d.Temporal.Client,
		Config:           cfg,
		Workflows:        store.NewWorkflowExtStore(d.DB),
		Daemons:          store.NewDaemonExtStore(d.DB),
		// The stall watchdog's (stall_watchdog.go); inert while it is off.
		Runs:          terminator,
		Observations:  store.NewNodeObservationExtStore(d.DB),
		UsageLimits:   store.NewProviderBackoffExtStore(d.DB),
		DataConverter: d.Temporal.DataConverter,
		PRLinks:       d.PRLinks,
	})
	r.SetResetGuard(d.ResetGuard)
	r.SetApprovals(approvalSweepStore{reads: store.NewApprovalExtStore(d.DB), closer: approvalclose.Publishing(d.DB, d.Publisher)})
	r.SetRunControlLocks(d.Locks)
	r.SetQueuedDelivery(d.Queued)
	if d.Answers != nil {
		r.SetOwedAnswers(d.Answers)
	}
	if d.Decisions != nil {
		r.SetOwedDecisions(d.Decisions)
	}
	r.SetBackgroundProcessDaemons(backgroundProcessDaemons{router: d.Router.NATSDaemonRouter, repo: store.NewDaemonAttachmentExtStore(d.DB)})
	if d.Activity != nil {
		r.SetHeldRunActivity(d.Activity, store.NewProviderBackoffExtStore(d.DB))
	}
	return &WorkflowReconciler{r}, nil
}

// Run reconciles in the background until ctx ends.
func (w *WorkflowReconciler) Run(ctx context.Context) error {
	w.reconciler.StartBackgroundReconciliation(ctx)
	<-ctx.Done()
	return nil
}

// Close waits for the reconciler's pass to stop.
func (w *WorkflowReconciler) Close(context.Context) error {
	w.reconciler.Stop()
	return nil
}

// ReliantKeySweep re-mints, hourly, every user's Reliant key that the control
// plane no longer honours.
type ReliantKeySweep struct{ healer *drivers.ReliantKeyHealer }

// ReliantKeySweepDeps is the process runtime that installed the healer.
type ReliantKeySweepDeps struct {
	Runtime *ProcessRuntime
}

// NewReliantKeySweep is the sweep, or nothing (nil) without a control plane:
// a self-hosted deployment has no Reliant key to heal.
//
//forge:root-only api
func NewReliantKeySweep(d ReliantKeySweepDeps) (*ReliantKeySweep, error) {
	if d.Runtime.KeyHealer == nil {
		return nil, nil
	}
	return &ReliantKeySweep{healer: d.Runtime.KeyHealer}, nil
}

// Run sweeps until ctx ends.
func (k *ReliantKeySweep) Run(ctx context.Context) error {
	drivers.RunReliantKeySweeps(ctx, k.healer, time.Hour)
	return nil
}

// PayloadGC is the claim-check store's GC: the api-server owns the schema,
// so it owns the unreferenced-payload sweep too.
type PayloadGC struct {
	store   *claimcheck.PostgresStore
	horizon time.Duration
}

// PayloadGCDeps is the store and how long an unreferenced blob is kept.
type PayloadGCDeps struct {
	Store    *claimcheck.PostgresStore
	Settings *APISettings
}

// NewPayloadGC is the GC loop.
//
//forge:root-only api
func NewPayloadGC(d PayloadGCDeps) (*PayloadGC, error) {
	return &PayloadGC{store: d.Store, horizon: d.Settings.PayloadGCHorizon}, nil
}

// Run collects until ctx ends.
func (p *PayloadGC) Run(ctx context.Context) error {
	p.store.RunGC(ctx, p.horizon)
	return nil
}

// The chat snapshot heads backfill: how often a pass starts, how many chat
// ids it lists at a time, how long it waits between chats, and the lock that
// keeps it to one replica at a time ("reliant\x03"). A pass over chats that
// are all complete is one indexed walk of update_stream_counters.
const (
	chatUpdateHeadsBackfillInterval = 10 * time.Minute
	chatUpdateHeadsBackfillBatch    = 200
	chatUpdateHeadsBackfillPause    = 25 * time.Millisecond
)

// ChatUpdateHeadsBackfill brings every chat's materialized snapshot heads up
// to its log: the chats that predate chat_update_heads, and any the previous
// release writes to during a rollout or after a rollback
// (chatupdates.Service.BackfillIncompleteChatUpdateHeads, dev-docs/design/
// chat-update-heads.md). Until a chat is backfilled its snapshot reads the
// log, as before, so this only makes opens faster; nothing waits on it. One
// replica runs a pass at a time; the others skip theirs.
type ChatUpdateHeadsBackfill struct {
	updates chatupdates.Service
	locker  dblock.Service
}

// ChatUpdateHeadsBackfillDeps is the update streams that backfill the heads,
// and the lock a pass runs under.
type ChatUpdateHeadsBackfillDeps struct {
	Updates chatupdates.Service
	// Locks takes the lock a pass runs under.
	Locks dblock.Service
}

// NewChatUpdateHeadsBackfill is the backfill loop.
//
//forge:root-only api
func NewChatUpdateHeadsBackfill(d ChatUpdateHeadsBackfillDeps) (*ChatUpdateHeadsBackfill, error) {
	return &ChatUpdateHeadsBackfill{updates: d.Updates, locker: d.Locks}, nil
}

// Run backfills until ctx ends.
func (b *ChatUpdateHeadsBackfill) Run(ctx context.Context) error {
	ticker := time.NewTicker(chatUpdateHeadsBackfillInterval)
	defer ticker.Stop()
	for {
		b.pass(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (b *ChatUpdateHeadsBackfill) pass(ctx context.Context) {
	release, ok, err := b.locker.TryLock(ctx, dblock.ChatUpdateHeads)
	if err != nil {
		logging.WarnContext(ctx, "chat snapshot heads backfill: taking the lock failed", "error", err)
		return
	}
	if !ok {
		return
	}
	defer release()
	report, err := b.updates.BackfillIncompleteChatUpdateHeads(ctx, chatUpdateHeadsBackfillBatch, chatUpdateHeadsBackfillPause)
	if err != nil && ctx.Err() == nil {
		logging.WarnContext(ctx, "chat snapshot heads backfill pass failed",
			"backfilled", report.Backfilled, "failed", report.Failed, "error", err)
		return
	}
	if report.Backfilled > 0 || report.Failed > 0 {
		logging.InfoContext(ctx, "chat snapshot heads backfill pass",
			"backfilled", report.Backfilled, "failed", report.Failed)
	}
}

// llmUsageRetentionInterval is how often the retention job runs. Each pass
// deletes only what has aged out, so an hour keeps the backlog small.
const llmUsageRetentionInterval = time.Hour

// LLMUsageRetention folds per-call LLM and tool usage rows the insights
// rollups do not count yet into them, freezes the cost of the runs behind pull
// requests, then deletes the rows older than llmusage.Retention. The rollups
// and the frozen costs are kept. Every replica runs it; each step is
// idempotent and skips rows another replica holds.
type LLMUsageRetention struct{ ledger llmusage.Service }

// LLMUsageRetentionDeps is the ledger that is pruned.
type LLMUsageRetentionDeps struct {
	Ledger llmusage.Service
}

// NewLLMUsageRetention is the retention loop.
//
//forge:root-only api
func NewLLMUsageRetention(d LLMUsageRetentionDeps) (*LLMUsageRetention, error) {
	return &LLMUsageRetention{ledger: d.Ledger}, nil
}

// Run prunes until ctx ends.
func (l *LLMUsageRetention) Run(ctx context.Context) error {
	ticker := time.NewTicker(llmUsageRetentionInterval)
	defer ticker.Stop()
	for {
		// Fold first: pruning keeps a row the insights rollups do not count
		// yet, so this is what lets rows from before the rollups (and from a
		// previous release during a rollout) age out.
		if n, err := l.ledger.FoldInsights(ctx); err != nil {
			logging.WarnContext(ctx, "folding usage into the insights rollups failed", "folded", n, "error", err)
		} else if n > 0 {
			logging.InfoContext(ctx, "folded usage into the insights rollups", "folded", n)
		}
		// Also before pruning, which keeps the calls a linked pull request's
		// cost still lacks. An error, not a warning: left failing, those
		// calls are deleted uncounted in the end.
		if n, err := l.ledger.FreezeContributions(ctx, time.Now()); err != nil && ctx.Err() == nil {
			logging.ErrorContext(ctx, "freezing the cost of pull requests failed", "frozen", n, "error", err)
		} else if n > 0 {
			logging.InfoContext(ctx, "froze the cost of pull requests", "frozen", n)
		}
		if n, err := l.ledger.PruneLLMCallUsage(ctx, time.Now()); err != nil {
			logging.WarnContext(ctx, "pruning LLM call usage failed", "deleted", n, "error", err)
		} else if n > 0 {
			logging.InfoContext(ctx, "pruned LLM call usage past retention", "deleted", n)
		}
		if n, err := l.ledger.PruneToolCallUsage(ctx, time.Now()); err != nil {
			logging.WarnContext(ctx, "pruning tool call usage failed", "deleted", n, "error", err)
		} else if n > 0 {
			logging.InfoContext(ctx, "pruned tool call usage past retention", "deleted", n)
		}
		if _, err := l.ledger.PruneLLMUsagePurgeFences(ctx, time.Now()); err != nil {
			logging.WarnContext(ctx, "pruning LLM usage purge fences failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// apiMountOptions is each user-audience service's mount options on top of the
// user chain. The services whose requests wake an asleep machine
// (machinewake: the worktree and filesystem services) report the wake as
// Unavailable + DaemonWaking, whatever error they wrap it in. ForgeService is
// always mounted — an unmounted one answers 404, which the web files as
// version skew — and when the operator turned the forge API off
// (RELIANT_DISABLE_FORGE_API) it answers every rpc FailedPrecondition, after
// auth, before the handler runs.
//
// The list reads the user-update stream makes a client refetch (the chat list,
// the archived list, a chat's approvals) go through one readguard: one user's
// identical concurrent reads share a read, and at most readguard.DefaultPerUser
// distinct ones run at once, so a client that storms them (desktop builds
// before #1865) cannot take the database pool from everyone else.
func apiMountOptions(disableForgeAPI bool) MountOptions {
	machineWake := mountkit.WithHandlerOptions(connect.WithInterceptors(machinewake.NewInterceptor()))
	listReads := mountkit.WithHandlerOptions(connect.WithInterceptors(readguard.NewInstrumented(readguard.Deps{
		Procedures: []readguard.Procedure{
			readguard.Read[reliantv1.ListChatsResponse](reliantv1connect.ChatServiceListChatsProcedure),
			readguard.Read[reliantv1.ListArchivedChatsResponse](reliantv1connect.ChatServiceListArchivedChatsProcedure),
			readguard.Read[reliantv1.ListApprovalsByChatResponse](reliantv1connect.ApprovalServiceListApprovalsByChatProcedure),
		},
	})))
	opts := MountOptions{
		Worktree:   []mountkit.Option{machineWake},
		FileSystem: []mountkit.Option{machineWake},
		Chat:       []mountkit.Option{listReads},
		Approval:   []mountkit.Option{listReads},
	}
	if disableForgeAPI {
		logging.Info("forge API disabled in this deployment (RELIANT_DISABLE_FORGE_API): ForgeService answers FailedPrecondition")
		opts.Forge = []mountkit.Option{grpcserver.ForgeAPIDisabled()}
	}
	return opts
}

// integrationAccess is the access refreshers of the access-gated
// integrations this deployment receives, keyed by integration id; nil when
// there are none.
func integrationAccess(gh *ghaccess.Refresher, lin *linearaccess.Refresher) map[string]webhook.AccessRefresher {
	var access map[string]webhook.AccessRefresher
	add := func(id string, a webhook.AccessRefresher) {
		if access == nil {
			access = map[string]webhook.AccessRefresher{}
		}
		access[id] = a
	}
	if gh != nil {
		add(ghaccess.IntegrationID, gitHubAccess{gh})
	}
	if lin != nil {
		add(linearaccess.IntegrationID, linearAccess{lin})
	}
	return access
}

// triggerAccess is the integration access TriggerService checks a trigger
// owner's against: the inbound receivers' refreshers (GitHub's, when this
// deployment receives GitHub events).
func triggerAccess(in *webhook.Inbound) map[string]trigger.IntegrationAccess {
	access := make(map[string]trigger.IntegrationAccess, len(in.Access))
	for id, a := range in.Access {
		access[id] = a
	}
	return access
}

// alertingProvisioner is a as TriggerService takes it: nil — not a typed nil
// in the interface, which would pass the handler's nil checks — without a
// control plane.
func alertingProvisioner(a *triggers.Alerting) trigger.AlertingProvisioner {
	if a == nil {
		return nil
	}
	return a
}

// hostedControlPlane is the control-plane client of a deployment a control
// plane hosts, for the handlers that act on it only then (cloning from
// GitHub, deleting the platform account, minting automation tokens). It is
// nil — never a typed nil in the handler's interface — when self-hosted, and
// never defaults to localhost: a deployment would then fail against a control
// plane that is not there.
func hostedControlPlane(cfg *configv1.ControlPlaneConfig) controlplane.Service {
	cp := ControlPlaneEndpoint(cfg)
	if !cp.Hosted() {
		return nil
	}
	return controlplane.NewInstrumented(controlplane.Deps{ControlPlane: cfg})
}

// controlPlaneClient is the control-plane client SettingsService mints LLM
// keys through, authenticated as the signed-in user.
func controlPlaneClient(cfg *configv1.ControlPlaneConfig) controlplane.Service {
	return controlplane.NewInstrumented(controlplane.Deps{ControlPlane: cfg})
}

// gitTokens is where TokenService gets a hosted user's git tokens: the
// control plane, as the internal service. nil self-hosted.
// recoveryCredentials fails closed on self-hosted deployments without the
// existing credential authority, without preventing ordinary worktree RPCs.
type recoveryCredentials struct{ client gitcredentialclient.Service }

func (c recoveryCredentials) UserAccessToken(ctx context.Context, userID, provider string) (gitcredentialclient.Token, error) {
	if c.client == nil {
		return gitcredentialclient.Token{}, gitcredentialclient.ErrNotConnected
	}
	return c.client.UserAccessToken(ctx, userID, provider)
}

func gitTokens(cfg *configv1.ControlPlaneConfig) (gitcredentialclient.Service, error) {
	cp := ControlPlaneEndpoint(cfg)
	if !cp.Hosted() {
		return nil, nil
	}
	// Hosted users' git tokens live at control-plane. NewTokenAuthority
	// already refused to boot without the secret; check again so this
	// wiring never rests on that ordering.
	secret := cp.InternalServiceSecret
	if secret == "" {
		return nil, errors.New("git tokens: RELIANT_CONTROL_PLANE_URL is set but INTERNAL_SERVICE_SECRET is not")
	}
	return gitcredentialclient.NewInstrumented(gitcredentialclient.Deps{
		ControlPlane: cfg,
		Sign:         func() (string, error) { return auth.SignInternalServiceToken(secret) },
	}), nil
}

// TriggerOrgRollout is the org rollout gates the API server's trigger handler
// runs with: ApiServerConfig orgs, nil (every gate off) when unset. One
// function, so the config-path test proves what newTrigger hands the handler.
func TriggerOrgRollout(api *configv1.ApiServerConfig) *configv1.OrgsConfig {
	return api.GetOrgs()
}

// ProjectOrgRollout is the org rollout gates the project handler decides a
// move with (project.MovesAllowed): ApiServerConfig orgs, off when unset. One
// function, so the config-path test proves what newProject hands it.
func ProjectOrgRollout(api *configv1.ApiServerConfig) *configv1.OrgsConfig {
	return api.GetOrgs()
}

// ChatTraceSpans is where a chat's Trace tab reads its spans: control-plane's
// ConversationTraceInternalService, signed as the internal service. nil —
// every trace is answered without spans, PARTIAL — when the control plane is
// not hosted or this process has no internal-service secret; never a typed
// nil in the handler's interface.
func ChatTraceSpans(cfg *configv1.ControlPlaneConfig) chat_trace.Spans {
	cp := ControlPlaneEndpoint(cfg)
	if !cp.Hosted() || cp.InternalServiceSecret == "" {
		return nil
	}
	secret := cp.InternalServiceSecret
	return controlplane.NewInstrumented(controlplane.Deps{
		ControlPlane: cfg,
		Sign:         func() (string, error) { return auth.SignInternalServiceToken(secret) },
	})
}

// ChangeAttributionGitHub is how the change-attribution handler asks GitHub
// what its caller can access: the trigger refresher's reads, without its
// writes. nil when this deployment has no GitHub App webhooks
// (NewGitHubAccess); never a typed nil in the handler's interface.
func ChangeAttributionGitHub(access *ghaccess.Refresher) change_attribution.GitHub {
	if access == nil {
		return nil
	}
	return access
}

// CoverageSourceBlobs is how the coverage-source handler reads a blob from
// GitHub: as the viewer, through the same token source GitHub triggers use
// (control-plane's delegated token when hosted, the user's saved GitHub
// connection when self-hosted). Never a project-wide credential: an App
// installation token would let anyone with tests:read read the code.
//
// nil (and no error) on a hosted deployment without INTERNAL_SERVICE_SECRET,
// which cannot fetch delegated tokens: every read is then NOT_YET_AVAILABLE,
// as the org usage view shows no estimates (OrgUsageListPrices).
func CoverageSourceBlobs(repo orm.Context, conns connectionvault.Service, keys vault.Service, cfg *configv1.ControlPlaneConfig, integrations *IntegrationSettings) (coverage_source.Blobs, error) {
	if cp := ControlPlaneEndpoint(cfg); cp.Hosted() && cp.InternalServiceSecret == "" {
		return nil, nil
	}
	var clients connections.OAuthClients
	if integrations != nil {
		clients = integrations.Webhooks.OAuthClients
	}
	tokens, err := gitHubTokenSource(repo, conns, keys, cfg, clients)
	if err != nil {
		return nil, fmt.Errorf("coverage source: %w", err)
	}
	return ghblobs.NewInstrumented(ghblobs.Deps{Tokens: tokens}), nil
}

// projectOrgMoveStarter starts a project move's saga on the shared task
// queue, keyed by the move id: a second start of a running or finished move
// is not an error, so a retried request never starts a second saga.
type projectOrgMoveStarter struct{ c client.Client }

func (s projectOrgMoveStarter) StartProjectOrgMove(ctx context.Context, moveID string) error {
	_, err := s.c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID:                    orgmove.WorkflowID(moveID),
		TaskQueue:             v2workflow.SharedTaskQueue,
		WorkflowIDReusePolicy: enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
	}, orgmove.WorkflowName, moveID)
	var started *serviceerror.WorkflowExecutionAlreadyStarted
	if errors.As(err, &started) {
		return nil
	}
	return err
}

// APIOrgConnections is whether the API server lets org owners and admins
// create org-owned connections: ApiServerConfig orgs.connections_enabled, off
// when unset. One function, so the config-path test proves what
// newAPIConnections hands the connection service.
func APIOrgConnections(api *configv1.ApiServerConfig) bool {
	return api.GetOrgs().GetConnectionsEnabled()
}

// APIOrgProviderAccounts is whether the API server lets org owners and admins
// add org-owned AI provider accounts and bind provider workspaces:
// ApiServerConfig orgs.provider_accounts_enabled, off when unset. One
// function, so the config-path test proves what newOrgProviderAccount hands
// the service.
func APIOrgProviderAccounts(api *configv1.ApiServerConfig) bool {
	return api.GetOrgs().GetProviderAccountsEnabled()
}

// NewOrgProviderAccount builds the API server's OrgProviderAccountService
// from d, with its rollout gates (Deps.OrgRollout) read from api: ApiServerConfig
// orgs, whose provider_accounts_enabled is APIOrgProviderAccounts.
// newOrgProviderAccount and the config-path test both build it here, so the
// test proves the wiring production runs.
func NewOrgProviderAccount(api *configv1.ApiServerConfig, d org_provider_account.Deps) (*org_provider_account.Service, error) {
	d.OrgRollout = api.GetOrgs()
	return org_provider_account.New(d)
}

// inboxMembers is the resolver as the inbox's member counter, nil for a
// deployment with no orgs (a nil *orgs.Resolver would be a non-nil interface).
func inboxMembers(r *orgs.Resolver) inbox.OrgMemberCounter {
	if r == nil {
		return nil
	}
	return r
}

// OrgPolicyAttendanceDeps is the store the attendance rule reads: chats,
// their launch events and whether a person has taken a turn.
type OrgPolicyAttendanceDeps struct {
	// Publisher is where the updates its writes commit go out (the hubs).
	Publisher core.UpdatePublisher
	Store     *orm.Client
}

// NewOrgPolicyAttendance is the attendance rule GetPolicyImpact judges an
// org's chats by: the activities' own (handlers.Attendance), the one every
// call made for a chat is scoped with, so the preview of the automations
// policy counts exactly the chats it will govern.
func NewOrgPolicyAttendance(d OrgPolicyAttendanceDeps) (handlers.Attendance, error) {
	return handlers.Attendance{Store: tools.ChatsPublishing(d.Store, d.Publisher), Triggers: handlers.NewTriggerReads(d.Store)}, nil
}
