package release

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/reliant-labs/forge/pkg/secretgen"
)

// Optional parts of the bundle document ([BundleDoc]) that a reader may not
// decode yet.
//
// WHY THIS EXISTS. A backend that records a bundle decodes its config blob
// with [DecodeBundleDoc], which refuses an unknown field — deliberately: a
// backend must not record a summary of a document it only half understood.
// The flip side is that every field added to the document breaks every
// control plane that predates it. forge#850 added three (the commit subject
// and author in the provenance, and the per-object summaries), and a forge
// carrying it could no longer record a release on a control plane built
// before it: `bundle document: json: unknown field "commit_subject"`, with no
// way to ship the control plane that understands the field, because shipping
// is recording.
//
// So an addition to the document is a FEATURE: written only to a reader that
// says it decodes it. A control plane advertises the features its own
// DecodeBundleDoc accepts from DeployService/GetCapabilities
// ([BundleDocFeatures]); forge asks before it builds a hosted bundle and
// leaves out every part the server did not name ([BundleReader.Limit]). A
// server that predates the capability, or the RPC, names none, and gets the
// document its strict decoder knew.
//
// The snapshot fields (Snapshot, SnapshotDigest, SnapshotLayer) are not
// features: a snapshot bundle is a different schema, and composing one already
// requires the server's snapshot capability and fails closed without it. The
// layered form (SnapshotLayer) is written only to a reader that names
// [CapabilitySnapshotLayer], a capability rather than a decode feature
// (snapshot_layer_ref.go says why).
//
// Adding an optional field to BundleDoc means adding a feature here.
// TestEveryBundleDocAdditionIsAFeature (bundle_features_test.go) fails until
// it is mapped.
const (
	// BundleFeaturePlacementPrerequisites gates required mixed dependency evidence.
	// Unlike browse-only additions, Limit must NEVER discard this safety contract.
	//
	// v2 (graph version 2) is v1 with the shared passive rule
	// (PlacementPassiveKind): every kind but the runtime kinds, ConfigMap and
	// Secret is applied inventory, where a v1 reader refused any kind outside
	// a closed list. v1 was never advertised by a control
	// plane and no v1 graph was ever recorded, so it is retired rather than
	// kept: a reader that names only v1 is refused before composition, never
	// handed a graph it would reject or under-check.
	BundleFeaturePlacementPrerequisites = "placement-prerequisites-v2"
	// BundleFeatureCommitIdentity is Provenance.CommitSubject and
	// Provenance.CommitAuthor (forge#850).
	BundleFeatureCommitIdentity = "provenance-commit-identity"
	// BundleFeatureObjectSummaries is BundleDoc.Objects, the per-object
	// summaries (forge#850).
	BundleFeatureObjectSummaries = "object-summaries"
	// BundleFeatureFrontendTelemetry is Shape.FrontendTelemetry and
	// ShapeObservabilityPolicy.Retention: what a frontend declares about its
	// browser telemetry, and how long the platform keeps it. The shape is
	// strict-decoded on two paths, the bundle document and the environment
	// declaration, so both are limited by it ([BundleReader.LimitShape]).
	BundleFeatureFrontendTelemetry = "shape-frontend-telemetry"
	// BundleFeatureStoreSecrets is Shape.StoreSecrets, Shape.GeneratedSecrets,
	// Shape.OpenBao and Shape.ExternalSecretsOperators: the store names each
	// namespace reads, the values to mint, and the components the env
	// declares. A control plane that predates them cannot derive the access a
	// store-backed Secret needs, so a shape carrying them is written only to
	// one that names the feature. It also owns
	// ShapeControlPlaneSecret.Delivery: a control plane that cannot read the
	// store bindings cannot write the store, so it is left delivering by push.
	BundleFeatureStoreSecrets = "shape-store-secrets"
	// BundleFeatureDataAccess is Shape.DataAccess: whether the env's database
	// may be queried (`forge db query`) openly, audited, or not at all. A
	// control plane that predates it cannot enforce the declaration, so a shape
	// carrying it is written only to one that names the feature.
	BundleFeatureDataAccess = "shape-data-access"
	// BundleFeatureReleaseHealth is Shape.ReleaseHealth: the thresholds the
	// env's promotions are judged by (forge.ReleaseHealth). A control plane
	// that predates it judges with the defaults.
	BundleFeatureReleaseHealth = "shape-release-health"
	// BundleFeatureReleaseHealthBaseline is ShapeReleaseHealth.RequireBaseline:
	// how many services a release needs a before window to compare against
	// (forge.ReleaseHealth.require_baseline). A control plane that predates it
	// is sent the policy without it, and judges by the default (any).
	BundleFeatureReleaseHealthBaseline = "shape-release-health-baseline"
	// BundleFeatureReleaseHealthRegressedMinEvents is
	// ShapeReleaseHealth.RegressedIssueMinEvents: the after-window events a
	// regressed issue needs before it counts
	// (forge.ReleaseHealth.regressed_issue_min_events). A control plane that
	// predates it is sent the policy without it, and counts every regression.
	BundleFeatureReleaseHealthRegressedMinEvents = "shape-release-health-regressed-min-events"
	// BundleFeatureReleaseHealthErrorRate is ShapeReleaseHealth.ErrorRateMinErrors
	// and ShapeReleaseHealth.BaselineWindowSeconds: the errors error_rate
	// needs, and the longer baseline a sparse endpoint is compared against
	// (forge.ReleaseHealth.error_rate_min_errors, baseline_window). A control
	// plane that predates it is sent the policy without them, and judges by
	// its own defaults.
	BundleFeatureReleaseHealthErrorRate = "shape-release-health-error-rate"
	// BundleFeatureReleaseHealthAlertBaseline is
	// ShapeReleaseHealth.AlertBaselineMinFirings: how often an alert must have
	// fired before the promotion to be read as the env's noise rather than
	// the release's (forge.ReleaseHealth.alert_baseline_min_firings). A
	// control plane that predates it is sent the policy without it, and
	// judges by its own rule.
	BundleFeatureReleaseHealthAlertBaseline = "shape-release-health-alert-baseline"
	// BundleFeatureUptimeChecks is Shape.UptimeChecks: the outside-in checks
	// the control plane's prober runs. A control plane that predates it
	// probes nothing for the env.
	BundleFeatureUptimeChecks = "shape-uptime-checks"
	// BundleFeatureUptimeCheckDefaultAlerts is ShapeUptimeCheck.DefaultAlerts:
	// a check kept out of the uptime alert defaults
	// (forge.UptimeCheck.default_alerts = False). The alert decision is
	// already made in the shape's alerts, which forge renders without the
	// check, so a control plane that predates it is sent the check without
	// the key and still never alerts on it; its prober decodes checks
	// strictly, which is why the key is withheld.
	BundleFeatureUptimeCheckDefaultAlerts = "shape-uptime-check-default-alerts"
	// BundleFeatureUptimeCheckBackend is ShapeUptimeCheck.Backend: the
	// Service a route check's HTTPRoute sends to. The alert grouping it
	// enables is already in the shape's alerts (forge renders the check ->
	// backend map into the rule), so a control plane that predates it is
	// sent the check without the key and still raises one alert per
	// backend; its prober decodes checks strictly, which is why the key is
	// withheld.
	BundleFeatureUptimeCheckBackend = "shape-uptime-check-backend"
	// BundleFeatureDatabaseDashboards is Shape.Databases: whether live
	// dashboard panels may query each managed database, and the row cap,
	// timeout and concurrency they run under. A control plane that predates it
	// cannot enforce the limits, so a shape carrying them is written only to
	// one that names the feature; one that does not reads every database as
	// dashboards-disabled, which is the fail-closed reading.
	BundleFeatureDatabaseDashboards = "shape-database-dashboards"
	// BundleFeatureDatabaseBranches is ShapeDatabase.BranchFrom and
	// ShapeDatabase.Branching: a database that bootstraps as a branch of
	// another env's database, and a database that offers branches. Decoding
	// them is this feature; ACTING on them (copying data across envs, keeping
	// a masked base) is [CapabilityBranchesDatabases] and
	// [CapabilityMasksDatabaseBranches], which a control plane advertises by
	// hand and forge checks before a deploy writes anything.
	BundleFeatureDatabaseBranches = "shape-database-branches"
	// BundleFeatureServiceCatalog is the manifests layer's
	// [BundleServiceCatalogPath] artifact, of any size up to the layer's
	// bound. It is a layer feature, not a document one: a control plane whose
	// [ValidateManifestsLayer] predates it refuses the whole layer ("only the
	// dedicated frozen frontend declaration asset is permitted under forge/"),
	// so forge uploads the catalog only to one that names it.
	BundleFeatureServiceCatalog = "layer-service-catalog"
	// BundleFeatureRunbooks is the manifests layer's runbooks/ directory: the
	// project's repo runbook pages and their index ([BundleRunbooksPath]). A
	// layer feature, like [BundleFeatureServiceCatalog]: a control plane whose
	// [ValidateManifestsLayer] predates it refuses the whole layer ("not in
	// the bundle layout"), so forge writes runbooks/ only to one that names
	// it. The same forge admits the pages as snapshot assets
	// ([Snapshot.Validate]), so a control plane that names it also takes them
	// in an evidence or composition snapshot.
	BundleFeatureRunbooks = "layer-runbooks"
	// BundleFeatureHealthGate is ShapeDeliveryPolicy.HealthGate: the envs a
	// release must be proven good in before this env takes it
	// (forge.HealthGate). A control plane that predates it gates nothing, so
	// a shape carrying it is written only to one that names the feature,
	// which is the control plane that enforces it.
	BundleFeatureHealthGate = "shape-health-gate"
	// BundleFeatureDeclaredEnvs is BundleDoc.DeclaredEnvs: the project's
	// declared-environment catalog (bundle_catalog.go). A control plane that
	// predates it lists only the envs it has records of.
	BundleFeatureDeclaredEnvs = "doc-declared-envs"
	// BundleFeatureShapePlacement is ShapeWorkload.Unit and Shape.HostInfra:
	// the two placement facts a reader needs to place every part of an env
	// from its shape alone — which delivery unit a cluster workload is in
	// (so whether the hub or forge applies it), and whether host infra votes
	// "host". Both strict-decoded paths carry the shape, so both are limited
	// by it ([BundleReader.LimitShape]).
	BundleFeatureShapePlacement = "shape-placement"
	// BundleFeatureIdentitySignIn is the identity v2 sign-in declaration on
	// ShapeIdentity: Owners, OwnerRole, Signup, Methods, PasskeyRPID, Social,
	// Email and DevMail. A control plane that predates it converges the
	// identity as v1 did: the login policy is left alone, nobody is seeded,
	// and no login_policy is delivered, so the broker serves its legacy
	// policy. That is the fail-closed reading: nothing is enabled that nobody
	// converged.
	BundleFeatureIdentitySignIn = "shape-identity-signin"
	// BundleFeatureIdentityCodeLifetime is ShapeIdentity.CodeLifetime: how
	// long a password-set code stays redeemable (forge#2265). A control
	// plane that predates it keeps the provider's one-hour default, so a
	// shape declaring a lifetime is sent to it without one rather than
	// refused.
	BundleFeatureIdentityCodeLifetime = "shape-identity-code-lifetime"
	// BundleFeatureIdentityEmailSender is ShapeIdentityEmail.Sender: the
	// hosted forge.Email a hosted instance's mail is sent as. A control
	// plane that predates it is sent the identity without one, and sends
	// from the platform's domain, which is what a sender whose domain is not
	// yet verified falls back to anyway: the mail still goes out.
	BundleFeatureIdentityEmailSender = "shape-identity-email-sender"
	// BundleFeatureIdentityClientApps is ShapeIdentity.ClientApps and
	// ShapeIdentityApplication.LoginOriginWorkload: the mobile apps a hosted
	// identity's broker signs in, with the redirects forge resolved, and the
	// broker workload whose public origin is the sign-in origin of an env
	// with no web frontend. No identity-provider application is involved. A
	// control plane that predates the keys refuses the shape whole, and one
	// that decodes them without honouring them ([CapabilityConvergesIdentityClientApps])
	// would record apps it never reports: so a declaration that carries them
	// is REFUSED to a reader that does not name both
	// ([BundleReader.CheckIdentityClientApps]), never sent with them stripped.
	// An env that declares no app carries neither key and needs nothing.
	BundleFeatureIdentityClientApps = "shape-identity-client-apps"
	// BundleFeatureIdentityUserIDFormat is ShapeIdentity.UserIDFormat: the
	// id format of the accounts a hosted identity's broker, invitations and
	// owner seeds create. A control plane that predates it refuses the key,
	// and one that decodes it without carrying it into the login policy and
	// its own creates ([CapabilityConvergesIdentityUserIDFormat]) would let
	// accounts get the provider's ids while the declaration read as
	// satisfied: so a declaration that carries it is REFUSED to a reader that
	// does not name both ([BundleReader.CheckIdentityUserIDFormat]), never
	// sent with it stripped. An identity that declares none carries no key.
	BundleFeatureIdentityUserIDFormat = "shape-identity-user-id-format"
	// BundleFeatureIdentitySocialApple is a ShapeIdentitySocial of type
	// apple, with its TeamID and KeyID. A control plane that predates it
	// refuses the keys, and one that decodes them without converging the
	// provider ([CapabilityConvergesIdentitySocialApple]) would fail the
	// instance's whole pass: so a declaration that carries one is REFUSED to
	// a reader that does not name both
	// ([BundleReader.CheckIdentitySocialApple]), never sent without it.
	BundleFeatureIdentitySocialApple = "shape-identity-social-apple"
	// BundleFeatureControlPlaneSecretObject is ShapeControlPlaneSecret.Object:
	// an admin_jwks delivery written as a ConfigMap. A control plane that
	// predates it refuses the key, and one that decodes it without writing the
	// ConfigMap ([CapabilityDeliversAdminKeysConfigMap]) would write a Secret
	// the app does not mount: so a shape that carries it is REFUSED to a
	// reader that does not name both ([BundleReader.CheckAdminActions]).
	BundleFeatureControlPlaneSecretObject = "shape-control-plane-secret-object"
	// BundleFeatureExternalDatabases is Shape.ExternalDatabases: the
	// databases the env uses but forge does not run, as routes (Service,
	// database, role, password Secret name). A control plane that predates it
	// lists only the env's managed databases, so a shape carrying them is
	// written only to one that names the feature. A shape that declares none
	// carries no key, so it needs nothing of the reader.
	BundleFeatureExternalDatabases = "shape-external-databases"
	// BundleFeatureExternalDatabaseTLS is authenticated external route TLS.
	// Older readers receive no such route, never a route with trust stripped
	// or authentication downgraded. Legacy routes remain unchanged.
	BundleFeatureExternalDatabaseTLS = "shape-external-database-tls"
	// BundleFeatureStorage is Shape.Buckets and ShapeDataAccess.Storage: the
	// env's buckets as the storage browser lists them, and the policy it
	// browses them under. A control plane that predates it browses nothing,
	// so a shape carrying either is written only to one that names the
	// feature; one that does not reads the storage policy as db_query's,
	// which is the fallback the field defines. A shape that declares no
	// bucket and no separate policy carries no key, so it needs nothing of
	// the reader.
	BundleFeatureStorage = "shape-storage"
	// BundleFeatureQueryComponent is ShapeDataAccess.Component: where the
	// env's forge query component runs. A control plane that predates it
	// queries the env's databases as it did, so it is not sent one.
	BundleFeatureQueryComponent = "shape-query-component"
	// BundleFeatureFunnelPerson is a ShapeFunnel counted by "visitor" or
	// "person" (forge.Funnel.by, the built-in product analytics). A reader
	// that predates it refuses those values, so it is sent only the funnels
	// counted by "session" or "user".
	BundleFeatureFunnelPerson = "shape-funnel-person"
	// BundleFeaturePreview is Shape.Preview: the env is a preview instance
	// with an expiry (forge.Preview). A control plane that predates it does
	// not delete the env when it expires — `forge env gc` still does — so a
	// shape carrying it is written only to one that names the feature.
	BundleFeaturePreview = "shape-preview"
	// BundleFeatureGenAIContent is ShapeObservabilityPolicy.GenAIContent:
	// the GenAI content (prompts, completions, tool I/O) the env opted in to
	// capturing. A control plane that predates it refuses the key, so it is
	// written only to one that names the feature; stripping it is the safe
	// downgrade, since an absent declaration captures nothing.
	BundleFeatureGenAIContent = "shape-genai-content"
	// BundleFeaturePromotionChecks is ShapeDeliveryPolicy.RequiredGates and
	// ShapeDeliveryPolicy.ApprovalHook: the gates a promotion must carry as
	// passed, and the team's approval hook asked before one is written. A
	// control plane that predates it enforces neither, so a shape carrying
	// them is written only to one that names the feature, which is the control
	// plane that enforces them — and forge refuses to declare an ENFORCING
	// one to a control plane that ENFORCES them
	// ([CapabilityEnforcesPromotionChecks], [BundleReader.UnenforcedChecks]).
	BundleFeaturePromotionChecks = "shape-promotion-checks"
	// BundleFeatureLicenseGate is ShapeDeliveryPolicy.LicenseGate: the
	// licenses what a release ships may carry. forge judges it at the
	// promotion of an env whose ledger is on this machine; a control plane
	// judges it at its promote once it advertises
	// [CapabilityEnforcesLicenseGate]. Decoding the key is not judging it,
	// so a shape carrying a gate that is not off is refused to a reader that
	// does not name both ([BundleReader.CheckLicenseGate]) — never sent with
	// the gate stripped. An off gate is stripped for a reader that does not
	// decode it.
	BundleFeatureLicenseGate = "shape-license-gate"
	// BundleFeatureSigningPublicKey is ShapeSigning.PublicKey: a customer
	// key's public half, which a control plane that advertises
	// [CapabilityEnforcesImageSigning] verifies the env's images with. A
	// reader that does not decode it is sent the signing control without it.
	BundleFeatureSigningPublicKey = "shape-signing-public-key"
	// BundleFeatureSigningControlPlaneVerifies is
	// ShapeSigning.ControlPlaneVerifies: the env's opt-in to its control
	// plane's verification of a customer or keyless signature. A reader
	// that does not decode it is sent the signing control without it, which
	// is the control it recorded before the opt-in existed; an ENFORCING
	// opt-in is refused, never stripped, to a reader that does not decode it
	// and advertise [CapabilityEnforcesImageSigning]
	// ([BundleReader.CheckImageSigning]).
	BundleFeatureSigningControlPlaneVerifies = "shape-signing-control-plane-verifies"
	// BundleFeatureDeployFreeze is ShapeDeliveryPolicy.Freeze: when
	// promotions into the env are refused (forge.Freeze). A reader that does
	// not decode it is sent the policy without it; an ENFORCING freeze is
	// refused, never stripped, to a reader that does not decode it and
	// advertise [CapabilityEnforcesDeployFreeze]
	// ([BundleReader.CheckDeliveryControls]).
	BundleFeatureDeployFreeze = "shape-deploy-freeze"
	// BundleFeaturePromotionSoak is ShapeHealthGate.MinSoak and
	// ShapeHealthGate.Require = "ran" (forge.HealthGate.min_soak, require;
	// "traffic" is [CapabilityEnforcesHealthGateTraffic]'s). A reader
	// that does not decode them is sent the gate without them, which asks a
	// PASS verdict and no soak; an ENFORCING gate that declares either is
	// refused, never stripped, to a reader that does not decode them and
	// advertise [CapabilityEnforcesPromotionSoak].
	BundleFeaturePromotionSoak = "shape-promotion-soak"
	// BundleFeatureApprovalRules is ShapeApprovals.ApproverRoles,
	// RequesterCounts, Expires and ExemptRollback (forge.Approvals). Stripping
	// them could leave a rule that names nobody (required = 2 by roles
	// alone), so a policy declaring any is refused, never stripped, to a
	// reader that does not decode them, and, enforcing, to one that does not
	// advertise [CapabilityEnforcesApprovals].
	BundleFeatureApprovalRules = "shape-approval-rules"
	// BundleFeatureSlos is Shape.Slos: the env's service level objectives
	// (forge.Slo). A reader that does not decode them is sent the shape
	// without them; their burn-rate alerts are ordinary Shape.Alerts, so a
	// control plane that predates them still evaluates those.
	BundleFeatureSlos = "shape-slos"
	// BundleFeatureErrorBudget is ShapeDeliveryPolicy.ErrorBudget
	// (forge.ErrorBudget). A reader that does not decode it (or Shape.Slos,
	// which it is judged from) is sent the policy without it; an ENFORCING
	// one is refused, never stripped, to a reader that does not decode both
	// and advertise [CapabilityEnforcesErrorBudget]
	// ([BundleReader.CheckErrorBudget]).
	BundleFeatureErrorBudget = "shape-error-budget"
	// BundleFeatureAdminActions is Shape.AdminActions: the admin actions an
	// env enables (forge.AdminActions), and the admin_jwks control-plane
	// secret kind that carries their keys. A reader that does not decode it
	// is sent the shape without them; an ENABLED declaration is refused,
	// never stripped, to a reader that does not also advertise
	// [CapabilityServesAdminActions] and [CapabilityDeliversAdminKeys]
	// ([BundleReader.CheckAdminActions]).
	BundleFeatureAdminActions = "shape-admin-actions"
	// BundleFeatureDoraPolicy is ShapeDeliveryPolicy.Dora: what counts as a
	// failed change in the env's delivery figures (forge.DoraPolicy). It
	// blocks nothing, so a reader that does not decode it is sent the policy
	// without it, and counts by the default (a rollback within 24h).
	BundleFeatureDoraPolicy = "shape-dora-policy"
	// BundleFeatureWorkloadTestLanes is ShapeWorkload.TestLanes: the test
	// lanes whose runs cover each workload (forge.Workload.test_lanes). A
	// reader that does not decode them is sent the workloads without them.
	BundleFeatureWorkloadTestLanes = "shape-workload-test-lanes"
	// BundleFeatureAnalyticsPrivacy is ShapeObservabilityPolicy.Analytics: the
	// product-analytics ceiling ("aggregate" or "off") the env holds every
	// source to. A control plane that predates it refuses the key. It is
	// stripped by LimitShape like any feature, but no producer lets it get
	// that far: decoding the key is not enforcing it, so a declaration is
	// refused to a reader that does not also advertise
	// [CapabilityEnforcesAnalyticsPrivacy] ([BundleReader.CheckAnalyticsPrivacy]).
	BundleFeatureAnalyticsPrivacy = "shape-analytics-privacy"
	// BundleFeatureSigningRegistryCredentials is
	// ShapeSigning.RegistryCredentials: how a control plane's verifier logs
	// in to a private registry. Decoding them is not reading them, so a shape
	// that declares any is refused to a reader that does not also advertise
	// [CapabilityReadsVerifierRegistryCredentials]
	// ([BundleReader.CheckVerifierRegistryCredentials]), never sent with
	// them stripped.
	BundleFeatureSigningRegistryCredentials = "shape-signing-registry-credentials"
	// BundleFeatureReleaseProbes is Shape.ReleaseProbes, and the release-probe
	// finding codes (HealthProbeFailed, HealthProbeLatency) in
	// ShapeReleaseHealth.FailOn. A control plane that predates it probes
	// nothing for the env, and its validation refuses a finding code it does
	// not know, so it is sent neither. It is also sent no browser finding
	// code in FailOn: those predate this feature by hours but have none of
	// their own, and such a reader judges no browser telemetry.
	BundleFeatureReleaseProbes = "shape-release-probes"
	// BundleFeatureReleaseHealthQuiet is ShapeReleaseHealth.Quiet
	// (forge.ReleaseHealth.quiet). A reader that does not decode it is sent
	// the policy without it, which judges a quiet release inconclusive.
	BundleFeatureReleaseHealthQuiet = "shape-release-health-quiet"
	// BundleFeatureReleaseHealthChangedOps is the changed-op finding codes
	// (HealthChangedOpErrors, HealthChangedOpLatency) in
	// ShapeReleaseHealth.FailOn. A value feature, like
	// BundleFeatureFunnelPerson: it adds no key, but a control plane that
	// predates it refuses a fail_on naming a code it does not know, and with
	// it the whole shape. So it is sent the policy without them, and judges
	// them as the default does: warn.
	BundleFeatureReleaseHealthChangedOps = "shape-release-health-changed-ops"
	// BundleFeatureReleaseHealthAI is the AI finding codes (AIFindings) in
	// ShapeReleaseHealth.FailOn: a value feature, as
	// BundleFeatureReleaseHealthChangedOps is. A control plane that predates
	// it is sent the policy without them; `forge obs check` judges them
	// itself either way.
	BundleFeatureReleaseHealthAI = "shape-release-health-ai"
	// BundleFeatureReleaseHealthInference is the inference finding codes
	// (InferenceFindings) in ShapeReleaseHealth.FailOn: a value feature, as
	// BundleFeatureReleaseHealthAI is. A control plane that predates it is
	// sent the policy without them; `forge obs check` judges them itself
	// either way.
	BundleFeatureReleaseHealthInference = "shape-release-health-inference"
	// BundleFeatureReleaseHealthAIOutcomes is the AI outcome finding codes
	// (AIOutcomeFindings: ai_cost, ai_score, ai_feedback) in
	// ShapeReleaseHealth.FailOn and ai_cost in a service's skip: a value
	// feature, as BundleFeatureReleaseHealthAI is. A control plane that
	// predates it is sent the policy without them; `forge obs check` judges
	// them itself either way.
	BundleFeatureReleaseHealthAIOutcomes = "shape-release-health-ai-outcomes"
	// BundleFeatureReleaseHealthSiteAudit is the site-audit finding codes
	// (HealthSEORegressed, HealthA11yRegressed) in ShapeReleaseHealth.FailOn,
	// and their thresholds, ShapeReleaseHealth.SEOMaxScoreDrop and
	// A11yMaxScoreDrop (forge.ReleaseHealth.seo_max_score_drop,
	// a11y_max_score_drop). A control plane that predates it refuses a
	// fail_on naming a code it does not know, and strict-decodes the
	// thresholds, so it is sent the policy without them; it judges no site
	// audit.
	BundleFeatureReleaseHealthSiteAudit = "shape-release-health-site-audit"
	// BundleFeatureReleaseHealthServices is ShapeReleaseHealth.Services: the
	// findings an env does not judge for one service
	// (forge.ReleaseHealth.services). A control plane that predates it
	// strict-decodes the policy, so it is sent the policy without them, and
	// judges every service as before: a skipped finding is still reported
	// there, with the policy it always had.
	BundleFeatureReleaseHealthServices = "shape-release-health-services"
	// BundleFeatureChanges is Shape.Changes: the Forge Changes the release
	// declares (changes.yaml). A control plane that predates it serves no
	// change for the env, so the app evaluates every key as unknown and
	// keeps its code defaults: a shape carrying them is written only to one
	// that names the feature. A project that declares none carries no key,
	// so it needs nothing of the reader.
	BundleFeatureChanges = "shape-changes"
	// BundleFeatureTelemetry is Shape.Telemetry: the declared telemetry
	// targets (forge.Telemetry) of a hosted env, which the platform collects
	// because forge runs no collector there. Like every feature here it means
	// only that the reader DECODES them: a control plane advertises
	// [BundleDocFeatures] verbatim on every forge pin bump. Collecting them is
	// [CapabilityCollectsTelemetry], and forge sends the targets only to a
	// reader that names both ([BundleReader.CollectsTelemetry]); to any other
	// it leaves them out and warns, naming the targets
	// ([BundleReader.TelemetryWarning]). A shape that declares no hosted
	// target carries no key, so it needs nothing of the reader.
	BundleFeatureTelemetry = "shape-telemetry"
	// BundleFeatureIdentities is Shape.Identities: the env's managed
	// identities when it declares several (KCL Bundle.identities). Decoding
	// the key is not converging it: a control plane advertises this list on
	// every forge pin bump, and one whose reconciler reads only
	// Shape.Identity would record such a shape and converge none of its
	// identities. So a shape carrying it is also refused to a control plane
	// that does not advertise [CapabilityConvergesSeveralIdentities]
	// ([BundleReader.CheckIdentities]) — never sent to it with the key
	// stripped. A shape with one identity carries Shape.Identity alone, as it
	// always did, and needs nothing of the reader.
	BundleFeatureIdentities = "shape-identities"
	// BundleFeatureVulnScopedExemptions is ShapeVulnGate.ScopedExemptions:
	// the env's vulnerability exemptions that cover their advisory only in
	// the packages, artifacts or paths they name (forge.VulnExemption's
	// packages, artifacts and locations). Decoding is not evaluation: producers
	// also require CapabilityEvaluatesScopedVulnExemptions before sending a
	// scoped policy to a control plane (CheckScopedVulnExemptions). Scoped
	// exemptions are never broadened into entries of Exemptions.
	BundleFeatureVulnScopedExemptions = "shape-vuln-scoped-exemptions"

	// BundleFeatureStatusPage is Shape.StatusPage: the env's declared status
	// page (forge.StatusPage). A control plane that predates it builds no
	// page for the env, so a shape carrying it is written only to one that
	// names the feature. The page names uptime checks, so it is also left
	// out for a reader that does not decode those. A project that declares
	// none carries no key, so it needs nothing of the reader.
	BundleFeatureStatusPage = "shape-status-page"
	// BundleFeatureStatusPageTheme is ShapeStatusPage.Theme: a status page's
	// fixed palette, dark or light. A reader that does not decode it is sent
	// the page without it, which then follows each visitor's light or dark
	// preference: the page itself, never a refused shape. A page with no
	// theme (or auto) carries no key, so it needs nothing of the reader.
	BundleFeatureStatusPageTheme = "shape-status-page-theme"

	// BundleFeatureReleaseURLs is Shape.HostedFrontends: what an env declares
	// about each hosted static frontend beyond its StaticSite, today
	// forge.Frontend.release_urls (the opt-out from per-release URLs). A
	// control plane that predates it is sent the shape without the key; one
	// that serves release URLs without decoding it is refused the opt-out
	// instead ([BundleReader.CheckReleaseURLs]), so the opt-out is never
	// dropped where it would matter. A shape whose frontends all keep the
	// default carries no key, so it needs nothing of the reader.
	BundleFeatureReleaseURLs = "shape-release-urls"

	// BundleFeatureChangePreviewURL is ShapeChange.PreviewURL: where a
	// declared change's variants render, which the console links each
	// variant to (changes.yaml preview_url). A control plane that predates
	// it strict-decodes the shape and would refuse it whole, so it is sent
	// the changes without it. The URL is presentation, not the change, so
	// stripping it loses only the links: nothing is refused for it. A change
	// that declares none carries no key, so it needs nothing of the reader.
	BundleFeatureChangePreviewURL = "shape-change-preview-url"

	// BundleFeatureEvaluators is Shape.Evaluators: the online LLM-as-judge
	// evaluators the release declares (evals.yaml). A control plane that
	// predates it strict-decodes the shape and would refuse it whole, so it
	// is sent the shape without them; nothing is judged there, which is the
	// default anyway (an evaluator runs only once a person turns it on). A
	// project that declares none carries no key.
	BundleFeatureEvaluators = "shape-evaluators"

	// BundleFeatureChangePrompts is ShapeChange.Prompts: a prompt change's
	// files, content-addressed per variant (changes.yaml `prompts: true`).
	// A control plane that predates it strict-decodes the shape and would
	// refuse it whole, so it is sent the changes without it. The variants
	// (which name the files) still ship, so the change launches and ramps
	// as any json change; only the digests the console shows, and the
	// refusal of a variant whose file the release does not carry, wait for
	// the reader. A change that is not a prompt change carries no key.
	BundleFeatureChangePrompts = "shape-change-prompts"

	// BundleFeatureChangePublic is ShapeChange.Public: whether a change is
	// in the snapshot a browser reads (changes.yaml `public`). A control
	// plane that predates it strict-decodes the shape and would refuse it
	// whole, so it is sent `public: true` changes without the field, which
	// says the same. A private change is never sent without it:
	// [BundleReader.CheckPrivateChanges] refuses the release first.
	BundleFeatureChangePublic = "shape-change-public"

	// CapabilityFiltersPrivateChanges is advertised beside the bundle
	// features by a control plane that keeps a private change out of the
	// snapshot it serves to browsers. It is deliberately not in
	// [BundleDocFeatures]: that list means "decodes" and is advertised
	// verbatim on every pin bump, which would claim a filter the proxy does
	// not run. A control plane adds it by hand, in the change that filters.
	CapabilityFiltersPrivateChanges = "filters-private-changes"

	// BundleFeatureAccessTokenSecrets is ShapeGeneratedSecret.Scopes and
	// .TTLDays, and the secretgen.KindAccessToken entries that carry them: a
	// control-plane token the control plane mints into a HostedStore on an
	// approved credential request. A control plane that predates it
	// strict-decodes the fields and would refuse the shape whole (and its
	// minter knows no such kind), so it is sent the shape without those
	// entries. The name they would fill is still read, so a consumer that
	// requires it waits for a value exactly as for any unwritten secret.
	BundleFeatureAccessTokenSecrets = "shape-access-token-secrets"

	// BundleFeatureAgentEvents is Shape.AgentEvents: which platform events
	// about the env may reach Reliant automations (forge.AgentEvents). A
	// control plane that predates it strict-decodes the shape and would
	// refuse it whole, so it is sent the shape without the key. Stripping
	// it is the safe downgrade: the declaration only narrows, and such a
	// control plane records no platform event to narrow. Decoding is not
	// converging ([CapabilityConvergesAgentEvents]); a deploy to a control
	// plane that does not converge it is warned
	// ([BundleReader.AgentEventsWarning]). An env that declares none
	// carries no key, so it needs nothing of the reader.
	BundleFeatureAgentEvents = "shape-agent-events"

	// BundleFeatureRemediation is Shape.Remediation: the env's remediation
	// policies (forge.Remediation), one per cluster. A control plane that
	// predates it strict-decodes the shape and would refuse it whole, so it
	// is sent the shape without the key. That loses nothing it had: the
	// policies are also in the release's manifests (the forge-ml-remediation
	// ConfigMap), which is where such a control plane reads them. The
	// policy document is decoded strictly too, so a key added to
	// mlremediate.Policy or mlremediate.Rule needs a feature of its own. An
	// env that declares none carries no key, so it needs nothing of the
	// reader.
	BundleFeatureRemediation = "shape-remediation"

	// BundleFeatureProtection is Shape.Protection: the access gate in front
	// of each protected hosted workload and frontend (forge.Protection, and
	// the default of a preview instance's). A control plane that predates it
	// strict-decodes the shape and would refuse it whole, so it is sent the
	// shape without the key, and serves every URL public, as it always did.
	// Decoding the gates is not enforcing them: a control plane that does
	// advertises [CapabilityEnforcesProtection] beside this. A shape whose
	// bindings are all public carries no key, so it needs nothing of the
	// reader.
	BundleFeatureProtection = "shape-protection"
)

