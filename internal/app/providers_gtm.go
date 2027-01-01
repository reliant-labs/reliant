// Copyright (c) 2026 Reliant Labs

package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/featuregate"
	gtmsvc "github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/gtm/analytics"
	"github.com/reliant-labs/reliant/internal/gtm/assetrelay"
	"github.com/reliant-labs/reliant/internal/gtm/assetstore"
	"github.com/reliant-labs/reliant/internal/gtm/email"
	"github.com/reliant-labs/reliant/internal/gtm/evidence"
	"github.com/reliant-labs/reliant/internal/gtm/sharepage"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/writeledger"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/reliant-labs/reliant/internal/workflowdrafts"
)

// GTM's providers: the feature gate every GTM surface asks, and the GTM
// domain (internal/gtm) each root serves it from.
//
// One Gate per process answers nav (GetGtmAccess), every GtmService rpc, the
// agent's GTM tools (call_llm's entitlements, the domain's own re-check),
// CatalogService.ListTools and the trigger activation cards, so they cannot
// disagree. It is GTM_ALLOWED_ORG_IDS over the org resolver authz decides
// with, and, with GTM_ALL_ORGS, each org's own switch (internal/orgfeatures,
// set by its owners or admins in Settings); an empty list and no switch, or a
// deployment with no orgs, is a Gate that allows nothing.
//
// The api-server's domain serves GtmService and sends nothing: no rpc sends
// an email or reads analytics. The worker's domain is the agent's: it reads
// product analytics through the control plane and sends approved emails
// through the run owner's Gmail.
//
// Both hold the GTM assets bucket (GTM_ASSETS_*, GtmAssets): the api for the
// upload and download rpcs, the worker for attach_gtm_asset. With no bucket
// configured, assets are off and those answer unavailable. Only the api runs
// the stale-PENDING sweep (GtmAssetSweep), on one replica at a time.
//
// Only the worker reads chat attachments (gtm.Deps.Attachments, for
// attach_gtm_asset), and only with GTM_ATTACH_FROM_CHAT_ENABLED: then an
// attachment is taken only when it is the actor's own AND stamped with the
// actor's org (gtmAttachments). Off, the tool answers unavailable.
//
// The settings are on ServerProcessConfig (GtmConfig, GtmAssetsConfig), read
// here as compose.go hands them over, so only the api and the worker, whose
// graphs read them, are given the GTM_* variables; the gateway never is.

// FeatureGateDeps is the allowlist the gate reads, the org switches it asks
// with GTM_ALL_ORGS, and the membership it asks.
type FeatureGateDeps struct {
	// Gtm is ServerProcessConfig.gtm (GTM_ALLOWED_ORG_IDS, GTM_ALL_ORGS);
	// nil is GTM off.
	Gtm *configv1.GtmConfig
	// OptIns is each org's own switch (internal/orgfeatures), asked only
	// with GTM_ALL_ORGS.
	OptIns featuregate.OptIns
	// Logger receives whether GTM is on; nil is slog.Default().
	Logger *slog.Logger
	// Membership is the org resolver authz decides org resources with; nil
	// when the deployment has no orgs (no control plane).
	Membership *orgs.Resolver
	// Authority is the token authority: control-plane's
	// AccessTokenInternalService on a hosted deployment, whose
	// ResolveEntitledOrgs lists the orgs granted `work`. Nil, or a
	// self-hosted store, leaves tasks and goals off.
	// forge:optional-dep
	Authority tokenauthority.Authority
}

// NewFeatureGate is the deployment's featuregate.Gate. featuregate.Work is on
// for the orgs control-plane reports granted it (featuregate.NewEntitled, the
// answer NewWorkDomain's gate gives), and every other feature is answered as
// follows. GTM is on for the
// orgs in GTM_ALLOWED_ORG_IDS (featuregate.NewStatic) and, with GTM_ALL_ORGS,
// for every org whose owners or admins turned it on (featuregate.NewOptIn
// over internal/orgfeatures), for their live members only. It fails closed:
// no list and no GTM_ALL_ORGS, or no orgs, is a Gate that allows nothing.
// The list is read once (a change takes a restart); an org's switch is read
// through orgfeatures' cache, so it takes effect without one.
func NewFeatureGate(d FeatureGateDeps) (featuregate.Gate, error) {
	deployment := deploymentFeatureGate(d)
	entitled := featuregate.DenyAll()
	if src, hosted := d.Authority.(featuregate.EntitledOrgs); hosted && d.Membership != nil {
		entitled = featuregate.NewEntitled(src, d.Membership)
	}
	return grantedFeatureGate{deployment: deployment, entitled: entitled}, nil
}

