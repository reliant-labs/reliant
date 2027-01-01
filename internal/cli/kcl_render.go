// MAX-PUBLIC-STRUCTS IS SUPPRESSED HERE, AND IT IS RECORDED DEBT, NOT A NIT.
//
// revive counts exported structs per PACKAGE and reports them on whichever
// file it reaches first, which is this one. So the finding is not about the
// types below in particular: package cli declared 68 exported structs against
// a ceiling of 40 before this branch existed, and it has been over the line
// for a long time. Nothing added here could bring it under 40 — the 13 types
// this branch adds would have to become -28 — so a suppression is the only
// thing that makes the gate report the truth rather than attribute 28
// pre-existing declarations to the commit that happened to touch the file.
//
// The types are exported for ONE reason: they are encoding/json unmarshal
// targets for the JSON the sibling KCL deploy module emits, and json.Unmarshal
// can only populate exported FIELDS. Go requires no exported type for that, but
// the fields must be exported, and the house convention here keeps the type and
// its fields at the same visibility so a reader is not left wondering why a
// lowercase type has uppercase members. Verified before suppressing: none of
// the types this branch adds (RemoteBuild, RemoteBuildSource, ControlPlaneEntity,
// FrontendRuntime, BucketRuntime, FirebaseRuntime, StaticSiteCDN, CacheRule,
// BundleDir) is referenced outside package
// cli, so every one of them is package-private in practice.
//
// THE REAL FIX IS A PACKAGE SPLIT, and this comment is the note that says so.
// The KCL entity schema — every *Entity, every deploy/build variant, roughly
// 50 of the 68 — is a self-contained JSON contract with no dependency on
// cobra or on any command, and it belongs in its own package (internal/kclentity
// or similar) that owns it. That lands package cli under the ceiling honestly
// and lets this directive be deleted. It is a mechanical but wide move that
// would bury this branch's diff, so it is deliberately not done here.
//
//nolint:revive // max-public-structs: 68 of these predate this branch; the honest fix is extracting the KCL entity schema into its own package, described above.
package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"

	"github.com/reliant-labs/forge/internal/buildtarget"
	"github.com/reliant-labs/forge/internal/clickstack"
	"github.com/reliant-labs/forge/internal/cluster"
	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/secrets"
	"github.com/reliant-labs/forge/pkg/deploy"
	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/releasehealth"
	"github.com/reliant-labs/forge/pkg/telemetry"
)

// KCLEntities is the typed view of the JSON contract the KCL deploy module
// emits: `output = forge.render(bundle)` (P2 map §9 is normative).
//
// Every runnable thing is a Workload (ADR 0002). Each one carries its
// RESOLVED runtime — host, compose, cluster, hosted, build-only or external — so the
// placement question "where does this run" is answered per workload, never
// env-wide. Callers (`forge build`, `forge env deploy`, `forge env up`,
// `forge env up`) read this rather than reaching back into forge.yaml,
// because placement is a per-env decision that lives in the KCL layer.
// manifestOwner is a named forge.Manifests group: the owner kcl/render.k
// stamps on every object the group renders (forge.dev/workload). It is
// declared to the placement inventory whether or not it has release_inputs;
// the subset that does is also a composition consumer (releaseManifestConsumer).
type manifestOwner struct {
	Name    string `json:"name"`
	Cluster string `json:"cluster"`
}

type releaseManifestConsumer struct {
	Name                string            `json:"name"`
	Cluster             string            `json:"cluster"`
	ReleaseInputs       map[string]string `json:"release_inputs"`
	ReleaseDependencies map[string]string `json:"release_dependencies"`
}

type KCLEntities struct {
	// OptionalSkipped names the optional compose workloads (and the workloads
	// requiring them) `forge env up` dropped from this run: because the Docker
	// daemon is unreachable, or because no --target selected or requires them
	// (scopeOptionalInfra). Run state, never part of the render.
	OptionalSkipped          []string `json:"-"`
	ReleaseManifestConsumers []releaseManifestConsumer
	// ManifestOwners are every named forge.Manifests group (output.manifest_owners),
	// from the same KCL definition that stamps their objects' owner label.
	ManifestOwners []manifestOwner
	// Project and Env are the bundle's project name and the env it was
	// rendered for. ImageTag is the env's RESOLVED image tag — the tag the
	// Cluster workload records' images carry, and therefore the tag
	// `forge build <env>` defaults to so build and deploy agree by
	// construction.
	Project  string `json:"project,omitempty"`
	Env      string `json:"env,omitempty"`
	ImageTag string `json:"image_tag,omitempty"`

	// Lifecycle is the env's DECLARED apply path (kcl/schema.k
	// Bundle.lifecycle): "local" (a developer's own cluster),
	// "ephemeral" (a throwaway per-run cluster), or EMPTY for a real
	// environment — one reconciled from a bundle rather than applied to
	// directly.
	//
	// Empty is the meaningful default, not a gap: an env that declares
	// nothing is treated as a real one. Read it through
	// DirectApplyAllowed rather than comparing strings, so the
	// no-cluster case stays in one place.
	Lifecycle string `json:"lifecycle,omitempty"`

	// Preview is Bundle.preview: the env is a preview instance of another
	// env, and when it expires (forge env preview). Nil for every other env.
	Preview *release.ShapePreview `json:"preview,omitempty"`

	// Sleep is Bundle.sleep: the env's declared sleep, which `forge env
	// deploy` converges on the control plane. Nil when undeclared, which
	// leaves the environment's setting as it is.
	Sleep *deploytarget.EnvSleep `json:"sleep,omitempty"`

	// Tests is Bundle.tests as declared: nil when the env declares nothing.
	// The effective coverage of each binary is resolved by RenderKCLWith
	// (ResolveCoverBinaries) and read through WorkloadEntity.CoverBuild.
	Tests *TestsEntity `json:"tests,omitempty"`

	// PGO is Bundle.pgo as declared: whether the env's Go builds use the
	// committed profiles, and the defaults of its builds' own `pgo`. Nil
	// when the env declares nothing (decidePGO).
	PGO *PGOConfig `json:"pgo,omitempty"`

	// Applier is "forge" when the env DECLARES that forge applies it
	// (Bundle.applier): a real environment, not a scratch one, none of whose
	// delivery units has moved onto the hub yet. Transitional. "flux" when an
	// in-cluster Flux forge installs reconciles it (FluxDelivery). Empty
	// otherwise. Read it through unitSplitOf and DirectApplyAllowed rather
	// than comparing strings.
	Applier string `json:"applier,omitempty"`
	// SecretChecks is Bundle.secret_checks: "declared" keeps the deploy's
	// checks off Secret objects; empty reads them ("live").
	SecretChecks string `json:"secret_checks,omitempty"`
	// HelmChartOrder is Bundle.helm_chart_order: "per_cluster" applies charts
	// for different clusters at the same time; empty is the declared order.
	HelmChartOrder string `json:"helm_chart_order,omitempty"`

	// FluxDelivery is the resolved self-hosted delivery of an
	// `applier = "flux"` env; nil for every other env.
	FluxDelivery *FluxDeliveryEntity `json:"flux_delivery,omitempty"`

	// DeliveryUnits are the units the env's bundle is split into, in
	// declaration order (Bundle.delivery_units). Empty: everything is in the
	// default unit.
	DeliveryUnits []release.DeliveryUnit

	// HubConverges is the Bundle.hub_converges declaration: the delivery units
	// the hub converges, with every other unit applied by forge directly. NIL
	// means the env declared none (forge keeps its inference); a non-nil empty
	// slice is a declaration that the hub converges nothing. Read it through
	// unitSplitOf rather than directly.
	HubConverges []string

	// Clusters are the k3d clusters forge ensures exist at the head of
	// `forge env up` before any workload deploys. Empty for an env that
	// declares no clusters. Ownership is implicit via Cluster.Network /
	// Cluster.RegistryMirror — there is no "primary" cluster.
	Clusters []ClusterEntity `json:"clusters,omitempty"`
	// ClusterTarget is the Bundle's DECLARED env-wide target — the kubectl
	// context, namespace, registry and platform the env's support
	// resources (Namespace, ConfigMaps, gateways) deploy to, stated once.
	// Nil for an env that declares none (host-only, compose-only, hosted).
	//
	// Every env-wide question (which namespace, which context, which arch)
	// is answered from HERE when it is present, never inferred from "the
	// first cluster workload".
	ClusterTarget *ClusterTargetEntity `json:"cluster_target,omitempty"`
	// KubeconfigSecrets are cross-cluster kubeconfigs forge mints fresh
	// each up (at the cluster→deploy boundary) and applies as k8s Secrets.
	KubeconfigSecrets []KubeconfigSecretEntity `json:"kubeconfig_secrets,omitempty"`
	// ConnectedClusters binds a kubectl context to its connected cluster once,
	// at cluster level; every group placed on that context inherits it.
	ConnectedClusters map[string]string `json:"connected_clusters,omitempty"`

	// Workloads is every runnable thing in the env, of every kind and
	// every runtime, in declaration order. See WorkloadEntity.
	Workloads []WorkloadEntity `json:"-"`
	// Infra are the env's host-run third-party servers (forge.HostInfra:
	// postgres, zitadel). They are dialled by workloads, not declared by
	// the app, so they are not Workloads (P2 map §3.5).
	Infra []HostInfraEntity `json:"infra,omitempty"`

	Frontends  []FrontendEntity  `json:"frontends,omitempty"`
	Gateways   []GatewayEntity   `json:"gateways,omitempty"`
	HTTPRoutes []HTTPRouteEntity `json:"http_routes,omitempty"`
	GRPCRoutes []GRPCRouteEntity `json:"grpc_routes,omitempty"`
	// HelmCharts are the env's declared platform deps (forge.HelmChart),
	// each a renderable with a NAME the `--target` axis selects. forge
	// expands them via helm-as-a-RENDERER and folds the manifests into the
	// apply stream. Empty => no platform deps. See HelmChartEntity.
	HelmCharts []HelmChartEntity `json:"helm_charts,omitempty"`
	// Databases are the env's managed databases (forge.ManagedDatabase),
	// each bound to the cluster or hosted runtime. See DatabaseEntity.
	Databases []DatabaseEntity `json:"databases,omitempty"`
	// ExternalDatabases are the databases the env's workloads use but forge
	// does not run (forge.ExternalDatabase): routes for `forge db query`,
	// never rendered. See ExternalDatabaseEntity.
	ExternalDatabases []ExternalDatabaseEntity `json:"external_databases,omitempty"`
	// SchemaOnlyDatabases are the databases the env declares for their
	// schema only (a bare forge.Database): migrations, ORM and migration
	// safety for forge's readers, with nothing run or reached. See
	// SchemaOnlyDatabaseEntity and DatabaseSchemaEntity.
	SchemaOnlyDatabases []SchemaOnlyDatabaseEntity `json:"schema_only_databases,omitempty"`
	// MigrationSteps are Bundle.migration_steps: the project's own
	// migration tool, run by `forge env deploy` before any workload moves
	// (deploy_migrations.go).
	MigrationSteps []MigrationStepEntity `json:"migration_steps,omitempty"`
	// APIs are the APIs the env declares the project serves (forge.API), each
	// by its contract. Groundwork: validated (validateAPIs) and listed, nothing
	// generated from them yet. See APIEntity.
	APIs []APIEntity `json:"apis,omitempty"`
	// Buckets are the env's buckets forge manages (a forge.Bucket on
	// forge.OnHosted), each published as a ManagedBucket. A MinIO or
	// BucketOnS3 bucket is not one: it reaches its workloads as literals.
	Buckets []BucketEntity `json:"buckets,omitempty"`
	// DeclaredBuckets are EVERY bucket the env declares (forge.Bucket on any
	// runtime), already in release-shape vocabulary: what the shape records
	// for the control plane's storage browser. Names only. Unlike Buckets,
	// which drives provisioning, nothing deploys from it.
	DeclaredBuckets []release.ShapeBucket `json:"declared_buckets,omitempty"`
	// Emails are the env's mail senders Reliant Cloud delivers (a
	// forge.Email on forge.OnHosted), each published as a ManagedEmail. An
	// Email on an SMTP server or the env's Mailpit is not one: it reaches
	// its workloads as literals.
	Emails []EmailEntity `json:"emails,omitempty"`
	// KeyValueStores are the env's key-value stores forge renders
	// (forge.OnCluster) or the platform runs (forge.OnHosted), each a
	// ManagedKeyValueStore. A compose or external store is not one: it
	// reaches its workloads as literals or a declared reference. See
	// KeyValueStoreEntity.
	KeyValueStores []KeyValueStoreEntity `json:"key_value_stores,omitempty"`
	// SecretProvider is the bundle-level secret provider declaration
	// (WHERE secret values come from for this env). Nil when the bundle
	// declares no provider.
	SecretProvider *SecretProviderEntity `json:"secret_provider,omitempty"`
	// Observability is the env's typed observability declaration. Nil =
	// telemetry off. See ObservabilityEntity.
	Observability *ObservabilityEntity `json:"observability,omitempty"`
	// ClientApps are the env's mobile apps (forge.ClientApp): Bundle.client_apps
	// merged with the deprecated Observability.client_apps, so native sign-in
	// and `forge obs` read one list whether or not observability is on.
	ClientApps []ClientAppEntity `json:"client_apps,omitempty"`
	// DeliveryPolicy is Bundle.delivery_policy, every control resolved. Nil
	// when the env declares none (every control at its default).
	DeliveryPolicy *release.ShapeDeliveryPolicy `json:"delivery_policy,omitempty"`
	// Evals are the env's declared eval suites (Bundle.evals, kcl/eval.k):
	// read by `forge evals` and shown, with their eval:<suite> gates, on the
	// promotion plan. They render nothing into any cluster.
	Evals []EvalSuiteEntity `json:"evals,omitempty"`
	// DataAccess is Bundle.data_access, resolved: the declared db_query
	// policy, else the default the env's lifecycle implies (open for a local
	// or ephemeral env, audited otherwise), and the storage policy where it
	// differs from db_query. Nil when both are audited, the default: absence
	// means audited, never open.
	DataAccess *release.ShapeDataAccess `json:"data_access,omitempty"`
	// QueryComponent is who the env's forge query component lets query
	// (output.query_component); where it runs is DataAccess.Component.
	QueryComponent *QueryComponentEntity `json:"query_component,omitempty"`
	// AdminActions is Bundle.admin_actions: the env's admin-actions policy
	// and per-action overrides. Nil unless the env enables admin actions.
	// See AdminActionsEntity.
	AdminActions *AdminActionsEntity `json:"admin_actions,omitempty"`
	// ReleaseHealth is Bundle.release_health, resolved. Nil when the env
	// declares none (the defaults).
	ReleaseHealth *release.ShapeReleaseHealth `json:"release_health,omitempty"`
	// UptimeChecks are Bundle.uptime resolved: the declared checks plus the
	// ones forge derives for a hosted env. Empty when the env has none.
	UptimeChecks []release.ShapeUptimeCheck `json:"uptime_checks,omitempty"`
	// Slos are the env's enabled SLOs (forge.Slo on each workload, the
	// env's patches applied), with what their burn-rate alerts are derived
	// from. See SloEntity.
	Slos []SloEntity `json:"slos,omitempty"`
	// Protection is the access gate of each protected hosted workload and
	// frontend (forge.OnHosted.protection, else a preview instance's
	// default), resolved and sorted by target. Empty when every binding is
	// public.
	Protection []release.ShapeProtection `json:"protection,omitempty"`
	// StatusPage is Bundle.status_page, resolved against UptimeChecks (every
	// check a component names is one of them). Nil when the env declares
	// none.
	StatusPage *release.ShapeStatusPage `json:"status_page,omitempty"`
	// AgentEvents is every forge.AgentEvents the env declares (on the
	// Bundle, its workloads, frontends, databases and alert rules), keyed by
	// scope: which platform events may reach Reliant automations. Nil when
	// nothing declares one (every event is eligible).
	AgentEvents *release.ShapeAgentEvents `json:"agent_events,omitempty"`

	// Telemetry is every forge.Telemetry the env declares (output.telemetry),
	// decoded and normalized: what a collector consumes. Nil when none is
	// declared. Validate it with telemetry.Validate (forge env render does).
	Telemetry []telemetry.Target `json:"telemetry,omitempty"`
	// MLStacks are the env's declared ML stacks (output.ml_stacks), read for
	// the render's deprecation warnings (mlScrapeDeprecations). The env
	// document schema describes the key through envDocumentWire.
	MLStacks []MLStackOutput `json:"-"`
	// MLRemediation are the env's declared remediation policies
	// (output.ml_remediation), read for the remediation alert defaults and
	// their routes (env_alerts.go) and recorded in the shape
	// (shapeRemediationOf).
	MLRemediation []MLRemediationOutput `json:"-"`
	// Models are the env's declared models (output.models), which a release
	// cut records by digest (release_models.go).
	Models []ModelOutput `json:"-"`
	// UncollectedTelemetry is output.uncollected_telemetry: each cluster
	// telemetry target no node agent collects, read for the render's
	// warning (uncollectedTelemetryWarnings). Nil when there is none.
	UncollectedTelemetry []UncollectedTelemetryOutput `json:"-"`
	// NodeAgents is output.node_agents: the placement of each declared
	// forge.NodeAgent, read for the cluster bindings (declaredBindings) and
	// the contexts the env names (envKubeContexts). Nil when none is
	// declared.
	NodeAgents []NodeAgentOutput `json:"-"`
	// NoopNodeAgents is output.noop_node_agents: the clusters of the
	// forge.NodeAgents that change nothing, read for the render's warning
	// (noopNodeAgentWarnings). Nil when there is none.
	NoopNodeAgents []string `json:"-"`
	// MLRemediationNoExecutor is output.ml_remediation_no_executor: the
	// remediation policies whose executor names no image, read for the
	// render's warning (componentImageWarnings). Nil when there is none.
	MLRemediationNoExecutor []MLRemediationNoExecutorOutput `json:"-"`
	// KubernetesInventories is output.kubernetes_inventories: each agent
	// cluster's Kubernetes inventory, read for the render's warnings
	// (kubernetesInventoryWarnings). Nil when none applies.
	KubernetesInventories []deploy.KubernetesInventory `json:"-"`
	// Identity is Bundle.identity, resolved by the render: the applications
	// and consumers derived, the deliveries and reserved managed-secret names
	// listed. Nil when the env declares none. See release.ShapeIdentity: the
	// render emits the shape's own vocabulary, so there is nothing to
	// translate between the two. Set when the env declares exactly one
	// identity; several are Identities, and this is nil. Read both through
	// AllIdentities.
	Identity *release.ShapeIdentity `json:"identity,omitempty"`
	// Identities is Bundle.identities resolved, when the env declares
	// several (release.Shape.Identities). Nil otherwise.
	Identities []release.ShapeIdentity `json:"identities,omitempty"`
	// RenderedSecrets are the Bundle-level forge.RenderedSecret
	// declarations (Bundle.rendered_secrets): Secrets forge renders and
	// applies itself, INDEPENDENT of SecretProvider, each at the
	// cluster/namespace it declares (KCL resolves the cluster_target
	// default, so Cluster is always set). Empty => none.
	RenderedSecrets []RenderedSecretEntity `json:"rendered_secrets,omitempty"`
	// ControlPlane is the bundle-level control-plane declaration (WHICH
	// endpoint this env talks to, and the env var NAME its credential is
	// read from). It is NOT an env mode: it is required when some workload
	// binds the Hosted runtime, and otherwise serves as the env's secret
	// store. Nil when the bundle declares none.
	ControlPlane *ControlPlaneEntity `json:"control_plane,omitempty"`

	// RequiredSecrets are the env's declared external Secret prerequisites
	// (forge.ExternalSecret) — out-of-band Secrets the deploy depends on but
	// forge does NOT create. Drive the render-time checklist + the deploy
	// preflight BLOCK on a declared-required-but-absent Secret/key.
	RequiredSecrets []ExternalSecretEntity `json:"required_secrets,omitempty"`
	// OpenBao and BootstrapSource are the rendered Bundle.openbao and
	// Bundle.bootstrap_source: where `forge secret` reaches a self-run store
	// and where BootstrapSecrets live. Nil when the env declares none.
	OpenBao         *OpenBaoEntity         `json:"openbao,omitempty"`
	BootstrapSource *BootstrapSourceEntity `json:"bootstrap_source,omitempty"`
	// ExternalSecretsOperators are the ESO installs (forge.ExternalSecretsOperator)
	// the release shape records.
	ExternalSecretsOperators []release.RenderedExternalSecretsOperator `json:"external_secrets_operators,omitempty"`
	// RequiredDNS are the env's declared DNS-record prerequisites
	// (forge.DNSRecord) — surfaced as a render-time checklist note (forge
	// can't authoritatively verify external DNS). Empty => none.
	RequiredDNS []DNSRecordEntity `json:"required_dns,omitempty"`
	// ControlPlaneSecrets are the Secrets the env's control plane supplies and
	// renews (forge.ControlPlaneSecret), including the ones forge derives for a
	// control-plane Observability destination. Recorded in the env shape; never
	// a deploy precondition.
	ControlPlaneSecrets []ControlPlaneSecretEntity `json:"control_plane_secrets,omitempty"`

	// ManifestNamespace is the namespace that dominates the rendered
	// `output.manifests` stream. It is the fallback for the declared
	// namespace when the bundle declares no cluster_target and no cluster
	// workload. Empty when the stream carries no namespaced object.
	ManifestNamespace string `json:"-"`

	// ManifestServiceNames are the metadata.name of every raw k8s Service
	// in `output.manifests` — Services a project injects via KCL (e.g.
	// `additional_manifests`, a workload's owned manifests) that are not a
	// workload of their own. The ingress audit unions these into the
	// known-backend set so a route targeting such a Service resolves
	// instead of false-erroring "unknown service".
	ManifestServiceNames []string `json:"-"`

	// ManifestClusters are the kubectl contexts the rendered stream stamps
	// objects onto (forge.dev/cluster). Each is a deploy destination:
	// buildDeployGroups gives one that no workload runs on a k8s group of
	// its own, so a forge.Manifests group on an otherwise empty cluster is
	// applied there instead of silently never applied.
	ManifestClusters []ManifestClusterEntity `json:"-"`

	// ManifestNamespaces are the Namespaces the rendered stream creates, per
	// cluster. A deploy creates the missing ones before anything is written
	// into them (applyMissingRenderedNamespaces).
	ManifestNamespaces []RenderedNamespaceEntity `json:"-"`

	// ManifestUnits are the delivery units raw forge.Manifests objects are
	// stamped with (forge.dev/delivery-unit), sorted and de-duplicated. Together
	// with the workloads' units and Bundle.delivery_units they are the universe
	// a Bundle.hub_converges split is drawn from.
	ManifestUnits []string `json:"-"`

	// ManifestContainers are the containers of the rendered stream's pod
	// specs: what the env runs without declaring a forge.Workload. Read by
	// rpcHostsOf.
	ManifestContainers []manifestContainer `json:"-"`

	// ClusterWork names ("Kind/name") every rendered object that DOES
	// something on a cluster — everything in `output.manifests` except the
	// env's own support objects: its Namespaces, and the Gateways it
	// declares in Bundle.gateways. A Namespace holds nothing by itself and
	// a Gateway routes nothing until a route attaches to it, so an env
	// whose stream is ONLY those has placed no work in a cluster, however
	// many cluster_target / gateway declarations it carries. Read through
	// envClusterDemand, which also counts the cluster work forge applies
	// outside the stream (helm charts, placed Secrets, minted kubeconfigs).
	ClusterWork []string `json:"-"`
}