// CapabilityEnforcesProtection is advertised beside the bundle features by a
// control plane that ENFORCES Shape.Protection: its proxy gates each listed
// hosted workload's and frontend's URL by the recorded modes. Like
// [CapabilityEnforcesPromotionChecks] it is deliberately not in
// [BundleDocFeatures]: that list means "decodes" and is advertised verbatim on
// every pin bump, which would claim a gate the proxy does not run. A control
// plane adds it by hand, in the change that enforces protection.
const CapabilityEnforcesProtection = "enforces-protection"

// CapabilityServesReleaseURLs is advertised beside the bundle features by a
// control plane that SERVES per-release URLs for hosted static frontends: each
// release it still retains at a URL of its own on the preview domain. Like
// [CapabilityEnforcesPromotionChecks] it is deliberately not in
// [BundleDocFeatures]: decoding Shape.HostedFrontends is a matter of the forge
// a control plane pins, serving the URLs is not. A control plane adds it by
// hand, in the change that serves them. Forge reads it only to refuse an
// opt-out such a control plane could not read ([BundleReader.CheckReleaseURLs]).
const CapabilityServesReleaseURLs = "serves-release-urls"

// CapabilityConvergesSeveralIdentities is advertised beside the bundle
// features by a control plane that converges EVERY entry of
// Shape.Identities (one instance per name, each with its own slug from
// [IdentitySlugFor], key-store namespace, status and deliveries) and whose
// IdentityService addresses an instance by the request's `identity` name.
// Like [CapabilityEnforcesPromotionChecks] it is deliberately not in
// [BundleDocFeatures]: that list means "decodes" and is advertised verbatim
// on every pin bump, which would claim a convergence the reconciler does not
// perform. A control plane adds this by hand, in the change that makes it
// converge several identities. Until it does, forge refuses to declare or
// record a shape with several identities there ([BundleReader.CheckIdentities]),
// so an older control plane fails the deploy instead of converging nothing.
const CapabilityConvergesSeveralIdentities = "converges-several-identities"