// grantedFeatureGate asks control-plane's entitlements about featuregate.Work
// and the deployment's own gate about everything else. It routes by feature
// rather than trying both (featuregate.AnyOf), so no entitlement can turn on a
// feature the deployment decides, nor the deployment one Reliant grants.
type grantedFeatureGate struct{ deployment, entitled featuregate.Gate }

func (g grantedFeatureGate) gate(f featuregate.Feature) featuregate.Gate {
	if f == featuregate.Work {
		return g.entitled
	}
	return g.deployment
}

// Allowed implements featuregate.Gate.
func (g grantedFeatureGate) Allowed(ctx context.Context, f featuregate.Feature, userID, orgID string) (bool, error) {
	return g.gate(f).Allowed(ctx, f, userID, orgID)
}

// AllowedForUser implements featuregate.Gate.
func (g grantedFeatureGate) AllowedForUser(ctx context.Context, f featuregate.Feature, userID string) (bool, error) {
	return g.gate(f).AllowedForUser(ctx, f, userID)
}

// deploymentFeatureGate is what the deployment's configuration and the orgs'
// own switches turn on.
func deploymentFeatureGate(d FeatureGateDeps) featuregate.Gate {
	cfg := d.Gtm
	log := orDefaultLogger(d.Logger)
	// A nil *orgs.Resolver must stay a nil Membership: NewStatic denies all
	// without one.
	var membership featuregate.Membership
	if d.Membership != nil {
		membership = d.Membership
	}
	n := len(featuregate.ParseOrgIDs(cfg.GetAllowedOrgIds()))
	allOrgs := cfg.GetAllOrgs()
	switch {
	case n == 0 && !allOrgs:
		log.Info("gtm: off: GTM_ALLOWED_ORG_IDS names no organization and GTM_ALL_ORGS is off")
	case membership == nil:
		log.Warn("gtm: off: GTM is configured but this deployment has no organizations (no control plane)")
	case allOrgs && d.OptIns == nil:
		log.Warn("gtm: GTM_ALL_ORGS is set but no organization switches are wired; only GTM_ALLOWED_ORG_IDS has GTM", "orgs", n)
	case allOrgs:
		log.Info("gtm: on for the organizations in GTM_ALLOWED_ORG_IDS and every organization whose admins turn it on", "orgs", n)
	default:
		log.Info("gtm: on for the organizations in GTM_ALLOWED_ORG_IDS", "orgs", n)
	}
	static := featuregate.NewStatic(cfg, membership)
	if !allOrgs || d.OptIns == nil {
		return static
	}
	return featuregate.AnyOf(static, featuregate.NewOptIn(d.OptIns, membership))
}

// GtmDomain is the api-server's GTM domain, which GtmService serves.
type GtmDomain struct{ gtmsvc.Service }

// GtmDomainDeps is the database, the gate, the saved connections a
// channel's connection_state is read from, and the connection tokens and
// control plane a person's Gmail send-as list is read with.
type GtmDomainDeps struct {
	DB              orm.Context
	Gate            featuregate.Gate
	ConnectionVault connectionvault.Service
	Assets          *GtmAssets
	// Gtm is ServerProcessConfig.gtm: whether a person may set a send-as
	// alias (send_as_alias_enabled).
	Gtm *configv1.GtmConfig
	// Connections builds the credential source ListGmailSendAs reads a Gmail
	// connection with; without it the list is unavailable. ControlPlane is
	// what the hosted blog's host is read from.
	Connections  *APIConnections
	ControlPlane *configv1.ControlPlaneConfig
	// WorkflowDrafts stamps an org-less workflow's org when GTM links it.
	WorkflowDrafts workflowdrafts.Service
	// Network is ServerProcessConfig.network: the egress policy an agent's
	// evidence for a fact is read under (an access token verifying one).
	Network *configv1.NetworkConfig
	// WriteLedger records a person's ad presses' calls before they are
	// made; without it the presses are unavailable.
	WriteLedger writeledger.Service
	// Orgs says who is still in an org, for an item's reviewer.
	Orgs *orgs.Resolver
	// Inbox tells a reviewer's open apps what waits on them changed.
	Inbox gtmsvc.InboxUpdates
}