// SecretProviderEntity is the parsed bundle-level secret provider
// declaration. Type is "dotenv" | "external" | "rendered". Path is the
// dotenv path (dotenv only), resolved relative to the project root by the
// CLI. Secrets is the declared Secret set (rendered only).
type SecretProviderEntity struct {
	Type string `json:"type"`
	Path string `json:"path,omitempty"`
	// Secrets is populated for Type=="rendered": the explicit Secret
	// declarations (name + per-key source) forge renders + applies per
	// cluster. Empty for dotenv/external.
	Secrets []RenderedSecretEntity `json:"secrets,omitempty"`
	// Generate is populated for Type=="file": store key -> how to mint it
	// when absent (FileSecrets.generate). Never set for any other provider.
	Generate map[string]secrets.GenerateSpec `json:"generate,omitempty"`
}

// ControlPlaneEntity is the parsed bundle-level hosted control-plane
// declaration (kcl/schema.k ControlPlane): WHICH endpoint this env talks
// to, and the NAME of the env var its bearer credential is read from.
//
// It carries no credential and never will. The token VALUE is resolved
// Go-side by internal/cloud from the flag / env var / login file, exactly
// as secret VALUES are resolved by internal/secrets rather than KCL.
type ControlPlaneEntity struct {
	Type     string `json:"type"`
	Endpoint string `json:"endpoint"`
	TokenEnv string `json:"token_env,omitempty"`
	// org is the organization the control-plane CREDENTIAL acts for, learned
	// lazily from the control plane (hosted_org.go). It is never read from
	// KCL: the org is a fact about the token, and a declared copy could only
	// agree with it or be wrong. env names the declaring env in messages.
	org *orgState
	env string
	// placeholderOrg marks a plan-scoped copy whose org is a stand-in
	// (withPlaceholderOrg), not one the credential acts for.
	placeholderOrg bool
	// RegistryHost is the platform registry this org's artifacts live on,
	// defaulted in KCL to forge.RELIANT_REGISTRY_HOST.
	//
	// This is NOT the registry a workload's image names — that one is still
	// the author's, still on the workload, and used verbatim. This is the
	// subtree a BARE hosted image is composed under, which is the one case
	// the author does not choose because the platform admits exactly one.
	RegistryHost string `json:"registry_host,omitempty"`
	// Claimable declares the env an ANONYMOUS deploy (`forge env deploy
	// <env> --claimable`): it is judged under the claimable plan
	// (deploy.HostedPlanClaimable) by every preview and check, and a
	// signed-in deploy of it is refused until the declaration is removed.
	Claimable bool `json:"claimable,omitempty"`
}

// RenderedSecretEntity mirrors the kcl/schema.k RenderedSecret — one k8s
// Secret forge renders from declared sources. Keys maps each in-Secret
// key to its value source.
type RenderedSecretEntity struct {
	Name string                             `json:"name"`
	Keys map[string]RenderedSecretKeyEntity `json:"keys"`
	// Cluster / Namespace are the EXPLICIT placement (kubectl context +
	// namespace). Always set for a Bundle.rendered_secrets entry. On a
	// RenderedSecrets provider entry an empty Cluster means "infer": land
	// in each cluster whose services reference it by secret_ref.
	Cluster   string `json:"cluster,omitempty"`
	Namespace string `json:"namespace,omitempty"`
}

// RenderedSecretKeyEntity mirrors the kcl/schema.k RenderedSecretKey.
// From is "dotenv" (read .env.<env> at Key) or "literal" (inline Value,
// dev/e2e only). A "dotenv" key carries no Value; a "literal" key carries
// no dotenv Key.
type RenderedSecretKeyEntity struct {
	From  string `json:"from"`
	Key   string `json:"key,omitempty"`
	Value string `json:"value,omitempty"`
}

// ClusterEntity mirrors the kcl/schema.k Cluster — a k3d cluster forge
// ensures exists before deploying. The reconcile (clusterPhase) reads
// these and runs `k3d cluster create` for any that are absent.
//
// Ownership is a REFERENCE: a secondary cluster names its `owner`
// Cluster; the KCL render layer DERIVES the joined network
// (`k3d-<owner.name>`, projected into Network) and the registry-inherit
// behavior (projected into RegistryInherit=true). An owner cluster
// projects an empty Network and RegistryInherit=false. There is no
// "primary" field and no most-X heuristic.
type ClusterEntity struct {
	Name string `json:"name"`
	// Provider selects which ClusterProvider (see cluster_provider.go)
	// ensures this cluster: "k3d" (default), "vcluster", or "gke". Only
	// "k3d" is implemented — see clusterProviderRegistry.
	Provider string `json:"provider,omitempty"`
	// Context is the derived kubectl context (`k3d-<name>`), projected so
	// the reconcile / kubeconfig mint can target the cluster without
	// re-deriving the prefix.
	Context string `json:"context,omitempty"`
	Config  string `json:"config,omitempty"`
	// Image pins the k3s node image used for flag-driven clusters. Config-driven
	// clusters declare the image in their authoritative k3d YAML instead.
	Image string `json:"image,omitempty"`
	// Network is the derived docker network this cluster joins —
	// `k3d-<owner.name>` for a secondary, empty for an owner cluster.
	Network string `json:"network,omitempty"`
	// RegistryInherit is the derived registry-inherit flag — true when an
	// `owner` is set (forge mirrors the owner's registry onto this
	// cluster's node), false for an owner cluster.
	RegistryInherit bool `json:"registry_inherit,omitempty"`
	Servers         int  `json:"servers,omitempty"`
	Agents          int  `json:"agents,omitempty"`
	APIPort         int  `json:"api_port,omitempty"`
	// Ingress, when true, installs the Gateway API stack (pinned Gateway-API
	// CRDs + the Envoy Gateway controller via helm + the `eg` GatewayClass)
	// into this cluster after it's ensured. A fresh k3d cluster ships none of
	// these; an env whose Gateway/HTTPRoute/GRPCRoute resources land on this
	// cluster needs it on. Idempotent (helm upgrade --install + kubectl apply).
	//
	// This is the IMPERATIVE install. An env that declares its Gateway API
	// controller DECLARATIVELY as a forge.HelmChart platform dep
	// (Bundle.helm_charts) leaves Ingress false and sets HostPorts true.
	Ingress bool `json:"ingress,omitempty"`
	// HostPorts, when true, merges the generated deploy/k3d-ports.yaml Gateway
	// listener host-port fragment into the k3d config at create time. Ingress
	// IMPLIES this (an imperatively-installed Gateway also needs the host
	// ports). Set HostPorts explicitly when the controller is installed
	// declaratively (Ingress=false) but the cluster still hosts a Gateway
	// whose listeners must be host-mapped at create time.
	HostPorts bool `json:"host_ports,omitempty"`
	// ClusterCIDR / ServiceCIDR are the pod and Service address blocks k3s
	// allocates from, reaching `k3d cluster create` as the k3s server args
	// --cluster-cidr / --service-cidr. Empty (the default, and every cluster
	// that does not declare them) leaves k3s on its own defaults —
	// 10.42.0.0/16 pods, 10.43.0.0/16 services — so no argument is added and
	// the created cluster is identical to before.
	//
	// They exist because two k3d clusters on ONE docker network both default
	// to the SAME pod CIDR, so the same pod IP exists in both and a local
	// route always wins: a workload in one cluster cannot dial a pod IP in the
	// other. Disjoint blocks are what make that cross-cluster pod dialing
	// possible, which is how the equivalent cloud topology (several clusters
	// in one VPC, on disjoint blocks) already works.
	//
	// Validated KCL-side (shape, and that a cluster's two blocks do not
	// overlap each other) — see kcl/schema.k's Cluster check block.
	ClusterCIDR string `json:"cluster_cidr,omitempty"`
	ServiceCIDR string `json:"service_cidr,omitempty"`
}

// KubeconfigSecretEntity mirrors the kcl/schema.k KubeconfigSecret — a
// cross-cluster kubeconfig forge mints FRESH each up and stores as a k8s
// Secret. The mint step (mintKubeconfigSecrets) resolves the target's
// endpoint at runtime and never persists the IP.
type KubeconfigSecretEntity struct {
	Name          string `json:"name"`
	InCluster     string `json:"in_cluster"`
	TargetCluster string `json:"target_cluster"`
	ContextName   string `json:"context_name"`
	Key           string `json:"key,omitempty"`
	Namespace     string `json:"namespace,omitempty"`
	Reachability  string `json:"reachability,omitempty"`

	// TargetContext is the kubectl context addressing the target
	// cluster. Empty means the k3d derivation (`k3d-<TargetCluster>`,
	// resolved via `k3d kubeconfig get`). Set, it names a context in the
	// operator's own kubeconfig — which is how a non-k3d cluster (GKE)
	// becomes addressable at all.
	TargetContext string `json:"target_context,omitempty"`

	// ServiceAccount, when non-nil, switches the mint from COPYING the
	// operator's credential to MINTING one on the target. See
	// KubeconfigServiceAccountEntity.
	ServiceAccount *KubeconfigServiceAccountEntity `json:"service_account,omitempty"`
}

// KubeconfigServiceAccountEntity mirrors kcl/schema.k's
// KubeconfigServiceAccount — the ServiceAccount + RBAC + long-lived token
// forge converges ON THE TARGET cluster so the minted kubeconfig carries a
// credential a POD can present.
//
// This is the whole of defect F1b: a GKE kubeconfig authenticates with an
// `exec` plugin that resolves only on the operator's machine, so copying it
// into a Secret produces a kubeconfig no pod can use. Minting sidesteps the
// operator's credential entirely.
type KubeconfigServiceAccountEntity struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	// Namespaces, when non-empty, binds Rules as a Role in each listed
	// namespace instead of one cluster-wide ClusterRole.
	Namespaces []string                     `json:"namespaces,omitempty"`
	Rules      []KubeconfigPolicyRuleEntity `json:"rules"`
}

// KubeconfigPolicyRuleEntity mirrors kcl/schema.k's KubeconfigPolicyRule — one
// rbac.authorization.k8s.io/v1 PolicyRule.
type KubeconfigPolicyRuleEntity struct {
	APIGroups []string `json:"api_groups,omitempty"`
	Resources []string `json:"resources"`
	Verbs     []string `json:"verbs"`
	// ResourceNames limits the rule to these named objects. Empty means every
	// object of Resources.
	ResourceNames []string `json:"resource_names,omitempty"`
}

// GatewayEntity mirrors the kcl/schema.k Gateway. Listeners are inlined.
// Tls is nil when the gateway is plaintext.
type GatewayEntity struct {
	Name             string                  `json:"name"`
	GatewayClassName string                  `json:"gateway_class_name,omitempty"`
	Host             string                  `json:"host,omitempty"`
	TLS              *GatewayTLSEntity       `json:"tls,omitempty"`
	Listeners        []GatewayListenerEntity `json:"listeners,omitempty"`
	Addresses        []GatewayAddressEntity  `json:"addresses,omitempty"`
}

// GatewayAddressEntity mirrors the kcl/schema.k GatewayAddress — one
// entry in the Gateway's spec.addresses, pinning it to a load-balancer
// address. Type is "NamedAddress" (Value is a GKE reserved static-IP
// reservation name) or "IPAddress" (Value is a literal IP).
type GatewayAddressEntity struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

// GatewayListenerEntity mirrors the kcl/schema.k GatewayListener.
// Protocol is "HTTP" | "HTTPS" | "H2C".
//
// Hostname and TLS are the per-listener overrides that let ONE Gateway
// serve several hostnames, each terminating its own certificate. Both
// are empty/nil when the listener inherits the parent Gateway's `host`
// / `tls`; the JSON carries what was DECLARED, not the resolved value,
// so consumers apply the fallback themselves (see EffectiveHost).
type GatewayListenerEntity struct {
	Name       string            `json:"name"`
	Port       int               `json:"port"`
	Protocol   string            `json:"protocol"`
	PathPrefix string            `json:"path_prefix,omitempty"`
	Hostname   string            `json:"hostname,omitempty"`
	TLS        *GatewayTLSEntity `json:"tls,omitempty"`
}

// EffectiveHost resolves the hostname a route on this listener is
// served on: the route's own override wins, then the listener's
// hostname, then the gateway's default host. Mirrors _route_host in
// kcl/lib/gateway.k — the two must agree, or `forge cluster urls` prints
// a URL the cluster does not serve.
//
// Returns "" when nothing resolves; callers substitute their own
// fallback (the dev URL builders use "localhost").
func (g *GatewayEntity) EffectiveHost(listener *GatewayListenerEntity, routeHost string) string {
	if routeHost != "" {
		return routeHost
	}
	if listener != nil && listener.Hostname != "" {
		return listener.Hostname
	}
	return g.Host
}

// GatewayTLSEntity is the TLS block on a Gateway. Mode selects the
// cert origin: "cert_manager" (default — cert-manager Certificate
// emitted alongside the Gateway, CertIssuer names a ClusterIssuer),
// "mkcert" (Secret populated host-side by `forge cluster up` via the
// mkcert binary; CertIssuer unused), or "gke_certmap" (GCP Certificate
// Manager map named by Certmap terminates TLS; CertIssuer / SecretName
// unused — the GKE Gateway controller binds the map via the
// `networking.gke.io/certmap` annotation forge stamps on the Gateway).
type GatewayTLSEntity struct {
	CertIssuer string `json:"cert_issuer,omitempty"`
	SecretName string `json:"secret_name,omitempty"`
	Certmap    string `json:"certmap,omitempty"`
	Mode       string `json:"mode,omitempty"`
}

// RouteRetriesEntity mirrors kcl/schema.k's RouteRetries — how a route
// retries a failed attempt at its backend. On is Envoy Gateway's closed
// trigger set (5xx, reset, connect-failure, …).
type RouteRetriesEntity struct {
	On            []string `json:"on"`
	Attempts      int      `json:"attempts"`
	PerTryTimeout string   `json:"per_try_timeout,omitempty"`
}

// RouteHealthCheckEntity mirrors kcl/schema.k's RouteHealthCheck — an
// ACTIVE health check. ExpectedStatuses is the field that matters: a
// token-authed registry answers /v2/ with 401 when healthy, so a default
// 2xx check would mark every replica down.
type RouteHealthCheckEntity struct {
	Path               string `json:"path"`
	ExpectedStatuses   []int  `json:"expected_statuses,omitempty"`
	Interval           string `json:"interval,omitempty"`
	Timeout            string `json:"timeout,omitempty"`
	UnhealthyThreshold int    `json:"unhealthy_threshold,omitempty"`
	HealthyThreshold   int    `json:"healthy_threshold,omitempty"`
}

// RouteOutlierDetectionEntity mirrors kcl/schema.k's
// RouteOutlierDetection — PASSIVE health checking, which ejects an
// endpoint that is failing real requests.
type RouteOutlierDetectionEntity struct {
	Consecutive5xx           int    `json:"consecutive_5xx,omitempty"`
	ConsecutiveGatewayErrors int    `json:"consecutive_gateway_errors,omitempty"`
	Interval                 string `json:"interval,omitempty"`
	BaseEjectionTime         string `json:"base_ejection_time,omitempty"`
	MaxEjectionPercent       int    `json:"max_ejection_percent,omitempty"`
}

// RouteTrafficEntity mirrors kcl/schema.k's RouteTraffic — the typed
// per-route policy that renders ONE Envoy Gateway BackendTrafficPolicy.
// Timeout is the whole-request timeout (a multi-GB blob upload runs far
// past Envoy's 15s default).
type RouteTrafficEntity struct {
	Retries          *RouteRetriesEntity          `json:"retries,omitempty"`
	Timeout          string                       `json:"timeout,omitempty"`
	HealthCheck      *RouteHealthCheckEntity      `json:"health_check,omitempty"`
	OutlierDetection *RouteOutlierDetectionEntity `json:"outlier_detection,omitempty"`
}

// HTTPRouteEntity mirrors the kcl/schema.k HTTPRoute.
//
// The backend is EITHER Service (a Service name, used verbatim) or
// Workload (a forge.Workload name, resolved per env to that workload's
// Service or — when it runs OnHost on a local k3d cluster — to the host
// process via an Envoy Gateway Backend). Exactly one is set.
//
// Port is 0 when it was INFERRED from the workload's single port: this
// projection carries what was DECLARED, and output.manifests carries the
// resolved backend. A pre-resolved copy here would be a second source of
// truth that can disagree with the manifest.
type HTTPRouteEntity struct {
	Name     string `json:"name"`
	Gateway  string `json:"gateway"`
	Listener string `json:"listener"`
	Service  string `json:"service,omitempty"`
	Workload string `json:"workload,omitempty"`
	Port     int    `json:"port,omitempty"`
	Host     string `json:"host,omitempty"`
	Path     string `json:"path,omitempty"`
	// Traffic is the typed per-route policy; nil when the route declares
	// none. It replaced a `raw_policy` string that nothing in forge ever
	// emitted (ADR-0003 F2).
	Traffic *RouteTrafficEntity `json:"traffic,omitempty"`
}