// CapabilityEnforcesPromotionChecks is advertised beside the bundle features
// by a control plane whose promote transaction JUDGES the required gates and
// the approval hook. It is deliberately not in [BundleDocFeatures]: that list
// means "decodes", and a control plane advertises it verbatim on every forge
// pin bump, so a pin bump alone would claim enforcement its promote does not
// perform, and an enforcing check would admit every promotion. A control
// plane adds this by hand, in the change that makes its promote judge both.
const CapabilityEnforcesPromotionChecks = "enforces-promotion-checks"

// CapabilityServesDashboardFilterParams is advertised beside the bundle
// features by a control plane that serves the dashboards forge ships only to
// a server that says so: the built-in card dashboards (pkg/obsbuiltin.Cards:
// Traffic and Uptime) and any dashboard whose sql panels read filter params
// ({f_<name>:String}, pkg/dashspec.FilterParam). Serving one needs the forge
// whose obsquery binds a filter param (to the empty string when the request
// names none); an older control plane cannot run such a panel.
//
// Like [CapabilityEnforcesPromotionChecks] it is deliberately not in
// [BundleDocFeatures]: a control plane advertises that list on every forge pin
// bump, and the bundles recorded while it does must also be served by the
// release it would roll back to. So a control plane adds this by hand, once
// its rollback target binds filter params too. Until a control plane names
// it, forge withholds those dashboards from the bundles it records there, and
// a bundle built for no control plane (the machine ledger) carries none.
const CapabilityServesDashboardFilterParams = "serves-dashboard-filter-params"

// CapabilityServesRunbookView advertises a console runbooks view that resolves
// alert IDs and environment scope. Accepting runbook assets alone is not enough
// to enable automatic alert links. This is not a bundle document feature.
const CapabilityServesRunbookView = "serves-runbook-view"

// CapabilityCollectsTelemetry is advertised beside the bundle features by a
// control plane that COLLECTS a hosted env's declared telemetry
// (Shape.Telemetry): its platform agent scrapes, receives and tails the
// targets the shape names. Decoding them is [BundleFeatureTelemetry], which
// a control plane advertises verbatim on every forge pin bump, so a pin bump
// alone would otherwise claim collection, and forge would send the targets
// without a warning while nothing collected them.
//
// Like [CapabilityEnforcesPromotionChecks] it is deliberately not in
// [BundleDocFeatures]. A control plane adds this by hand, in the change that
// makes it collect hosted telemetry. Until a control plane names both, forge
// withholds the targets from what it records there and warns the person
// deploying ([BundleReader.TelemetryWarning]).
const CapabilityCollectsTelemetry = "collects-telemetry"

// CapabilityServesNamedSiteAPIs is advertised beside the bundle features by
// a control plane that SERVES a hosted static site's named same-origin APIs
// (StaticSiteSpec.APIs): its operator records each name's host in the site's
// serving document and writes `apis` into config.js, and its origin routes
// <any host of the site>/_api/@<name>/* to that host, prefix stripped, with
// the client's X-Forwarded-* replaced by its own.
//
// Decoding the field is a matter of the forge a control plane pins, which it
// would gain on any pin bump; serving it is not. So, like
// [CapabilityEnforcesPromotionChecks], it is deliberately not in
// [BundleDocFeatures]: a control plane adds it by hand, in the change that
// serves the routes. Until it does, forge refuses to record a site that
// declares named APIs there ([BundleReader.CheckNamedSiteAPIs]), so a deploy
// fails with the capability named instead of shipping a site whose
// /_api/@<name> calls 404.
const CapabilityServesNamedSiteAPIs = "serves-named-site-apis"

// CapabilityServesClusterSiteAPIs is advertised beside the bundle features by
// a control plane that serves a hosted static site's named same-origin APIs
// from workloads of its OWN cluster (StaticSiteSpec.ClusterAPIs, KCL
// forge.ClusterWorkload), and only to an organization its operator listed an
// environment of: for everyone else the route does not exist, so neither does
// the claim. The operator's (environment, workload) list still decides each
// route. Like [CapabilityServesNamedSiteAPIs] it is added by hand, never in
// [BundleDocFeatures]. Without it forge refuses to record a site that declares
// one ([BundleReader.CheckClusterSiteAPIs]).
const CapabilityServesClusterSiteAPIs = "serves-cluster-site-apis"

// CapabilityServesMarkdownNegotiation is advertised beside the bundle
// features by a control plane that NEGOTIATES a hosted static site's Markdown
// twins (StaticSiteSpec.MarkdownNegotiation): its origin serves a page's
// `.md` twin to a request preferring text/markdown, with `Vary: Accept` and a
// `Link` rel=alternate. Like [CapabilityServesNamedSiteAPIs] it is
// deliberately not in [BundleDocFeatures]: a control plane adds it by hand,
// in the change that serves it. Until it does, forge refuses to record a
// site that asks for it ([BundleReader.CheckMarkdownNegotiation]).
const CapabilityServesMarkdownNegotiation = "serves-markdown-negotiation"

// CapabilityHonorsEdgeLogOptOut is advertised beside the bundle features by a
// control plane that DROPS a hosted static site's edge request log when the
// env opted out (StaticSiteSpec.EdgeLogs = false). Not in
// [BundleDocFeatures], for the same reason: decoding the field is not
// honouring it. Until a control plane names it, forge refuses to record a
// site that opts out there ([BundleReader.CheckEdgeLogOptOut]) rather than
// let the opt-out be silently ignored.
const CapabilityHonorsEdgeLogOptOut = "honors-edge-log-opt-out"

// CapabilityHonorsKeepAssetReleases is advertised beside the bundle features
// by a control plane that SERVES as many releases' hashed assets as a hosted
// static site declares (StaticSiteSpec.KeepAssetReleases,
// forge.OnHosted.keep_asset_releases), and retains at least that many
// archived releases. Not in [BundleDocFeatures], for the same reason as
// [CapabilityServesMarkdownNegotiation]: decoding the field is not honouring
// it, and an older control plane would serve its own default depth with
// nothing saying so. Until a control plane names it, forge refuses to record
// a site that declares it ([BundleReader.CheckKeepAssetReleases]).
const CapabilityHonorsKeepAssetReleases = "honors-keep-asset-releases"