// NewGtmDomain builds the api-server's domain: no email sender and no
// analytics, which only the agent's tools use.
//
//forge:root-only api
func NewGtmDomain(d GtmDomainDeps) (*GtmDomain, error) {
	sendAs, threads, err := gtmGmailReaders(d)
	if err != nil {
		return nil, err
	}
	var adResolver *connections.Resolver
	if d.Connections != nil && d.Connections.Tokens != nil && d.DB != nil {
		adResolver = connections.NewResolver(connections.ResolverDeps{Owners: connections.NewOwners(d.DB), Runs: store.NewWorkflowExtStore(d.DB), Store: d.ConnectionVault, Tokens: d.Connections.Tokens})
	}
	return &GtmDomain{gtmsvc.NewInstrumented(gtmsvc.Deps{
		Store:       gtmsvc.NewStore(d.DB),
		Gate:        d.Gate,
		Connections: gtmConnections{store: d.ConnectionVault},
		Assets:      d.Assets.store(),
		SendAs:      sendAs,
		Threads:     threads,
		// Send-as aliases are on by default; an operator can turn them off
		// (GTM_SEND_AS_ALIAS_ENABLED).
		Cfg:       d.Gtm,
		Workflows: gtmWorkflowCatalog{db: d.DB, drafts: d.WorkflowDrafts},
		Triggers:  gtmTriggerStatus{db: d.DB},
		Pools:     gtmMachinePools{db: d.DB},
		Tools:     gtmToolCatalog{},
		BlogHost:  gtmBlogHost(d.ControlPlane),
		Evidence:  gtmEvidence(d.Network),
		// A person's ad presses (CreateAdPaused, ActivateAd, PauseAd).
		Ads:       gtmAdCalls(adResolver, d.WriteLedger, orDefaultLogger(nil)),
		Admins:    gtmOrgAdmins{},
		Members:   gtmLiveMembers{orgs: d.Orgs},
		Inbox:     d.Inbox,
		Mailboxes: email.NewMailboxes(email.NewConnectionAccounts(d.ConnectionVault)),
	})}, nil
}

// gtmEvidence is the server's own check of the evidence an agent verifies
// a fact on, reading public https under the process's egress policy
// (netguard.ForDeployment: private, loopback, link-local and metadata
// addresses are refused unless an operator opted a self-hosted deployment
// in).
func gtmEvidence(network *configv1.NetworkConfig) gtmsvc.EvidenceChecker {
	return evidence.NewServiceWithForgeMiddleware(evidence.New(evidence.Deps{Network: network}))
}

// gtmGmailReaders are the readers of a person's Gmail send-as addresses
// and of a sent email's thread, through their own connection or one of
// their org's (gmailReads), or nil (ListGmailSendAs unavailable,
// GetItemThread stored-only) without the connection tokens.
func gtmGmailReaders(d GtmDomainDeps) (gtmsvc.SendAs, gtmsvc.Threads, error) {
	if d.Connections == nil || d.Connections.Tokens == nil || d.DB == nil {
		return nil, nil, nil
	}
	repo := d.DB
	creds := gmailReads(connections.NewResolver(connections.ResolverDeps{Owners: connections.NewOwners(repo), Runs: store.NewWorkflowExtStore(repo), Store: d.ConnectionVault, Tokens: d.Connections.Tokens}))
	runner := httpaction.NewRunner(netguard.New())
	sendAs, err := email.NewSendAsReader(email.SendAsDeps{Runner: runner, Credentials: creds})
	if err != nil {
		return nil, nil, err
	}
	threads, err := email.NewThreadReader(email.ThreadDeps{Runner: runner, Credentials: creds})
	if err != nil {
		return nil, nil, err
	}
	return sendAs, threads, nil
}

// gmailReads reads Gmail as a member of the acting org: the connections an
// approved email may go out on (connauth.NewMemberReads), so an org's mailbox
// a send used is read back too.
func gmailReads(resolver *connections.Resolver) email.MemberReads {
	return func(userID, orgID string) httpaction.CredentialSource {
		return connauth.NewMemberReads(resolver, userID, orgID)
	}
}

// WorkerGtmDomain is the worker's GTM domain, which the agent's GTM tools
// call, and the approver send_gtm_email sends through.
type WorkerGtmDomain struct {
	gtmsvc.Service
	// Email is send_gtm_email's approver over Service: the card, and the
	// send of exactly what the owner approved, from their Gmail.
	Email *email.Approver
}