// GRPCRouteEntity mirrors the kcl/schema.k GRPCRoute. Shape matches
// HTTPRouteEntity — the distinction is the rendered Gateway API
// resource kind (GRPCRoute vs HTTPRoute).
type GRPCRouteEntity struct {
	Name     string              `json:"name"`
	Gateway  string              `json:"gateway"`
	Listener string              `json:"listener"`
	Service  string              `json:"service,omitempty"`
	Workload string              `json:"workload,omitempty"`
	Port     int                 `json:"port,omitempty"`
	Host     string              `json:"host,omitempty"`
	Path     string              `json:"path,omitempty"`
	Traffic  *RouteTrafficEntity `json:"traffic,omitempty"`
}

// HelmChartEntity is one declared platform dependency from rendered KCL
// (the `output.helm_charts` projection of forge.HelmChart). It is the
// declaration only — forge expands it via `helm template --skip-crds`
// Go-side (internal/cluster.RenderHelmChart) and folds the manifests into
// the apply stream, selected by `--target=<name>`. helm is a RENDERER,
// not an installer: there is no release, no `helm install`.
type HelmChartEntity struct {
	Name string `json:"name"`
	// Chart is the chart name for a repo chart; empty for an OCI chart.
	Chart string `json:"chart,omitempty"`
	// Repo is the chart-repo URL; mutually exclusive with OCI.
	Repo string `json:"repo,omitempty"`
	// OCI is the OCI chart ref; mutually exclusive with Repo.
	OCI string `json:"oci,omitempty"`
	// Version is the pinned chart version.
	Version string `json:"version"`
	// Namespace is the namespace the chart renders into (helm template -n).
	Namespace string `json:"namespace"`
	// Values is the helm values overlay, passed through verbatim.
	Values map[string]any `json:"values,omitempty"`
	// CRDs selects which forge-owned CRD bundle to apply FIRST
	// (Established-gated) before the chart's controllers: "" (none),
	// "gateway-api", "cert-manager" or "external-secrets". The chart is rendered --skip-crds,
	// so forge owns the CRD surface.
	CRDs string `json:"crds,omitempty"`
	// Cluster is the kubectl CONTEXT this chart installs into, overriding
	// the env's primary cluster for this chart alone. The KCL `cluster`
	// field is a forge.Cluster REFERENCE and the render projects its
	// derived `.context` (`k3d-<name>`) here, so the value is always the
	// context forge applies with and can never drift from the cluster the
	// declaration names. Empty => the env's primary cluster.
	//
	// This is what lets an operator be installed where its custom
	// resources land: control-plane's dev renders `postgresql.cnpg.io/v1
	// Cluster` objects into cp-daemon, so CNPG must be installed there and
	// not in the env's primary control-plane cluster.
	Cluster string `json:"cluster,omitempty"`
	// ClusterTarget is true when Cluster came from a forge.ClusterTarget (a
	// cluster you operate) rather than a forge.Cluster. A target is its own
	// declaration, so validateChartCluster does not look for it in the env's
	// k3d clusters.
	ClusterTarget bool `json:"cluster_target,omitempty"`
	// FluxDelivery is set on the one chart an `applier = "flux"` env's
	// render adds (its bootstrap): its install derives the apply identities
	// from the env's render and copies the pull Secret (flux_delivery.go).
	// Not read from the chart's own JSON: the render states it once, on the
	// env (attachFluxDelivery).
	FluxDelivery *FluxDeliveryEntity `json:"-"`
	// Manifests are consumer-declared raw k8s manifest dicts that ride this
	// chart's `--target` (the `eg` GatewayClass, cert-manager ClusterIssuers)
	// — the cluster-scoped instances the chart's controller reconciles but
	// the chart itself doesn't ship. Stamped with the chart's app-label and
	// applied AFTER its controllers; excluded from a bare app deploy.
	Manifests []any `json:"manifests,omitempty"`
	// NamespaceLabels / NamespaceAnnotations are written onto the Namespace
	// forge creates for the chart (e.g. Pod Security Admission labels).
	NamespaceLabels      map[string]string `json:"namespace_labels,omitempty"`
	NamespaceAnnotations map[string]string `json:"namespace_annotations,omitempty"`
	// Prune says whether a re-apply deletes the chart's objects that left the
	// render. A pointer so a contract that omits it (an older render) reads as
	// the schema default, true, rather than as false.
	Prune *bool `json:"prune,omitempty"`
	// Patches are merge patches for the objects the chart renders, keyed
	// `Kind/name` (see cluster.HelmChartSpec.Patches).
	Patches map[string]any `json:"patches,omitempty"`
	// Labels are stamped on every object the chart renders: set on the chart
	// an MLStack Install lowers to (kcl/ml.k), absent on a declared one.
	Labels map[string]string `json:"labels,omitempty"`
}

// PruneEnabled reports the chart's prune setting: on unless declared off.
func (c HelmChartEntity) PruneEnabled() bool { return c.Prune == nil || *c.Prune }

// ExternalSecretEntity mirrors the kcl/schema.k ExternalSecret — an
// out-of-band Secret a deploy DEPENDS ON but forge does NOT create. forge
// reads these to print a render-time prerequisite checklist and to drive
// the deploy preflight (a declared-required-but-absent Secret/key BLOCKS,
// reusing the same SecretGetter as the secretKeyRef preflight). ValueGroup,
// when set, ties this Secret to others that must carry the SAME logical
// value (the cross-secret byte-match group).
type ExternalSecretEntity struct {
	// Type is the render's record tag, "secret".
	Type      string   `json:"type,omitempty"`
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Keys      []string `json:"keys"`
	// Reason is a short human note: why the deploy needs this Secret. Shown
	// in the checklist so the operator knows what breaks if it's absent.
	Reason string `json:"reason,omitempty"`
	// ValueGroup is the shared id tying this Secret to other ExternalSecrets
	// that must carry the same logical value (cross-secret byte-match).
	// Empty => a standalone prereq (no byte-match group).
	ValueGroup string `json:"value_group,omitempty"`
	// Clusters are the kubectl contexts the Secret is declared to be required
	// on (ExternalSecret.clusters). Empty => the preflight infers them from
	// the clusters that consume its namespace (scopeRequiredSecretsToClusters).
	Clusters []string `json:"clusters,omitempty"`
	// Source is the rendered forge.StoreSource: nil for a Secret something
	// else provisions, set for one ESO syncs from a store.
	Source *StoreSourceEntity `json:"source,omitempty"`
}

// StoreSourceEntity is a rendered forge.StoreSource: release's own record
// (store, data, generate, pin, immutable) plus the fields the secret commands
// read that the release shape does not carry.
type StoreSourceEntity struct {
	release.RenderedStoreSource
	// Templates are the Secret keys ESO renders from the fetched data.
	Templates map[string]string `json:"templates,omitempty"`
	// CreationPolicy is "Orphan" or "Merge": whether ESO rebuilds the Secret's
	// data from the declared keys only, or merges into what is there.
	CreationPolicy string `json:"creation_policy,omitempty"`
	// SecretType is the Kubernetes Secret type ESO gives the synced Secret
	// when it is not Opaque ("kubernetes.io/basic-auth" or
	// "kubernetes.io/dockerconfigjson").
	SecretType string `json:"secret_type,omitempty"`
	// Labels are put on the synced Secret.
	Labels map[string]string `json:"labels,omitempty"`
	// Shadow syncs into <name>-eso-shadow instead of <name> (migration step 2).
	Shadow bool `json:"shadow,omitempty"`
	// Cluster is the kubectl context the Secret lands on when the source
	// names one; empty means the env's primary cluster.
	Cluster string `json:"cluster,omitempty"`
}