// CapabilityAutoscalesWorkloads is advertised beside the bundle features by a
// control plane that APPLIES a hosted workload's autoscale
// (WorkloadSpec.Autoscale): its operator renders the HorizontalPodAutoscaler,
// hands spec.replicas over to it, and admits the workload at its maximum.
//
// Decoding the field is a matter of the forge a control plane pins, which it
// would gain on any pin bump, and a control plane that predates it ignores
// the unknown field, so the workload would run at one replica with nothing
// saying so. Like [CapabilityEnforcesPromotionChecks] it is deliberately not
// in [BundleDocFeatures]: a control plane adds it by hand, in the change that
// applies HPAs. Until it does, forge refuses to deploy an autoscaled hosted
// workload there ([BundleReader.CheckAutoscaledWorkloads]).
const CapabilityAutoscalesWorkloads = "autoscales-workloads"

// CapabilityMountsScratchVolumes is advertised beside the bundle features by a
// control plane that ADMITS a hosted workload's size-limited emptyDir volume
// (WorkloadSpec.Volumes with an emptyDir source): its workload operator
// validates with a forge whose ProfileRestricted allows one (owner decision
// 2026-12-17). An older one refuses the workload at admission as a Full-only
// field, after the release is recorded. Like [CapabilityAutoscalesWorkloads]
// it is not in [BundleDocFeatures]: a control plane adds it by hand, once its
// forge pin carries the Restricted emptyDir. Until it does, forge refuses to
// deploy such a workload there ([BundleReader.CheckScratchVolumes]).
const CapabilityMountsScratchVolumes = "mounts-scratch-volumes"

// CapabilityJobBackoffLimit is advertised beside the bundle features by a
// control plane that runs a hosted job with its declared backoffLimit
// (WorkloadSpec.BackoffLimit). An older one decodes a workload's spec
// strictly, but only when it converges the env: the release and its promotion
// are recorded by then, and every pass refuses the whole environment with
// `unknown field "backoffLimit"`. Like [CapabilityMountsScratchVolumes] it is
// not in [BundleDocFeatures]: a control plane adds it by hand, once its forge
// pin carries the field. Until it does, forge refuses to deploy such a job
// there ([BundleReader.CheckJobBackoffLimits]).
const CapabilityJobBackoffLimit = "job-backoff-limit"

// CapabilityManagesKeyValueStores is advertised beside the bundle features by
// a control plane that RUNS hosted key-value stores: its operator converges
// each hosted ManagedKeyValueStore (pkg/deploy/v1alpha1) into a Valkey with
// its own volume and writes the credential Secret, and its workload operator
// resolves a keyValueStoreRef env var against it.
//
// Decoding the kind and the env channel is a matter of the forge a control
// plane pins, which it would gain on any pin bump; running them is not. An
// older control plane would refuse the unknown kind, or prune an unknown
// keyValueStoreRef from a workload's spec and start it with the variable
// empty. So, like [CapabilityEnforcesPromotionChecks], it is deliberately not
// in [BundleDocFeatures]: a control plane adds it by hand, in the change that
// runs the stores, and only where its operator is enabled. Until it does,
// forge refuses to record a hosted key-value store, or a reference to one,
// there, naming this capability.
const CapabilityManagesKeyValueStores = "manages-key-value-stores"

// CapabilityManagesEmail is advertised beside the bundle features by a
// control plane that DELIVERS hosted email: its managedemail operator
// converges each hosted ManagedEmail (pkg/deploy/v1alpha1) into a sender with
// its own credential and writes the Secret deploy.EmailCredentialSecretName
// names, and its workload operator resolves an emailRef env var against it.
//
// Decoding the kind and the env channel is a matter of the forge a control
// plane pins, which it would gain on any pin bump; delivering mail is not. An
// older control plane would refuse the unknown kind, or prune an unknown
// emailRef from a workload's spec and start it with the variable empty. So,
// like [CapabilityEnforcesPromotionChecks], it is deliberately not in
// [BundleDocFeatures]: a control plane adds it by hand, in the change that
// delivers hosted mail. Until it does, forge refuses to deploy a hosted Email
// there ([BundleReader.CheckManagedEmails]).
const CapabilityManagesEmail = "manages-email"

// CapabilityOpensSMTPSubmissionEgress is advertised beside the bundle
// features by a control plane that opens SMTP egress for a hosted workload's
// WorkloadSpec.SMTPServers (pkg/deploy/v1alpha1): TCP to each named server on
// its submission port, 587 or 465, and never 25. forge fills SMTPServers from
// the forge.EmailOnSMTP references of a workload on forge.OnHosted.
//
// An older control plane would prune the unknown field and start the
// workload with hosted egress alone (HTTP and HTTPS), so every send would
// fail to connect. So, like [CapabilityManagesEmail], it is deliberately not
// in [BundleDocFeatures]: a control plane adds it by hand, in the change that
// opens the egress. Until it does, forge refuses to deploy such a workload
// there ([BundleReader.CheckSMTPSubmissionEgress]).
const CapabilityOpensSMTPSubmissionEgress = "opens-smtp-submission-egress"

// CapabilityEnvDocumentObservability is advertised beside the bundle features
// by a control plane that stores an env document's observability declaration
// (EnsureEnvironment's DeployEnvironmentSpec.document_observability) and
// honours it for an environment no deploy declares: `forge obs init` sends a
// monitoring-only env's genai_content through it. The control plane keeps it
// beside the deploy's declared shape, never in it, and prefers the deploy's
// whenever there is one.
//
// An older control plane would drop the unknown field, leaving capture off,
// while forge reported it declared. So, like [CapabilityManagesEmail], it is
// deliberately not in [BundleDocFeatures]: a control plane adds it by hand,
// in the change that stores it, and forge sends the declaration only to one
// that names it.
const CapabilityEnvDocumentObservability = "env-document-observability"

// CapabilitySleepsEnvironments is advertised beside the bundle features by a
// control plane that SLEEPS an environment on its own scale-to-zero setting
// (DeployEnvironmentSpec.scale_to_zero_enabled and
// scale_to_zero_idle_seconds): its idle sweeper takes the env's eligible
// services to zero replicas after the idle window and its proxy wakes them on
// the next request. forge converges that setting from the env's declared
// Bundle.sleep on `forge env deploy`.
//
// The setting is an UpdateEnvironment field older control planes already
// store, so storing it proves nothing: one that predates env sleep keeps the
// bit and runs the env at full size with nothing saying so. And sleep is
// switched on per control plane, at first for some organizations only. So,
// like [CapabilityAutoscalesWorkloads], it is deliberately not in
// [BundleDocFeatures]: a control plane adds it by hand, and only where its
// app sleep switch is on for the caller. Until it does, forge refuses to
// converge a declared sleep there ([BundleReader.CheckEnvironmentSleep]).
const CapabilitySleepsEnvironments = "sleeps-environments"

// CapabilityEnforcesLicenseGate is advertised beside the bundle features by
// a control plane whose promote JUDGES an env's delivery_policy.license_gate
// inside the promotion transaction, with pkg/licensegate's judgement over the
// licenses of every shipping artifact's SBOM: refused license_gate_blocked
// or license_gate_unscanned under enforce, recorded as a license_gate gate
// either way. Like [CapabilityEnforcesPromotionChecks] it is deliberately not
// in [BundleDocFeatures]: that list means "decodes" and is advertised
// verbatim on every forge pin bump, which would claim a judgement the promote
// does not perform. A control plane adds it by hand, in the change that makes
// its promote judge the gate. Until a control plane names it, forge refuses
// to declare or record a license gate there ([BundleReader.CheckLicenseGate]).
const CapabilityEnforcesLicenseGate = "enforces-license-gate"

// CapabilityEnforcesImageSigning is advertised beside the bundle features by
// a control plane whose promote JUDGES an env's delivery_policy.signing with a
// customer key or keyless Sigstore inside the promotion transaction: every
// image the release ships that the org pushed must carry a signature, and a
// SLSA provenance attestation naming the release, that verify under the env's
// key or identity (internal/imagesign's verification, run by the control plane
// against the registry, never read from the release's record). It refuses
// signature_unverified, signature_missing, signature_invalid,
// provenance_missing or provenance_invalid under enforce and records a
// signing gate either way. Like [CapabilityEnforcesLicenseGate] it is
// deliberately not in [BundleDocFeatures], and a control plane adds it by
// hand in the change that makes its promote judge signatures. Until a control
// plane names it, forge refuses to declare an ENFORCING customer or keyless
// signing control there ([BundleReader.CheckImageSigning]).
const CapabilityEnforcesImageSigning = "enforces-image-signing"

// CapabilityReadsVerifierRegistryCredentials is advertised beside the bundle
// features by a control plane whose image signature verifier READS an env's
// delivery_policy.signing.registry_credentials: for an image on one of the
// declared registry hosts it logs in with the username and the value of the
// named env secret (read from the env's secret store, only by the verifier,
// and only to pull the image's manifest and its .sig and .att tags), and
// records "could not verify", naming the secret and the `forge env secret
// set` command, when the secret has no value. Like
// [CapabilityEnforcesImageSigning] it is deliberately not in
// [BundleDocFeatures], and a control plane adds it by hand in the change that
// makes its verifier read them. Until a control plane names it, forge refuses
// to declare an env with registry credentials there
// ([BundleReader.CheckVerifierRegistryCredentials]).
const CapabilityReadsVerifierRegistryCredentials = "reads-verifier-registry-credentials"

// CapabilityEnforcesDeployFreeze is advertised beside the bundle features by
// a control plane whose promote JUDGES an env's delivery_policy.freeze inside
// the promotion transaction, with its own clock: refused
// [RefusalDeployFrozen] under enforce, the override and rollback rules
// applied, recorded as a [DeployFreezeGateName] gate either way. Like
// [CapabilityEnforcesLicenseGate] it is deliberately not in
// [BundleDocFeatures], and a control plane adds it by hand in the change that
// makes its promote judge freezes. Until a control plane names it, forge
// refuses to declare an ENFORCING freeze there
// ([BundleReader.CheckDeliveryControls]).
const CapabilityEnforcesDeployFreeze = "enforces-deploy-freeze"

// CapabilityEnforcesPromotionSoak is advertised beside the bundle features by
// a control plane whose promote JUDGES an env's health_gate.min_soak and
// health_gate.require = "ran": refused [RefusalPromotionSoakPending] while
// the release has not soaked, recorded as a [PromotionSoakGateName] gate.
// Hand-advertised, as [CapabilityEnforcesDeployFreeze] is; until a control
// plane names it, forge refuses to declare an ENFORCING gate with either.
const CapabilityEnforcesPromotionSoak = "enforces-promotion-soak"

// CapabilityEnforcesHealthGateTraffic is advertised beside the bundle features
// by a control plane whose promote JUDGES an env's health_gate.require =
// "traffic": the release passed on real requests in each env of after.
// Hand-advertised, as [CapabilityEnforcesDeployFreeze] is; until a control
// plane names it, forge refuses to declare such a gate there, in every mode
// ([BundleReader.CheckHealthGateTraffic]).
const CapabilityEnforcesHealthGateTraffic = "enforces-health-gate-traffic"

// CapabilityEnforcesApprovals is advertised beside the bundle features by a
// control plane whose promote JUDGES an env's delivery_policy.approvals: a
// promotion whose quorum is not met becomes a pending promotion request that
// people approve or deny, recorded as a [PromotionApprovalsGateName] gate once
// it ships. Hand-advertised, as [CapabilityEnforcesDeployFreeze] is; until a
// control plane names it, forge refuses to declare an ENFORCING approvals
// rule that uses approver_roles, requester_counts, expires or
// exempt_rollback there, and a deploy with a head count alone is warned that
// it blocks no promotion yet.
const CapabilityEnforcesApprovals = "enforces-approvals"

// The capabilities of a control plane that ENFORCES a delivery_policy setting
// every control plane so far only records. Until a control plane names one, a
// deploy with that setting at enforce is warned, never refused, that it blocks
// no promotion yet.
//
// A control plane adds a name to what it advertises only in the pull request
// that builds the enforcement, and by hand, as [CapabilityEnforcesDeployFreeze]
// is. So none of them may be in [BundleDocFeatures], which a control plane
// advertises verbatim on every forge pin bump: the warning would stop with
// nothing enforced.
const (
	// CapabilityEnforcesTrustedBuilder: delivery_policy.trusted_builder.
	CapabilityEnforcesTrustedBuilder = "enforces-trusted-builder"
	// CapabilityEnforcesAdmissionVerify: delivery_policy.admission_verify.
	CapabilityEnforcesAdmissionVerify = "enforces-admission-verify"
	// CapabilityEnforcesSignedPromotions: delivery_policy.signed_promotions.
	CapabilityEnforcesSignedPromotions = "enforces-signed-promotions"
	// CapabilityEnforcesBundleKinds: delivery_policy.bundle_kinds.
	CapabilityEnforcesBundleKinds = "enforces-bundle-kinds"
)

// CapabilityEnforcesErrorBudget is advertised beside the bundle features by a
// control plane that COMPUTES the error budget of every SLO in Shape.Slos
// (from the rpc.server.* metrics, over each one's rolling window) and whose
// promote JUDGES an env's delivery_policy.error_budget inside the promotion
// transaction: refused [RefusalSloBudgetExhausted], [RefusalSloBurning],
// [RefusalSloThin] (on_thin = "fail") or [RefusalSloStatusStale] (no fresh
// budget) under enforce (rollbacks, and with freeze = "features" a declared fix,
// admitted), recorded as one [SloGateName] gate per selected SLO plus an
// [ErrorBudgetGateName] verdict either way. Hand-advertised, as
// [CapabilityEnforcesDeployFreeze] is; until a control plane names it, forge
// refuses to declare an ENFORCING error budget there, and an SLO is a
// declaration whose only live effect is its burn-rate alerts.
const CapabilityEnforcesErrorBudget = "enforces-error-budget"