// WorkerGtmDomainDeps is what the agent's GTM reaches: the database and
// gate, the saved connections, the credential source and write ledger a
// Gmail send goes through, and the control plane analytics is read from.
type WorkerGtmDomainDeps struct {
	DB              orm.Context
	Gate            featuregate.Gate
	ConnectionVault connectionvault.Service
	Credentials     *WorkerIntegrationCredentials
	WriteLedger     writeledger.Service
	ControlPlane    *configv1.ControlPlaneConfig
	// Tokens is the deployment's token authority: in a hosted deployment,
	// control-plane's MintForUser, which mints each analytics query's
	// short-lived token for the caller.
	Tokens tokenauthority.Authority
	// Gtm is ServerProcessConfig.gtm: the deprecated analytics token, and
	// whether the agent may copy chat attachments (attach_from_chat_enabled).
	Gtm    *configv1.GtmConfig
	Logger *slog.Logger
	Assets *GtmAssets
	// WorkflowDrafts stamps an org-less workflow's org when GTM links it.
	WorkflowDrafts workflowdrafts.Service
	// Network is ServerProcessConfig.network: the egress policy an agent's
	// evidence for a fact is read under (save_gtm_fact status VERIFIED).
	Network *configv1.NetworkConfig
	// Orgs says who is still in an org, for an item's reviewer.
	Orgs *orgs.Resolver
	// Inbox tells a reviewer's open apps what waits on them changed.
	Inbox gtmsvc.InboxUpdates
}

// NewWorkerGtmDomain builds the worker's domain. Analytics is off without a
// control plane or with a URL the client refuses, and email is off if the
// Gmail sender cannot be built: each is then reported unavailable by the
// tool that needs it, and the rest of GTM still works.
//
//forge:root-only worker
func NewWorkerGtmDomain(d WorkerGtmDomainDeps) (*WorkerGtmDomain, error) {
	log := orDefaultLogger(d.Logger)
	accounts := email.NewConnectionAccounts(d.ConnectionVault)
	svc := gtmsvc.NewInstrumented(gtmsvc.Deps{
		Store:       gtmsvc.NewStore(d.DB),
		Gate:        d.Gate,
		Analytics:   gtmAnalytics(d.ControlPlane, d.Gtm, d.Tokens, log),
		Email:       gtmEmail(d.Credentials, d.WriteLedger, log),
		Connections: gtmConnections{store: d.ConnectionVault},
		Assets:      d.Assets.store(),
		Attachments: gtmChatAttachments(d.Gtm, d.DB, log),
		// record_gtm_reply (the reply watcher) reads a sent email's thread
		// as the run's owner, through their own connection.
		Threads: gtmWorkerThreads(d.Credentials, log),
		// No agent tool sets an alias; set as the api's, so the two
		// processes never disagree about it.
		Cfg:       d.Gtm,
		Workflows: gtmWorkflowCatalog{db: d.DB, drafts: d.WorkflowDrafts},
		Triggers:  gtmTriggerStatus{db: d.DB},
		Pools:     gtmMachinePools{db: d.DB},
		Tools:     gtmToolCatalog{},
		// The blog publisher's run publishes held posts as the worker.
		BlogHost: gtmBlogHost(d.ControlPlane),
		Evidence: gtmEvidence(d.Network),
		// The ads-results sync's reads and its armed pause.
		Ads:       gtmWorkerAdCalls(d.Credentials, d.WriteLedger, log),
		Admins:    gtmOrgAdmins{},
		Members:   gtmLiveMembers{orgs: d.Orgs},
		Inbox:     d.Inbox,
		Mailboxes: email.NewMailboxes(accounts),
	})
	return &WorkerGtmDomain{
		Service: svc,
		Email:   email.NewApprover(svc, accounts),
	}, nil
}

// gtmWorkerAdCalls is the worker's ad calls, over the resolver under its
// credential source, or nil.
func gtmWorkerAdCalls(creds *WorkerIntegrationCredentials, ledger writeledger.Service, log *slog.Logger) gtmsvc.AdCalls {
	if creds == nil {
		return gtmAdCalls(nil, ledger, log)
	}
	return gtmAdCalls(creds.Runs, ledger, log)
}

// gtmWorkerThreads is the reader of a sent email's Gmail thread on the
// worker, over the resolver under the worker's credential source
// (gmailReads), or nil (record_gtm_reply unavailable) without one.
func gtmWorkerThreads(creds *WorkerIntegrationCredentials, log *slog.Logger) gtmsvc.Threads {
	if creds == nil || creds.Runs == nil {
		log.Warn("gtm: reading Gmail threads unavailable: no integration credentials")
		return nil
	}
	threads, err := email.NewThreadReader(email.ThreadDeps{Runner: httpaction.NewRunner(netguard.New()), Credentials: gmailReads(creds.Runs)})
	if err != nil {
		log.Error("gtm: reading Gmail threads unavailable", "error", err)
		return nil
	}
	return threads
}

// GtmSharePage is the public share-link page (internal/gtm/sharepage),
// mounted by GtmService's RegisterHTTP. Its Handler is nil with no share
// origin (GTM_SHARE_ORIGIN): share links off, nothing mounted.
type GtmSharePage struct{ *sharepage.Handler }