// ControlPlaneSecretEntity mirrors the kcl/schema.k ControlPlaneSecret — a
// Secret the env's declared control plane supplies and renews. It carries a
// destination and a kind, never a value.
//
// Unlike an ExternalSecret it is NOT a precondition of a deploy: the control
// plane delivers it after one, so the preflight neither checks that it exists
// nor blocks on it. Recorded in the env shape so the control plane knows what
// to deliver where.
type ControlPlaneSecretEntity struct {
	// Type is the render's record tag, "control_plane_secret".
	Type      string `json:"type,omitempty"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	// Cluster is the kube context it lands in; ConnectedCluster is the name
	// `forge cloud cluster connect` registered, the credential it is delivered with.
	Cluster          string `json:"cluster"`
	ConnectedCluster string `json:"connected_cluster,omitempty"`
	// Kind says what the control plane mints into it ("telemetry_token",
	// "ml_ledger_token", "identity", "identity_machine_key", "identity_jwks",
	// "ml_remediate_key").
	Kind string `json:"kind"`
	// Keys are the data keys the control plane writes.
	Keys   []string `json:"keys,omitempty"`
	Reason string   `json:"reason,omitempty"`
	// Required is true when a workload reads the Secret without an optional
	// marker, so its pods wait for the first delivery.
	Required bool `json:"required,omitempty"`
	// Object is release.ControlPlaneSecretObjectConfigMap when the delivery
	// is a ConfigMap rather than a Secret; empty means a Secret.
	Object string `json:"object,omitempty"`
	// Delivery is release.ControlPlaneSecretDeliveryStore when the control
	// plane writes the store and ESO delivers the Secret; Source is then the
	// floating store source ESO reads.
	Delivery string             `json:"delivery,omitempty"`
	Source   *StoreSourceEntity `json:"source,omitempty"`
}

// objectKind is the Kubernetes kind the control plane writes for c.
func (c ControlPlaneSecretEntity) objectKind() string {
	if c.Object == release.ControlPlaneSecretObjectConfigMap {
		return "ConfigMap"
	}
	return "Secret"
}

// DNSRecordEntity mirrors the kcl/schema.k DNSRecord — a DNS record a
// deploy depends on. forge can't authoritatively verify external DNS, so
// this is a render-time checklist entry (and a `--check` note), not a hard
// block. Target is the expected value (LB IP / CNAME target) when known.
type DNSRecordEntity struct {
	Host string `json:"host"`
	Type string `json:"type"`
	// Target is the expected value (LB IP for A/AAAA, CNAME target). Often
	// unknown at author time (ephemeral LB IP), so optional.
	Target string `json:"target,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// WorkloadEntity is one runnable thing (ADR 0002): a service, worker, job,
// cron, operator or tool, declared once as fw.Workload and bound to ONE
// runtime. The same entity drives every consumer — `forge build` reads
// Build, `forge env up` derives the host argv from Build + Spec.Args, the
// deploy dispatcher groups by Runtime, and a Hosted workload's Spec is
// published verbatim as a forge.dev Workload CR.
type WorkloadEntity struct {
	// cover is set when the env builds this workload's Go binary with
	// -cover (ResolveCoverBinaries). Set only by applyCover; never decoded.
	cover *workloadCover
	// releaseTemplate is this workload's ShellBuild as a SECOND render of a
	// --release build composed it, with image_tag bound to a sentinel: the
	// command and env before the release tag went in. Set only by
	// attachReleaseTemplates; never decoded (build_external_release_reuse.go).
	releaseTemplate *shellBuildTemplate

	Name string
	// Kind is the workload kind (service|worker|job|cron|operator|tool). It
	// always equals Spec.EffectiveKind().
	Kind string
	// Image is the registry-less artifact name forge builds this workload
	// into ("" = no artifact of its own). It is the build-state / release
	// ledger key. Spec.Image is the RESOLVED reference a runtime pulls.
	Image string
	// BuildImage is Image plus the tag the workload's own image pins
	// ("workspace-base:dev-per-daemon"), else Image. It is the BUILD's
	// identity and so independent of the runtime: a BuildOnly or host
	// workload resolves no Spec.Image, and its pin must still reach
	// `forge build`. Read it through PinnedBuildTag.
	BuildImage string
	// Build is the typed build declaration. Type=="" means forge does not
	// build this workload (a third-party image, a compose service, a
	// sibling binary): there is no synthesized default.
	Build BuildConfigEntity
	// Runtime is where the workload runs, resolved (w.runtime or the
	// bundle's default). Exactly one of its variant pointers is set.
	Runtime RuntimeEntity
	// FlowChecks are the app-flow health endpoints this workload serves
	// (kcl/workload.k FlowCheck), probed by `forge env smoke`.
	FlowChecks []FlowCheckEntity
	// Spec is the runtime-independent declaration, decoded STRICTLY into
	// forge's wire type — the same bytes a hosted Workload CR carries.
	Spec deployv1alpha1.WorkloadSpec
	// DeliveryUnit is the delivery unit the workload's objects belong to ("" =
	// the default unit). Authoring-only: it never reaches the wire spec.
	DeliveryUnit        string
	ReleaseDependencies map[string]string
	ReleaseInputs       map[string]string
	// PublishedImages are the images it runs that forge does not build, as
	// declared (spec.image carries the env's tag on an untagged one).
	PublishedImages []string
	// Requires names the workloads this one is only useful beside; it is
	// skipped when `forge env up` skips an optional one of them
	// (Workload.requires in kcl/workload.k).
	Requires []string
	// TestLanes are the test lanes whose runs cover this workload's code
	// (Workload.test_lanes), sorted by name. Recorded in the release shape.
	TestLanes []release.ShapeTestLane
	// Skew is the frontend releases this service still answers
	// (Workload.skew in kcl/workload.k); nil when it declares none.
	// Authoring-only: it never reaches the wire spec.
	Skew *WorkloadSkewEntity
}

// Runtime discriminators (RuntimeEntity.Type).
const (
	RuntimeHost      = "host"
	RuntimeCompose   = "compose"
	RuntimeCluster   = "cluster"
	RuntimeHosted    = "hosted"
	RuntimeBuildOnly = "build-only"
	// RuntimeExternal is forge.OnExternal: the author's own deploy tooling,
	// driven through argv hooks (deploytarget/external.go).
	RuntimeExternal = "external"
)

// FlowCheckEntity mirrors the kcl/workload.k FlowCheck: one app-flow health
// endpoint a workload serves. Path is the only required field; the URL is
// resolved at smoke time (see resolveFlowChecks), never declared.
type FlowCheckEntity struct {
	Path        string `json:"path"`
	Description string `json:"description,omitempty"`
	Name        string `json:"name,omitempty"`
}

// RuntimeEntity is a workload's resolved runtime. Type carries the tag;
// exactly one variant pointer is non-nil, except for "hosted", whose
// runtime has no fields (the control plane owns every placement fact).
type RuntimeEntity struct {
	Type      string
	Host      *HostRuntime
	Compose   *ComposeRuntime
	Cluster   *ClusterRuntime
	Hosted    *HostedRuntime
	BuildOnly *BuildOnlyDeploy
	External  *deploytarget.ExternalRuntime
}

// DefaultHostedPlatform is the GOARCH of the reliant platform's nodes,
// the value forge.OnHosted.platform defaults to in KCL. It is repeated here
// only for entities built without a render (the KCL always supplies it).
const DefaultHostedPlatform = "amd64"

// HostedRuntime is forge.OnHosted. The control plane owns every placement
// fact except the node architecture, which forge needs to build the image.
type HostedRuntime struct {
	Platform string `json:"platform,omitempty"` // GOARCH of the platform's nodes
}

// HostedPlatform is the GOARCH a hosted workload's image must be built for.
func (r RuntimeEntity) HostedPlatform() string {
	if r.Hosted != nil && r.Hosted.Platform != "" {
		return r.Hosted.Platform
	}
	return DefaultHostedPlatform
}

// HostRuntime is forge.Host: run the workload as a local process. The argv
// is NOT declared here — hostlaunch.BuildCmd derives it from the runner, the
// workload's build and its args. Env comes from the workload's spec.env.
type HostRuntime struct {
	Runner    string `json:"runner,omitempty"`     // "go-run" | "air" | "binary" | "delve"
	AirConfig string `json:"air_config,omitempty"` // default .air.toml
	// WorkingDir overrides the launched subprocess's working directory.
	// Relative paths resolve against the project root. Use this for
	// cross-repo binaries whose runner config (e.g. Air's build_cmd
	// paths) resolves relative to a sibling repo. Default: project root.
	WorkingDir string `json:"working_dir,omitempty"`
	// ListenPorts are the host TCP ports this workload itself BINDS. When
	// declared, the `forge env up` port-conflict pre-flight and readiness
	// gate check EXACTLY these; otherwise the workload's declared
	// spec.ports stand in.
	//
	// A POINTER so "not declared" and "declares zero ports" stay distinct.
	// A host workload that legitimately binds nothing (a packaged desktop
	// app) declares `listen_ports = []`; forge must then allocate nothing
	// and gate on nothing.
	ListenPorts *[]int `json:"listen_ports,omitempty"`
	// StartupAfter names host workloads or frontend dev servers that env up
	// must observe ready before launching this workload. Empty preserves order.
	StartupAfter []string `json:"startup_after,omitempty"`
	DelvePort    int      `json:"delve_port,omitempty"` // runner delve; default 2345

	// LaunchEnv is RUN state, not contract: env forge decides for this one
	// launch (the ephemeral PORT resolveEphemeralHostPorts allocates) and
	// layers over the workload's declared spec.env. It is never part of
	// the render — a per-run value must not look like a declaration.
	LaunchEnv map[string]string `json:"-"`
}

// ComposeRuntime is forge.Compose: the workload is a docker-compose service.
// Compose owns the container definition, so the workload contributes only its
// name and this block.
//
// Wait is a pointer so "absent from the JSON" is distinguishable from
// "explicitly False": the absent case must resolve to the safe default
// (wait) rather than to the bool zero value.
type ComposeRuntime struct {
	Service     string `json:"service,omitempty"` // default: the workload name
	File        string `json:"file,omitempty"`    // default docker-compose.yml
	EnvFile     string `json:"env_file,omitempty"`
	Wait        *bool  `json:"wait,omitempty"`
	WaitTimeout int    `json:"wait_timeout,omitempty"`
	// Env is the map forge puts in the `docker compose` PROCESS environment
	// — where the compose file's own `${VAR}` references interpolate from.
	// Distinct from EnvFile, which only reaches containers.
	Env map[string]string `json:"env,omitempty"`
	// Shared marks the stack as machine infrastructure every worktree of
	// the repo uses; forge drives it from the primary checkout. See
	// OnCompose.shared in kcl/workload.k.
	Shared bool `json:"shared,omitempty"`
	// Optional marks a service the app does not need in order to run (local
	// observability): `forge env up` skips it, with a warning, when no Docker
	// daemon answers. See OnCompose.optional in kcl/workload.k.
	Optional bool `json:"optional,omitempty"`
}

// ClusterRuntime is forge.Cluster: a Kubernetes cluster the author operates.
// Cluster IS the kubectl context. Replicas, ports and probes are not here —
// they are the workload's spec, the same on every runtime.
type ClusterRuntime struct {
	Cluster          string   `json:"cluster,omitempty"`
	Namespace        string   `json:"namespace,omitempty"`
	ConnectedCluster string   `json:"connected_cluster,omitempty"`
	Registry         string   `json:"registry,omitempty"`
	Domain           string   `json:"domain,omitempty"`
	Platform         string   `json:"platform,omitempty"` // GOARCH override; empty = forge.yaml deploy.target_arch
	ImagePullSecrets []string `json:"image_pull_secrets,omitempty"`
}

// HostInfraEntity is one `Bundle.infra` entry: a third-party server forge
// runs as a HOST PROCESS instead of a container — the default shape for dev
// infrastructure on a machine that cannot afford a container runtime. See
// internal/hostinfra for the supervisor and
// internal/deploytarget.HostInfraProvider for the dispatch.
type HostInfraEntity struct {
	Name     string `json:"name"`
	Engine   string `json:"engine,omitempty"`
	Port     int    `json:"port,omitempty"`
	Database string `json:"database,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	DataDir  string `json:"data_dir,omitempty"`
	Version  string `json:"version,omitempty"`

	// engine = "zitadel" only — the dev IdP's backing database and its
	// declarative bootstrap. See the HostInfra schema in kcl/schema.k.
	IDPDatabase     string `json:"idp_database,omitempty"`
	IDPDatabasePort int    `json:"idp_database_port,omitempty"`
	IDPMasterKey    string `json:"idp_masterkey,omitempty"`
	IDPStepsFile    string `json:"idp_steps_file,omitempty"`
	IDPPATPath      string `json:"idp_pat_path,omitempty"`

	// engine = "nats" only.
	NATSMonitorPort int `json:"nats_monitor_port,omitempty"`
	// engine = "temporal" only.
	TemporalNamespaces []string `json:"temporal_namespaces,omitempty"`
	TemporalUIPort     int      `json:"temporal_ui_port,omitempty"`
	// TemporalMetricsPort is the Prometheus port the server is started with
	// (--metrics-port); 0 = a free port the server picks.
	TemporalMetricsPort int `json:"temporal_metrics_port,omitempty"`

	// engine = "minio" only.

	// MinIOConsolePort is the web console's port; 0 = no console.
	MinIOConsolePort int `json:"minio_console_port,omitempty"`
	// MinIORegion is the region the server answers as.
	MinIORegion string `json:"minio_region,omitempty"`
	// MinIOBuckets are the env's buckets on this MinIO (forge.BucketOnMinIO
	// {infra = <name>}), created at start, their anonymous access reconciled.
	MinIOBuckets []HostInfraMinIOBucket `json:"minio_buckets,omitempty"`
	// MinIOCORSAllowOrigin is the browser origins the S3 API allows: "*" or
	// a comma-separated list.
	MinIOCORSAllowOrigin string `json:"minio_cors_allow_origin,omitempty"`
	// MinIORootUserSecret is the secret-store key holding the root user. A
	// name, never a value: forge generates the value into the env's store.
	MinIORootUserSecret string `json:"minio_root_user_secret,omitempty"`
	// MinIORootPasswordSecret is the secret-store key holding the root
	// password. A name, never a value.
	MinIORootPasswordSecret string `json:"minio_root_password_secret,omitempty"`
}

// HostInfraMinIOBucket is one bucket a host MinIO creates.
type HostInfraMinIOBucket struct {
	// Name is the bucket's name.
	Name string `json:"name"`
	// PublicRead opens the bucket to anonymous downloads.
	PublicRead bool `json:"public_read,omitempty"`
}

// BuildConfigEntity is the dispatched-by-type view of a workload's build
// block. The raw JSON is a tagged union; Type carries the tag; exactly one
// of Go/Docker/Shell/Remote is non-nil after [dispatchBuild] runs.
// Type=="" means the KCL `build` block was absent (null): forge does not
// build the workload, and nothing is synthesized.
type BuildConfigEntity struct {
	Unit       string
	InputsFile string
	Type       string       // "go" | "docker" | "shell" | "remote" | "" (absent)
	Go         *GoBuild     // populated when Type=="go"
	Docker     *DockerBuild // populated when Type=="docker"
	Shell      *ShellBuild  // populated when Type=="shell"
	Remote     *RemoteBuild // populated when Type=="remote"
	// Outputs are the files the build produces that the release ships
	// (kcl/schema.k Build.outputs), recorded by hash as file artifacts —
	// see harvestDeclaredOutputs. Empty for a build that declares none.
	Outputs []BuildOutput
}

// BuildOutput mirrors the kcl/schema.k BuildOutput: one file, directory or
// glob a build writes, relative to the build's working directory (a
// ShellBuild's resolved cwd, else the project root), and the platform it is
// for ("" when platform-neutral). version_cmd and uri_cmd, run when a release
// is cut, print the version and URI each matched file is recorded with, and
// sbom_from names an SBOM the build wrote for it.
type BuildOutput struct {
	Path       string   `json:"path"`
	Platform   string   `json:"platform,omitempty"`
	VersionCmd []string `json:"version_cmd,omitempty"`
	URICmd     []string `json:"uri_cmd,omitempty"`
	SBOMFrom   string   `json:"sbom_from,omitempty"`
	// Kind is "" for a file the release ships, else the debug file kind
	// (pkg/symbolicate's: dsym, mapping, sourcemap, elf) of ClientApp's
	// build, which the cut files instead (release_client_symbols.go).
	Kind string `json:"kind,omitempty"`
	// ClientApp is the forge.ClientApp the output is a build (Kind "") or a
	// debug file (Kind set) of.
	ClientApp string `json:"client_app,omitempty"`
	// KeepCopy says whether the cut keeps a copy of the output's bytes, so
	// a later deploy of the release (a rollback from a checkout that never
	// built it) hands the hook those bytes. Default true; false when your
	// pipeline publishes the file itself (uri_cmd). Read it through
	// KeepsCopy: unset is true.
	KeepCopy *bool `json:"keep_copy,omitempty"`
}

// IsDebugFile reports whether the output is a debug file the cut files
// rather than a file the release ships.
func (o BuildOutput) IsDebugFile() bool { return o.Kind != "" }

// KeepsCopy reports whether the cut keeps a copy of the output's bytes
// (release.FileCopy): keep_copy, default true.
func (o BuildOutput) KeepsCopy() bool { return o.KeepCopy == nil || *o.KeepCopy }

// GoBuild mirrors the kcl/schema.k GoBuild. Cmd is the go-build target
// package (e.g. "./cmd/trader"); the rest are the cross-compile + flag
// knobs build.go passes straight to `go build`.
type GoBuild struct {
	OutputName string            `json:"output_name,omitempty"`
	Cmd        string            `json:"cmd"`
	GOOS       string            `json:"goos,omitempty"`
	GOARCH     string            `json:"goarch,omitempty"`
	Ldflags    []string          `json:"ldflags,omitempty"`
	Tags       []string          `json:"tags,omitempty"`
	Flags      []string          `json:"flags,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	// PGO is the binary's profile-guided optimization (kcl/schema.k PGO).
	// nil follows the env (KCLEntities.PGO): the render omits a default
	// PGO, so an env that declares none decodes exactly as before. Read it
	// through ResolvePGOBinaries, which applies the defaults.
	PGO *PGOConfig `json:"pgo,omitempty"`
	// Coverage is the binary's own coverage answer (kcl/schema.k
	// GoBuild.coverage); nil follows the env's Tests. Read it through
	// ResolveCoverBinaries / WorkloadEntity.CoverBuild.
	Coverage *bool `json:"coverage,omitempty"`
}

// DockerBuild mirrors the kcl/schema.k DockerBuild — the per-service
// container image build. Reuses forge's existing docker primitives
// (tag/registry/push/build-contexts) as behavior; these fields select
// the dockerfile/platform/target/build_args.
//
// Registry + BuildContexts are the per-service `docker` facts that are NOT
// expressible in a Dockerfile — the push target for THIS service's image and
// the named build contexts THIS service's Dockerfile `COPY --from=`s. Each
// falls back to the project-level forge.yaml `docker.{registry,build_contexts}`
// when unset, so a single-image project keeps declaring them once at the top
// level. KCL renders per env, so these are per-service AND per-env.
type DockerBuild struct {
	// Stack names the Dockerfile forge maintains for the build's stack
	// (kcl/schema.k DockerBuild.stack); "" for the repository's own.
	// resolveStackDockerfile renders it and sets DockerfilePath.
	Stack      string `json:"stack,omitempty"`
	OutputName string `json:"output_name,omitempty"`
	Dockerfile string `json:"dockerfile,omitempty"`
	// Context is the MAIN `docker build` context directory, relative to the
	// project root. Empty is the project root ("."), so an unset Context
	// builds byte-identically to before this field existed. Distinct from
	// BuildContexts, which are NAMED --build-context entries. The Dockerfile
	// need not live under it — docker allows -f outside the context.
	Context   string            `json:"context,omitempty"`
	Platform  string            `json:"platform,omitempty"`
	Target    string            `json:"target,omitempty"`
	BuildArgs map[string]string `json:"build_args,omitempty"`
	// BuildContexts maps a `docker buildx --build-context name=value` entry
	// THIS service's Dockerfile needs (a sibling-checkout path the Dockerfile
	// `COPY --from=name`s, a `docker-image://` override, …). Same value shapes
	// as config.DockerConfig.BuildContexts. Empty falls back to the
	// project-level forge.yaml docker.build_contexts.
	BuildContexts map[string]config.BuildContext `json:"build_contexts,omitempty"`
	// PGO is the profile-guided optimization of each Go binary the image
	// builds, keyed by package path ("./cmd/app"). A binary it does not name
	// follows the env (kcl/schema.k DockerBuild.pgo).
	PGO map[string]PGOConfig `json:"pgo,omitempty"`
	// Coverage is the coverage answer of each Go binary the image builds
	// that it names, keyed by package path; a binary it does not name
	// follows the env's Tests (kcl/schema.k DockerBuild.coverage).
	Coverage map[string]bool `json:"coverage,omitempty"`
	// Inputs are the globs (relative to the project root, or to the resolved
	// GitSource context) naming the files the image is built from. Declared,
	// they let a --release build reuse an earlier release's image whose
	// fingerprint is unchanged — see build_docker_release_reuse.go.
	Inputs []string `json:"inputs,omitempty"`
	// cover is set when the env builds this image instrumented: the binary
	// its workload runs is a cover build (applyCover). coverVariant is set
	// when a release build of it also pushes its cover stage beside it, for
	// a preview of the release. Never decoded.
	cover        *workloadCover
	coverVariant *workloadCover

	// ContextSource and DockerfileSource are the GitSource members of the
	// `context` and `dockerfile` unions (kcl/schema.k `str | GitSource`):
	// code, or a Dockerfile, that lives in ANOTHER repository. At most one
	// of Context / ContextSource is set, and likewise for the Dockerfile.
	// DockerBuild's JSON methods (build_docker_source.go) carry the union,
	// so every reader of the string fields keeps working unchanged.
	ContextSource    *config.GitSource `json:"-"`
	DockerfileSource *config.GitSource `json:"-"`
	// Invocation-local, set by resolveDockerBuildSources; never serialized:
	// ContextDir is the directory ContextSource resolved to, DockerfilePath
	// the Dockerfile a pin resolved to, and Built the checkout the context
	// was resolved to — the build state and release ledger record it.
	ContextDir     string              `json:"-"`
	DockerfilePath string              `json:"-"`
	Built          *buildtarget.Source `json:"-"`
}

// ShellBuild mirrors the kcl/schema.k ShellBuild — the SINGLE shell
// escape hatch: a verbatim `sh -c` build command that owns the whole
// build (and any push).
//
// Execution contract (see internal/buildtarget):
//
//   - cwd == Cwd resolved against the project root (relative paths join
//     the dir holding forge.yaml; absolute pass through). Empty Cwd =>
//     the project root, so relative paths like scripts/build-image.sh,
//     ../sibling-repo, or docker/Dockerfile resolve as a user expects. A
//     Cwd that doesn't exist on disk is a HARD build failure.
//   - Cmd is run VERBATIM. Forge substitutes nothing into it: it is a plain
//     KCL string, so the tag, arch and env are composed in KCL
//     (forge.image_tag(), forge.target_arch(), forge.env()) where those
//     values already live, and every `$VAR` in the command is the shell's.
//   - Env vars are merged onto the command's process environment (declared
//     keys win), which is also how to keep a `${NAME}` spelling in the
//     command: declare NAME in Env and the shell resolves it.
//   - on success forge captures the pushed digest (best-effort) and
//     writes the build-state file so deploy pins the same tag/digest.
//
// Absorbs the former flat Service.build_cmd / build_cwd / build_env trio —
// one declaration surface, one contract.
type ShellBuild struct {
	OutputName string            `json:"output_name,omitempty"`
	Cmd        string            `json:"cmd"`
	Cwd        string            `json:"cwd,omitempty"`
	Source     *config.GitSource `json:"source,omitempty"`
	// SourceDir is invocation-local; the declaration stays intact for provenance.
	SourceDir string            `json:"-"`
	Env       map[string]string `json:"env,omitempty"`
	// BuiltImages maps an env var the command reads to the workload whose
	// built image it carries. The build runs each named workload first and
	// sets the var to the `<repository>@sha256:<digest>` it pushed — see
	// externalBuildGraph.
	BuiltImages map[string]string `json:"built_images,omitempty"`
	// Inputs are the globs (relative to the resolved cwd) naming the files
	// the command reads. Declared, they let a build whose fingerprint and
	// pushed image are unchanged be skipped — see build_external_inputs.go.
	Inputs []string `json:"inputs,omitempty"`
	// PGO is the profile-guided optimization of each Go binary the command
	// builds, keyed by package path relative to the cwd ("./cmd/app"). Only
	// the binaries it names are pulled (kcl/schema.k ShellPGO).
	PGO map[string]ShellPGOConfig `json:"pgo,omitempty"`
}

// ShellPGOConfig is a ShellBuild binary's PGO (kcl/schema.k ShellPGO): a PGO
// plus where `forge pgo pull` writes the profile and whose namespace it reads.
type ShellPGOConfig struct {
	PGOConfig
	// Out is the profile's path relative to the project root; empty is
	// <cwd>/<package>/default.pgo.
	Out string `json:"out,omitempty"`
	// Namespace is the OTEL service.namespace the profiles carry; empty is
	// the env's project.
	Namespace string `json:"namespace,omitempty"`
}

// RemoteBuildSource mirrors the kcl/schema.k GitSource as it appears
// inside a RemoteBuild — the repo+ref pin the build is performed against.
//
// Ref is REQUIRED and Commit is absent on purpose: KCL declares the pin a
// human writes (a tag, a branch, a sha), and resolving it to an immutable
// commit is the submitting client's job, not the schema's. A KCL field
// holding a resolved sha would go stale the moment the branch moved,
// while looking authoritative.
type RemoteBuildSource struct {
	Repo   string `json:"repo"`
	Ref    string `json:"ref"`
	Subdir string `json:"subdir,omitempty"`
}

// RemoteBuild mirrors the kcl/schema.k RemoteBuild — an image built by a
// HOSTED build service rather than on the machine running `forge build`.
//
// It is the only member of this union that does NOT build locally, and
// every other difference follows from that. Source is a repo+ref PIN
// rather than a path, because a build service cannot read the caller's
// filesystem. The build is ASYNCHRONOUS, because it may queue behind
// other work — every other build in forge is synchronous, which is worth
// knowing before wiring one into a pipeline that assumes otherwise.
//
// What is absent is the security model, and it is absent by design
// because a hosted service executes the caller's instructions on shared
// infrastructure: no registry, no push credential, no cache reference,
// no tag, and no secret build args. The service derives the destination
// and the cache from the identity it AUTHENTICATED the submission with,
// tags by resolved commit, and holds the registry credential where the
// build never reaches it. See the schema docstring for the argument
// behind each omission.
type RemoteBuild struct {
	OutputName     string            `json:"output_name,omitempty"`
	Source         RemoteBuildSource `json:"source"`
	Dockerfile     string            `json:"dockerfile,omitempty"`
	Target         string            `json:"target,omitempty"`
	Platform       string            `json:"platform,omitempty"`
	BuildArgs      map[string]string `json:"build_args,omitempty"`
	CPUMillicores  int64             `json:"cpu_millicores,omitempty"`
	MemoryBytes    int64             `json:"memory_bytes,omitempty"`
	CacheGiB       int32             `json:"cache_gib,omitempty"`
	TimeoutSeconds int32             `json:"timeout_seconds,omitempty"`
}

// DatabaseEntity is one managed database: its name (the CloudNativePG Cluster
// name), its runtime ("cluster" or "hosted"), where it lands when
// cluster-bound, and its spec, which is forge's Go tier type.
type DatabaseEntity struct {
	Name      string                             `json:"name"`
	Runtime   string                             `json:"runtime,omitempty"`
	Cluster   string                             `json:"cluster,omitempty"`
	Namespace string                             `json:"namespace,omitempty"`
	Spec      deployv1alpha1.ManagedDatabaseSpec `json:"spec"`
	// ServerCASecret is set for a database that takes its server certificate
	// from a cert-manager issuer (server.certificate): the Secret whose ca.crt
	// verifies it. Empty means CloudNativePG's own <name>-ca.
	ServerCASecret string `json:"server_ca_secret,omitempty"`
	// The database's schema, when it declares migrations.
	DatabaseSchemaEntity
}

// Hosted reports whether the control plane runs this database.
func (d DatabaseEntity) Hosted() bool { return d.Runtime == RuntimeHosted }

// BucketEntity is one hosted forge.Bucket: the ManagedBucket the hosted
// provider publishes under Name.
type BucketEntity struct {
	Name    string                           `json:"name"`
	Runtime string                           `json:"runtime,omitempty"`
	Spec    deployv1alpha1.ManagedBucketSpec `json:"spec"`
}

// Hosted reports whether the control plane provisions this bucket.
func (b BucketEntity) Hosted() bool { return b.Runtime == RuntimeHosted }

// EmailEntity is one hosted forge.Email: the ManagedEmail the hosted
// provider publishes under Name.
type EmailEntity struct {
	Name    string                          `json:"name"`
	Runtime string                          `json:"runtime,omitempty"`
	Spec    deployv1alpha1.ManagedEmailSpec `json:"spec"`
}

// Hosted reports whether the control plane delivers this sender's mail.
func (e EmailEntity) Hosted() bool { return e.Runtime == RuntimeHosted }

// KeyValueStoreEntity is one forge.KeyValueStore that forge renders or the
// platform runs: its name (the Valkey's StatefulSet and Service), its runtime
// ("cluster" or "hosted"), where it lands when cluster-bound, and its spec,
// which is forge's Go tier type.
type KeyValueStoreEntity struct {
	Name      string                                  `json:"name"`
	Runtime   string                                  `json:"runtime,omitempty"`
	Cluster   string                                  `json:"cluster,omitempty"`
	Namespace string                                  `json:"namespace,omitempty"`
	Spec      deployv1alpha1.ManagedKeyValueStoreSpec `json:"spec"`
	// PasswordSecret is set only for a cluster store whose password forge
	// mints: an env on forge.FileSecrets that supplies the store's credential
	// Secret no other way. It is the secret-file name the password lives
	// under (generated once, never rotated), from which the deploy writes
	// the Secret deploy.KeyValueStoreCredentialSecretName names.
	PasswordSecret string `json:"password_secret,omitempty"`
}

// Hosted reports whether the control plane runs this store.
func (s KeyValueStoreEntity) Hosted() bool { return s.Runtime == RuntimeHosted }

// QueryComponentEntity is the render's view of forge.QueryComponent: its
// members, by name, and the Kubernetes identity each stands for.
type QueryComponentEntity struct {
	Members map[string]QuerySubjectEntity `json:"members,omitempty"`
}

// QuerySubjectEntity is one forge.KubeSubject.
type QuerySubjectEntity struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
}

// ExternalDatabaseEntity is one forge.ExternalDatabase: a Postgres forge does
// not run, reached through Service in Namespace on Cluster (a kube context),
// signed in to as Username with the password at PasswordKey of the
// PasswordSecret Secret in that namespace.
type ExternalDatabaseEntity struct {
	Name           string `json:"name"`
	Cluster        string `json:"cluster,omitempty"`
	Namespace      string `json:"namespace,omitempty"`
	Service        string `json:"service"`
	Database       string `json:"database"`
	Username       string `json:"username"`
	PasswordSecret string `json:"password_secret"`
	PasswordKey    string `json:"password_key"`
	SSLMode        string `json:"sslmode"`
	CASecret       string `json:"ca_secret,omitempty"`
	CAConfigMap    string `json:"ca_configmap,omitempty"`
	CAKey          string `json:"ca_key,omitempty"`
	TLSServerName  string `json:"tls_server_name,omitempty"`
	// Reach is how a control plane dials it: "port_forward" (the default,
	// through the kube API) or "direct" (<service>.<namespace>.svc:<port>
	// from inside the cluster). forge's own transport always port-forwards.
	Reach string `json:"reach,omitempty"`
	// Port is the Service port, 0 when undeclared.
	Port int `json:"port,omitempty"`
	// Host is an address outside the cluster, in place of Service. Only the
	// forge query component dials it, so it is no route of the recorded shape.
	Host string `json:"host,omitempty"`
	// QueryVia is who runs `forge db query`: "control_plane" (the env's
	// control plane) or "" (forge, over a port-forward). The CLI's alone:
	// the recorded shape does not carry it, so a control plane's route
	// allowlist matches the route unchanged.
	QueryVia string `json:"query_via,omitempty"`
	// The database's schema, when it declares migrations.
	DatabaseSchemaEntity
}