// CapabilityServesSloStatus is advertised beside the bundle features by a
// control plane that RECORDS the error budget of every SLO in Shape.Slos (a
// recorder counting the env's rpc.server.* metrics into a rollup) and serves
// it through controlplane.v1.SloService (ListSlos, GetSlo): each SLO's SLI,
// budget remaining, burn rates, state, the counts behind them and when they
// were computed. `forge obs slo list|show|check` read it in place of the raw
// metrics while every status they need is fresh ([SloStatusStaleAfter]).
// Hand-advertised, as [CapabilityEnforcesDeployFreeze] is.
const CapabilityServesSloStatus = "serves-slo-status"

// CapabilityServesAdminActions is advertised beside the bundle features by a
// control plane that SERVES an env's Shape.AdminActions: it lists the
// actions of the env's running release, authorizes a caller (the env-bound
// admin:invoke grant and the env's roles), applies the approvals, rate and
// bulk limits, audits, mints a short-lived operator token and calls the
// app's admin listener. Hand-advertised, as [CapabilityEnforcesDeployFreeze]
// is; until a control plane names it, forge refuses to enable admin actions
// there ([BundleReader.CheckAdminActions]).
const CapabilityServesAdminActions = "serves-admin-actions"

// CapabilityDeliversAdminKeys is advertised beside the bundle features by a
// control plane that converges an env's operator-token signing key (one per
// AdminActions.key_generation) and delivers its JWKS snapshot as the
// [ControlPlaneSecretAdminJWKS] secret, re-delivering it daily and
// withdrawing it when the env disables admin actions. Hand-advertised; until
// a control plane names it, forge refuses to enable admin actions there.
const CapabilityDeliversAdminKeys = "delivers-admin-keys"

// CapabilityDeliversAdminKeysConfigMap is advertised beside
// [CapabilityDeliversAdminKeys] by a control plane that decodes
// ShapeControlPlaneSecret.Object and writes an admin_jwks delivery whose
// object is [ControlPlaneSecretObjectConfigMap] as a ConfigMap. A control
// plane that would write a Secret instead leaves the app with no keys, so
// forge refuses such a shape until it is named
// ([BundleReader.CheckAdminActions]). Hand-advertised.
const CapabilityDeliversAdminKeysConfigMap = "delivers-admin-keys-config-map"

// CapabilityConvergesIdentityClientApps is advertised beside the bundle
// features by a control plane that RECORDS a hosted identity's mobile apps
// (ShapeIdentity.ClientApps) and REPORTS them through
// IdentityService/GetIdentityStatus (IdentityApp.kind, redirect_uris,
// native_redirect_uris, problem), and resolves
// ShapeIdentityApplication.LoginOriginWorkload to the workload's public
// origin for the broker's sign-in URI. Like [CapabilityConvergesSeveralIdentities]
// it is deliberately not in [BundleDocFeatures]: that list means "decodes" and
// is advertised verbatim on every forge pin bump, which would claim a
// behaviour the reconciler does not perform. A control plane adds it by hand,
// in the change that implements it.
const CapabilityConvergesIdentityClientApps = "converges-identity-client-apps"

// CapabilityConvergesIdentityUserIDFormat is advertised beside the bundle
// features by a control plane that HONOURS ShapeIdentity.UserIDFormat: it
// delivers it in the identity's login policy (devidp LoginPolicy.UserIDFormat,
// so the broker creates accounts with that id) and creates the accounts it
// makes itself (invitations, owners) with it. Like
// [CapabilityConvergesIdentityClientApps] it is not in [BundleDocFeatures]: a
// control plane adds it by hand, in the change that implements it.
const CapabilityConvergesIdentityUserIDFormat = "converges-identity-user-id-format"

// CapabilityConvergesIdentitySocialApple is advertised beside the bundle
// features by a control plane that CONVERGES an apple ShapeIdentitySocial: it
// gives the instance the team id, key id and private key, and its public
// /idps/callback route accepts the POST Apple answers with (Google and GitHub
// answer with a GET). Like [CapabilityConvergesIdentityUserIDFormat] it is not
// in [BundleDocFeatures]: a control plane adds it by hand, in the change that
// implements it.
const CapabilityConvergesIdentitySocialApple = "converges-identity-social-apple"

// ResourceFeatureStaticSiteWellKnown is named in a control plane's
// DeployService/GetCapabilities `resourceFeatures` (NOT its
// bundleDocumentFeatures) when it accepts StaticSite.spec.wellKnown AND serves
// every file in it, after every sync, at the host root's /.well-known/ as
// `Content-Type: application/json`, byte for byte and with no redirect. It
// gates the CR payload, not the bundle document, so it is not in
// [BundleDocFeatures]: a control plane advertises it only once its CRD,
// operator and origin all serve the files. Until it does, forge refuses to
// publish, seal or promote a site that carries them, rather than drop the
// files a verifier would then fail to fetch.
const ResourceFeatureStaticSiteWellKnown = "static-site-well-known"

// BundleDocFeatures is every optional bundle feature this version's
// [DecodeBundleDoc] and [ValidateManifestsLayer] accept. A control plane
// advertises exactly this list, so what it claims to decode and what its
// decoder accepts are one fact.
func BundleDocFeatures() []string {
	return []string{BundleFeatureCommitIdentity, BundleFeatureObjectSummaries, BundleFeatureFrontendTelemetry, BundleFeatureStoreSecrets, BundleFeatureDataAccess, BundleFeatureReleaseHealth, BundleFeatureUptimeChecks, BundleFeatureDatabaseDashboards, BundleFeatureDatabaseBranches, BundleFeatureServiceCatalog, BundleFeatureRunbooks, BundleFeaturePlacementPrerequisites, BundleFeatureHealthGate, BundleFeatureDeclaredEnvs, BundleFeatureShapePlacement, BundleFeatureIdentitySignIn, BundleFeatureExternalDatabases, BundleFeatureExternalDatabaseTLS, BundleFeatureStorage, BundleFeatureFunnelPerson, BundleFeatureReleaseProbes, BundleFeatureReleaseHealthBaseline, BundleFeaturePromotionChecks, BundleFeaturePreview, BundleFeatureReleaseHealthRegressedMinEvents, BundleFeatureReleaseHealthErrorRate, BundleFeatureReleaseHealthAlertBaseline, BundleFeatureReleaseHealthChangedOps, BundleFeatureIdentityCodeLifetime, BundleFeatureTelemetry, BundleFeatureChanges, BundleFeatureIdentities, BundleFeatureStatusPage, BundleFeatureVulnScopedExemptions, BundleFeatureReleaseURLs, BundleFeatureReleaseHealthSiteAudit, BundleFeatureReleaseHealthAI, BundleFeatureIdentityEmailSender, BundleFeatureReleaseHealthServices, BundleFeatureReleaseHealthInference, BundleFeatureChangePreviewURL, BundleFeatureGenAIContent, BundleFeatureReleaseHealthAIOutcomes, BundleFeatureEvaluators, BundleFeatureChangePrompts, BundleFeatureAccessTokenSecrets, BundleFeatureLicenseGate, BundleFeatureAnalyticsPrivacy, BundleFeatureTelemetryExports, BundleFeatureSigningPublicKey, BundleFeatureSigningControlPlaneVerifies, BundleFeatureAgentEvents, BundleFeatureProtection, BundleFeatureDeployFreeze, BundleFeaturePromotionSoak, BundleFeatureApprovalRules, BundleFeatureDoraPolicy, BundleFeatureWorkloadTestLanes, BundleFeatureAdminActions, BundleFeatureSlos, BundleFeatureErrorBudget, BundleFeatureUptimeCheckDefaultAlerts, BundleFeatureIdentityClientApps, BundleFeatureUptimeCheckBackend, BundleFeatureStatusPageTheme, BundleFeatureIdentityUserIDFormat, BundleFeatureSigningRegistryCredentials, BundleFeatureQueryComponent, BundleFeatureControlPlaneSecretObject, BundleFeatureChangePublic, BundleFeatureReleaseHealthQuiet, BundleFeatureRemediation, BundleFeatureIdentitySocialApple}
}

// BundleReader is what the backend a bundle is recorded in decodes: the
// optional document features it named. A nil *BundleReader is this forge's
// own decoder — every feature — which is what a machine ledger reads with.
type BundleReader struct {
	Features []string
	// Telemetry is the caps the control plane holds a hosted env's declared
	// telemetry to (GetCapabilities.telemetry_limits), nil when it advertises
	// none: then the defaults apply ([BundleReader.TelemetryCaps]).
	Telemetry *TelemetryLimits
}

// Supports reports whether the reader decodes feature. A nil reader decodes
// every feature this forge writes.
func (r *BundleReader) Supports(feature string) bool {
	return r == nil || slices.Contains(r.Features, feature)
}

// Limit removes optional browse-only parts the reader does not decode.
// PlacementPrerequisites is a safety contract and is NEVER removed: producers
// must refuse unsupported readers before effects rather than drop dependencies.
// Omitted browse-only fields use omitempty; empty unknown fields still fail.
func (r *BundleReader) Limit(d BundleDoc) BundleDoc {
	if !r.Supports(BundleFeatureCommitIdentity) {
		d.Provenance.CommitSubject = ""
		d.Provenance.CommitAuthor = ""
	}
	if !r.Supports(BundleFeatureObjectSummaries) {
		d.Objects = nil
	}
	if !r.Supports(BundleFeatureDeclaredEnvs) {
		d.DeclaredEnvs = nil
	}
	d.Shape = r.LimitShape(d.Shape)
	return d
}

// HasOptionalParts reports whether s carries any part a reader that decodes
// NO optional feature would withhold — so whether sending s to a control
// plane needs its feature list first.
//
// It is DERIVED from LimitShape rather than listing fields, and that is the
// point: the environment declaration once asked only when the shape had
// frontend telemetry, so when forge #1285 added uptime checks to the shape a
// control plane predating them strict-decoded the declaration, refused it
// whole ("spec.shape is not a release.Shape"), and every release cut against
// it failed before building. A feature added to LimitShape is covered here
// with no second edit.
func (s Shape) HasOptionalParts() bool {
	limited, err := json.Marshal((&BundleReader{Features: []string{}}).LimitShape(s).Canonical())
	if err != nil {
		return true
	}
	full, err := json.Marshal(s.Canonical())
	if err != nil {
		return true
	}
	return !bytes.Equal(limited, full)
}

// UnenforcedChecks names the promotion checks s declares in enforce mode that
// this reader does not enforce: one that does not advertise
// [CapabilityEnforcesPromotionChecks] (decoding the fields is not judging
// them) would admit every promotion they were declared to refuse. The
// environment declaration refuses to send such a shape rather than let an
// enforcing check silently become nothing.
func (r *BundleReader) UnenforcedChecks(s Shape) []string {
	if r.Supports(CapabilityEnforcesPromotionChecks) || s.DeliveryPolicy == nil {
		return nil
	}
	var out []string
	if g := s.DeliveryPolicy.RequiredGates; g != nil && g.Mode == DeliveryEnforce && len(g.Names) > 0 {
		out = append(out, "required_gates")
	}
	if h := s.DeliveryPolicy.ApprovalHook; h != nil && h.Mode == DeliveryEnforce {
		out = append(out, "approval_hook")
	}
	return out
}