// GtmSharePageDeps is the domain a page reads through, the share origin and
// the proxies a client address is read behind.
type GtmSharePageDeps struct {
	Domain *GtmDomain
	// Gtm is ServerProcessConfig.gtm: share_origin.
	Gtm *configv1.GtmConfig
	// API is the api server's config: trusted_proxy_hops.
	API    *configv1.ApiServerConfig
	Logger *slog.Logger
}

// NewGtmSharePage builds the page, off without a share origin. An origin
// that does not parse is off too, and said so at boot.
//
//forge:root-only api
func NewGtmSharePage(d GtmSharePageDeps) (*GtmSharePage, error) {
	log := orDefaultLogger(d.Logger)
	origin, err := gtmsvc.ShareOrigin(d.Gtm.GetShareOrigin())
	if err != nil {
		log.Error("gtm: share links off: GTM_SHARE_ORIGIN is invalid", "error", err)
		return &GtmSharePage{}, nil
	}
	if origin == "" || d.Domain == nil {
		log.Info("gtm: share links off: GTM_SHARE_ORIGIN is not set")
		return &GtmSharePage{}, nil
	}
	log.Info("gtm: share links served", "origin", origin)
	return &GtmSharePage{sharepage.New(d.Domain, sharepage.Config{
		Origin:           origin,
		TrustedProxyHops: int(d.API.GetTrustedProxyHops()),
		Logger:           log,
	})}, nil
}

// GtmAssets is the GTM assets bucket (internal/gtm/assetstore over forge
// blobstore), shared by the process's GTM domain and its sweep.
type GtmAssets struct {
	// Store is nil when no bucket is configured: assets are off.
	Store gtmsvc.AssetStore
}

// GtmAssetsDeps is the config the bucket is read from, and the boot context
// its client is built under.
type GtmAssetsDeps struct {
	Ctx context.Context
	// Assets is ServerProcessConfig.gtm_assets (GTM_ASSETS_*); nil is
	// assets off.
	Assets *configv1.GtmAssetsConfig
	// Logger receives whether assets are on; nil is slog.Default().
	Logger *slog.Logger
}

// NewGtmAssets opens the bucket. No GTM_ASSETS_BUCKET is assets off, never
// an error; a bucket its backend cannot use (an s3 one without its endpoint or
// credentials, a gcs one with them) fails boot (the config's own validation
// refuses it at load too).
func NewGtmAssets(d GtmAssetsDeps) (*GtmAssets, error) {
	blobs, err := assetstore.StoreFromConfig(d.Ctx, d.Assets)
	if err != nil {
		return nil, err
	}
	if blobs == nil {
		orDefaultLogger(d.Logger).Info("gtm: assets off: GTM_ASSETS_BUCKET is not set")
	}
	return &GtmAssets{Store: assetstore.New(blobs)}, nil
}

// WorkerGtmAssetRelayDeps are what the worker's relayed asset store reads:
// the API server's URL and the internal-service secret its calls are signed
// with.
type WorkerGtmAssetRelayDeps struct {
	Worker       *configv1.WorkerConfig
	ControlPlane *configv1.ControlPlaneConfig
	Logger       *slog.Logger
}

// buildWorkerGtmAssetRelay is the worker's GTM assets as a relay to the API
// server (internal/gtm/assetrelay): RELIANT_WORKER_GTM_ASSETS_API_URL names
// the API server, and each call is signed with INTERNAL_SERVICE_SECRET. The
// worker opens no bucket. A URL the client refuses, or no secret to sign
// with, fails boot: a worker told to relay must never fall back to holding
// the bucket itself.
func buildWorkerGtmAssetRelay(d WorkerGtmAssetRelayDeps) (*GtmAssets, error) {
	secret := ControlPlaneEndpoint(d.ControlPlane).InternalServiceSecret
	if secret == "" {
		return nil, errors.New("gtm: RELIANT_WORKER_GTM_ASSETS_API_URL needs INTERNAL_SERVICE_SECRET to sign the asset relay's calls")
	}
	relay, err := assetrelay.NewInstrumented(assetrelay.Deps{
		Worker: d.Worker,
		Sign:   func() (string, error) { return auth.SignInternalServiceToken(secret) },
	})
	if err != nil {
		return nil, fmt.Errorf("gtm: RELIANT_WORKER_GTM_ASSETS_API_URL: %w", err)
	}
	orDefaultLogger(d.Logger).Info("gtm: assets are stored through the API server's relay; this worker opens no bucket", "api_url", d.Worker.GetGtmAssetsApiUrl())
	return &GtmAssets{Store: relayedGtmAssets{relay: relay}}, nil
}