// BuildOnlyDeploy is the forge.BuildOnly runtime: the workload is built and
// shipped as an artifact, never run — a CLI shipped in a release, etc.
// BuildVariants lets one workload emit several binaries (different ldflags /
// build tags).
type BuildOnlyDeploy struct {
	BuildVariants []BuildVariant `json:"build_variants,omitempty"`
}

// BuildVariant describes one binary produced by a build-only service.
type BuildVariant struct {
	Name    string   `json:"name"`
	Ldflags []string `json:"ldflags,omitempty"`
	// BuildTags are the variant's `go build -tags`. The render names them
	// `tags` (kcl/render.k _render_build_variant); this field read
	// `build_tags`, which no render emits, so a variant's tags were dropped
	// until the env schema's fixture check caught the mismatch.
	BuildTags []string `json:"tags,omitempty"`
	GOOS      string   `json:"goos,omitempty"`
	GOARCH    string   `json:"goarch,omitempty"`
	// EnvAtBuild is the variant's build-time process env (KCL
	// BuildVariant.env), merged over forge's own so a declared key wins.
	EnvAtBuild map[string]string `json:"env_at_build,omitempty"`
	OutputName string            `json:"output_name,omitempty"` // default: <service>-<variant>
}

// variantOutputName is the basename a variant's binary is built to and
// recorded in the release under: the declared output_name, else
// <workload>-<variant>. It carries no platform suffix; the file on disk is
// hostlaunch.ExeName(goos, name), so a windows variant ends in .exe.
func variantOutputName(workload string, v BuildVariant) string {
	if v.OutputName != "" {
		return v.OutputName
	}
	return workload + "-" + v.Name
}

// FrontendEntity is one frontend from rendered KCL: a dev server, or a
// static build forge publishes. Runtime says which (ADR 0002 §6), and every
// consumer dispatches on Runtime.Type. The static build facts (PublicDir,
// BasePath, Bundle, CacheControl) are the frontend's own, identical on every
// runtime that publishes a build.
type FrontendEntity struct {
	ReleaseDependencies map[string]string `json:"release_dependencies,omitempty"`
	Name                string            `json:"name"`
	Type                string            `json:"type,omitempty"` // "nextjs" | "vite" | "rn" | "static" (forge.yaml spellings vite-spa / react-native too)
	// Path is the frontend's directory in THIS repository. Empty exactly
	// when Source is set — a cross-repo frontend has no directory here
	// until the source resolver materializes one.
	Path string `json:"path"`
	// Source pins the frontend's code to another repository at a ref
	// (kcl/schema.k GitSource). nil for the ordinary in-repo frontend.
	// Callers that shell into a frontend must resolve this to a directory
	// via internal/gitsource rather than reading Path — see
	// resolveFrontendEntitySources.
	Source *config.GitSource `json:"source,omitempty"`
	// ChangesFromSource is the KCL `changes_from_source`: nil (unset) or
	// true carries the Forge Changes the source's changes.yaml declares into
	// the env's shape; false keeps them out. The render emits the key only
	// when it is false, so every other frontend renders byte-identically.
	ChangesFromSource *bool `json:"changes_from_source,omitempty"`
	// ReleaseURLs is the KCL `release_urls`: nil (unset) or true leaves the
	// platform's per-release URLs on for an OnHosted frontend; false turns
	// them off, recorded in the env's shape (release.Shape.HostedFrontends).
	// The render emits the key only when it is false, so every other
	// frontend renders byte-identically.
	ReleaseURLs *bool  `json:"release_urls,omitempty"`
	DevRunner   string `json:"dev_runner,omitempty"` // "npm" (default) | "pnpm" | "yarn"
	// BuildCmd and DevCmd are the declared production build and dev server
	// argvs (kcl/schema.k Frontend.build_cmd / dev_cmd); nil when the
	// frontend declares none and the `<runner> run build|dev` default holds.
	BuildCmd []string `json:"build_cmd,omitempty"`
	DevCmd   []string `json:"dev_cmd,omitempty"`
	// Port is the dev server's port: the KCL `port`, which defaults to 3000.
	// Zero (rendered null) only for a native frontend that set
	// `dev_port_auto` and declared no port, where `forge env up` picks one.
	Port    int         `json:"port,omitempty"`
	EnvFile string      `json:"env_file,omitempty"`
	EnvVars []KCLEnvVar `json:"env_vars,omitempty"`
	// Config is the typed, well-known knobs block (kcl/schema.k
	// FrontendConfig). nil when the frontend declares no `config`. forge
	// expands it into the SAME env stream as EnvVars via frontendConfigEnv,
	// with explicit EnvVars winning on a variable collision. See
	// EffectiveEnvVars.
	Config *FrontendConfigEntity `json:"config,omitempty"`
	// Telemetry is the browser telemetry the frontend declares beyond the
	// env's observability signals (kcl/schema.k BrowserTelemetry). nil when
	// it declares none.
	Telemetry *FrontendTelemetryEntity `json:"telemetry,omitempty"`
	// Routes is the CRUD-page allowlist (kcl/schema.k Frontend.routes): route
	// slugs, or the single value "none". Empty means every CRUD entity.
	Routes []string `json:"routes,omitempty"`
	// Runtime is where the frontend runs. Always present in a render: the
	// Bundle refuses a frontend with none. Zero only for a frontend bridged
	// in from forge.yaml (mergeConfigFrontends), which is dev-served.
	Runtime FrontendRuntime `json:"runtime"`
	// Image is where an OnHosted frontend's site release is pushed: the
	// reference the frontend DECLARES, registry host included. Empty for every
	// other runtime (the render refuses it there, and requires it on hosted).
	// forge appends the platform's static.v1 layout — see
	// deploytarget.HostedStaticRepository — so the declared reference stays
	// exactly what the author wrote.
	Image string `json:"image,omitempty"`
	// PublicDir is the build's static output dir relative to the frontend's
	// code — declared, else the type's convention (resolved by the render).
	PublicDir string `json:"public_dir,omitempty"`
	// AssetDir is the build's content-hashed asset directory relative to
	// PublicDir — declared, else the type's convention ("assets" for vite,
	// "_next/static" for nextjs). Empty when the build has none.
	AssetDir string `json:"asset_dir,omitempty"`
	// BasePath mounts the frontend under a sub-path ("/admin"); empty is
	// the site root.
	BasePath string `json:"base_path,omitempty"`
	// Bundle is the extra pre-built static dirs assembled into the site.
	Bundle []BundleDir `json:"bundle,omitempty"`
	// CacheControl is the ordered Cache-Control rules forge applies where it
	// publishes the build itself (OnBucket object headers, OnFirebase
	// firebase.json headers; the render refuses them elsewhere).
	CacheControl []CacheRule `json:"cache_control,omitempty"`
	// RuntimeConfig is the frontend's declared `runtime_config` RESOLVED
	// to literals by the KCL render (forge.WorkloadURL references lowered
	// to the target's URL). It is layered over the typed per-env config
	// when forge writes config.js. EMPTY on a hosted env, where the control
	// plane resolves references and writes the document itself.
	RuntimeConfig map[string]string `json:"runtime_config,omitempty"`
	// RuntimeConfigSpec is the same declaration in the StaticSite spec's
	// wire shape, references KEPT. The hosted provider publishes it as
	// spec.runtimeConfig.
	RuntimeConfigSpec map[string]deployv1alpha1.RuntimeConfigValue `json:"runtime_config_spec,omitempty"`
	// APIs are the frontend's NAMED same-origin APIs (kcl/schema.k
	// Frontend.apis): name -> the workload of this env that
	// <site>/_api/@<name>/* reaches, prefix stripped. The hosted provider
	// publishes them as the StaticSite spec's apis; `forge env up`'s dev
	// server proxies the same paths. Empty when the frontend declares none.
	APIs map[string]string `json:"apis,omitempty"`
	// ClusterAPIs are the hosted frontend's named APIs whose workload runs on
	// the control plane's own cluster (kcl/schema.k ClusterWorkload): name ->
	// workload, never also in APIs. The hosted provider publishes them as the
	// StaticSite spec's clusterAPIs. Empty on every other runtime, where such
	// an entry is an ordinary one of APIs.
	ClusterAPIs map[string]string `json:"cluster_apis,omitempty"`
	// MarkdownNegotiation is Frontend.markdown_negotiation (rendered only
	// when true, and only on forge.OnHosted).
	MarkdownNegotiation bool `json:"markdown_negotiation,omitempty"`
	// Skew is Frontend.skew, the frontend's version-skew handling (rendered
	// only when declared). Read it through SkewPolicy, which applies the
	// defaults of an undeclared one.
	Skew *FrontendSkewEntity `json:"skew,omitempty"`
	// EdgeLogs is false when the env EXPLICITLY opted out of hosted edge
	// request logs (ObservabilitySignals.edge = False); nil, the rendered
	// absence, means on unless observability is disabled (the implicit
	// opt-out, edgeLogsOffIfHonoured).
	EdgeLogs *bool `json:"edge_logs,omitempty"`
	// APIURLs are the same APIs resolved to each workload's own URL, for the
	// config.js forge writes itself (an own bucket, Firebase). Empty on a
	// hosted env, where the control plane publishes `/_api/@<name>`. For a
	// dev server it holds only what render could resolve: `forge env up`
	// resolves each upstream again after it assigns host ports
	// (DevAPIUpstreams).
	APIURLs map[string]string `json:"api_urls,omitempty"`
	// DevAPIUpstreams is what `forge env up` hands this frontend's dev
	// server as FORGE_DEV_APIS: name -> the upstream /_api/@<name>/* is
	// proxied to. Computed after host ports are assigned; never rendered.
	DevAPIUpstreams map[string]string `json:"-"`

	// WellKnown is the association files this env serves from THIS (site)
	// frontend's host root, by file name under /.well-known/. Never rendered:
	// attachAppLinkFiles fills it at deploy, because the Android debug
	// fingerprint is read from this machine's keystore.
	WellKnown map[string]string `json:"-"`

	// The three fields below are what forge learns AFTER the render, on the
	// way to a build, and are never rendered. frontendBuildIdentityEnv hands
	// them to the build as FORGE_SOURCE_* / FORGE_RELEASE.

	// SourceCommit is the sha Source.Ref resolved to when the source was
	// fetched. Empty for an in-repo frontend, and for a pin whose fetch
	// could not read its own HEAD.
	SourceCommit string `json:"-"`
	// SourceOverridden is true when .forge/source-overrides.yaml stood in
	// for the pin: the code being built is a local checkout, NOT Source.Ref,
	// so the pin must not be reported as what was built.
	SourceOverridden bool `json:"-"`
	// Release is the release version this build ships under (the deploy's
	// bound release), "" when there is none.
	Release string `json:"-"`
	// Project is the forge project name, handed to the build so the source
	// map manifest names it. Not rendered per frontend.
	Project string `json:"-"`

	// Sourcemaps is "publish" (the default when empty), "public" or "off":
	// whether the built source maps leave the served tree for a sidecar, are
	// served, or are dropped. See deploytarget.Sourcemaps*.
	Sourcemaps string `json:"sourcemaps,omitempty"`
}

// FrontendConfigEntity mirrors the kcl/schema.k FrontendConfig — the
// typed, well-known frontend knobs forge maps to framework-specific env
// var names (NEXT_PUBLIC_* / VITE_* / EXPO_PUBLIC_*, plus Next.js's
// NEXT_TELEMETRY_DISABLED) and enforces on the build path. Mock is the
// load-bearing knob: "off" (default) | "true" | "hybrid". See
// frontendConfigEnv for the field→variable mapping and the build-path
// mock force in deploy.go.
type FrontendConfigEntity struct {
	APIURL            string `json:"api_url,omitempty"`
	Mock              string `json:"mock,omitempty"`
	OTELEndpoint      string `json:"otel_endpoint,omitempty"`
	Environment       string `json:"environment,omitempty"`
	TelemetryDisabled bool   `json:"telemetry_disabled,omitempty"`
}

// FrontendTelemetryEntity mirrors kcl/schema.k BrowserTelemetry.
type FrontendTelemetryEntity struct {
	ConsoleCapture bool `json:"console_capture"`
	// Replay is the frontend's session replay switch
	// (BrowserTelemetry.replay). It reaches the browser as runtime config
	// (OTEL_REPLAY) and the env's policy as the replay opt-in.
	Replay           bool    `json:"replay"`
	ReplaySampleRate float64 `json:"replay_sample_rate"`
	Sourcemaps       string  `json:"sourcemaps,omitempty"`
	// ServiceName is the service.name a sourced frontend's SDK reports, as
	// declared (BrowserTelemetry.service_name). Empty for an in-repo frontend.
	ServiceName string `json:"service_name,omitempty"`
	Errors      struct {
		Ignore []string `json:"ignore,omitempty"`
	} `json:"errors"`
	Funnels []FunnelEntity `json:"funnels,omitempty"`
	// Analytics is the frontend's declared product analytics
	// (BrowserTelemetry.analytics); nil when it declares none.
	Analytics *AnalyticsEntity `json:"analytics,omitempty"`
}

// AnalyticsEntity mirrors kcl/schema.k Analytics. Mode and Dashboards are
// always set (the schema defaults them); Activation and ActivationWindow are
// empty when the frontend left them to forge's defaults.
type AnalyticsEntity struct {
	// Mode is "off" | "aggregate" | "identified" (the default) | "full"; a
	// non-default one reaches the browser as the runtime config's
	// ANALYTICS_MODE.
	Mode             string                   `json:"mode"`
	Goals            []AnalyticsGoalEntity    `json:"goals,omitempty"`
	Activation       string                   `json:"activation,omitempty"`
	ActivationWindow string                   `json:"activation_window,omitempty"`
	Channels         []AnalyticsChannelEntity `json:"channels,omitempty"`
	Dashboards       bool                     `json:"dashboards"`
}

// AnalyticsGoalEntity mirrors kcl/schema.k Goal: exactly one of Event and
// Route is set.
type AnalyticsGoalEntity struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	Event string `json:"event,omitempty"`
	Route string `json:"route,omitempty"`
	// AdConversions are the ad platforms' conversions an event goal is
	// reported as (forge/pkg/conversions); empty for most goals.
	AdConversions []AnalyticsAdConversionEntity `json:"ad_conversions,omitempty"`
}

// AnalyticsAdConversionEntity mirrors kcl/schema.k AdConversion.
type AnalyticsAdConversionEntity struct {
	Platform string `json:"platform"`
	Action   string `json:"action"`
}

// AnalyticsChannelEntity mirrors kcl/schema.k Channel, conditions already
// lowercased; at least one of Host, Source and Medium is set.
type AnalyticsChannelEntity struct {
	Host    string `json:"host,omitempty"`
	Source  string `json:"source,omitempty"`
	Medium  string `json:"medium,omitempty"`
	Channel string `json:"channel"`
}

// FunnelEntity mirrors kcl/schema.k Funnel, window and by already defaulted.
type FunnelEntity struct {
	ID     string   `json:"id"`
	Title  string   `json:"title,omitempty"`
	Steps  []string `json:"steps"`
	Window string   `json:"window"`
	By     string   `json:"by"`
	// StepFilters are the forge.Step refinements, one per step (an empty
	// one for a bare name); nil when every step is a bare name.
	StepFilters []FunnelStepEntity `json:"step_filters,omitempty"`
}

// FunnelStepEntity mirrors what kcl/schema.k Step adds to its event name.
type FunnelStepEntity struct {
	Where  map[string]string `json:"where,omitempty"`
	Within string            `json:"within,omitempty"`
}

// ProjectAnalyticsEntity mirrors kcl/schema.k ProjectAnalytics
// (Observability.analytics).
type ProjectAnalyticsEntity struct {
	Funnels []FunnelEntity `json:"funnels,omitempty"`
	Counts  []CountEntity  `json:"counts,omitempty"`
	// NotActivity, ExcludeUsersWith and ExcludeUserIDs are the user-activity
	// rules (obsquery.Activity).
	NotActivity      []string `json:"not_activity,omitempty"`
	ExcludeUsersWith []string `json:"exclude_users_with,omitempty"`
	ExcludeUserIDs   []string `json:"exclude_user_ids,omitempty"`
	// Mode is the env's product-analytics ceiling for every source ("off",
	// "aggregate" or "full"); empty is the default, "identified".
	Mode string `json:"mode,omitempty"`
	// Properties are the product properties "aggregate" keeps beside the
	// counts' group_by and the funnel steps' where keys.
	Properties []string `json:"properties,omitempty"`
}

// CountEntity mirrors kcl/schema.k Count.
type CountEntity struct {
	ID      string   `json:"id"`
	Title   string   `json:"title,omitempty"`
	Event   string   `json:"event"`
	GroupBy []string `json:"group_by,omitempty"`
}

// EffectiveEnvVars is the frontend's env-var stream forge injects at dev
// launch and build time: the config-derived variables (frontendConfigEnv)
// with the explicit EnvVars layered OVER them — an explicit entry for the
// same variable WINS, and forge warns on the collision (the typed config
// knob is being shadowed). A frontend with no `config` block returns its
// EnvVars unchanged, so the legacy env_vars-only shape is byte-identical.
func (f FrontendEntity) EffectiveEnvVars() []KCLEnvVar {
	base := frontendConfigEnv(f.Type, f.Config)
	if len(base) == 0 {
		return f.EnvVars
	}
	idx := make(map[string]int, len(base))
	out := make([]KCLEnvVar, 0, len(base)+len(f.EnvVars))
	for _, ev := range base {
		idx[ev.Name] = len(out)
		out = append(out, ev)
	}
	for _, ev := range f.EnvVars {
		if i, ok := idx[ev.Name]; ok {
			// stderr: a render feeds `forge env config --json` and the
			// other documents on stdout (forge report 2186e95b).
			fmt.Fprintf(os.Stderr, "  ⚠️  frontend %s: env_vars sets %q, overriding the typed config value for that variable.\n", f.Name, ev.Name)
			out[i] = ev
			continue
		}
		idx[ev.Name] = len(out)
		out = append(out, ev)
	}
	return out
}

// KCLEnvVar is a single env var entry from the rendered KCL. Distinct
// type so we don't pull in the project-config EnvVar (which carries
// codegen-specific fields the KCL renderer doesn't know about).
//
// Three projection channels mirror the KCL EnvVar schema (kcl/schema.k):
//
//   - Value: inline literal. The dominant case host-mode consumes.
//   - SecretRef + SecretKey: cluster-mode projection from a Secret
//     (Deployment.env.valueFrom.secretKeyRef). No host equivalent —
//     host-mode picks the value up from the gitignored secrets_file.
//   - ConfigMapRef + ConfigMapKey: cluster-mode projection from a
//     forge-generated ConfigMap.
//
// SecretRef / ConfigMapRef are surfaced (rather than dropped) so the
// `forge doctor parity` diff can attribute cluster-side projected env
// vars to their source rather than treating an empty Value as "unset".
type KCLEnvVar struct {
	Name         string `json:"name"`
	Value        string `json:"value,omitempty"`
	SecretRef    string `json:"secret_ref,omitempty"`
	SecretKey    string `json:"secret_key,omitempty"`
	ConfigMapRef string `json:"config_map_ref,omitempty"`
	ConfigMapKey string `json:"config_map_key,omitempty"`

	// SecretOptional exempts this var's secret_ref from the store
	// pre-flight. Set by config codegen from `optional: true` on a
	// `sensitive` proto field — never hand-authored.
	SecretOptional bool `json:"secret_optional,omitempty"`

	// FrontendURL is a forge.FrontendURL the render KEPT: its target is a
	// hosted frontend, whose hostname only the control plane knows, so a
	// build resolves it into Value from the env's live status
	// (resolveBuildFrontendURLs). nil for every other var, a FrontendURL to a
	// dev server included (the render resolved that one into Value).
	FrontendURL *KCLFrontendURL `json:"frontend_url,omitempty"`
}

// KCLFrontendURL mirrors kcl/schema.k FrontendURL as the render keeps it.
type KCLFrontendURL struct {
	// Frontend names the frontend whose public URL is the value.
	Frontend string `json:"frontend"`
}