// LimitShape returns s without every optional part the reader does not decode.
// Limit applies it to a bundle document's shape; the environment declaration,
// which a control plane strict-decodes into the same Shape, applies it to the
// shape it sends. A copy: s is not modified.
func (r *BundleReader) LimitShape(s Shape) Shape {
	if !r.Supports(BundleFeatureAccessTokenSecrets) && slices.ContainsFunc(s.GeneratedSecrets, platformMinted) {
		s.GeneratedSecrets = slices.DeleteFunc(slices.Clone(s.GeneratedSecrets), platformMinted)
		if len(s.GeneratedSecrets) == 0 {
			s.GeneratedSecrets = nil
		}
	}
	if !r.Supports(BundleFeatureStoreSecrets) {
		s.StoreSecrets, s.GeneratedSecrets, s.OpenBao, s.ExternalSecretsOperators = nil, nil, nil, nil
		if slices.ContainsFunc(s.ControlPlaneSecrets, func(c ShapeControlPlaneSecret) bool { return c.Delivery != "" }) {
			cps := slices.Clone(s.ControlPlaneSecrets)
			for i := range cps {
				cps[i].Delivery = ""
			}
			s.ControlPlaneSecrets = cps
		}
	}
	s = r.limitControlPlaneSecretObject(s)
	if !r.Supports(BundleFeatureReleaseHealth) {
		s.ReleaseHealth = nil
	} else if s.ReleaseHealth != nil {
		h, limited := *s.ReleaseHealth, false
		if !r.Supports(BundleFeatureReleaseHealthBaseline) && h.RequireBaseline != "" {
			h.RequireBaseline, limited = "", true
		}
		if !r.Supports(BundleFeatureReleaseHealthRegressedMinEvents) && h.RegressedIssueMinEvents != 0 {
			h.RegressedIssueMinEvents, limited = 0, true
		}
		if !r.Supports(BundleFeatureReleaseHealthErrorRate) && (h.ErrorRateMinErrors != 0 || h.BaselineWindowSeconds != 0) {
			h.ErrorRateMinErrors, h.BaselineWindowSeconds, limited = 0, 0, true
		}
		if !r.Supports(BundleFeatureReleaseHealthAlertBaseline) && h.AlertBaselineMinFirings != nil {
			h.AlertBaselineMinFirings, limited = nil, true
		}
		if changedOp := func(c string) bool { return slices.Contains(ChangedOpFindings, c) }; !r.Supports(BundleFeatureReleaseHealthChangedOps) && slices.ContainsFunc(h.FailOn, changedOp) {
			h.FailOn, limited = slices.DeleteFunc(slices.Clone(h.FailOn), changedOp), true
		}
		if ai := func(c string) bool { return slices.Contains(AIFindings, c) }; !r.Supports(BundleFeatureReleaseHealthAI) && slices.ContainsFunc(h.FailOn, ai) {
			h.FailOn, limited = slices.DeleteFunc(slices.Clone(h.FailOn), ai), true
		}
		if inf := func(c string) bool { return slices.Contains(InferenceFindings, c) }; !r.Supports(BundleFeatureReleaseHealthInference) {
			if slices.ContainsFunc(h.FailOn, inf) {
				h.FailOn, limited = slices.DeleteFunc(slices.Clone(h.FailOn), inf), true
			}
			services := make(map[string]ShapeReleaseHealthService, len(h.Services))
			for name, service := range h.Services {
				if slices.ContainsFunc(service.Skip, inf) {
					service.Skip = slices.DeleteFunc(slices.Clone(service.Skip), inf)
					limited = true
				}
				services[name] = service
			}
			if limited && h.Services != nil {
				h.Services = services
			}
		}
		if outcome := func(c string) bool { return slices.Contains(AIOutcomeFindings, c) }; !r.Supports(BundleFeatureReleaseHealthAIOutcomes) {
			if slices.ContainsFunc(h.FailOn, outcome) {
				h.FailOn, limited = slices.DeleteFunc(slices.Clone(h.FailOn), outcome), true
			}
			skipped := false
			services := make(map[string]ShapeReleaseHealthService, len(h.Services))
			for name, service := range h.Services {
				if slices.ContainsFunc(service.Skip, outcome) {
					service.Skip = slices.DeleteFunc(slices.Clone(service.Skip), outcome)
					skipped = true
				}
				services[name] = service
			}
			if skipped {
				h.Services, limited = services, true
			}
		}
		if !r.Supports(BundleFeatureReleaseHealthSiteAudit) {
			if siteAudit := func(c string) bool { return slices.Contains(SiteAuditFindings, c) }; slices.ContainsFunc(h.FailOn, siteAudit) {
				h.FailOn, limited = slices.DeleteFunc(slices.Clone(h.FailOn), siteAudit), true
			}
			if h.SEOMaxScoreDrop != nil || h.A11yMaxScoreDrop != nil {
				h.SEOMaxScoreDrop, h.A11yMaxScoreDrop, limited = nil, nil, true
			}
		}
		if !r.Supports(BundleFeatureReleaseHealthServices) && h.Services != nil {
			h.Services, limited = nil, true
		}
		if !r.Supports(BundleFeatureReleaseHealthQuiet) && h.Quiet != "" {
			h.Quiet, limited = "", true
		}
		switch {
		case !limited:
		case h.IsDefault():
			s.ReleaseHealth = nil // all that differed from the default was what the reader cannot decode
		default:
			s.ReleaseHealth = &h
		}
	}
	if !r.Supports(BundleFeatureDataAccess) {
		s.DataAccess = nil
	}
	if !r.Supports(BundleFeatureUptimeChecks) {
		s.UptimeChecks = nil
	} else {
		quiet := !r.Supports(BundleFeatureUptimeCheckDefaultAlerts) && slices.ContainsFunc(s.UptimeChecks, func(c ShapeUptimeCheck) bool { return c.DefaultAlerts != nil })
		backend := !r.Supports(BundleFeatureUptimeCheckBackend) && slices.ContainsFunc(s.UptimeChecks, func(c ShapeUptimeCheck) bool { return c.Backend != "" })
		if quiet || backend {
			// Copy before clearing: limiting must not mutate the full declaration.
			checks := slices.Clone(s.UptimeChecks)
			for i := range checks {
				if quiet {
					checks[i].DefaultAlerts = nil
				}
				if backend {
					checks[i].Backend = ""
				}
			}
			s.UptimeChecks = checks
		}
	}
	if !r.Supports(BundleFeatureReleaseProbes) {
		// A probed env that keeps the default policy records none, and the
		// default now fails on probe_failed. A reader of release health is
		// sent that policy stated, without the probe (or browser) codes, so
		// what it judges by is the producer's policy rather than its own
		// default. An env without probes is sent as before.
		if s.ReleaseHealth == nil && len(s.ReleaseProbes) > 0 && r.Supports(BundleFeatureReleaseHealth) {
			def := DefaultReleaseHealth()
			s.ReleaseHealth = &def
		}
		s.ReleaseProbes = nil
		s.ReleaseHealth = withoutProbeFindings(s.ReleaseHealth)
	}
	if !r.Supports(BundleFeatureDatabaseDashboards) {
		s.Databases = nil
	} else if !r.Supports(BundleFeatureDatabaseBranches) {
		s.Databases = limitDatabaseBranches(s.Databases)
	}
	if !r.CollectsTelemetry() {
		s.Telemetry = nil
	}
	if !r.Supports(BundleFeatureTelemetryExports) {
		s.TelemetryExports = nil
	}
	if !r.Supports(BundleFeatureExternalDatabases) {
		s.ExternalDatabases = nil
	} else if !r.Supports(BundleFeatureExternalDatabaseTLS) {
		// Copy before filtering: limiting must not mutate the full declaration.
		s.ExternalDatabases = slices.DeleteFunc(slices.Clone(s.ExternalDatabases), func(x ShapeExternalDatabase) bool {
			return x.SSLMode == ExternalDatabaseSSLVerifyFull || x.CASecret != "" || x.CAConfigMap != "" || x.CAKey != "" || x.TLSServerName != ""
		})
	}
	if !r.Supports(BundleFeatureShapePlacement) {
		s.HostInfra = false
		if slices.ContainsFunc(s.Workloads, func(w ShapeWorkload) bool { return w.Unit != "" }) {
			ws := slices.Clone(s.Workloads)
			for i := range ws {
				ws[i].Unit = ""
			}
			s.Workloads = ws
		}
	}
	if s.Identity != nil {
		id := r.limitIdentity(*s.Identity)
		s.Identity = &id
	}
	if !r.Supports(BundleFeatureIdentities) {
		// Never reached for a shape that carries them: CheckIdentities refuses
		// the reader first. Stripped for the strict decoder all the same.
		s.Identities = nil
	} else if len(s.Identities) > 0 {
		ids := slices.Clone(s.Identities)
		for i := range ids {
			ids[i] = r.limitIdentity(ids[i])
		}
		s.Identities = ids
	}
	if !r.Supports(BundleFeatureHealthGate) && s.DeliveryPolicy != nil && s.DeliveryPolicy.HealthGate != nil {
		pol := *s.DeliveryPolicy
		pol.HealthGate = nil
		s.DeliveryPolicy = &pol
	}
	if !r.Supports(BundleFeatureVulnScopedExemptions) && s.DeliveryPolicy != nil && len(s.DeliveryPolicy.VulnGate.ScopedExemptions) > 0 {
		pol := *s.DeliveryPolicy
		pol.VulnGate.ScopedExemptions = nil
		s.DeliveryPolicy = &pol
		if pol.IsDefault() {
			s.DeliveryPolicy = nil // all that differed from the default was what the reader cannot decode
		}
	}
	if !r.Supports(BundleFeaturePreview) {
		s.Preview = nil
	}
	if !r.Supports(BundleFeatureChanges) {
		s.Changes = nil
	} else {
		if !r.Supports(BundleFeatureChangePreviewURL) {
			s.Changes = withoutChangePreviewURLs(s.Changes)
		}
		if !r.Supports(BundleFeatureChangePrompts) {
			s.Changes = withoutChangePrompts(s.Changes)
		}
		if !r.Supports(BundleFeatureChangePublic) {
			s.Changes = withoutChangePublicTrue(s.Changes)
		}
	}
	if !r.Supports(BundleFeatureEvaluators) {
		s.Evaluators = nil
	}
	if !r.Supports(BundleFeatureStatusPage) || !r.Supports(BundleFeatureUptimeChecks) {
		s.StatusPage = nil
	}
	if !r.Supports(BundleFeatureStatusPageTheme) && s.StatusPage != nil && s.StatusPage.Theme != "" {
		page := *s.StatusPage
		page.Theme = ""
		s.StatusPage = &page
	}
	if !r.Supports(BundleFeatureReleaseURLs) {
		s.HostedFrontends = nil
	}
	if !r.Supports(BundleFeatureSlos) {
		s.Slos = nil
	}
	s = r.limitAdminActions(s)
	if !r.Supports(BundleFeatureAgentEvents) {
		s.AgentEvents = nil
	}
	if !r.Supports(BundleFeatureProtection) {
		s.Protection = nil
	}
	if !r.Supports(BundleFeatureRemediation) {
		s.Remediation = nil
	}
	if !r.Supports(BundleFeaturePromotionChecks) && s.DeliveryPolicy != nil &&
		(s.DeliveryPolicy.RequiredGates != nil || s.DeliveryPolicy.ApprovalHook != nil) {
		pol := *s.DeliveryPolicy
		pol.RequiredGates, pol.ApprovalHook = nil, nil
		s.DeliveryPolicy = &pol
	}
	if !r.Supports(BundleFeatureSigningPublicKey) && s.DeliveryPolicy != nil && s.DeliveryPolicy.Signing.PublicKey != "" {
		pol := *s.DeliveryPolicy
		pol.Signing.PublicKey = ""
		s.DeliveryPolicy = &pol
	}
	if !r.Supports(BundleFeatureSigningControlPlaneVerifies) && s.DeliveryPolicy != nil && s.DeliveryPolicy.Signing.ControlPlaneVerifies {
		pol := *s.DeliveryPolicy
		pol.Signing.ControlPlaneVerifies = false
		s.DeliveryPolicy = &pol
	}
	if !r.Supports(BundleFeatureSigningRegistryCredentials) && s.DeliveryPolicy != nil && len(s.DeliveryPolicy.Signing.Registries()) > 0 {
		pol := *s.DeliveryPolicy
		pol.Signing.RegistryCredentials = nil
		s.DeliveryPolicy = &pol
	}
	if !r.Supports(BundleFeatureLicenseGate) && s.DeliveryPolicy != nil && s.DeliveryPolicy.LicenseGate != nil {
		pol := *s.DeliveryPolicy
		pol.LicenseGate = nil
		s.DeliveryPolicy = &pol
		if pol.IsDefault() {
			s.DeliveryPolicy = nil // all that differed from the default was what the reader cannot decode
		}
	}
	if s.DeliveryPolicy != nil {
		s.DeliveryPolicy = r.limitDeliveryControls(s.DeliveryPolicy)
	}
	s = r.limitDora(s)
	if !r.Supports(BundleFeatureQueryComponent) && s.DataAccess != nil && s.DataAccess.Component != nil {
		da := *s.DataAccess
		da.Component = nil
		s.DataAccess = &da
		if da.IsDefault() {
			s.DataAccess = nil
		}
	}
	if !r.Supports(BundleFeatureStorage) {
		s.Buckets = nil
		if s.DataAccess != nil && s.DataAccess.Storage != "" {
			da := *s.DataAccess
			da.Storage = ""
			s.DataAccess = &da
		}
	}
	if !r.Supports(BundleFeatureGenAIContent) && s.ObservabilityPolicy != nil && s.ObservabilityPolicy.GenAIContent != nil {
		pol := *s.ObservabilityPolicy
		pol.GenAIContent = nil
		s.ObservabilityPolicy = &pol
	}
	// Reached only by a caller that skipped CheckAnalyticsPrivacy (or a
	// browse-only reader): every producer refuses the declaration first.
	if !r.Supports(BundleFeatureAnalyticsPrivacy) && s.ObservabilityPolicy != nil && s.ObservabilityPolicy.Analytics != nil {
		pol := *s.ObservabilityPolicy
		pol.Analytics = nil
		s.ObservabilityPolicy = &pol
	}
	if r.Supports(BundleFeatureFrontendTelemetry) {
		if !r.Supports(BundleFeatureFunnelPerson) {
			s.FrontendTelemetry = withoutProductFunnels(s.FrontendTelemetry)
		}
		return s
	}
	s.FrontendTelemetry = nil
	if s.ObservabilityPolicy != nil && s.ObservabilityPolicy.Retention != nil {
		pol := *s.ObservabilityPolicy
		pol.Retention = nil
		s.ObservabilityPolicy = &pol
	}
	return s
}

// limitIdentity is one identity without the parts the reader does not decode.
// A copy: id's lists are not modified.
func (r *BundleReader) limitIdentity(id ShapeIdentity) ShapeIdentity {
	if !r.Supports(BundleFeatureIdentitySignIn) {
		id.Owners, id.OwnerRole, id.Signup, id.Methods = nil, "", nil, nil
		id.PasskeyRPID, id.Social, id.Email, id.DevMail = "", nil, nil, ""
		// The login_policy output is a sign-in addition too: a reader predating
		// it rejects a consumer that maps or omits it as an unknown output.
		id.Consumers = withoutLoginPolicyOutput(id.Consumers)
	}
	if !r.Supports(BundleFeatureIdentityCodeLifetime) && id.CodeLifetime != "" {
		id.CodeLifetime = ""
	}
	if !r.Supports(BundleFeatureIdentityUserIDFormat) {
		// Reached only by a caller that skipped CheckIdentityUserIDFormat
		// (or a browse-only reader).
		id.UserIDFormat = ""
	}
	if !r.Supports(BundleFeatureIdentitySocialApple) && slices.ContainsFunc(id.Social, isAppleSocial) {
		// Reached only by a caller that skipped CheckIdentitySocialApple (or
		// a browse-only reader).
		id.Social = slices.DeleteFunc(slices.Clone(id.Social), isAppleSocial)
	}
	if !r.Supports(BundleFeatureIdentityClientApps) {
		// Reached only by a caller that skipped CheckIdentityClientApps (or
		// a browse-only reader): every producer refuses the declaration
		// first, because dropping a declared app would read as converged.
		id.ClientApps = nil
		if slices.ContainsFunc(id.Applications, func(a ShapeIdentityApplication) bool { return a.LoginOriginWorkload != "" }) {
			apps := slices.Clone(id.Applications)
			for i := range apps {
				apps[i].LoginOriginWorkload = ""
			}
			id.Applications = apps
		}
	}
	if !r.Supports(BundleFeatureIdentityEmailSender) && id.Email != nil && id.Email.Sender != nil {
		e := *id.Email
		e.Sender = nil
		id.Email = &e
	}
	return id
}

// CapabilityEvaluatesScopedVulnExemptions is advertised explicitly by a control
// plane only once promotion and vulnerability reads evaluate exemptions against
// occurrence data. It is deliberately NOT in BundleDocFeatures: decoding the
// scoped field alone does not mean the server honours it.
const CapabilityEvaluatesScopedVulnExemptions = "evaluates-scoped-vuln-exemptions"