// errGtmAssetNotRelayed is a gtm.AssetStore call the worker's relay does not
// carry: only Put and Delete cross it, the only calls the worker's GTM
// domain makes (it attaches; it never presigns, opens or stats an object).
var errGtmAssetNotRelayed = errors.New("gtm: only Put and Delete are relayed to the API server")

// relayedGtmAssets is the worker's gtmsvc.AssetStore over the relay.
type relayedGtmAssets struct{ relay assetrelay.Service }

var _ gtmsvc.AssetStore = relayedGtmAssets{}

func (a relayedGtmAssets) Put(ctx context.Context, key string, r io.Reader, opts gtmsvc.PutOptions) error {
	return a.relay.Put(ctx, key, r, opts)
}

func (a relayedGtmAssets) Delete(ctx context.Context, key string) error {
	return a.relay.Delete(ctx, key)
}

func (relayedGtmAssets) PresignPut(context.Context, string, gtmsvc.PutOptions) (gtmsvc.PresignedRequest, error) {
	return gtmsvc.PresignedRequest{}, errGtmAssetNotRelayed
}

func (relayedGtmAssets) Open(context.Context, string) (io.ReadCloser, error) {
	return nil, errGtmAssetNotRelayed
}

func (relayedGtmAssets) Stat(context.Context, string) (int64, error) {
	return 0, errGtmAssetNotRelayed
}

func (relayedGtmAssets) PresignGet(context.Context, string, gtmsvc.GetOptions) (gtmsvc.PresignedRequest, error) {
	return gtmsvc.PresignedRequest{}, errGtmAssetNotRelayed
}

// store is a's AssetStore, nil (assets off) for a nil a.
func (a *GtmAssets) store() gtmsvc.AssetStore {
	if a == nil {
		return nil
	}
	return a.Store
}

// gtmAssetSweepInterval is how often the api looks for stale PENDING assets.
const gtmAssetSweepInterval = time.Hour

// GtmAssetSweep deletes GTM assets left PENDING past
// assetstore.StalePendingAge, whose org never came back to finish or retry
// the upload. It runs in the api root only.
//
// The lock is per pass, not a lease: every api replica runs its own hourly
// ticker, and a pass runs only while its replica holds dblock.GtmAssetSweep,
// so two passes never overlap. A replica whose tick finds the lock free runs
// its pass even if another replica swept minutes ago, so with N replicas the
// sweep may run up to N times an hour. That is safe: a pass is idempotent
// (it deletes only rows still PENDING and older than StalePendingAge, then
// their objects), so a repeat finds nothing left to do.
type GtmAssetSweep struct {
	sweeper *assetstore.Sweeper
	locker  dblock.Service
}

// GtmAssetSweepDeps is the database the asset rows live in and the bucket
// their objects are in.
type GtmAssetSweepDeps struct {
	DB     orm.Context
	Assets *GtmAssets
	// Locks takes the lock a pass runs under.
	Locks dblock.Service
}

// NewGtmAssetSweep is the sweep, or nothing (nil) with assets off.
//
//forge:root-only api
func NewGtmAssetSweep(d GtmAssetSweepDeps) (*GtmAssetSweep, error) {
	if d.Assets.store() == nil {
		return nil, nil
	}
	return &GtmAssetSweep{
		sweeper: assetstore.NewSweeper(assetstore.SweeperDeps{DB: d.DB, Assets: d.Assets.Store}),
		locker:  d.Locks,
	}, nil
}