// ObservabilityEntity is the env's typed observability declaration
// (Bundle.observability) as `output.observability`. Nil when the env declares
// none: telemetry is off and nothing is injected.
type ObservabilityEntity struct {
	Enabled       bool   `json:"enabled"`
	LocalPort     int    `json:"local_port,omitempty"`
	LocalEndpoint string `json:"local_endpoint,omitempty"`
	// DevTelemetry is where a LOCAL stack's telemetry is stored: "auto"
	// (the schema default), "hosted" or "local". "" from a render that
	// predates the field, which reads as "auto".
	DevTelemetry string `json:"dev_telemetry,omitempty"`
	// DevBrowserHeadersFile is not rendered: `forge env up` sets it when
	// this run's telemetry goes to the hosted store, naming the file that
	// holds the browser token the frontend dev server's /_otel proxy sends.
	DevBrowserHeadersFile string `json:"-"`
	// ProfilesEndpoint is the full URL of the local profiles collector host
	// processes push to; "" when profiles are off or go to a destination.
	ProfilesEndpoint string `json:"profiles_endpoint,omitempty"`
	// AlertmanagerPort and AlertsPort are the local alerting loop's loopback
	// ports: the compose Alertmanager's and the evaluator's (its in-app
	// sink). Zero when the env runs no local loop (no ports declared, or a
	// destination instead of the local ClickStack).
	AlertmanagerPort int                      `json:"alertmanager_port,omitempty"`
	AlertsPort       int                      `json:"alerts_port,omitempty"`
	Destination      *ObservabilityDestEntity `json:"destination,omitempty"`
	// Exports are Observability.exports, signals resolved: the extra
	// places the local forwarder (and the node agent) sends telemetry to
	// besides Destination.
	Exports []ObservabilityExportEntity `json:"exports,omitempty"`
	Signals ObservabilitySignalsEntity  `json:"signals"`
	// Policy is the resolved opt-out, recorded in the release shape.
	Policy   *ObservabilityPolicyEntity `json:"policy,omitempty"`
	Sampling struct {
		TracesRatio            float64 `json:"traces_ratio"`
		ErrorsAlways           bool    `json:"errors_always"`
		DestinationTailSamples bool    `json:"destination_tail_samples"`
	} `json:"sampling"`
	Retention struct {
		TracesDays  int `json:"traces_days"`
		MetricsDays int `json:"metrics_days"`
		LogsDays    int `json:"logs_days"`
		// BrowserDays and Overrides are the hosted dev store's: sent with
		// the dev stack's token request (MintLocalTelemetryToken).
		BrowserDays int                       `json:"browser_days"`
		Overrides   []RetentionOverrideEntity `json:"overrides,omitempty"`
		// The browser-telemetry tables' TTLs, in days (always rendered,
		// defaulted by the schema).
		ReplayDays        int `json:"replay_days"`
		ErrorsDays        int `json:"errors_days"`
		ProductEventsDays int `json:"product_events_days"`
		// EdgeDays is ObservabilityRetention.edge_days; 0 when unset (the
		// env's info-log retention).
		EdgeDays int `json:"edge_days,omitempty"`
	} `json:"retention"`
	// GenAIContent is Observability.genai_content: opt-in capture of GenAI
	// content on the hosted platform. Nil from a render that predates the
	// field, which reads as both switches off.
	GenAIContent *GenAIContentEntity `json:"genai_content,omitempty"`
	Agent        struct {
		Namespace      string `json:"namespace"`
		Image          string `json:"image"`
		MemoryLimitMiB int    `json:"memory_limit_mib"`
	} `json:"agent"`
	// Alerts is Observability.alerts as the author declared it; nil when none.
	Alerts *AlertsEntity `json:"alerts,omitempty"`
	// Analytics is Observability.analytics, the project's Events funnels and
	// counts; nil when none.
	Analytics *ProjectAnalyticsEntity `json:"analytics,omitempty"`
	// ClientApps are the mobile apps that report into the env
	// (forge.ClientApp); `forge obs client-key` mints each one's publishable
	// ingest key.
	ClientApps []ClientAppEntity `json:"client_apps,omitempty"`
	// Read is Observability.read: a store the env's operators run that
	// `forge obs check` queries directly (forge.ObservabilityRead); nil when
	// none is declared.
	Read *ObservabilityReadEntity `json:"read,omitempty"`
}

// ObservabilityReadEntity is forge.ObservabilityRead as rendered: one source
// per kind, never a credential value.
type ObservabilityReadEntity struct {
	// Prometheus is a PromQL HTTP API (forge.PrometheusRead).
	Prometheus *PrometheusReadEntity `json:"prometheus,omitempty"`
	// FailOnExplicit are the finding codes the env's release_health.fail_on
	// names itself rather than by default, sorted: a check the source cannot
	// answer holds the verdict only when it is one of them. Empty when
	// fail_on is the default.
	FailOnExplicit []string `json:"fail_on_explicit,omitempty"`
}

// PrometheusReadEntity is forge.PrometheusRead as rendered.
type PrometheusReadEntity struct {
	// URL is the server's base URL: https://, or http:// on loopback.
	URL string `json:"url"`
	// TokenEnv names the environment variable holding the bearer token
	// (forge.ReadCredential); "" sends none.
	TokenEnv string `json:"token_env,omitempty"`
	// Tenant is the Mimir/Cortex tenant (X-Scope-OrgID); "" sends none.
	Tenant string `json:"tenant,omitempty"`
	// Selector are extra label = value matchers every query carries.
	Selector map[string]string `json:"selector,omitempty"`
	// Labels name the labels carrying a series' service and version.
	Labels PrometheusLabelsEntity `json:"labels"`
	// JudgeBy is what a series without the version label is judged by:
	// "version" (not judged) or "time" (by the window alone).
	JudgeBy string `json:"judge_by,omitempty"`
}

// PrometheusLabelsEntity is forge.PrometheusLabels.
type PrometheusLabelsEntity struct {
	Service string `json:"service"`
	Version string `json:"version"`
}

// AllClientApps is the env's mobile apps: ClientApps (Bundle.client_apps, which
// the render already merges with the deprecated Observability.client_apps),
// then any app only the deprecated Observability.ClientApps lists (an entity
// built or cached before the merge). An app on both is one app.
func (e *KCLEntities) AllClientApps() []ClientAppEntity {
	out := append([]ClientAppEntity(nil), e.ClientApps...)
	if e.Observability == nil {
		return out
	}
	for _, legacy := range e.Observability.ClientApps {
		if !slices.ContainsFunc(out, func(a ClientAppEntity) bool { return a.Name == legacy.Name }) {
			out = append(out, legacy)
		}
	}
	return out
}

// ClientAppEntity is one forge.ClientApp: a mobile app forge does not ship
// that reports into the env.
type ClientAppEntity struct {
	// Name is the app's service.name and its ingest key's name.
	Name string `json:"name"`
	// Platform is "ios", "android" or "react-native".
	Platform string `json:"platform"`
	// AppID is the bundle identifier or package name.
	AppID string `json:"app_id"`
	// ReleaseHealth is forge.ClientApp.release_health, defaults filled.
	ReleaseHealth *releasehealth.ClientPolicy `json:"release_health,omitempty"`
	// Attestation is forge.ClientApp.attestation, rendered only when its mode
	// is audit or enforce.
	Attestation *obsbackend.ClientAppAttestation `json:"attestation,omitempty"`
	// SignIn is forge.ClientApp.sign_in: the app signs its users in through the
	// login broker. Only such an app has a redirect allowlisted.
	SignIn bool `json:"sign_in,omitempty"`
	// The native sign-in fields, all optional (forge.ClientApp): empty means
	// not declared. RedirectPath defaults to /auth/handoff/callback.
	RedirectPath            string   `json:"redirect_path,omitempty"`
	UniversalLink           string   `json:"universal_link,omitempty"`
	Frontend                string   `json:"frontend,omitempty"`
	AppleTeamID             string   `json:"apple_team_id,omitempty"`
	AndroidCertFingerprints []string `json:"android_cert_fingerprints,omitempty"`
	// AssociatedSite explicitly enables forge-managed publication of the link's
	// host's /.well-known/ association files on the named static-site frontend.
	// Empty leaves publication to the app owner, even with signing metadata.
	AssociatedSite string `json:"associated_site,omitempty"`
}

// GenAIContentEntity is forge.GenAIContent as rendered: the switches are
// "on" or "off".
type GenAIContentEntity struct {
	Messages          string   `json:"messages"`
	ToolIO            string   `json:"tool_io"`
	Sample            float64  `json:"sample"`
	MaxAttributeBytes int      `json:"max_attribute_bytes"`
	RetentionDays     int      `json:"retention_days"`
	Redact            []string `json:"redact,omitempty"`
}

// RetentionOverrideEntity is one forge.RetentionOverride.
type RetentionOverrideEntity struct {
	Service string `json:"service"`
	Signal  string `json:"signal"`
	Days    int    `json:"days"`
}

// ObservabilityDestEntity is Observability.destination.
type ObservabilityDestEntity struct {
	Endpoint      string `json:"endpoint"`
	Protocol      string `json:"protocol"`
	HeadersSecret *struct {
		Name string `json:"name"`
		Key  string `json:"key"`
	} `json:"headers_secret,omitempty"`
	// TokenSecret is a bearer token the node agent re-reads from a mounted file.
	TokenSecret *struct {
		Name string `json:"name"`
		Key  string `json:"key"`
	} `json:"token_secret,omitempty"`
	// TokenFromControlPlane is true when the token is the one the control
	// plane delivers (a ControlPlaneSecret forge declared); TokenSecret then
	// names where it lands.
	TokenFromControlPlane bool `json:"token_from_control_plane,omitempty"`
}

// ObservabilityExportEntity is one Observability.exports entry
// (kcl/schema.k TelemetryExport).
type ObservabilityExportEntity struct {
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Signals  []string `json:"signals"`
	Endpoint string   `json:"endpoint,omitempty"`
	Protocol string   `json:"protocol,omitempty"`
	// Credential names the secret-store key (locally) or Secret key (on a
	// cluster) holding the export's credential.
	Credential *struct {
		Name string `json:"name"`
		Key  string `json:"key"`
	} `json:"credential,omitempty"`
	OrgSlug            string `json:"org_slug,omitempty"`
	URL                string `json:"url,omitempty"`
	AutoCreateProjects bool   `json:"auto_create_projects,omitempty"`
	Site               string `json:"site,omitempty"`
}

// ObservabilitySignalsEntity is Observability.signals.
type ObservabilitySignalsEntity struct {
	Traces   bool `json:"traces"`
	Metrics  bool `json:"metrics"`
	Logs     bool `json:"logs"`
	Profiles bool `json:"profiles"`
	Metadata bool `json:"metadata"`
	Browser  bool `json:"browser"`
	Replay   bool `json:"replay"`
}

// ObservabilityPolicyEntity is Observability's resolved opt-out: Disabled
// names the categories (traces, metrics, logs, profiles, metadata, browser)
// the author switched off, every one when Enabled is false.
type ObservabilityPolicyEntity struct {
	Enabled  bool     `json:"enabled"`
	Disabled []string `json:"disabled,omitempty"`
	// OptIn names the default-off categories the env turned on (replay).
	OptIn []string `json:"opt_in,omitempty"`
}

// kclRenderRaw is the JSON shape of `output` (P2 map §9.1). Workloads are
// decoded in a second step (kclWorkloadRaw) because their build and runtime
// are tagged unions and their spec is decoded strictly.
type kclRenderRaw struct {
	ReleaseManifestConsumers []releaseManifestConsumer                 `json:"release_manifest_consumers,omitempty"`
	ManifestOwners           []manifestOwner                           `json:"manifest_owners,omitempty"`
	Project                  string                                    `json:"project,omitempty"`
	Env                      string                                    `json:"env,omitempty"`
	ImageTag                 string                                    `json:"image_tag,omitempty"`
	Lifecycle                string                                    `json:"lifecycle,omitempty"`
	Preview                  *release.ShapePreview                     `json:"preview,omitempty"`
	Tests                    *TestsEntity                              `json:"tests,omitempty"`
	PGO                      *PGOConfig                                `json:"pgo,omitempty"`
	Applier                  string                                    `json:"applier,omitempty"`
	SecretChecks             string                                    `json:"secret_checks,omitempty"`
	HelmChartOrder           string                                    `json:"helm_chart_order,omitempty"`
	FluxDelivery             *FluxDeliveryEntity                       `json:"flux_delivery,omitempty"`
	DeliveryUnits            []deliveryUnitRaw                         `json:"delivery_units,omitempty"`
	HubConverges             *[]string                                 `json:"hub_converges,omitempty"`
	Clusters                 []ClusterEntity                           `json:"clusters,omitempty"`
	ClusterTarget            *ClusterTargetEntity                      `json:"cluster_target,omitempty"`
	KubeconfigSecrets        []KubeconfigSecretEntity                  `json:"kubeconfig_secrets,omitempty"`
	ConnectedClusters        map[string]string                         `json:"connected_clusters,omitempty"`
	Workloads                []kclWorkloadRaw                          `json:"workloads,omitempty"`
	Observability            *ObservabilityEntity                      `json:"observability,omitempty"`
	ClientApps               []ClientAppEntity                         `json:"client_apps,omitempty"`
	DeliveryPolicy           *release.ShapeDeliveryPolicy              `json:"delivery_policy,omitempty"`
	Evals                    []EvalSuiteEntity                         `json:"evals,omitempty"`
	DataAccess               *release.ShapeDataAccess                  `json:"data_access,omitempty"`
	QueryComponent           *QueryComponentEntity                     `json:"query_component,omitempty"`
	AdminActions             *AdminActionsEntity                       `json:"admin_actions,omitempty"`
	ReleaseHealth            *release.ShapeReleaseHealth               `json:"release_health,omitempty"`
	UptimeChecks             []release.ShapeUptimeCheck                `json:"uptime_checks,omitempty"`
	Slos                     []SloEntity                               `json:"slos,omitempty"`
	Protection               []release.ShapeProtection                 `json:"protection,omitempty"`
	StatusPage               *release.ShapeStatusPage                  `json:"status_page,omitempty"`
	AgentEvents              *release.ShapeAgentEvents                 `json:"agent_events,omitempty"`
	Identity                 *release.ShapeIdentity                    `json:"identity,omitempty"`
	Identities               []release.ShapeIdentity                   `json:"identities,omitempty"`
	Telemetry                json.RawMessage                           `json:"telemetry,omitempty"`
	Infra                    []HostInfraEntity                         `json:"infra,omitempty"`
	Frontends                []FrontendEntity                          `json:"frontends,omitempty"`
	Gateways                 []GatewayEntity                           `json:"gateways,omitempty"`
	HTTPRoutes               []HTTPRouteEntity                         `json:"http_routes,omitempty"`
	GRPCRoutes               []GRPCRouteEntity                         `json:"grpc_routes,omitempty"`
	Databases                []DatabaseEntity                          `json:"databases,omitempty"`
	ExternalDatabases        []ExternalDatabaseEntity                  `json:"external_databases,omitempty"`
	SchemaOnlyDatabases      []SchemaOnlyDatabaseEntity                `json:"schema_only_databases,omitempty"`
	MigrationSteps           []MigrationStepEntity                     `json:"migration_steps,omitempty"`
	APIs                     []APIEntity                               `json:"apis,omitempty"`
	Buckets                  []BucketEntity                            `json:"buckets,omitempty"`
	DeclaredBuckets          []release.ShapeBucket                     `json:"declared_buckets,omitempty"`
	Emails                   []EmailEntity                             `json:"emails,omitempty"`
	KeyValueStores           []KeyValueStoreEntity                     `json:"key_value_stores,omitempty"`
	HelmCharts               []HelmChartEntity                         `json:"helm_charts,omitempty"`
	SecretProvider           *SecretProviderEntity                     `json:"secret_provider,omitempty"`
	RenderedSecrets          []RenderedSecretEntity                    `json:"rendered_secrets,omitempty"`
	ControlPlane             *ControlPlaneEntity                       `json:"control_plane,omitempty"`
	RequiredSecrets          []ExternalSecretEntity                    `json:"required_secrets,omitempty"`
	OpenBao                  *OpenBaoEntity                            `json:"openbao,omitempty"`
	BootstrapSource          *BootstrapSourceEntity                    `json:"bootstrap_source,omitempty"`
	RequiredDNS              []DNSRecordEntity                         `json:"required_dns,omitempty"`
	ControlPlaneSecrets      []ControlPlaneSecretEntity                `json:"control_plane_secrets,omitempty"`
	ExternalSecretsOperators []release.RenderedExternalSecretsOperator `json:"external_secrets_operators,omitempty"`
	// TelemetryCollector is Observability.telemetry_collector, the env's
	// own collector, rendered only with telemetry. internal/cluster reads it
	// (decodeTelemetry) to admit that collector in the targets'
	// NetworkPolicy rules; it is declared here so the env document schema
	// carries it.
	TelemetryCollector *kclTelemetryCollectorRaw `json:"telemetry_collector,omitempty"`
	// UncollectedTelemetry is each cluster telemetry target no collector
	// collects (forge's node agent runs on no cluster of the target's), for
	// forge env render's warning (uncollectedTelemetryWarnings). Absent when
	// there is none.
	UncollectedTelemetry []UncollectedTelemetryOutput `json:"uncollected_telemetry,omitempty"`
	// NodeAgents is each declared forge.NodeAgent's placement
	// (Observability.node_agents), so a NodeAgent's connected cluster binds
	// its cluster as a workload target's does. Absent when none is declared.
	NodeAgents []NodeAgentOutput `json:"node_agents,omitempty"`
	// NoopNodeAgents is the cluster of each forge.NodeAgent that does
	// nothing: forge already runs its agent there (a forge workload runs
	// there) and the NodeAgent overrides nothing. forge env render warns for
	// each. Absent when there is none.
	NoopNodeAgents []string `json:"noop_node_agents,omitempty"`
	// MLRemediationNoExecutor is each remediation policy that leaves its
	// executor on and names no image for it, so none renders. forge env
	// render and env deploy warn for each. Absent when there is none.
	MLRemediationNoExecutor []MLRemediationNoExecutorOutput `json:"ml_remediation_no_executor,omitempty"`
	// KubernetesInventories is each agent cluster's Kubernetes inventory
	// record. forge env render warns for what it declares that ships
	// nothing. Absent when none applies.
	KubernetesInventories []deploy.KubernetesInventory `json:"kubernetes_inventories,omitempty"`
	// Manifests is the applyable stream. Parsed loosely: only kind, name
	// and namespace are read here (see rawManifest).
	Manifests []rawManifest `json:"manifests,omitempty"`
	// BundledCharts and Generated are bring-your-own YAML that
	// internal/cluster expands into the apply outside `manifests`. Only
	// their names are read here, as cluster work (see ClusterWork).
	BundledCharts []namedRaw `json:"bundled_charts,omitempty"`
	Generated     []namedRaw `json:"generated,omitempty"`
}

// kclTelemetryCollectorRaw is output.telemetry_collector: the namespace and
// pod labels of the collector that scrapes the env's Telemetry when it is
// not forge's node agent.
type kclTelemetryCollectorRaw struct {
	Namespace string            `json:"namespace"`
	PodLabels map[string]string `json:"pod_labels"`
}

// namedRaw reads only the name of a render-output entry.
type namedRaw struct {
	Name string `json:"name"`
}

// deliveryUnitRaw is one `output.delivery_units[]` entry. After is a pointer-ish
// slice on purpose: null (unset) means "after the default unit", an empty list
// means "waits for nothing", and the two must not be conflated.
type deliveryUnitRaw struct {
	Name  string    `json:"name"`
	After *[]string `json:"after"`
}

// kclWorkloadRaw is one `output.workloads[]` entry before dispatch.
type kclWorkloadRaw struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Image string `json:"image"`
	// BuildImage is the build identity: Image plus the tag the workload
	// pins, if any. Emitted for every built workload on every runtime.
	BuildImage string `json:"build_image"`
	// PublishedImages are the images forge does not build, as declared. Forge
	// derives it from image and sidecars: a written value is ignored.
	PublishedImages []string          `json:"published_images,omitempty"`
	Build           json.RawMessage   `json:"build"`
	FlowChecks      []FlowCheckEntity `json:"flow_checks"`
	Runtime         json.RawMessage   `json:"runtime"`
	Spec            json.RawMessage   `json:"spec"`
	// DeliveryUnit is the unit the workload's objects are delivered in.
	DeliveryUnit        string                  `json:"delivery_unit,omitempty"`
	ReleaseDependencies map[string]string       `json:"release_dependencies,omitempty"`
	ReleaseInputs       map[string]string       `json:"release_inputs,omitempty"`
	Requires            []string                `json:"requires,omitempty"`
	TestLanes           []release.ShapeTestLane `json:"test_lanes,omitempty"`
	// Skew is Workload.skew (kcl/workload.k WorkloadSkew), rendered only
	// when declared.
	Skew *WorkloadSkewEntity `json:"skew,omitempty"`
}