// CheckScopedVulnExemptions refuses a scoped policy unless the reader both
// decodes and evaluates it. Call before declaration or recording, before LimitShape
// can strip unsupported fields. The nil reader is this forge's local evaluator.
func (r *BundleReader) CheckScopedVulnExemptions(s Shape) error {
	if s.DeliveryPolicy == nil || len(s.DeliveryPolicy.VulnGate.ScopedExemptions) == 0 {
		return nil
	}
	if r.Supports(BundleFeatureVulnScopedExemptions) && r.Supports(CapabilityEvaluatesScopedVulnExemptions) {
		return nil
	}
	return RefuseUnlessRollback(fmt.Errorf("this env declares scoped vulnerability exemptions, but this control plane does not advertise %q and %q; upgrade the control plane, or remove the scoped exemptions until it is (the findings they cover then count in the gate)", BundleFeatureVulnScopedExemptions, CapabilityEvaluatesScopedVulnExemptions))
}

// CapabilityEnforcesAnalyticsPrivacy is advertised beside the bundle features
// by a control plane whose ingest ENFORCES ShapeObservabilityPolicy.Analytics
// on every source of the env's telemetry (its gateway deletes identifiers and
// unlisted product properties under "aggregate", and product events under
// "off", before anything is stored), and that honours the same declaration
// sent from an env document (HostedEnvRef.DocumentObservability). Like
// [CapabilityEnforcesPromotionChecks] it is deliberately not in
// [BundleDocFeatures]: that list means "decodes" and is advertised verbatim
// on every pin bump, which would claim an enforcement the ingest does not
// perform. A control plane adds it by hand, in the change that enforces it.
const CapabilityEnforcesAnalyticsPrivacy = "enforces-analytics-privacy"

// CheckAnalyticsPrivacy refuses a shape declaring a product-analytics ceiling
// ("aggregate" or "off") to a reader that does not both decode and enforce
// it: one that decodes it alone would record a privacy guarantee its ingest
// never applies, and one that predates it would be sent the shape with the
// declaration stripped. A shape without one, and the nil reader (this
// forge's own machine ledger), always pass. Callers run it before anything is
// written, before LimitShape can strip the declaration.
func (r *BundleReader) CheckAnalyticsPrivacy(s Shape) error {
	if s.ObservabilityPolicy == nil || s.ObservabilityPolicy.Analytics == nil {
		return nil
	}
	if r.Supports(BundleFeatureAnalyticsPrivacy) && r.Supports(CapabilityEnforcesAnalyticsPrivacy) {
		return nil
	}
	return AnalyticsPrivacyUnenforcedError(s.ObservabilityPolicy.Analytics.Mode)
}

// AnalyticsPrivacyUnenforcedError is the refusal of a declared analytics mode
// to a control plane that does not enforce it, shared by the deploy and the
// env-document paths so both say the same thing.
func AnalyticsPrivacyUnenforcedError(mode string) error {
	return RefuseUnlessRollback(fmt.Errorf("this env declares observability.analytics.mode = %q, and this control plane does not enforce it at ingest "+
		"right now (it does not advertise %q and %q), so user ids and product properties would be stored anyway. "+
		"It offers this only while it can enforce it, so a retry may work. Otherwise upgrade the control plane, remove the mode, "+
		"or declare it on a control plane that enforces it",
		mode, BundleFeatureAnalyticsPrivacy, CapabilityEnforcesAnalyticsPrivacy))
}

// CheckLicenseGate refuses a shape whose delivery policy declares a license
// gate that is not off to a reader that does not judge it: one that does not
// advertise [BundleFeatureLicenseGate] and [CapabilityEnforcesLicenseGate]
// would record the policy (or, not decoding it, be sent none) and admit every
// promotion the gate refuses, and an audit gate would record nothing. No
// gate, an off one, and the nil reader (this forge's own machine ledger,
// whose promote forge judges) always pass. Callers run it before anything is
// written, and before [BundleReader.LimitShape] could strip the gate.
func (r *BundleReader) CheckLicenseGate(s Shape) error {
	if s.DeliveryPolicy == nil || s.DeliveryPolicy.LicenseGate == nil || s.DeliveryPolicy.LicenseGate.Mode == DeliveryOff {
		return nil
	}
	if r.Supports(BundleFeatureLicenseGate) && r.Supports(CapabilityEnforcesLicenseGate) {
		return nil
	}
	return RefuseUnlessRollback(fmt.Errorf("this env declares delivery_policy.license_gate, and this control plane does not judge it "+
		"right now (it does not advertise %q), so it would admit every promotion the gate refuses. It offers the gate only while "+
		"it can judge it, so a retry may work. Otherwise upgrade the control plane, or remove license_gate and run "+
		"`forge security scan` in CI for the same verdict until it is", CapabilityEnforcesLicenseGate))
}

// CheckImageSigning refuses a shape whose delivery policy ENFORCES signing
// with a customer key or keyless Sigstore AND opts in to the control plane's
// verification ([ShapeSigning.ControlPlaneVerifies]) to a reader that does
// not judge it: one that does not decode the opt-in and advertise
// [CapabilityEnforcesImageSigning] would record the policy and admit every
// promotion whose images it refuses (forge does not verify an env's images
// where a control plane is its ledger). A control that does not opt in is
// the declaration every control plane recorded before the opt-in existed,
// and passes as it always did. The org_kms key (the control plane's own
// bundle signature), an audit or off control, and the nil reader (this
// forge's own machine ledger, whose promote forge judges) always pass.
// Callers run it before anything is written.
func (r *BundleReader) CheckImageSigning(s Shape) error {
	if s.DeliveryPolicy == nil {
		return nil
	}
	sig := s.DeliveryPolicy.Signing
	if sig.Mode != DeliveryEnforce || !sig.VerifiedByControlPlane() {
		return nil
	}
	if r.Supports(BundleFeatureSigningControlPlaneVerifies) && r.Supports(CapabilityEnforcesImageSigning) {
		return nil
	}
	return RefuseUnlessRollback(fmt.Errorf("this env's delivery_policy.signing enforces a %s key with control_plane_verifies, and this control plane does not verify image signatures "+
		"(it does not advertise %q), so it would admit every promotion whose images do not verify. Upgrade the control plane, "+
		"or set signing's mode to \"audit\" until it is (forge still signs and attests each image at the cut)", sig.Key, CapabilityEnforcesImageSigning))
}

// CheckVerifierRegistryCredentials refuses a shape whose delivery policy
// declares signing.registry_credentials to a reader that does not read them:
// one that does not advertise [BundleFeatureSigningRegistryCredentials] (it
// would refuse the shape, or be sent it without them) and
// [CapabilityReadsVerifierRegistryCredentials] (it would record them and read
// the registry anonymously anyway), so every private image would be "could
// not verify". No credentials, and the nil reader (this forge's own machine
// ledger, whose promote reads the registry with the machine's docker
// credentials and ignores them), always pass. Callers run it before anything
// is written, and before [BundleReader.LimitShape] could strip them.
func (r *BundleReader) CheckVerifierRegistryCredentials(s Shape) error {
	if s.DeliveryPolicy == nil || len(s.DeliveryPolicy.Signing.Registries()) == 0 {
		return nil
	}
	missing := CapabilityReadsVerifierRegistryCredentials
	switch {
	case r.Supports(BundleFeatureSigningRegistryCredentials) && r.Supports(CapabilityReadsVerifierRegistryCredentials):
		return nil
	case r.Supports(CapabilityReadsVerifierRegistryCredentials):
		missing = BundleFeatureSigningRegistryCredentials
	}
	registries := make([]string, len(s.DeliveryPolicy.Signing.Registries()))
	for i, c := range s.DeliveryPolicy.Signing.Registries() {
		registries[i] = c.Registry
	}
	return RefuseUnlessRollback(fmt.Errorf("this env's delivery_policy.signing declares registry_credentials for %s, and this control plane's image signature "+
		"verifier does not read them (it does not advertise %q), so it would read those registries anonymously and could not verify a "+
		"private image there. Upgrade the control plane, or until it is, remove registry_credentials and make the images' signatures "+
		"readable without them: grant an anonymous read of each image's .sig and .att tags, or push the images to the platform registry",
		strings.Join(registries, ", "), missing))
}

// CheckIdentities refuses a shape with several identities to a reader that
// does not converge them: one that does not advertise
// [CapabilityConvergesSeveralIdentities] would record the shape and converge
// none of its identities (or, predating [BundleFeatureIdentities], be sent
// none at all), so every workload reading them would wait on Secrets nobody
// writes. A shape with one identity, and the nil reader (this forge's own
// machine ledger), always pass. Callers run it before anything is written.
func (r *BundleReader) CheckIdentities(s Shape) error {
	if len(s.Identities) == 0 || r.Supports(CapabilityConvergesSeveralIdentities) {
		return nil
	}
	names := make([]string, 0, len(s.Identities))
	for _, i := range s.Identities {
		names = append(names, i.Name)
	}
	return RefuseUnlessRollback(fmt.Errorf("this env declares %d managed identities (%s), and this control plane converges only one per env "+
		"(it does not advertise %q). Upgrade the control plane, or declare one identity in this env until it is",
		len(names), strings.Join(names, ", "), CapabilityConvergesSeveralIdentities))
}

// CheckIdentityClientApps refuses a shape whose hosted identity declares
// mobile apps (ShapeIdentity.ClientApps, or an application that names a
// LoginOriginWorkload) to a reader that does not both decode them
// ([BundleFeatureIdentityClientApps]) and converge them
// ([CapabilityConvergesIdentityClientApps]). A reader that decoded them
// without converging would record apps it never reports, and one that
// predates them would refuse the shape whole or, with the keys stripped, sign
// nobody in while the declaration read as satisfied: fail closed, naming the
// fix. A shape with no such app, and the nil reader (this forge's own machine
// ledger), always pass. Callers run it before anything is written.
func (r *BundleReader) CheckIdentityClientApps(s Shape) error {
	if r.Supports(BundleFeatureIdentityClientApps) && r.Supports(CapabilityConvergesIdentityClientApps) {
		return nil
	}
	var apps []string
	for _, i := range s.AllIdentities() {
		for _, a := range i.ClientApps {
			apps = append(apps, a.Name)
		}
		for _, a := range i.Applications {
			if a.LoginOriginWorkload != "" && len(i.ClientApps) == 0 {
				apps = append(apps, a.Name)
			}
		}
	}
	if len(apps) == 0 {
		return nil
	}
	missing := CapabilityConvergesIdentityClientApps
	if !r.Supports(BundleFeatureIdentityClientApps) {
		missing = BundleFeatureIdentityClientApps
	}
	return RefuseUnlessRollback(fmt.Errorf("this env's hosted identity signs in mobile app(s) %s, and this control plane cannot honour that "+
		"(it does not advertise %q), so the apps would be recorded without being converged or reported and nobody could tell. "+
		"Nothing was sent. Upgrade the control plane, or drop sign_in = True from the forge.ClientApp(s) of this env until it is",
		strings.Join(apps, ", "), missing))
}