// Run sweeps hourly until ctx ends.
func (s *GtmAssetSweep) Run(ctx context.Context) error {
	ticker := time.NewTicker(gtmAssetSweepInterval)
	defer ticker.Stop()
	for {
		s.pass(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (s *GtmAssetSweep) pass(ctx context.Context) {
	release, ok, err := s.locker.TryLock(ctx, dblock.GtmAssetSweep)
	if err != nil {
		logging.WarnContext(ctx, "gtm: stale asset sweep: taking the lock failed", "error", err)
		return
	}
	if !ok {
		return
	}
	defer release()
	res, err := s.sweeper.SweepStalePending(ctx, time.Now())
	switch {
	case err != nil && ctx.Err() == nil:
		logging.WarnContext(ctx, "gtm: stale asset sweep pass failed", "deleted", res.Deleted, "orphaned", res.Orphaned, "error", err)
	case res.Deleted > 0:
		logging.InfoContext(ctx, "gtm: stale asset sweep pass", "deleted", res.Deleted, "orphaned", res.Orphaned)
	}
}

// gtmAnalytics is the product-analytics read over the control plane's
// ObservabilityService. Each query sends a short-lived token minted for the
// caller (gtmAnalyticsTokens); the deprecated GTM_ANALYTICS_TOKEN, when set,
// is sent instead, as before. nil (the read is unavailable) without a
// control plane or with a URL it refuses.
func gtmAnalytics(cp *configv1.ControlPlaneConfig, cfg *configv1.GtmConfig, minter analytics.Minter, log *slog.Logger) gtmsvc.Analytics {
	endpoint := ControlPlaneEndpoint(cp)
	if !endpoint.Hosted() {
		log.Info("gtm: product analytics unavailable: no control plane (RELIANT_CONTROL_PLANE_URL)")
		return nil
	}
	client, err := analytics.NewObservabilityClient(endpoint.URL)
	if err != nil {
		log.Warn("gtm: product analytics unavailable: the control-plane URL was refused", "error", err)
		return nil
	}
	// One token per caller for the whole analytics read path, the panel
	// query and the environment lookup alike (obs:read, deploy:read);
	// nothing else sends it.
	token := gtmAnalyticsTokens(endpoint, cfg, minter, log)
	// The environment filter resolves a name to the org's environment ids
	// through the control plane's DeployService. Without it a query that
	// names an environment is refused, never read across every one.
	var envs analytics.EnvResolver
	if deploy, err := analytics.NewDeployClient(endpoint.URL); err != nil {
		log.Warn("gtm: product analytics environment filter unavailable", "error", err)
	} else {
		envs = analytics.NewEnvResolver(analytics.EnvResolverDeps{CP: deploy, Token: token, Log: log})
	}
	return analytics.NewInstrumented(analytics.Deps{
		CP:    client,
		Token: token,
		Envs:  envs,
		Log:   log,
	})
}

// gtmAnalyticsTokens is where each analytics query's token comes from: one
// minted per caller (user, org) through control-plane's internal
// MintForUser, which needs the internal-service secret, and cached until
// near its expiry; GTM_ANALYTICS_TOKEN (deprecated), when set, overrides it
// for every query. Without a way to mint, a query with no override fails
// closed, saying what is missing.
func gtmAnalyticsTokens(endpoint controlplane.Endpoint, cfg *configv1.GtmConfig, minter analytics.Minter, log *slog.Logger) analytics.TokenSource {
	override := func() string { return cfg.GetAnalyticsToken() } //nolint:staticcheck // SA1019: the deprecated override keeps working within v1
	if strings.TrimSpace(override()) != "" {
		log.Warn("gtm: GTM_ANALYTICS_TOKEN is deprecated: product analytics mints a short-lived token per caller without it; unset it")
	}
	var minted analytics.TokenSource
	switch {
	case endpoint.InternalServiceSecret == "":
		minted = analytics.UnavailableTokens("no internal service secret (INTERNAL_SERVICE_SECRET) to mint the caller's analytics credential with")
	case minter == nil:
		minted = analytics.UnavailableTokens("no control-plane token authority to mint the caller's analytics credential with")
	default:
		minted = analytics.NewMintedTokens(analytics.MintedTokensDeps{Minter: minter, Name: gtmAnalyticsTokenName(), Log: log})
	}
	return analytics.WithOverride(override, minted)
}

// gtmAnalyticsTokenName names this process's minted analytics tokens. Each
// mint rotates the (user, org)'s live token of the same name, so the host
// (the pod) is in it: two workers never revoke each other's tokens.
func gtmAnalyticsTokenName() string {
	host, err := os.Hostname()
	if host = strings.TrimSpace(host); err != nil || host == "" {
		return analytics.DefaultMintName
	}
	const maxHost = 64
	if len(host) > maxHost {
		host = host[:maxHost]
	}
	return "Reliant GTM analytics (" + host + ")"
}

// gtmEmail is the Gmail sender (internal/gtm/email): message.send through
// the integration runner, recorded in the write ledger as the run's write,
// with the run owner's own Gmail connection. nil (sending is unavailable)
// when it cannot be built, and without a write ledger: a send must be
// recorded as the run's write, so none goes out unrecorded.
func gtmEmail(creds *WorkerIntegrationCredentials, ledger writeledger.Service, log *slog.Logger) gtmsvc.Email {
	if creds == nil || creds.Runs == nil {
		log.Warn("gtm: email sending unavailable: no run records")
		return nil
	}
	if ledger == nil {
		log.Warn("gtm: email sending unavailable: no write ledger to record sends in")
		return nil
	}
	runner := ledger.Wrap(httpaction.NewRunner(netguard.New()))
	sender, err := email.NewGmail(email.Deps{Runner: runner, Credentials: creds.Source, Runs: creds.Runs})
	if err != nil {
		log.Error("gtm: email sending unavailable", "error", err)
		return nil
	}
	return sender
}

// gtmChatAttachments is gtm.Attachments over the attachments table, or nil
// (attach_gtm_asset unavailable) unless GTM_ATTACH_FROM_CHAT_ENABLED is on.
func gtmChatAttachments(cfg *configv1.GtmConfig, repo orm.Context, log *slog.Logger) gtmsvc.Attachments {
	if !cfg.GetAttachFromChatEnabled() || repo == nil {
		log.Info("gtm: copying chat attachments into assets is off (GTM_ATTACH_FROM_CHAT_ENABLED)")
		return nil
	}
	return gtmAttachments{db: repo}
}

// gtmAttachments is gtm.Attachments over the attachments table: an
// attachment opens only for its owner, only when it is stamped with the
// actor's org (store.GetAttachmentForUserInOrg), and only when it was made for
// the end user the actor's chat acts for (authz.SameEndUser). Anything else
// (another user's, another org's, one stamped with no org, one that does not
// exist, a file reference with no stored bytes, or any for an actor with no
// chat to read) is the bare gtm.ErrNotFound, so an agent in one org cannot
// pull a file its owner attached in another.
type gtmAttachments struct{ db orm.Context }

func (a gtmAttachments) Open(ctx context.Context, actor gtmsvc.Actor, attachmentID string) (gtmsvc.AttachmentFile, io.ReadCloser, error) {
	if actor.ChatID == "" {
		return gtmsvc.AttachmentFile{}, nil, gtmsvc.ErrNotFound
	}
	chat, err := store.GetChatRow(ctx, a.db, actor.ChatID)
	switch {
	case errors.Is(err, core.ErrChatNotFound):
		return gtmsvc.AttachmentFile{}, nil, gtmsvc.ErrNotFound
	case err != nil:
		return gtmsvc.AttachmentFile{}, nil, err
	}
	att, err := store.GetAttachmentForUserInOrg(ctx, a.db, actor.UserID, actor.OrgID, attachmentID)
	switch {
	case err != nil:
		return gtmsvc.AttachmentFile{}, nil, err
	case att == nil || att.Content == nil || !authz.SameEndUser(chat, att):
		return gtmsvc.AttachmentFile{}, nil, gtmsvc.ErrNotFound
	}
	return gtmsvc.AttachmentFile{Filename: att.Filename, ContentType: att.MimeType, Size: int64(len(att.Content))},
		io.NopCloser(bytes.NewReader(att.Content)), nil
}

// gtmConnections is gtm.Connections over the saved connections: whether the
// actor has a live connection of an integration, for an INTEGRATED channel's
// connection_state. Display only, never authorization. It reads as
// email.NewConnectionAccounts (and connections.Resolver) do: a named
// connection is the actor's own, else their org's; none named is the actor's
// default connection of the integration.
type gtmConnections struct{ store connectionvault.Service }

func (c gtmConnections) State(ctx context.Context, actor gtmsvc.Actor, integrationKind, connectionID string) (gtmsvc.ConnectionState, error) {
	if c.store == nil || actor.UserID == "" || integrationKind == "" {
		return gtmsvc.ConnectionUnknown, nil
	}
	var conn *core.Connection
	var err error
	if connectionID != "" {
		conn, err = c.store.GetConnection(ctx, actor.UserID, connectionID)
		if connectionMissing(err) && actor.OrgID != "" {
			conn, err = c.store.GetOwnedConnection(ctx, core.OrgConnectionOwner(actor.OrgID), connectionID)
		}
	} else {
		conn, err = c.store.DefaultConnection(ctx, actor.UserID, integrationKind)
	}
	switch {
	case connectionMissing(err):
		return gtmsvc.ConnectionNotConnected, nil
	case err != nil:
		return gtmsvc.ConnectionUnknown, err
	case conn == nil || conn.IntegrationID != integrationKind || conn.Status != core.ConnectionStatusActive:
		return gtmsvc.ConnectionNotConnected, nil
	}
	return gtmsvc.ConnectionConnected, nil
}

// orDefaultLogger is log, or slog.Default() for nil.
func orDefaultLogger(log *slog.Logger) *slog.Logger {
	if log == nil {
		return slog.Default()
	}
	return log
}

func connectionMissing(err error) bool {
	return err != nil && (errors.Is(err, core.ErrConnectionNotFound) || svcerr.IsNotFound(err))
}