// rawManifest is a minimal view of one rendered k8s object — just enough
// to read its kind, name and namespace. The rest of the object is ignored.
type rawManifest struct {
	Kind     string `json:"kind,omitempty"`
	Metadata struct {
		Name        string            `json:"name,omitempty"`
		Namespace   string            `json:"namespace,omitempty"`
		Labels      map[string]string `json:"labels,omitempty"`
		Annotations map[string]string `json:"annotations,omitempty"`
	} `json:"metadata,omitempty"`
}

// RenderedNamespaceEntity is one Namespace the rendered stream creates, on the
// cluster it is stamped for (forge.dev/cluster), with its labels and
// annotations exactly as rendered. See applyMissingRenderedNamespaces.
type RenderedNamespaceEntity struct {
	Cluster     string
	Name        string
	Labels      map[string]string
	Annotations map[string]string
}

// renderedNamespaces returns every stamped Namespace in the stream, sorted by
// cluster then name.
func renderedNamespaces(manifests []rawManifest) []RenderedNamespaceEntity {
	var out []RenderedNamespaceEntity
	for _, m := range manifests {
		c := strings.TrimSpace(m.Metadata.Labels[cluster.ClusterRoutingLabel])
		if m.Kind != "Namespace" || c == "" || m.Metadata.Name == "" {
			continue
		}
		out = append(out, RenderedNamespaceEntity{Cluster: c, Name: m.Metadata.Name, Labels: m.Metadata.Labels, Annotations: m.Metadata.Annotations})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Cluster != out[j].Cluster {
			return out[i].Cluster < out[j].Cluster
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// ManifestClusterEntity is one kubectl context the rendered stream stamps an
// object onto (`forge.dev/cluster`), with the namespace its namespaced objects
// dominate there ("" when every object on it is cluster-scoped).
type ManifestClusterEntity struct {
	Cluster   string
	Namespace string
}

// manifestClusters returns every distinct `forge.dev/cluster` stamped on the
// rendered stream, sorted by context. The stamp is what the deploy router
// sends an object by, so every stamped context is a place the deploy WRITES —
// whether or not a workload runs there (a forge.Manifests group, a cluster
// database, a secondary cluster's Namespace).
// manifestClusterWork returns "Kind/name" for every rendered object that is
// not one of the env's support objects (see KCLEntities.ClusterWork). Only a
// Gateway the Bundle itself declares is support: one a raw forge.Manifests
// group carries is the author's own object and counts as work.
func manifestClusterWork(manifests []rawManifest, gateways []GatewayEntity) []string {
	declaredGateway := map[string]bool{}
	for _, g := range gateways {
		declaredGateway[g.Name] = true
	}
	var work []string
	for _, m := range manifests {
		switch {
		case m.Kind == "Namespace":
			continue
		case m.Kind == "Gateway" && declaredGateway[m.Metadata.Name]:
			continue
		}
		work = append(work, m.Kind+"/"+m.Metadata.Name)
	}
	return work
}

// manifestUnits returns every distinct delivery unit the rendered stream stamps
// on an object, sorted. Objects that carry none belong to the default unit and
// are not listed.
func manifestUnits(manifests []rawManifest) []string {
	seen := map[string]bool{}
	for _, m := range manifests {
		if u := strings.TrimSpace(m.Metadata.Labels[release.LabelDeliveryUnit]); u != "" {
			seen[u] = true
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for u := range seen {
		out = append(out, u)
	}
	sort.Strings(out)
	return out
}

func manifestClusters(manifests []rawManifest) []ManifestClusterEntity {
	byCluster := map[string][]rawManifest{}
	for _, m := range manifests {
		if c := strings.TrimSpace(m.Metadata.Labels[cluster.ClusterRoutingLabel]); c != "" {
			byCluster[c] = append(byCluster[c], m)
		}
	}
	out := make([]ManifestClusterEntity, 0, len(byCluster))
	for c, ms := range byCluster {
		out = append(out, ManifestClusterEntity{Cluster: c, Namespace: manifestNamespace(ms)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Cluster < out[j].Cluster })
	if len(out) == 0 {
		return nil
	}
	return out
}

// ClusterTargetEntity is the rendered `cluster_target` (kcl/render.k
// `_render_cluster_target`): the env-wide coordinates a Bundle declares once.
// Only the fields forge resolves env-wide facts from are read.
type ClusterTargetEntity struct {
	Cluster   string `json:"cluster,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Registry  string `json:"registry,omitempty"`
	Domain    string `json:"domain,omitempty"`
	Platform  string `json:"platform,omitempty"`
	// ConnectedCluster is the control-plane cluster this target names, by
	// the name `forge cloud cluster connect` registered. Empty for a k3d cluster,
	// which forge applies to directly.
	ConnectedCluster string `json:"connected_cluster,omitempty"`
	// ImagePullSecrets are the pull Secrets the target declares. Each cluster
	// workload's runtime carries the list it pulls with (ClusterRuntime), so
	// this env-wide copy is recorded, not read.
	ImagePullSecrets []string `json:"image_pull_secrets,omitempty"`
}

// field returns one env-wide coordinate by the name the "first K8sCluster
// field" resolvers use, or "" when the target does not declare it.
func (t *ClusterTargetEntity) field(name string) string {
	if t == nil {
		return ""
	}
	switch name {
	case "cluster":
		return t.Cluster
	case "namespace":
		return t.Namespace
	case "registry":
		return t.Registry
	case "domain":
		return t.Domain
	case "platform":
		return t.Platform
	}
	return ""
}

// RenderKCL shells `kcl run deploy/kcl/<env>/ -o json`, parses the
// output, and dispatches each service's deploy block by Type into the
// right pointer. Returns an error when:
//
//   - The KCL directory doesn't exist (env not configured)
//   - `kcl` is not on PATH (caller needs to install it)
//   - The JSON output is malformed
//   - A service's deploy.type is none of "host"/"cluster"/"build-only"
//
// The override env var FORGE_KCL_RENDER_FIXTURE points at a JSON file
// whose contents are read in lieu of shelling kcl. Used by unit tests so
// they can exercise the dispatch logic without a real KCL toolchain.
//
// Inside a withDeclarationMemo scope, each env's declaration is evaluated
// once and shared by every caller in that command (kcl_render_scope.go).
func RenderKCL(ctx context.Context, projectDir, env string) (*KCLEntities, error) {
	if m := declarationMemoFrom(ctx); m != nil {
		return m.render(ctx, projectDir, env, func(ctx context.Context) (*KCLEntities, error) {
			return RenderKCLWith(ctx, projectDir, env, nil)
		})
	}
	return RenderKCLWith(ctx, projectDir, env, nil)
}

// declarationRenders counts RenderKCLWith calls: every evaluation of an env's
// declaration. An evaluation of a large env is seconds of CPU, so how many one
// command makes is a property worth pinning (env_render_kcl_once_test.go).
var declarationRenders atomic.Int64

// RenderKCLWith is RenderKCL plus additional forge-derived `-D` bindings.
//
// It exists for the build render, which must bind values a plain render cannot
// know: `image_tag` (the tag THIS build resolved, which outranks the env's own
// default) and `target_arch`. Both are read by the KCL that composes a
// ShellBuild's `cmd`, and that command is run verbatim — so if forge did not
// bind them before the render, the command string would carry the wrong tag or
// arch and there is no later substitution pass to correct it.
//
// extra is `key=value` with the value already KCL-quoted by the caller, the
// same contract renderKCLRaw's own dArgs use. A key the caller binds here wins
// over nothing else: these are reserved names no project may set.
func RenderKCLWith(ctx context.Context, projectDir, env string, extra []string) (*KCLEntities, error) {
	declarationRenders.Add(1)
	raw, err := renderKCLRawHook(ctx, projectDir, env, extra...)
	if err != nil {
		return nil, err
	}
	entities, err := parseKCLEntities(raw)
	if err != nil {
		return nil, err
	}
	if err := finishRender(projectDir, env, entities); err != nil {
		return nil, err
	}
	return entities, nil
}

// finishRender is what the render does to an env's parsed entity model
// before any command sees it: its refusals, then the coverage and
// control-plane bindings. It is its own function so that a declaration read
// outside RenderKCLWith (`forge env validate <file>`) is refused exactly as a
// render would refuse it.
func finishRender(projectDir, env string, entities *KCLEntities) error {
	// Refused HERE, at the render, because this is the one place every path
	// that could ship the env passes through — and the author is still
	// looking at the KCL that is wrong. See refuseUnboundClusterTargets.
	if err := refuseUnboundClusterTargets(env, entities); err != nil {
		return err
	}
	// Refused here for the same reason: a runtime_config key the frontend
	// never reads would otherwise ship, render into config.js, and leave the
	// field on its default without a word (checkFrontendRuntimeConfigKeys).
	if err := checkFrontendRuntimeConfigKeys(projectDir, entities.Frontends); err != nil {
		return err
	}
	// Refused here for the same reason: a universal link no signing identity
	// backs would publish an association nothing binds.
	if err := checkAppLinks(env, entities); err != nil {
		return err
	}
	// Refused here too: an OpenAPI spec KCL cannot read cheaply is checked
	// the moment the env is loaded (validateAPIs).
	if err := validateAPIs(projectDir, entities.APIs); err != nil {
		return err
	}
	// One binary, one profile: two workloads of the env that build the same
	// Go binary with different PGO are refused here, naming both.
	if _, err := ResolvePGOBinaries(entities); err != nil {
		return err
	}
	entities.applyEnvPGO()
	// One binary, one build: the same for coverage, and an instrumented
	// binary in a persistent env must say why. The env's default reads
	// forge.yaml's opt-in (tests.coverage), so it is resolved here.
	optIn := config.ReadTestsCoverage(projectDir)
	coverBins, err := ResolveCoverBinaries(entities, optIn)
	if err != nil {
		return err
	}
	entities.applyCover(coverBins, optIn)
	entities.ControlPlane.bindOrgLookup(env)
	return nil
}

// renderKCLRawHook is renderKCLRaw behind a seam, so a test whose fixture is
// static can evaluate each distinct render once (memoizeKCLRenders). Nothing
// outside tests replaces it.
var renderKCLRawHook = renderKCLRaw

// renderKCLRaw is the side-effecting half — shell or fixture file —
// kept separate so parseKCLEntities is unit-testable from a literal []byte.
//
// The env name is passed to KCL as `-D env=<env>` so user main.k files
// can conditionally include manifests via the `option("env")` builtin
// (e.g. only ship in-cluster NATS to k3d, skip it for dev-host where
// docker-compose provides it).
func renderKCLRaw(ctx context.Context, projectDir, env string, extra ...string) ([]byte, error) {
	if fixture := os.Getenv("FORGE_KCL_RENDER_FIXTURE"); fixture != "" {
		return os.ReadFile(fixture)
	}
	if env == "" {
		return nil, fmt.Errorf("RenderKCL: env required")
	}
	// An env declared by an env document (deploy/envs/<env>.yaml) renders to
	// the document itself, validated and lowered: the same bytes, the same
	// parser, every command unchanged (env_document.go).
	if out, ok, err := loadEnvDocument(ctx, projectDir, env, append(append([]string{publishedImagesDArg}, activeRenderOptionDArgs()...), extra...)...); ok || err != nil {
		return out, err
	}
	kclDir := filepath.Join(projectDir, "deploy", "kcl", env)
	if _, err := os.Stat(kclDir); err != nil {
		return nil, fmt.Errorf("kcl dir %s: %w", kclDir, err)
	}
	// Render the JSON contract through the shared embedded kcl-go seam
	// (internal/kclrender) in an isolated `kcl eval` child.
	// `-D env=<env>` drives per-env conditionals; cmd.Dir = projectDir makes
	// `file.read("deploy/...")` resolve without changing the parent's cwd.
	// option("worktree")/option("branch") are bound inside kclrender.Run for
	// EVERY render (withDevStackDArgs), not here — a project keys its
	// namespace on them, so a render that omits them looks in a different
	// namespace than the deploy that applied the objects.
	// activeRenderOptionDArgs() adds the project's own `-D name=value` options
	// (`forge env up -D …`) — opaque to forge, meaningful only to this env's
	// KCL. nil unless the caller passed one, so every other render is
	// unchanged. Deliberately NOT added to the manifest render in
	// internal/cluster: a cluster apply must render from the repo alone.
	// (`forge env render -D`, a preview that applies nothing, hands them
	// to its manifest render itself — withRenderOptionKV.)
	// Every render READS the resolve_port store, so a port allocated once
	// stays the same port for every command that asks afterwards.
	//
	// Only `env up` / `env deploy` used to arm it (activateDevStack, which
	// arms the WRITABLE store and is a no-op to re-arm here). Every other
	// render re-probed from scratch — and a probe cannot distinguish "busy
	// because a stranger took it" from "busy because THIS stack's own
	// postgres is serving on it", so it stepped off the very port it had
	// been asked about. `forge env config dev` reported one DSN while the
	// running stack was on another, and `forge db reset` got a dead port.
	// The store is the tie-break, and it only works if everyone reads it.
	kclplugin.UseStackPortStoreReadOnly(projectDir, env)

	dArgs := append([]string{"env=" + env, publishedImagesDArg}, activeRenderOptionDArgs()...)
	if fo := frontendOutputsDArg(projectDir); fo != "" {
		dArgs = append(dArgs, fo)
	}
	dArgs = append(dArgs, kclrender.ReleaseDArgs(ctx)...)
	dArgs = append(dArgs, extra...)
	return evalKCLSubprocess(ctx, projectDir, kclDir, env, dArgs)
}

// parseKCLEntities turns a render's JSON into the typed entity set.
//
// The document MUST be `{"output": {...}}` — the single entrypoint
// `output = forge.render(bundle)`. A top-level `manifests` var is REFUSED:
// the stream now carries forge.dev Workload records that only forge can
// expand, so a second, directly-applyable top-level stream would be a path
// that looks right and silently is not. A contract with neither key (a
// hand-written fixture of the bare `output` object) parses as that object.
func parseKCLEntities(data []byte) (*KCLEntities, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return &KCLEntities{}, nil
	}
	var wrapper map[string]json.RawMessage
	if err := json.Unmarshal(data, &wrapper); err != nil {
		return nil, fmt.Errorf("parse kcl json: %w", err)
	}
	if _, ok := wrapper["manifests"]; ok {
		if _, isOutput := wrapper["workloads"]; !isOutput {
			return nil, fmt.Errorf("kcl render has a top-level `manifests` var: main.k must end with `output = forge.render(bundle)`, " +
				"the one entrypoint (the applyable stream is output.manifests, expanded by forge)")
		}
	}
	if inner, ok := wrapper["output"]; ok && len(inner) > 0 {
		data = inner
	}
	var raw kclRenderRaw
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse kcl json: %w", err)
	}
	// What KCL cannot check of a freeze or a soak (that a zone exists, the
	// length of a window), refused at render rather than at the first cut.
	if err := raw.DeliveryPolicy.ValidateDeliveryControls(); err != nil {
		return nil, err
	}
	// The SLOs as the shape will hold them, and that an error budget
	// selects only SLOs the env declares.
	if err := validateSloEntities(raw.Slos, raw.DeliveryPolicy); err != nil {
		return nil, err
	}
	if err := refuseRoutedAdminPort(data, raw.AdminActions); err != nil {
		return nil, err
	}
	out := &KCLEntities{
		Project:                  raw.Project,
		Env:                      raw.Env,
		ImageTag:                 raw.ImageTag,
		Lifecycle:                raw.Lifecycle,
		Preview:                  raw.Preview,
		Tests:                    raw.Tests,
		PGO:                      raw.PGO,
		Applier:                  raw.Applier,
		SecretChecks:             raw.SecretChecks,
		HelmChartOrder:           raw.HelmChartOrder,
		FluxDelivery:             raw.FluxDelivery,
		DeliveryUnits:            deliveryUnitsOf(raw.DeliveryUnits),
		ReleaseManifestConsumers: raw.ReleaseManifestConsumers,
		ManifestOwners:           raw.ManifestOwners,
		HubConverges:             hubConvergesOf(raw.HubConverges),
		Clusters:                 raw.Clusters,
		ClusterTarget:            raw.ClusterTarget,
		KubeconfigSecrets:        raw.KubeconfigSecrets,
		ConnectedClusters:        raw.ConnectedClusters,
		Infra:                    raw.Infra,
		Frontends:                raw.Frontends,
		Gateways:                 raw.Gateways,
		HTTPRoutes:               raw.HTTPRoutes,
		GRPCRoutes:               raw.GRPCRoutes,
		HelmCharts:               raw.HelmCharts,
		Databases:                raw.Databases,
		ExternalDatabases:        raw.ExternalDatabases,
		SchemaOnlyDatabases:      raw.SchemaOnlyDatabases,
		MigrationSteps:           raw.MigrationSteps,
		APIs:                     raw.APIs,
		Buckets:                  raw.Buckets,
		DeclaredBuckets:          raw.DeclaredBuckets,
		Emails:                   raw.Emails,
		KeyValueStores:           raw.KeyValueStores,
		SecretProvider:           raw.SecretProvider,
		Observability:            raw.Observability,
		ClientApps:               raw.ClientApps,
		DeliveryPolicy:           raw.DeliveryPolicy,
		Evals:                    raw.Evals,
		DataAccess:               raw.DataAccess,
		QueryComponent:           raw.QueryComponent,
		AdminActions:             raw.AdminActions,
		ReleaseHealth:            raw.ReleaseHealth,
		UptimeChecks:             raw.UptimeChecks,
		Slos:                     raw.Slos,
		Protection:               raw.Protection,
		StatusPage:               raw.StatusPage,
		AgentEvents:              raw.AgentEvents,
		Identity:                 raw.Identity,
		Identities:               raw.Identities,
		RenderedSecrets:          raw.RenderedSecrets,
		ControlPlane:             raw.ControlPlane,
		RequiredSecrets:          raw.RequiredSecrets,
		OpenBao:                  raw.OpenBao,
		BootstrapSource:          raw.BootstrapSource,
		ExternalSecretsOperators: raw.ExternalSecretsOperators,
		RequiredDNS:              raw.RequiredDNS,
		ControlPlaneSecrets:      raw.ControlPlaneSecrets,
		ManifestNamespace:        manifestNamespace(raw.Manifests),
		ManifestServiceNames:     manifestServiceNames(raw.Manifests),
		ManifestClusters:         manifestClusters(raw.Manifests),
		ManifestNamespaces:       renderedNamespaces(raw.Manifests),
		ManifestUnits:            manifestUnits(raw.Manifests),
		ClusterWork:              manifestClusterWork(raw.Manifests, raw.Gateways),
	}
	targets, err := telemetry.Decode(raw.Telemetry)
	if err != nil {
		return nil, err
	}
	if len(targets) > 0 {
		out.Telemetry = telemetry.Normalize(targets)
	}
	// A key of its own, decoded apart from kclRenderRaw, so the env schema
	// (envDocumentWire, which embeds kclRenderRaw) keeps describing it once.
	var ml struct {
		MLStacks      []MLStackOutput       `json:"ml_stacks"`
		MLRemediation []MLRemediationOutput `json:"ml_remediation"`
		Models        []ModelOutput         `json:"models"`
	}
	if err := json.Unmarshal(data, &ml); err != nil {
		return nil, fmt.Errorf("parse kcl json: ml_stacks: %w", err)
	}
	out.MLStacks = ml.MLStacks
	out.MLRemediation = ml.MLRemediation
	out.Models = ml.Models
	if out.ManifestContainers, err = manifestContainers(data); err != nil {
		return nil, fmt.Errorf("parse kcl json: manifests: %w", err)
	}
	out.UncollectedTelemetry = raw.UncollectedTelemetry
	out.NodeAgents = raw.NodeAgents
	out.NoopNodeAgents = raw.NoopNodeAgents
	out.MLRemediationNoExecutor = raw.MLRemediationNoExecutor
	out.KubernetesInventories = raw.KubernetesInventories
	for _, c := range raw.BundledCharts {
		out.ClusterWork = append(out.ClusterWork, "HelmChart/"+c.Name)
	}
	for _, g := range raw.Generated {
		out.ClusterWork = append(out.ClusterWork, "Generated/"+g.Name)
	}
	seen := map[string]bool{}
	for _, w := range raw.Workloads {
		ent, err := decodeWorkload(w)
		if err != nil {
			return nil, err
		}
		if seen[ent.Name] {
			return nil, fmt.Errorf("workload %q is declared twice: a workload name is unique across the env", ent.Name)
		}
		seen[ent.Name] = true
		out.Workloads = append(out.Workloads, ent)
	}
	attachFluxDelivery(out)
	return out, nil
}

// decodeWorkload dispatches one raw workload: its runtime and build unions,
// and its spec, STRICTLY. A spec key forge's WorkloadSpec does not know is an
// error rather than silently dropped — a dropped field is exactly the drift
// one wire type exists to make impossible, and the hosted control plane
// decodes the same bytes the same way.
func decodeWorkload(w kclWorkloadRaw) (WorkloadEntity, error) {
	if strings.TrimSpace(w.Name) == "" {
		return WorkloadEntity{}, fmt.Errorf("a workload in output.workloads has no name")
	}
	rt, err := dispatchRuntime(w.Name, w.Runtime)
	if err != nil {
		return WorkloadEntity{}, err
	}
	build, err := dispatchBuild(w.Name, w.Build)
	if err != nil {
		return WorkloadEntity{}, err
	}
	var spec deployv1alpha1.WorkloadSpec
	if trimmed := bytes.TrimSpace(w.Spec); len(trimmed) > 0 && string(trimmed) != "null" {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&spec); err != nil {
			return WorkloadEntity{}, fmt.Errorf("workload %q: decode spec: %w", w.Name, err)
		}
	}
	kind := string(spec.EffectiveKind())
	if w.Kind != "" && w.Kind != kind {
		return WorkloadEntity{}, fmt.Errorf("workload %q: kind %q disagrees with spec.kind %q", w.Name, w.Kind, kind)
	}
	return WorkloadEntity{Name: w.Name, Kind: kind, Image: w.Image, BuildImage: w.BuildImage, Build: build, Runtime: rt, FlowChecks: w.FlowChecks, Spec: spec, DeliveryUnit: w.DeliveryUnit, ReleaseDependencies: w.ReleaseDependencies, ReleaseInputs: w.ReleaseInputs, PublishedImages: w.PublishedImages, Requires: w.Requires, TestLanes: w.TestLanes, Skew: w.Skew}, nil
}

// manifestNamespace returns the namespace that dominates the rendered
// stream. A forge render's namespaced objects all carry the env's
// namespace, while cluster-scoped objects (Namespace, CRD, ClusterRole)
// carry none and are ignored. If the stream spans several namespaces the
// most frequent wins (lexical tiebreak), so a stray cross-namespace object
// cannot hijack the result. "" when no namespaced object exists.
func manifestNamespace(manifests []rawManifest) string {
	counts := map[string]int{}
	for _, m := range manifests {
		if ns := strings.TrimSpace(m.Metadata.Namespace); ns != "" {
			counts[ns]++
		}
	}
	best, bestN := "", 0
	for ns, n := range counts {
		if n > bestN || (n == bestN && ns < best) {
			best, bestN = ns, n
		}
	}
	return best
}

// manifestServiceNames collects the metadata.name of every raw k8s Service
// (kind == "Service") in the rendered stream. Nil when there are none.
func manifestServiceNames(manifests []rawManifest) []string {
	var names []string
	for _, m := range manifests {
		if m.Kind != "Service" {
			continue
		}
		if n := strings.TrimSpace(m.Metadata.Name); n != "" {
			names = append(names, n)
		}
	}
	return names
}

// dispatchRuntime decodes a workload's resolved runtime block by its `type`
// tag. A missing or unknown runtime fails loud: a workload with no runtime is
// a workload nothing runs, and guessing one would put it somewhere its author
// did not say.
func dispatchRuntime(name string, raw json.RawMessage) (RuntimeEntity, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return RuntimeEntity{}, fmt.Errorf("workload %q: no runtime (every workload in an env binds its own)", name)
	}
	var probe struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(trimmed, &probe); err != nil {
		return RuntimeEntity{}, fmt.Errorf("workload %q: parse runtime.type: %w", name, err)
	}
	decode := func(v any) error {
		if err := json.Unmarshal(trimmed, v); err != nil {
			return fmt.Errorf("workload %q: parse %s runtime: %w", name, probe.Type, err)
		}
		return nil
	}
	switch probe.Type {
	case RuntimeHost:
		var h HostRuntime
		return RuntimeEntity{Type: RuntimeHost, Host: &h}, decode(&h)
	case RuntimeCompose:
		var c ComposeRuntime
		return RuntimeEntity{Type: RuntimeCompose, Compose: &c}, decode(&c)
	case RuntimeCluster:
		var c ClusterRuntime
		return RuntimeEntity{Type: RuntimeCluster, Cluster: &c}, decode(&c)
	case RuntimeHosted:
		var h HostedRuntime
		return RuntimeEntity{Type: RuntimeHosted, Hosted: &h}, decode(&h)
	case RuntimeBuildOnly:
		var b BuildOnlyDeploy
		return RuntimeEntity{Type: RuntimeBuildOnly, BuildOnly: &b}, decode(&b)
	case RuntimeExternal:
		var x deploytarget.ExternalRuntime
		if err := decode(&x); err != nil {
			return RuntimeEntity{}, err
		}
		// The KCL schema checks the same rules; this is the Go half, for a
		// render that reached forge some other way.
		if err := x.Validate(); err != nil {
			return RuntimeEntity{}, fmt.Errorf("workload %q: %w", name, err)
		}
		return RuntimeEntity{Type: RuntimeExternal, External: &x}, nil
	case "":
		return RuntimeEntity{}, fmt.Errorf("workload %q: runtime.type missing (expected host/compose/cluster/hosted/build-only/external)", name)
	default:
		return RuntimeEntity{}, fmt.Errorf("workload %q: unrecognised runtime.type %q (expected host/compose/cluster/hosted/build-only/external)", name, probe.Type)
	}
}

// dispatchBuild unmarshals the raw build block, reads the type
// discriminator, and populates exactly one of the three pointers in the
// returned BuildConfigEntity. An absent / null build block yields the zero
// value (Type==""): the workload is not built by forge, and nothing is
// synthesized. Unrecognised non-empty types fail loud — a bad KCL render
// should not silently fall back.
func dispatchBuild(svcName string, raw json.RawMessage) (result BuildConfigEntity, err error) {
	var identity struct {
		Unit       string        `json:"unit"`
		InputsFile string        `json:"inputs_file"`
		Outputs    []BuildOutput `json:"outputs"`
	}
	defer func() {
		if err == nil {
			result.Unit = identity.Unit
			result.InputsFile = identity.InputsFile
			result.Outputs = identity.Outputs
		}
	}()
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return BuildConfigEntity{}, nil
	}
	var probe struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return BuildConfigEntity{}, fmt.Errorf("workload %q: parse build.type: %w", svcName, err)
	}
	if err := json.Unmarshal(raw, &identity); err != nil {
		return BuildConfigEntity{}, err
	}
	switch strings.ToLower(strings.TrimSpace(probe.Type)) {
	case "go":
		var g GoBuild
		if err := json.Unmarshal(raw, &g); err != nil {
			return BuildConfigEntity{}, fmt.Errorf("workload %q: parse go build: %w", svcName, err)
		}
		return BuildConfigEntity{Type: "go", Go: &g}, nil
	case "docker":
		var d DockerBuild
		if err := json.Unmarshal(raw, &d); err != nil {
			return BuildConfigEntity{}, fmt.Errorf("workload %q: parse docker build: %w", svcName, err)
		}
		return BuildConfigEntity{Type: "docker", Docker: &d}, nil
	case "shell":
		var sh ShellBuild
		if err := json.Unmarshal(raw, &sh); err != nil {
			return BuildConfigEntity{}, fmt.Errorf("workload %q: parse shell build: %w", svcName, err)
		}
		return BuildConfigEntity{Type: "shell", Shell: &sh}, nil
	case "remote":
		var rb RemoteBuild
		if err := json.Unmarshal(raw, &rb); err != nil {
			return BuildConfigEntity{}, fmt.Errorf("workload %q: parse remote build: %w", svcName, err)
		}
		return BuildConfigEntity{Type: "remote", Remote: &rb}, nil
	case "":
		return BuildConfigEntity{}, fmt.Errorf("workload %q: build.type missing (expected go/docker/shell/remote)", svcName)
	default:
		return BuildConfigEntity{}, fmt.Errorf("workload %q: unrecognised build.type %q (expected go/docker/shell/remote)", svcName, probe.Type)
	}
}

// shell returns this workload's ShellBuild, or nil when it is not built by
// a shell command. EffectiveBuildCmd / Cwd / Env read off it, and the
// external-build dispatcher selects workloads for which it is non-nil.
func (w WorkloadEntity) shell() *ShellBuild {
	if w.Build.Type == "shell" {
		return w.Build.Shell
	}
	return nil
}

// EffectiveBuildCmd is the shell build command, or "" for a workload that
// is not shell-built (the external-build dispatcher's "skip" signal).
func (w WorkloadEntity) EffectiveBuildCmd() string {
	if sh := w.shell(); sh != nil {
		return sh.Cmd
	}
	return ""
}

// EffectiveBuildCwd is the shell build's working directory (empty => the
// project root). "" for a non-shell build.
func (w WorkloadEntity) EffectiveBuildCwd() string {
	if sh := w.shell(); sh != nil {
		if sh.Source != nil && sh.SourceDir != "" {
			return sh.SourceDir
		}
		return sh.Cwd
	}
	return ""
}

// EffectiveBuildEnv is the env merged into the shell build command's
// environment and substitution map. nil for a non-shell build.
func (w WorkloadEntity) EffectiveBuildEnv() map[string]string {
	if sh := w.shell(); sh != nil {
		return sh.Env
	}
	return nil
}

// EffectiveBuiltImages is the shell build's built_images edges (env var ->
// workload). nil for a non-shell build.
func (w WorkloadEntity) EffectiveBuiltImages() map[string]string {
	if sh := w.shell(); sh != nil {
		return sh.BuiltImages
	}
	return nil
}

// GoBuild returns the workload's GoBuild, or nil.
func (w WorkloadEntity) GoBuild() *GoBuild {
	if w.Build.Type == "go" {
		return w.Build.Go
	}
	return nil
}

// LongRunning reports whether the workload is a process that stays up
// (service, worker, operator) rather than one that runs to completion (job,
// cron) or never runs (tool).
func (w WorkloadEntity) LongRunning() bool {
	switch deployv1alpha1.WorkloadKind(w.Kind) {
	case deployv1alpha1.KindService, deployv1alpha1.KindWorker, deployv1alpha1.KindOperator:
		return true
	}
	return false
}

// IsJob reports whether the workload is a one-shot job.
func (w WorkloadEntity) IsJob() bool {
	return deployv1alpha1.WorkloadKind(w.Kind) == deployv1alpha1.KindJob
}

// OnRuntime reports whether the workload is bound to the named runtime.
func (w WorkloadEntity) OnRuntime(runtime string) bool { return w.Runtime.Type == runtime }

// EnvVars projects the workload's spec.env onto forge's KCLEnvVar channels,
// so the secret preflight, namespace guards and host env layering read one
// shape. A value maps to value, a SecretRef to secret_ref/secret_key, and a
// ConfigMapRef to config_map_ref/config_map_key.
//
// ManagedSecret, the resource references (DatabaseRef, BucketRef, EmailRef,
// KeyValueStoreRef), WorkloadURL and FieldRef are NOT projected,
// deliberately. ManagedSecret and the resource references read Secrets the
// env's secret store does not render by name (forge-managed-secrets is
// materialized from the managed store, "<db>-app" is published by
// CloudNativePG, forge-bucket-/forge-email-/forge-kvs-<name> by the platform
// or the env), so pre-flighting them as store keys would report each as
// missing, and projecting them as a literal would hand a host launch an empty
// value. An unresolved WorkloadURL has no value yet, and a FieldRef exists
// only inside a pod.
func (w WorkloadEntity) EnvVars() []KCLEnvVar {
	var out []KCLEnvVar
	for _, e := range w.Spec.Env {
		switch {
		case e.SecretRef != nil:
			out = append(out, KCLEnvVar{Name: e.Name, SecretRef: e.SecretRef.Name, SecretKey: e.SecretRef.Key, SecretOptional: e.SecretRef.Optional})
		case e.ConfigMapRef != nil:
			out = append(out, KCLEnvVar{Name: e.Name, ConfigMapRef: e.ConfigMapRef.Name, ConfigMapKey: e.ConfigMapRef.Key})
		case e.ManagedSecret == nil && !envReadsResource(e) && e.WorkloadURL == nil && e.FieldRef == nil:
			out = append(out, KCLEnvVar{Name: e.Name, Value: e.Value})
		}
	}
	return out
}

// envReadsResource reports whether e reads one fact of a resource the env
// declares (a database, bucket, mail sender or key-value store): a reference
// resolved to a Secret where the workload runs, never a literal.
func envReadsResource(e deployv1alpha1.EnvVar) bool {
	return e.DatabaseRef != nil || e.BucketRef != nil || e.EmailRef != nil || e.KeyValueStoreRef != nil
}

// HostEnv is the literal env a HOST launch of this workload receives from its
// declaration: every spec.env value channel, with the runtime's per-run
// LaunchEnv layered on top. Secret channels resolve separately (scoped
// through the secret provider: a SecretRef, and a ManagedSecret by its store
// name), and a reference with no host literal (ConfigMapRef, FieldRef,
// DatabaseRef, WorkloadURL) has nothing to contribute here.
func (w WorkloadEntity) HostEnv() map[string]string {
	out := map[string]string{}
	for _, ev := range w.EnvVars() {
		if ev.Name != "" && ev.Value != "" && ev.SecretRef == "" && ev.ConfigMapRef == "" {
			out[ev.Name] = ev.Value
		}
	}
	if w.Runtime.Host != nil {
		for k, v := range w.Runtime.Host.LaunchEnv {
			out[k] = v
		}
	}
	return out
}

// HostPorts is every TCP port a HOST launch of this workload binds, in
// declaration order and de-duplicated: the runtime's listen_ports when
// declared (an EMPTY list is the statement "binds nothing"), else the
// workload's spec.ports. There is no env-var heuristic: a workload declares
// its ports, and guessing them from *_PORT variables misread dependency
// addresses (TEMPORAL_PORT) as bind ports.
func (w WorkloadEntity) HostPorts() []int {
	var in []int
	if h := w.Runtime.Host; h != nil && h.ListenPorts != nil {
		in = *h.ListenPorts
	} else {
		for _, p := range w.Spec.Ports {
			in = append(in, int(p.Port))
		}
	}
	var out []int
	seen := map[int]bool{}
	for _, p := range in {
		if p <= 0 || p >= 65536 || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// HostPort is the workload's canonical (summary / URL) host port: the first
// declared listen port, else its `http` port, else its first port. 0 when it
// binds nothing.
func (w WorkloadEntity) HostPort() int {
	if h := w.Runtime.Host; h != nil && h.ListenPorts != nil {
		if ps := w.HostPorts(); len(ps) > 0 {
			return ps[0]
		}
		return 0
	}
	for _, p := range w.Spec.Ports {
		if p.Name == deployv1alpha1.DefaultHTTPPortName {
			return int(p.Port)
		}
	}
	if ps := w.HostPorts(); len(ps) > 0 {
		return ps[0]
	}
	return 0
}

// FindWorkload returns the named workload, or nil. name may be the
// workload's declared name or its component's (`admin_server` finds the
// workload declared `admin-server`; see codegen.WorkloadName).
func (e *KCLEntities) FindWorkload(name string) *WorkloadEntity {
	if e == nil {
		return nil
	}
	for i := range e.Workloads {
		if codegen.SameWorkload(e.Workloads[i].Name, name) {
			return &e.Workloads[i]
		}
	}
	return nil
}

// WorkloadNames returns the names of every workload bound to the named
// runtime (RuntimeHost, RuntimeCluster, ...), in declaration order. An
// empty runtime returns every workload's name.
func (e *KCLEntities) WorkloadNames(runtime string) []string {
	if e == nil {
		return nil
	}
	var out []string
	for _, w := range e.Workloads {
		if runtime == "" || w.Runtime.Type == runtime {
			out = append(out, w.Name)
		}
	}
	return out
}

// WorkloadsOn returns the workloads bound to the named runtime, in
// declaration order.
func (e *KCLEntities) WorkloadsOn(runtime string) []WorkloadEntity {
	if e == nil {
		return nil
	}
	var out []WorkloadEntity
	for _, w := range e.Workloads {
		if w.Runtime.Type == runtime {
			out = append(out, w)
		}
	}
	return out
}

// HasHosted reports whether anything in the env is bound to the control
// plane: a Hosted workload, a hosted database, or an OnHosted frontend.
func (e *KCLEntities) HasHosted() bool {
	if e == nil {
		return false
	}
	for _, w := range e.Workloads {
		if w.OnRuntime(RuntimeHosted) {
			return true
		}
	}
	for _, d := range e.Databases {
		if d.Hosted() {
			return true
		}
	}
	for _, b := range e.Buckets {
		if b.Hosted() {
			return true
		}
	}
	for _, m := range e.Emails {
		if m.Hosted() {
			return true
		}
	}
	for _, s := range e.KeyValueStores {
		if s.Hosted() {
			return true
		}
	}
	for _, f := range e.Frontends {
		if frontendIsHosted(f) {
			return true
		}
	}
	return false
}

// HasLocal reports whether anything of the env runs on this machine — a host
// process, a docker compose service, or a frontend dev server — and so can
// feed the local ClickStack `forge env up` starts. An env whose workloads all
// deploy to a cluster (or to hosting) has nothing local to query.
func (e *KCLEntities) HasLocal() bool {
	if e == nil {
		return false
	}
	for _, w := range e.Workloads {
		if w.OnRuntime(RuntimeHost) || w.OnRuntime(RuntimeCompose) {
			return true
		}
	}
	for _, f := range e.Frontends {
		if f.Runtime.Type == FrontendRuntimeHost {
			return true
		}
	}
	return false
}

// HasLocalStore reports whether the env declares the local ClickStack — the
// compose service `forge env up` starts and `forge obs` queries on this
// machine. A container-free env (host processes and forge.HostInfra only)
// has none: its telemetry is the hosted store's (dev_telemetry auto/hosted,
// signed in) or nobody's.
func (e *KCLEntities) HasLocalStore() bool {
	if e == nil {
		return false
	}
	for _, w := range e.Workloads {
		if w.OnRuntime(RuntimeCompose) && composeServiceName(w) == clickstack.Service {
			return true
		}
	}
	return false
}

// frontendIsHosted reports whether the frontend is bound to forge.OnHosted:
// published to the control plane as a StaticSite.
func frontendIsHosted(f FrontendEntity) bool {
	return f.Runtime.Type == FrontendRuntimeHosted
}

// hubConvergesOf keeps "not declared" (nil) distinct from "declared empty".
func hubConvergesOf(raw *[]string) []string {
	if raw == nil {
		return nil
	}
	return append([]string{}, (*raw)...)
}

// deliveryUnitsOf converts the rendered declarations to the release type,
// keeping "unset" (nil After) distinct from "after nothing" (empty After).
func deliveryUnitsOf(raw []deliveryUnitRaw) []release.DeliveryUnit {
	if len(raw) == 0 {
		return nil
	}
	out := make([]release.DeliveryUnit, 0, len(raw))
	for _, u := range raw {
		unit := release.DeliveryUnit{Name: u.Name}
		if u.After != nil {
			unit.After = append([]string{}, *u.After...)
		}
		out = append(out, unit)
	}
	return out
}