// CheckIdentityUserIDFormat refuses a shape whose identity declares a
// UserIDFormat to a reader that does not both decode it
// ([BundleFeatureIdentityUserIDFormat]) and honour it
// ([CapabilityConvergesIdentityUserIDFormat]). Stripped or ignored, accounts
// would be created with the provider's ids while the declaration read as
// converged, and ids a second store cannot key would be minted for good: fail
// closed, naming the fix. A shape with none, and the nil reader (this forge's
// own machine ledger), always pass. Callers run it before anything is written.
func (r *BundleReader) CheckIdentityUserIDFormat(s Shape) error {
	if r.Supports(BundleFeatureIdentityUserIDFormat) && r.Supports(CapabilityConvergesIdentityUserIDFormat) {
		return nil
	}
	var names []string
	for _, i := range s.AllIdentities() {
		if i.UserIDFormat != "" {
			names = append(names, i.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	missing := CapabilityConvergesIdentityUserIDFormat
	if !r.Supports(BundleFeatureIdentityUserIDFormat) {
		missing = BundleFeatureIdentityUserIDFormat
	}
	return RefuseUnlessRollback(fmt.Errorf("this env's identity %s declares user_id_format, and this control plane cannot honour it "+
		"(it does not advertise %q), so accounts would be created with the identity provider's own ids. "+
		"Nothing was sent. Upgrade the control plane, or drop user_id_format until it is",
		strings.Join(names, ", "), missing))
}

func isAppleSocial(s ShapeIdentitySocial) bool { return s.Type == IdentitySocialApple }

// CheckIdentitySocialApple refuses a shape whose identity declares Sign in
// with Apple to a reader that does not both decode it
// ([BundleFeatureIdentitySocialApple]) and converge it
// ([CapabilityConvergesIdentitySocialApple]). Stripped, people would lose the
// button while the declaration read as converged: fail closed, naming the fix.
// A shape with none, and the nil reader (this forge's own machine ledger),
// always pass. Callers run it before anything is written.
func (r *BundleReader) CheckIdentitySocialApple(s Shape) error {
	if r.Supports(BundleFeatureIdentitySocialApple) && r.Supports(CapabilityConvergesIdentitySocialApple) {
		return nil
	}
	var names []string
	for _, i := range s.AllIdentities() {
		if slices.ContainsFunc(i.Social, isAppleSocial) {
			names = append(names, i.Name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	missing := CapabilityConvergesIdentitySocialApple
	if !r.Supports(BundleFeatureIdentitySocialApple) {
		missing = BundleFeatureIdentitySocialApple
	}
	return RefuseUnlessRollback(fmt.Errorf("this env's identity %s declares Sign in with Apple, and this control plane cannot set it up "+
		"(it does not advertise %q). Nothing was sent. Upgrade the control plane, or drop forge.IdentityApple until it is",
		strings.Join(names, ", "), missing))
}

// CheckNamedSiteAPIs refuses static sites that declare named same-origin
// APIs (sites names them) to a reader that does not serve them: one that
// does not advertise [CapabilityServesNamedSiteAPIs] would publish the site
// and answer every /_api/@<name> call with a 404. No such site, and the nil
// reader (this forge's own machine ledger), always pass. Callers run it
// before anything is written.
func (r *BundleReader) CheckNamedSiteAPIs(sites []string) error {
	if len(sites) == 0 || r.Supports(CapabilityServesNamedSiteAPIs) {
		return nil
	}
	return RefuseUnlessRollback(fmt.Errorf("static site %s declares named same-origin APIs (Frontend.apis, served at /_api/@<name>), and this control plane "+
		"does not serve them (it does not advertise %q), so every call to one would 404. Upgrade the control plane, or call those "+
		"backends by URL (a literal in runtime_config) until it is",
		strings.Join(sites, ", "), CapabilityServesNamedSiteAPIs))
}

// CheckClusterSiteAPIs refuses static sites that name a workload on the
// control plane's own cluster as a same-origin API (sites names them) to a
// reader that does not serve such routes for the caller's organization: one
// that does not advertise [CapabilityServesClusterSiteAPIs]. No such site, and
// the nil reader (this forge's own machine ledger), always pass. Callers run
// it before anything is written.
func (r *BundleReader) CheckClusterSiteAPIs(sites []string) error {
	if len(sites) == 0 || r.Supports(CapabilityServesClusterSiteAPIs) {
		return nil
	}
	return RefuseUnlessRollback(fmt.Errorf("static site %s names a workload on a cluster as a same-origin API (forge.ClusterWorkload in Frontend.apis), and this "+
		"control plane does not serve that for your organization (it does not advertise %q): it is for the platform's own environments, whose "+
		"cluster the control plane runs on. Bind the workload to forge.OnHosted {} and name it plainly, or call it by URL (a literal in runtime_config)",
		strings.Join(sites, ", "), CapabilityServesClusterSiteAPIs))
}

// CheckMarkdownNegotiation refuses static sites that ask for Markdown
// negotiation (sites names them) to a reader that does not negotiate: one
// that does not advertise [CapabilityServesMarkdownNegotiation] would serve
// HTML to every agent asking for Markdown. No such site, and the nil reader,
// always pass. Callers run it before anything is written.
func (r *BundleReader) CheckMarkdownNegotiation(sites []string) error {
	if len(sites) == 0 || r.Supports(CapabilityServesMarkdownNegotiation) {
		return nil
	}
	return RefuseUnlessRollback(fmt.Errorf("static site %s declares markdown_negotiation, and this control plane does not negotiate Markdown twins "+
		"(it does not advertise %q), so it would serve HTML to every request asking for text/markdown. Upgrade the control plane, "+
		"or remove markdown_negotiation until it is (the .md twins are still served at their own URLs)",
		strings.Join(sites, ", "), CapabilityServesMarkdownNegotiation))
}

// CheckEdgeLogOptOut refuses static sites whose env opted out of edge logs
// (sites names them) to a reader that does not honour the opt-out: one that
// does not advertise [CapabilityHonorsEdgeLogOptOut] might keep logging them.
// No such site, and the nil reader, always pass. Callers run it before
// anything is written.
func (r *BundleReader) CheckEdgeLogOptOut(sites []string) error {
	if len(sites) == 0 || r.Supports(CapabilityHonorsEdgeLogOptOut) {
		return nil
	}
	return RefuseUnlessRollback(fmt.Errorf("static site %s opts out of edge logs (ObservabilitySignals.edge = False, or observability disabled), and this "+
		"control plane does not honour that opt-out (it does not advertise %q). Upgrade the control plane, or remove the opt-out until it is",
		strings.Join(sites, ", "), CapabilityHonorsEdgeLogOptOut))
}

// CheckKeepAssetReleases refuses static sites that declare their asset
// retention depth (sites names them) to a reader that does not honour it:
// one that does not advertise [CapabilityHonorsKeepAssetReleases] would serve
// its own default depth instead. No such site, and the nil reader, always
// pass. Callers run it before anything is written.
func (r *BundleReader) CheckKeepAssetReleases(sites []string) error {
	if len(sites) == 0 || r.Supports(CapabilityHonorsKeepAssetReleases) {
		return nil
	}
	return RefuseUnlessRollback(fmt.Errorf("static site %s declares keep_asset_releases (forge.OnHosted), and this control plane does not honour a declared asset "+
		"retention depth (it does not advertise %q), so it would serve its own default instead. Upgrade the control plane, or remove "+
		"keep_asset_releases until it is (the platform keeps serving previous releases' assets at its default depth)",
		strings.Join(sites, ", "), CapabilityHonorsKeepAssetReleases))
}

// CheckAutoscaledWorkloads refuses hosted workloads that declare autoscale
// (workloads names them) to a reader that does not apply it: one that does
// not advertise [CapabilityAutoscalesWorkloads] would run each at one replica
// and never scale it. One error per workload, joined. No such workload, and
// the nil reader (this forge's own machine ledger), always pass. Callers run
// it before anything is written.
func (r *BundleReader) CheckAutoscaledWorkloads(workloads []string) error {
	if len(workloads) == 0 || r.Supports(CapabilityAutoscalesWorkloads) {
		return nil
	}
	errs := make([]error, 0, len(workloads))
	for _, name := range workloads {
		errs = append(errs, fmt.Errorf("workload %q declares autoscale, but this control plane does not apply HorizontalPodAutoscalers yet "+
			"(it does not advertise %q); set replicas instead until it is upgraded", name, CapabilityAutoscalesWorkloads))
	}
	return errors.Join(errs...)
}

// CheckScratchVolumes refuses hosted workloads that mount an emptyDir
// (workloads names them) to a reader that does not admit one: one that does
// not advertise [CapabilityMountsScratchVolumes] would refuse each at
// admission after the release is recorded. One error per workload, joined.
// No such workload, and the nil reader (this forge's own machine ledger),
// always pass. Callers run it before anything is written.
func (r *BundleReader) CheckScratchVolumes(workloads []string) error {
	if len(workloads) == 0 || r.Supports(CapabilityMountsScratchVolumes) {
		return nil
	}
	errs := make([]error, 0, len(workloads))
	for _, name := range workloads {
		errs = append(errs, fmt.Errorf("workload %q mounts an emptyDir volume, but this control plane does not admit hosted scratch volumes yet "+
			"(it does not advertise %q); remove the volume (the app then has no writable path but /tmp) until it is upgraded", name, CapabilityMountsScratchVolumes))
	}
	return errors.Join(errs...)
}

// CheckJobBackoffLimits refuses hosted jobs that declare a backoffLimit (jobs
// names them) to a reader that does not take one: one that does not advertise
// [CapabilityJobBackoffLimit] would record the release and then refuse to
// converge the env. One error per job, joined. No such job, and the nil reader
// (this forge's own machine ledger), always pass. Callers run it before
// anything is written.
func (r *BundleReader) CheckJobBackoffLimits(jobs []string) error {
	if len(jobs) == 0 || r.Supports(CapabilityJobBackoffLimit) {
		return nil
	}
	errs := make([]error, 0, len(jobs))
	for _, name := range jobs {
		errs = append(errs, fmt.Errorf("job %q declares backoffLimit, but this control plane does not take it for hosted jobs yet "+
			"(it does not advertise %q); remove backoffLimit until it is upgraded", name, CapabilityJobBackoffLimit))
	}
	return errors.Join(errs...)
}

// CheckEnvironmentSleep refuses a declared env sleep (Bundle.sleep) to a
// reader that does not sleep environments: one that does not advertise
// [CapabilitySleepsEnvironments] would store the setting and keep the env
// running. An env that declares none, and the nil reader (this forge's own
// machine ledger), always pass. Callers run it before anything is written.
func (r *BundleReader) CheckEnvironmentSleep(env string, declared bool) error {
	if !declared || r.Supports(CapabilitySleepsEnvironments) {
		return nil
	}
	return fmt.Errorf("env %q declares sleep, but this control plane does not sleep environments here yet "+
		"(it does not advertise %q: it predates env sleep, or sleep is not switched on for your organization). "+
		"Remove sleep from deploy/kcl/%s/main.k until it does; the env keeps running meanwhile", env, CapabilitySleepsEnvironments, env)
}

// CheckManagedEmails refuses hosted mail senders (emails names them) to a
// reader that does not deliver them: one that does not advertise
// [CapabilityManagesEmail] would refuse the ManagedEmail kind, or start every
// workload reading one with its mail settings empty. No such sender, and the
// nil reader (this forge's own machine ledger), always pass. Callers run it
// before anything is written.
func (r *BundleReader) CheckManagedEmails(emails []string) error {
	if len(emails) == 0 || r.Supports(CapabilityManagesEmail) {
		return nil
	}
	return fmt.Errorf("forge.Email %s is on forge.OnHosted, and this control plane does not deliver hosted email yet "+
		"(it does not advertise %q). Upgrade the control plane, or until it is, remove the hosted Email from this env "+
		"(a hosted identity still sends its own mail from the platform's domain without one)",
		strings.Join(emails, ", "), CapabilityManagesEmail)
}

// CheckSMTPSubmissionEgress refuses hosted workloads that send through their
// own SMTP server (workloads names them) to a reader that does not open that
// egress: one that does not advertise [CapabilityOpensSMTPSubmissionEgress]
// would start each with no route to its server. No such workload, and the
// nil reader (this forge's own machine ledger), always pass. Callers run it
// before anything is written.
func (r *BundleReader) CheckSMTPSubmissionEgress(workloads []string) error {
	if len(workloads) == 0 || r.Supports(CapabilityOpensSMTPSubmissionEgress) {
		return nil
	}
	return fmt.Errorf("workload %s sends mail through your own SMTP server (a forge.Email on forge.EmailOnSMTP), and this control plane "+
		"does not open SMTP egress for a hosted workload yet (it does not advertise %q), so every send would fail to connect. Upgrade the "+
		"control plane, or until it is, bind the Email to forge.OnHosted {} in this env (Reliant delivers it), or send through your "+
		"provider's HTTP API", strings.Join(workloads, ", "), CapabilityOpensSMTPSubmissionEgress)
}

// CheckKeyValueStores refuses hosted key-value stores (stores names them) to
// a reader that does not run them: one that does not advertise
// [CapabilityManagesKeyValueStores] would refuse the ManagedKeyValueStore
// kind, or prune a keyValueStoreRef and start every workload reading one with
// its connection settings empty. No such store, and the nil reader (this
// forge's own machine ledger), always pass. Callers run it before anything is
// written.
func (r *BundleReader) CheckKeyValueStores(stores []string) error {
	if len(stores) == 0 || r.Supports(CapabilityManagesKeyValueStores) {
		return nil
	}
	return fmt.Errorf("forge.KeyValueStore %s is on forge.OnHosted, and this control plane does not run hosted key-value stores yet "+
		"(it does not advertise %q). Upgrade the control plane, or until it is, bind the store in this env to "+
		"forge.KeyValueStoreExternal {url = forge.ManagedSecret {name = ...}} (a store you buy)",
		strings.Join(stores, ", "), CapabilityManagesKeyValueStores)
}

// identityOutputLoginPolicy is the identity output the sign-in feature added.
const identityOutputLoginPolicy = "login_policy"

// withoutLoginPolicyOutput returns cs with every login_policy mapping and
// omission removed. A copy when anything is removed: cs is not modified.
func withoutLoginPolicyOutput(cs []ShapeIdentityConsumer) []ShapeIdentityConsumer {
	names := func(c ShapeIdentityConsumer) bool {
		_, mapped := c.Fields[identityOutputLoginPolicy]
		return mapped || slices.Contains(c.Omit, identityOutputLoginPolicy)
	}
	if !slices.ContainsFunc(cs, names) {
		return cs
	}
	out := slices.Clone(cs)
	for i, c := range out {
		if !names(c) {
			continue
		}
		if _, mapped := c.Fields[identityOutputLoginPolicy]; mapped {
			fields := maps.Clone(c.Fields)
			delete(fields, identityOutputLoginPolicy)
			if len(fields) == 0 {
				fields = nil
			}
			out[i].Fields = fields
		}
		if slices.Contains(c.Omit, identityOutputLoginPolicy) {
			omit := slices.DeleteFunc(slices.Clone(c.Omit), func(o string) bool { return o == identityOutputLoginPolicy })
			if len(omit) == 0 {
				omit = nil
			}
			out[i].Omit = omit
		}
	}
	return out
}

// withoutProductFunnels returns ts without the funnels counted by "visitor"
// or "person", dropping an entry left declaring nothing. A copy when anything
// is removed: ts is not modified.
func withoutProductFunnels(ts []ShapeFrontendTelemetry) []ShapeFrontendTelemetry {
	product := func(f ShapeFunnel) bool { return f.By == FunnelByVisitor || f.By == FunnelByPerson }
	if !slices.ContainsFunc(ts, func(t ShapeFrontendTelemetry) bool { return slices.ContainsFunc(t.Funnels, product) }) {
		return ts
	}
	var out []ShapeFrontendTelemetry
	for _, t := range ts {
		t.Funnels = slices.DeleteFunc(slices.Clone(t.Funnels), product)
		if len(t.Funnels) == 0 {
			t.Funnels = nil
		}
		if !t.IsDefault() {
			out = append(out, t)
		}
	}
	return out
}

// withoutChangePreviewURLs returns cs with every change's PreviewURL cleared.
// A copy when any change declares one: cs is not modified.
// withoutChangePrompts is cs with every change's Prompts dropped, cloned
// only when one has any.
func withoutChangePrompts(cs map[string]ShapeChange) map[string]ShapeChange {
	var out map[string]ShapeChange
	for key, c := range cs {
		if c.Prompts == nil {
			continue
		}
		if out == nil {
			out = maps.Clone(cs)
		}
		c.Prompts = nil
		out[key] = c
	}
	if out == nil {
		return cs
	}
	return out
}

func withoutChangePreviewURLs(cs map[string]ShapeChange) map[string]ShapeChange {
	var out map[string]ShapeChange
	for key, c := range cs {
		if c.PreviewURL == "" {
			continue
		}
		if out == nil {
			out = maps.Clone(cs)
		}
		c.PreviewURL = ""
		out[key] = c
	}
	if out == nil {
		return cs
	}
	return out
}

// withoutChangePublicTrue is cs with `public: true` dropped, cloned only when
// a change says it: absent means the same. `public: false` is NEVER dropped,
// because absent would publish the change. A reader that cannot decode it
// refuses the shape, so a path that skipped CheckPrivateChanges fails there.
func withoutChangePublicTrue(cs map[string]ShapeChange) map[string]ShapeChange {
	var out map[string]ShapeChange
	for key, c := range cs {
		if c.Public == nil || !*c.Public {
			continue
		}
		if out == nil {
			out = maps.Clone(cs)
		}
		c.Public = nil
		out[key] = c
	}
	if out == nil {
		return cs
	}
	return out
}

// platformMinted reports a generated secret the control plane mints on an
// approved credential request ([BundleFeatureAccessTokenSecrets]).
func platformMinted(g ShapeGeneratedSecret) bool { return secretgen.Kind(g.Kind).PlatformMinted() }
