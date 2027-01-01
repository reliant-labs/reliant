package deploytarget

// The HOSTED provider: ship forge's deploy tiers to a control plane.
//
// A workload bound to the Hosted runtime (forge.OnHosted), a hosted
// ManagedDatabase, a hosted bucket and an OnHosted frontend are not applied to
// any cluster forge can see. They ride the env's BUNDLE as forge.dev/v1alpha1
// records — a Workload, ManagedDatabase, ManagedBucket or StaticSite per
// hosted thing, under the hosted
// cluster tree (release.BundleHostedCluster) — and the control plane's hub
// Flux applies that bundle when the promotion lands. This provider never
// shells out to kubectl, ensures no cluster, and writes NO per-deployment row
// or config artifact: there is no EnsureDeployment and no
// PublishDeploymentConfig. Hosting is PER WORKLOAD: the same env may apply
// other workloads to a cluster in the same deploy.
//
// THE ORDER IS THE CONTRACT, and it is fixed so that nothing is written until
// everything is known to be admissible:
//
//  1. pin every workload's image to the digest the env's bound release froze
//  2. Workload.Validate(ProfileRestricted) + CheckShapeBand EVERY workload
//     (the band is skipped for an anonymous --claimable deploy, which has its
//     own caps), and render the hosted set as the platform will — a refusal here costs
//     zero RPCs
//  3. EnsureEnvironment (by name)
//  4. record the bundle (the RecordBundle hook: build, push, record)
//  5. a bounded readiness wait on the environment's rollout; timing out is
//     reported as timed out, never as success
//
// forge does not import control-plane. The request and response shapes below
// are the proto3-JSON subset forge reads, declared here, and carried by an
// injected Caller (cloud.Client in production).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/cluster"
	"github.com/reliant-labs/forge/internal/phasehook"
	"github.com/reliant-labs/forge/pkg/deploy"
	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/topology"
)

// HostedProviderID is the registry id of the hosted provider.
const HostedProviderID = "hosted"

// HostedCaller is the one method the provider needs from a control-plane
// client. Declared here, at its consumer; cloud.Client satisfies it.
type HostedCaller interface {
	Call(ctx context.Context, procedure string, req, out any) error
}

// HostedTier is the tier a hosted workload is published as.
type HostedTier string

// The hosted tiers, one per forge.dev kind the control plane admits.
const (
	HostedTierWorkload HostedTier = "workload"
	HostedTierDatabase HostedTier = "database"
	HostedTierStatic   HostedTier = "static"
	// HostedTierBucket is a ManagedBucket: provisioned by the control
	// plane's managedbucket operator, never release-bound, and not a
	// deployment the readiness wait observes (a workload reading it through
	// bucketRef does not start until its Secret exists, so that workload's
	// readiness is the bucket's too).
	HostedTierBucket HostedTier = "bucket"
	// HostedTierEmail is a ManagedEmail: a mail sender the control plane's
	// managedemail operator credentials. Like a bucket it is never
	// release-bound and not a deployment the readiness wait observes: a
	// workload reading it through emailRef does not start until its Secret
	// exists. Deploying one needs a control plane that delivers hosted mail
	// (release.CapabilityManagesEmail).
	HostedTierEmail HostedTier = "email"
	// HostedTierKeyValueStore is a ManagedKeyValueStore: a Valkey the
	// control plane's operator runs in the env's namespace, with its own
	// volume and credential Secret. Like a bucket it is never release-bound,
	// and this deploy does not wait on it: a workload reading it through
	// keyValueStoreRef does not start until its Secret exists, so that
	// workload's readiness is the store's too. Deploying one needs a control
	// plane that runs them (release.CapabilityManagesKeyValueStores).
	HostedTierKeyValueStore HostedTier = "key-value-store"
)

// HostedWorkload is one declaration bound for the control plane. Exactly one
// of Workload / Database / Bucket / Email / KeyValueStore / Static is set,
// matching Tier.
type HostedWorkload struct {
	Tier HostedTier
	// Artifact is the release-ledger artifact name this workload's digest is
	// bound under. Empty means HostedArtifactName(Workload.Image) for a
	// workload and the workload's own name for a static site (the frontend
	// name `forge build` records its site release under).
	Artifact string
	// Workload is the spec published as a forge.dev Workload CR (named by
	// the ResolvedService name). Its Image is the declared image — a
	// registry-less artifact name this project builds, or a pinned
	// third-party reference — and the plan pins it to the release digest.
	Workload *v1alpha1.WorkloadSpec
	Database *v1alpha1.ManagedDatabaseSpec
	Bucket   *v1alpha1.ManagedBucketSpec
	Email    *v1alpha1.ManagedEmailSpec
	// KeyValueStore is a hosted forge.KeyValueStore's tier spec.
	KeyValueStore *v1alpha1.ManagedKeyValueStoreSpec
	// Static is the deployed half of a StaticSite: everything but the
	// digest, which planHosted pins from the bound release as liveDigest.
	Static *v1alpha1.StaticSiteSpec
	// EdgeLogsOffIfHonoured is the IMPLICIT edge-log opt-out of a static
	// site (its env disabled observability without naming edge logs): the
	// spec gets `edgeLogs: false` only for a control plane that advertises
	// release.CapabilityHonorsEdgeLogOptOut, and is sent as before to one
	// that does not. That is still honoured: a control plane without the
	// capability collects no per-env edge logs, and the control plane's
	// edge worker ships only with it. Never a reason to refuse a deploy.
	EdgeLogsOffIfHonoured bool
}

// HostedTarget is the env-level half of a hosted group.
type HostedTarget struct {
	// Endpoint is the control plane's normalized base URL. Display only —
	// the Caller already addresses it.
	Endpoint string
	// Project is the forge project name the environment is addressed under
	// on the control plane (identity is (org, project, env name)).
	Project string
	// Release is the version the env is promoted to. Empty means unbound,
	// which a deploy refuses: a hosted deploy ships only promoted digests.
	Release string
	// PromotionID is the promotion whose frozen pins this deploy is
	// publishing — the one forge read Digests from. Recorded server-side
	// as Deployment.applied_promotion_id, which is what lets the
	// converger tell "a promotion is waiting to be applied" from "this
	// row has drifted": the two need opposite answers under the OBSERVE
	// policy, and comparing digests cannot distinguish them because both
	// read as "the row does not match the pin".
	//
	// Empty when the env is unbound, or when a control plane that
	// predates the ledger's promotion ids returned none. An omitted
	// promotion leaves the stored one untouched server-side, which is the
	// correct reading of a hand-run deploy: that is drift, not a
	// promotion.
	PromotionID string
	// Digests is the bound release's artifact → digest map (the ledger's
	// Resolved set).
	Digests map[string]string
	// Registries is the bound release's artifact → registry map: where each
	// image was pushed (the release artifact's URI). It locates the bytes of
	// a workload whose image THIS project builds, which is declared
	// registry-less (`image = "api"`): forge composed the address from the
	// env's declared push base, and recorded it here by
	// `forge env build <env> --push`.
	Registries map[string]string
	// PushBase is the registry subtree this env's hosted artifacts live
	// under, composed by forge from the env's declaration
	// (`<registry_host>/<org>/<project>`) and carried here so the
	// pre-publish check judges a pinned image against the same base the
	// build pushed to.
	//
	// It is the CLIENT's composition, deliberately: the server does not
	// advertise a base, it ENFORCES one — at publish (ociregistry.Admit) and
	// at the registry realm, which refuses a token outside its own org's
	// subtree. So a mis-declared org is caught by the thing that knows,
	// rather than by forge believing an answer it was handed.
	PushBase string
	// Shape and DeclaredBy are the env's rendered DECLARATION, recorded by
	// the EnsureEnvironment this deploy already performs rather than by a
	// write of their own.
	//
	// That placement is the contract, not a convenience. The order in this
	// file's header exists so nothing is written until everything is known
	// to be admissible — every workload validated, the hosted set rendered
	// as the platform will — and a deploy that forge is about to refuse
	// (unbound, off shape band, image outside the push base) must leave the
	// control plane untouched. A declaration sent ahead of the plan would
	// be the one write that escaped that rule.
	//
	// Nil means "no render to record", which leaves the stored shape
	// untouched server-side.
	Shape      *release.Shape
	DeclaredBy *release.Provenance
	// Sleep is the env's declared sleep (Bundle.sleep): nil when the env
	// declares none, which leaves the environment's setting as it is. The
	// provider converges the setting to it once the environment is ensured.
	Sleep *EnvSleep
	// Kind is the env's control-plane kind as the CLI derived it from the
	// whole render (hostedEnvKindOf). "" means "not derived", which the
	// provider reads as PERSISTENT. It is the legacy wire field the control
	// plane is retiring; placement itself is per workload.
	Kind HostedEnvKind
}

// ClusterBinding is one rendered cluster and the connected cluster it maps to.
// Mirrors controlplane.v1.ClusterBinding.
type ClusterBinding struct {
	// Cluster is the rendered cluster / kube-context name, as it appears in
	// the bundle's ClusterPaths. forge's key.
	Cluster string
	// ClusterID is the connected cluster's id, from ConnectCluster.
	ClusterID string
}

// ─── Wire (controlplane.v1, proto3 JSON) ─────────────────────────────────────

const (
	procEnsureEnvironment = "controlplane.v1.DeployService/EnsureEnvironment"
	procGetStatus         = "controlplane.v1.DeployService/GetStatus"
	procListEnvironments  = "controlplane.v1.DeployService/ListEnvironments"
	procGetEnvironment    = "controlplane.v1.DeployService/GetEnvironment"
	procUpdateEnvironment = "controlplane.v1.DeployService/UpdateEnvironment"
)

type wireEnvironment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Project is the forge project the environment belongs to (forge.yaml
	// `name`). Identity is (org, project, name).
	Project   string `json:"project,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	// NO ImagePushBase. The push base is forge's to COMPOSE from the env's
	// declaration and credential — `<registry_host>/<org>/<project>`, see
	// internal/hostedimage.PushBase — not the server's to advertise. Reading
	// it off the wire made the address unknowable offline and put a cached
	// second copy on disk; the server's role is to ENFORCE the subtree at
	// publish and at the registry realm, which it still does.

	// ConvergesPromotions reports whether a promotion to this environment
	// will be APPLIED server-side (DeployEnvironment.converges_promotions,
	// tag 17): the control plane runs a converger and the env's reconcile
	// policy is not PINNED.
	//
	// It exists so a client can refuse FAST instead of waiting out a
	// timeout. A `forge env deploy <env> vX` against an environment that
	// converges nothing would poll for fifteen minutes and then report a
	// failure whose cause is "nobody was ever going to apply this" —
	// which looks exactly like a broken release. Reading this turns that
	// into an immediate, accurate "this env does not converge promotions;
	// add --deploy".
	//
	// DERIVED server-side, not stored: it is a fact about the control
	// plane's own configuration and the env's policy, so a stored copy
	// could disagree with either.
	ConvergesPromotions bool `json:"convergesPromotions,omitempty"`

	// DeclaredAt is when the environment's declaration was last recorded
	// (DeployEnvironment.declared_at, tag 22): set exactly when one exists.
	// Nil from a row never declared, and from a control plane that predates
	// the field, which a reader therefore treats as "not declared".
	DeclaredAt *time.Time `json:"declaredAt,omitempty"`

	// The environment's settings UpdateEnvironment REPLACES as a whole
	// (DeployEnvironmentSpec): convergeEnvironmentSleep sends the ones it
	// does not own back as they were. ExpiresAt stays the server's own
	// proto3-JSON timestamp string, so it is echoed byte for byte.
	SourceRef              string `json:"sourceRef,omitempty"`
	ExpiresAt              string `json:"expiresAt,omitempty"`
	ScaleToZeroEnabled     bool   `json:"scaleToZeroEnabled,omitempty"`
	ScaleToZeroIdleSeconds int32  `json:"scaleToZeroIdleSeconds,omitempty"`
}

type wireObserved struct {
	State       string `json:"state,omitempty"`
	Replicas    int    `json:"replicas,omitempty"`
	ImageDigest string `json:"imageDigest,omitempty"`
	LastError   string `json:"lastError,omitempty"`
	URL         string `json:"url,omitempty"`
	// URLServingPath is the DeployServingPath value NAME for URL's host:
	// which platform path its DNS reaches, as the control plane resolves it.
	URLServingPath string     `json:"urlServingPath,omitempty"`
	StableSince    *time.Time `json:"stableSince,omitempty"`
	// Domains is the per-domain convergence state for every custom
	// hostname this deployment declares. Absent from a control plane that
	// does not serve custom domains — which is also the one that does not
	// advertise the capability, so forge refused the declaration before
	// ever publishing it.
	Domains []wireCustomDomainStatus `json:"domains,omitempty"`
	// Backup is a managed database's DeployBackupStatus (tag 9).
	Backup *wireBackupStatus `json:"backup,omitempty"`
}

type wireBackupStatus struct {
	LastSuccessfulBackup   *time.Time `json:"lastSuccessfulBackup,omitempty"`
	WALArchivingHealthy    bool       `json:"walArchivingHealthy,omitempty"`
	EarliestRestorableTime *time.Time `json:"earliestRestorableTime,omitempty"`
	LastError              string     `json:"lastError,omitempty"`
}

// backupOf is the topology view of a deployment's backup state (NS HO-19).
func backupOf(obs *wireObserved) *topology.Backup {
	if obs == nil || obs.Backup == nil {
		return nil
	}
	b := obs.Backup
	stamp := func(t *time.Time) string {
		if t == nil || t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	return &topology.Backup{
		LastSuccessfulBackup:   stamp(b.LastSuccessfulBackup),
		WALArchivingHealthy:    b.WALArchivingHealthy,
		EarliestRestorableTime: stamp(b.EarliestRestorableTime),
		LastError:              b.LastError,
	}
}

type wireDeployment struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Tier     string        `json:"tier,omitempty"`
	Observed *wireObserved `json:"observed,omitempty"`
	RunState string        `json:"runState,omitempty"`

	// Artifact is the release artifact KEY whose digest this deployment
	// runs (Deployment.artifact, tag 12) — the same key forge computes for
	// its own plan, which is why the client sends it rather than the
	// server inferring it: the two cannot then pair a workload with a
	// digest differently.
	//
	// EMPTY MEANS NOT RELEASE-BOUND: a ManagedDatabase, or a third-party
	// image pinned directly in the spec. The server's converger SKIPS an
	// empty one rather than guessing a pairing from the deployment's name.
	// Names coinciding with artifact keys is a convention, not a
	// guarantee, and a converger that guessed would silently repoint the
	// wrong workload the first time they differed.
	Artifact string `json:"artifact,omitempty"`

	// AppliedPromotionID is the promotion whose pins this row's spec
	// currently carries (tag 13).
	//
	// It is the discriminator between "a promotion is waiting to be
	// applied" and "this row has drifted", which need opposite answers
	// under the OBSERVE policy: a promotion is a declared change and
	// ships, while drift is corrected only under CONVERGE. Comparing
	// digests cannot tell them apart — both read as "the row does not
	// match the pin" — which is why this is a promotion id and not a
	// digest comparison.
	AppliedPromotionID string `json:"appliedPromotionId,omitempty"`
}

type wireDeploymentStatus struct {
	Deployment    wireDeployment `json:"deployment"`
	Verdict       string         `json:"verdict,omitempty"`
	VerdictReason string         `json:"verdictReason,omitempty"`
	DesiredDigest string         `json:"desiredDigest,omitempty"`
	Drifted       bool           `json:"drifted,omitempty"`
	ObservedAt    *time.Time     `json:"observedAt,omitempty"`
}

type wireStatusResponse struct {
	Deployments        []wireDeploymentStatus `json:"deployments"`
	EnvironmentVerdict string                 `json:"environmentVerdict,omitempty"`
	ReconcilePolicy    string                 `json:"reconcilePolicy,omitempty"`
}

// The verdict and observed-state value names this file branches on.
const (
	wireVerdictPrefix     = "DEPLOY_VERDICT_"
	wireVerdictConverged  = "DEPLOY_VERDICT_CONVERGED"
	wireObservedPrefix    = "DEPLOY_OBSERVED_STATE_"
	wireObservedReady     = "DEPLOY_OBSERVED_STATE_READY"
	wireObservedPending   = "DEPLOY_OBSERVED_STATE_PENDING"
	wireObservedProgress  = "DEPLOY_OBSERVED_STATE_PROGRESSING"
	wireObservedDegraded  = "DEPLOY_OBSERVED_STATE_DEGRADED"
	wireObservedSuspended = "DEPLOY_OBSERVED_STATE_SUSPENDED"
	wireObservedDeleted   = "DEPLOY_OBSERVED_STATE_DELETED"
)

// ─── Environment lookup (shared with the CLI's hosted ledger and secrets) ────

// ErrHostedEnvironmentNotFound is LookupHostedEnvironment's "no environment of
// that name" answer.
var ErrHostedEnvironmentNotFound = errors.New("the control plane has no environment")

// HostedEnvKind is the controlplane.v1.DeployEnvironmentKind value name an
// environment is ensured with. It is IMMUTABLE server-side: ensuring an
// existing environment with a different kind is refused (FailedPrecondition),
// which is what keeps a persistent env's secrets from ever becoming pullable.
type HostedEnvKind string

const (
	// HostedEnvPersistent is an env whose workloads the platform runs (it
	// declares at least one hosted tier).
	HostedEnvPersistent HostedEnvKind = "DEPLOY_ENVIRONMENT_KIND_PERSISTENT"
	// HostedEnvLocal is an env whose workloads run on a developer machine
	// (`forge env up`); the control plane is only its secret store, and its
	// secrets are pullable.
	HostedEnvLocal HostedEnvKind = "DEPLOY_ENVIRONMENT_KIND_LOCAL"
	// HostedEnvSelfManaged is an env whose ledger the control plane keeps
	// while forge applies it to a cluster the author operates, or through
	// the author's own deploy hooks (forge.OnExternal): nothing is hosted,
	// something runs off this machine. The platform places nothing, and its
	// secrets are write-only — such an env's secrets must never be pullable
	// the way a LOCAL env's are.
	HostedEnvSelfManaged HostedEnvKind = "DEPLOY_ENVIRONMENT_KIND_SELF_MANAGED"
)

// HostedEnvRef addresses one control-plane environment: (project, name) in
// the caller's org, plus the kind an ensure creates it with, plus — for the
// paths that have rendered the env — what its KCL declares.
type HostedEnvRef struct {
	// Project is the forge project name (forge.yaml `name`).
	Project string
	Name    string
	Kind    HostedEnvKind

	// Shape is the env's rendered shape, recorded as the DECLARATION:
	// what runs, where, which secrets it needs, one hash per object. It is
	// what lets a reader answer "what kind, which secrets, which provider"
	// with no checkout and no daemon, which is the whole point of
	// recording it.
	//
	// NIL MEANS "I DID NOT RENDER", NOT "THE ENV DECLARES NOTHING". An
	// absent shape leaves the stored one untouched server-side, so the
	// ensures that run without a render — `forge secret set`, a promote —
	// cannot erase a declaration that a build recorded. Only a path that
	// actually rendered the env may set it.
	Shape *release.Shape
	// DeclaredBy is the provenance of the render Shape came from: which
	// commit, which checkout, which forge. It is a CLAIM, recorded as
	// one — identity is the caller's token, never this (O-11).
	DeclaredBy *release.Provenance

	// DocumentObservability is the env DOCUMENT's observability declaration,
	// sent by `forge obs init` for a monitoring-only env (one no deploy
	// declares). The control plane stores it BESIDE the declared shape,
	// never in it, and honours it only while no deploy has declared the env,
	// so it cannot overwrite what a deploy recorded. Nil sends nothing and
	// leaves the stored one untouched; a non-nil one with no GenAIContent
	// clears it. Send it only to a control plane that advertises
	// [release.CapabilityEnvDocumentObservability]: an older one drops it.
	DocumentObservability *DocumentObservability

	// ClusterBindings maps each cluster the bundle renders for to the
	// CONNECTED cluster it deploys to — the control plane's record of where
	// this environment lands.
	//
	// A REPEATED FIELD BECAUSE ONE ENV CAN HAVE SEVERAL TARGETS. A forge
	// bundle renders a subtree per cluster (release.BundleClusterPath), so
	// an env that spans two clusters has two bindings, which a single
	// cluster id could not express.
	//
	// Nil means "no bindings to record", which leaves the stored ones
	// untouched server-side — the same rule Shape follows, and for the same
	// reason: an ensure that did not render (a secret set, a promote) must
	// not erase what a build recorded.
	ClusterBindings []ClusterBinding

	// HubConverged is WHO APPLIES the env's bound clusters, as decided from
	// the same render as Shape: true ONLY when the control plane's hub
	// converges EVERY delivery unit and forge applies none of them, false when
	// forge applies any part of the env from the author's machine. It is the
	// env-level summary of HubConvergedUnits, kept because a control plane that
	// predates per-unit convergence reads only this: sending true for an env
	// that has moved some units would make an old control plane converge the
	// units forge still applies, so the summary is deliberately the
	// conservative one. A bound cluster says WHERE the env lands, not who puts
	// it there.
	//
	// A SHAPE FIELD, sent only beside a Shape, because it is a projection of
	// that render. Nil means "this ensure did not render" and leaves the
	// stored value untouched, like Shape and ClusterBindings. An env never
	// declared is treated as forge-applied server-side, so an older forge
	// can never make the hub a second applier over a cluster it applies.
	HubConverged *bool
	// HubConvergedUnits are the delivery units the control plane's hub
	// converges, by name: the per-unit declaration an env uses to move onto
	// Flux one unit at a time (Bundle.hub_converges). Every other unit of the
	// env is applied by forge. Nil means this ensure did not render, like
	// HubConverged; a non-nil empty slice says "the hub converges none".
	//
	// A control plane that predates the field ignores it (connect's JSON codec
	// discards unknown fields) and obeys HubConverged, which is false until
	// every unit has moved: so an old control plane never converges a
	// partially moved env.
	HubConvergedUnits *[]string

	// Warn is where an ensure that proceeds despite something it could not
	// verify says so (a telemetry export credential it could not check), and
	// where the control plane's word on a looser delivery policy is printed
	// (PolicyOutcome). Nil is os.Stderr.
	Warn io.Writer
}

// DeclaresShape reports whether this ref carries a declaration to record.
func (r HostedEnvRef) DeclaresShape() bool { return r.Shape != nil }

// LookupHostedEnvironment resolves an environment (project, NAME) to the
// control plane's id, by listing the caller's environments and matching the
// name EXACTLY. `search` only narrows server-side: it is a free-text match,
// and "prod" must not resolve to "prod-eu". Two exact matches is a contract
// violation and is refused rather than guessed at — a guess would write into
// the wrong env.
func LookupHostedEnvironment(ctx context.Context, c HostedCaller, project, envName string) (string, error) {
	env, _, err := lookupHostedEnvironment(ctx, c, project, envName)
	return env.ID, err
}

// HostedEnvironment is a control-plane environment's identity: what a verb
// that acts on it shows the user before it does.
type HostedEnvironment struct {
	ID      string
	Name    string
	Project string
	// CodeSourceWarning is the control plane's two-repositories warning for
	// the environment's app (DeployAppCodeSources.warning, control-plane
	// docs/design/unified-shell-and-projects.md D5): set when the app has
	// been cut or deployed from more than one repository. Only
	// FindHostedEnvironment reads it; "" from a server that predates it.
	CodeSourceWarning string
	// Declared reports that the control plane holds a declaration for the
	// environment (its declared_at is set). Only FindHostedEnvironment
	// reads it; false from a server that predates declared_at, so a caller
	// that skips a write on it falls back to writing.
	Declared bool
}

// FindHostedEnvironment is LookupHostedEnvironment with the environment's
// identity, not only its id, its app's code-source warning, and whether it is
// declared.
func FindHostedEnvironment(ctx context.Context, c HostedCaller, project, envName string) (HostedEnvironment, error) {
	env, warning, err := lookupHostedEnvironment(ctx, c, project, envName)
	return HostedEnvironment{ID: env.ID, Name: env.Name, Project: env.Project, CodeSourceWarning: warning,
		Declared: env.DeclaredAt != nil && !env.DeclaredAt.IsZero()}, err
}

// GetHostedEnvironment reads one environment by the control plane's id. An
// id the caller's org does not hold is ErrHostedEnvironmentNotFound.
func GetHostedEnvironment(ctx context.Context, c HostedCaller, id string) (HostedEnvironment, error) {
	var resp struct {
		Environment wireEnvironment `json:"environment"`
	}
	if err := c.Call(ctx, procGetEnvironment, map[string]any{"environmentId": id}, &resp); err != nil {
		var cerr *cloud.Error
		if errors.As(err, &cerr) && cerr.HasCode(cloud.CodeNotFound) {
			return HostedEnvironment{}, fmt.Errorf("%w with id %q", ErrHostedEnvironmentNotFound, id)
		}
		return HostedEnvironment{}, fmt.Errorf("read hosted environment %q: %w", id, err)
	}
	e := resp.Environment
	if strings.TrimSpace(e.ID) == "" {
		return HostedEnvironment{}, fmt.Errorf("%w with id %q", ErrHostedEnvironmentNotFound, id)
	}
	return HostedEnvironment{ID: e.ID, Name: e.Name, Project: e.Project}, nil
}

// ListHostedEnvironments lists the caller's environments of project. Rows
// that state another project, or none, are left out: a row with no project
// predates the dimension and cannot be shown to be this project's.
func ListHostedEnvironments(ctx context.Context, c HostedCaller, project string) ([]HostedEnvironment, error) {
	var resp struct {
		Environments []wireEnvironment `json:"environments"`
	}
	if err := c.Call(ctx, procListEnvironments, map[string]any{"project": project}, &resp); err != nil {
		return nil, fmt.Errorf("list hosted environments: %w", err)
	}
	out := make([]HostedEnvironment, 0, len(resp.Environments))
	for _, e := range resp.Environments {
		if e.Project == project && strings.TrimSpace(e.ID) != "" {
			out = append(out, HostedEnvironment{ID: e.ID, Name: e.Name, Project: e.Project})
		}
	}
	return out, nil
}

// wireAppCodeSources is DeployAppCodeSources as the lookup reads it: whose
// app, and its two-repositories warning.
type wireAppCodeSources struct {
	Project string `json:"project"`
	Warning string `json:"warning"`
}

// lookupHostedEnvironment also returns the matched environment's app's
// code-source warning, "" when there is none.
func lookupHostedEnvironment(ctx context.Context, c HostedCaller, project, envName string) (wireEnvironment, string, error) {
	var resp struct {
		Environments []wireEnvironment `json:"environments"`
		// One entry per listed app with any recorded source. Absent from
		// a control plane that predates it.
		AppCodeSources []wireAppCodeSources `json:"appCodeSources"`
	}
	req := map[string]any{"search": envName}
	if project != "" {
		req["project"] = project
	}
	if err := c.Call(ctx, procListEnvironments, req, &resp); err != nil {
		return wireEnvironment{}, "", fmt.Errorf("resolve hosted environment %q: %w", envName, err)
	}
	var matches []wireEnvironment
	for _, e := range resp.Environments {
		// The project filter is applied server-side; this is the client's
		// second check. A row that states a DIFFERENT project is never
		// ours. (A row stating none predates the project dimension.)
		if e.Name == envName && (e.Project == "" || project == "" || e.Project == project) {
			matches = append(matches, e)
		}
	}
	switch len(matches) {
	case 0:
		return wireEnvironment{}, "", fmt.Errorf("%w named %q\nfix: `forge env deploy %s` creates it on first deploy",
			ErrHostedEnvironmentNotFound, envName, envName)
	case 1:
		if strings.TrimSpace(matches[0].ID) == "" {
			return wireEnvironment{}, "", fmt.Errorf("the control plane returned environment %q with no id", envName)
		}
		return matches[0], appCodeSourceWarning(resp.AppCodeSources, matches[0].Project), nil
	default:
		return wireEnvironment{}, "", fmt.Errorf("the control plane returned %d environments named %q; refusing to guess", len(matches), envName)
	}
}

// appCodeSourceWarning is the warning of project's entry, "" when it has
// none. An environment that names no project (it predates the dimension)
// belongs to no app, so it has none either.
func appCodeSourceWarning(apps []wireAppCodeSources, project string) string {
	if project == "" {
		return ""
	}
	for _, a := range apps {
		if a.Project == project {
			return strings.TrimSpace(a.Warning)
		}
	}
	return ""
}

// EnsureHostedEnvironment makes the environment ref names exist in the
// caller's org and returns its id and whether this call created it. It is the
// one write every hosted path that needs an environment goes through, so a
// hosted env is DECLARED in KCL and never provisioned by a manual step —
// whichever of promote / deploy / secret set runs first creates it.
func EnsureHostedEnvironment(ctx context.Context, c HostedCaller, ref HostedEnvRef) (string, bool, error) {
	env, created, err := ensureHostedEnvironment(ctx, c, ref)
	return env.ID, created, err
}

// CheckDeclaredShape is the refusal an ensure of ref would answer for
// declared, asked without writing anything.
func CheckDeclaredShape(ctx context.Context, c HostedCaller, ref HostedEnvRef, declared release.Shape) error {
	_, err := limitDeclaredShape(ctx, c, ref, declared)
	return err
}

// limitDeclaredShape is the declared shape as this control plane can take it.
// The control plane strict-decodes a shape, so a part it predates would be
// refused whole: it is asked what it reads only when there is something to
// withhold, so every other declaration costs no call. An ENFORCING promotion
// check it does not enforce would be withheld and so enforce nothing: that is
// refused rather than let a declared refusal silently become an admission.
func limitDeclaredShape(ctx context.Context, c HostedCaller, ref HostedEnvRef, declared release.Shape) (release.Shape, error) {
	env := ref.Name
	if !declared.HasOptionalParts() {
		return declared, nil
	}
	reader, err := HostedBundleReader(ctx, c)
	if err != nil {
		return release.Shape{}, fmt.Errorf("ensure environment %q: %w", env, err)
	}
	// First: a rollback goes on past the refusals below, never past this one,
	// which keeps a private flag from being published.
	if err := reader.CheckPrivateChanges(declared); err != nil {
		return release.Shape{}, fmt.Errorf("ensure environment %q: %w", env, err)
	}
	// Next, so that a gate this control plane cannot read is what gets named,
	// ahead of the checks it merely does not enforce.
	if err := reader.CheckHealthGateTraffic(declared); err != nil {
		return release.Shape{}, fmt.Errorf("ensure environment %q: %w", env, err)
	}
	if missing := reader.UnenforcedChecks(declared); len(missing) > 0 {
		return release.Shape{}, release.RefuseUnlessRollback(fmt.Errorf("ensure environment %q: delivery_policy.%s is \"enforce\", but this control plane "+
			"does not enforce it yet (it does not advertise %q), so it would admit every promotion the policy refuses. "+
			"Set its mode to \"audit\" until the control plane is upgraded, or remove it",
			env, strings.Join(missing, " and delivery_policy."), release.CapabilityEnforcesPromotionChecks))
	}
	// Several identities sent to a control plane that converges one would be
	// recorded and never converged: refused, never stripped.
	if err := reader.CheckIdentities(declared); err != nil {
		return release.Shape{}, fmt.Errorf("ensure environment %q: %w", env, err)
	}
	// Mobile apps a hosted identity signs in, sent to a control plane that
	// does not converge them, would read as satisfied and sign nobody in:
	// refused, never stripped.
	if err := reader.CheckIdentityClientApps(declared); err != nil {
		return release.Shape{}, fmt.Errorf("ensure environment %q: %w", env, err)
	}
	// So would an id format for created accounts: refused, never stripped.
	if err := reader.CheckIdentityUserIDFormat(declared); err != nil {
		return release.Shape{}, fmt.Errorf("ensure environment %q: %w", env, err)
	}
	// So would a declared Sign in with Apple.
	if err := reader.CheckIdentitySocialApple(declared); err != nil {
		return release.Shape{}, fmt.Errorf("ensure environment %q: %w", env, err)
	}
	if err := reader.CheckScopedVulnExemptions(declared); err != nil {
		return release.Shape{}, fmt.Errorf("ensure environment %q: %w", env, err)
	}
	// An enforcing customer-key or keyless signing control sent to a control
	// plane that does not verify image signatures would be recorded and
	// admit everything: refused, never stripped.
	if err := reader.CheckImageSigning(declared); err != nil {
		return release.Shape{}, fmt.Errorf("ensure environment %q: %w", env, err)
	}
	// Registry credentials sent to a control plane whose verifier does not
	// read them would leave every private image unverifiable: refused,
	// never stripped.
	if err := reader.CheckVerifierRegistryCredentials(declared); err != nil {
		return release.Shape{}, fmt.Errorf("ensure environment %q: %w", env, err)
	}
	// An enforcing freeze, soak or approvals rule sent to a control plane
	// that does not judge it would be recorded and admit everything:
	// refused, never stripped.
	if err := reader.CheckDeliveryControls(declared); err != nil {
		return release.Shape{}, fmt.Errorf("ensure environment %q: %w", env, err)
	}
	// Likewise an enforcing error budget: refused, never stripped.
	if err := reader.CheckErrorBudget(declared); err != nil {
		return release.Shape{}, fmt.Errorf("ensure environment %q: %w", env, err)
	}
	// Admin actions enabled on a control plane that does not serve them
	// would be recorded (or stripped) and nobody could run one, while the
	// env believes they are on: refused, never stripped.
	if err := reader.CheckAdminActions(declared); err != nil {
		return release.Shape{}, fmt.Errorf("ensure environment %q: %w", env, err)
	}
	// A release-URL opt-out sent to a control plane that serves them but
	// cannot read it would be stripped and ignored: refused, never stripped.
	if err := reader.CheckReleaseURLs(declared); err != nil {
		return release.Shape{}, fmt.Errorf("ensure environment %q: %w", env, err)
	}
	// These three capabilities come and go at runtime, so they are judged
	// after every check of what a control plane is built to do.
	// A product-analytics ceiling sent to a control plane that does not
	// enforce it would be stripped or ignored, and identifiers stored:
	// refused, never stripped.
	if err := reader.CheckAnalyticsPrivacy(declared); err != nil {
		return release.Shape{}, fmt.Errorf("ensure environment %q: %w", env, err)
	}
	// Hosted telemetry exports sent to a control plane whose gateway does not
	// forward them would forward nothing: refused, never stripped.
	if err := reader.CheckTelemetryExports(declared); err != nil {
		return release.Shape{}, fmt.Errorf("ensure environment %q: %w", env, err)
	}
	// A license gate sent to a control plane that does not judge it would be
	// recorded and admit everything: refused, never stripped.
	if err := reader.CheckLicenseGate(declared); err != nil {
		return release.Shape{}, fmt.Errorf("ensure environment %q: %w", env, err)
	}
	// Last, so every refusal that needs no read of the env's secrets comes
	// first. An export whose credential holds no value forwards nothing
	// from its first request: refused while nothing is written.
	if err := checkHostedExportCredentials(ctx, c, ref, reader, declared); err != nil {
		return release.Shape{}, err
	}
	return reader.LimitShape(declared), nil
}

// applyStaticSiteCapabilities refuses the plan's static sites that ask for
// Markdown negotiation, name a workload on the control plane's own cluster as
// a same-origin API, or EXPLICITLY opt out of edge logs unless the control
// plane honours each, and resolves the IMPLICIT opt-out
// (EdgeLogsOffIfHonoured) in place: `edgeLogs: false` where it is honoured,
// the spec unchanged where it is not (never refused). It asks the control
// plane only when a site declares one of them, so every other deploy costs
// no call.
func applyStaticSiteCapabilities(ctx context.Context, c HostedCaller, plan []hostedPlanItem) error {
	markdown, clusterAPIs, edgeOff, keepAssets := staticSitesNeedingCapabilities(plan)
	implicit := slices.ContainsFunc(plan, func(i hostedPlanItem) bool { return i.EdgeLogsOffIfHonoured })
	if len(markdown) == 0 && len(clusterAPIs) == 0 && len(edgeOff) == 0 && len(keepAssets) == 0 && !implicit {
		return nil
	}
	reader, err := HostedBundleReader(ctx, c)
	if err != nil {
		return err
	}
	if err := errors.Join(reader.CheckMarkdownNegotiation(markdown), reader.CheckClusterSiteAPIs(clusterAPIs), reader.CheckEdgeLogOptOut(edgeOff), reader.CheckKeepAssetReleases(keepAssets)); err != nil {
		return err
	}
	applyImplicitEdgeLogOptOut(plan, reader.Supports(release.CapabilityHonorsEdgeLogOptOut))
	return nil
}

// applyImplicitEdgeLogOptOut writes `edgeLogs: false` into every plan item
// carrying the implicit opt-out when the reader honours it.
func applyImplicitEdgeLogOptOut(plan []hostedPlanItem, honoured bool) {
	if !honoured {
		return
	}
	for i := range plan {
		spec, ok := plan[i].Spec.(v1alpha1.StaticSiteSpec)
		if !ok || !plan[i].EdgeLogsOffIfHonoured || spec.EdgeLogs != nil {
			continue
		}
		off := false
		spec.EdgeLogs = &off
		plan[i].Spec = spec
	}
}

// staticSitesNeedingCapabilities names the plan's static sites that ask for
// Markdown negotiation, those that name a same-origin API on the control
// plane's own cluster, those that explicitly opt out of edge logs, and those
// that declare their asset retention depth, in plan order.
func staticSitesNeedingCapabilities(plan []hostedPlanItem) (markdown, clusterAPIs, edgeOff, keepAssets []string) {
	for _, item := range plan {
		spec, ok := item.Spec.(v1alpha1.StaticSiteSpec)
		if !ok {
			continue
		}
		if spec.MarkdownNegotiation {
			markdown = append(markdown, item.Name)
		}
		if len(spec.ClusterAPIs) > 0 {
			clusterAPIs = append(clusterAPIs, item.Name)
		}
		if spec.EdgeLogs != nil && !*spec.EdgeLogs {
			edgeOff = append(edgeOff, item.Name)
		}
		if spec.KeepAssetReleases != nil {
			keepAssets = append(keepAssets, item.Name)
		}
	}
	return markdown, clusterAPIs, edgeOff, keepAssets
}

// checkAutoscaleApplied refuses the plan's autoscaled workloads unless the
// control plane applies them. An older control plane decodes the spec and
// ignores the unknown field, so the workload would run at one replica with
// nothing saying so: refused, never stripped. It asks the control plane only
// when a workload autoscales, so every other deploy costs no call.
func checkAutoscaleApplied(ctx context.Context, c HostedCaller, plan []hostedPlanItem) error {
	var scaled []string
	for _, item := range plan {
		if spec, ok := item.Spec.(v1alpha1.WorkloadSpec); ok && spec.Autoscale != nil {
			scaled = append(scaled, item.Name)
		}
	}
	if len(scaled) == 0 {
		return nil
	}
	reader, err := HostedBundleReader(ctx, c)
	if err != nil {
		return err
	}
	return reader.CheckAutoscaledWorkloads(scaled)
}

// checkScratchVolumesAdmitted refuses the plan's workloads that mount an
// emptyDir unless the control plane admits one (an older one refuses the
// field at admission, after the release is recorded). It asks only when a
// workload mounts one.
func checkScratchVolumesAdmitted(ctx context.Context, c HostedCaller, plan []hostedPlanItem) error {
	var mounting []string
	for _, item := range plan {
		if spec, ok := item.Spec.(v1alpha1.WorkloadSpec); ok && slices.ContainsFunc(spec.Volumes, func(v v1alpha1.Volume) bool { return v.Source.EmptyDir != nil }) {
			mounting = append(mounting, item.Name)
		}
	}
	if len(mounting) == 0 {
		return nil
	}
	reader, err := HostedBundleReader(ctx, c)
	if err != nil {
		return err
	}
	return reader.CheckScratchVolumes(mounting)
}

// checkJobBackoffLimitsTaken refuses the plan's jobs that declare a
// backoffLimit unless the control plane takes one (an older one records the
// release and then refuses to converge the env). It asks only when a job
// declares one.
func checkJobBackoffLimitsTaken(ctx context.Context, c HostedCaller, plan []hostedPlanItem) error {
	var declaring []string
	for _, item := range plan {
		if spec, ok := item.Spec.(v1alpha1.WorkloadSpec); ok && spec.BackoffLimit != nil {
			declaring = append(declaring, item.Name)
		}
	}
	if len(declaring) == 0 {
		return nil
	}
	reader, err := HostedBundleReader(ctx, c)
	if err != nil {
		return err
	}
	return reader.CheckJobBackoffLimits(declaring)
}

// checkManagedEmailsDelivered refuses the plan's hosted mail senders unless
// the control plane delivers hosted mail (release.CapabilityManagesEmail). A
// reader of one names it through emailRef, which the plan already requires
// to name a published sender, so refusing the senders refuses their readers.
// It asks the control plane only when the env declares one, so every other
// deploy costs no call.
func checkManagedEmailsDelivered(ctx context.Context, c HostedCaller, plan []hostedPlanItem) error {
	var emails []string
	for _, item := range plan {
		if item.Tier == HostedTierEmail {
			emails = append(emails, item.Name)
		}
	}
	if len(emails) == 0 {
		return nil
	}
	reader, err := HostedBundleReader(ctx, c)
	if err != nil {
		return err
	}
	return reader.CheckManagedEmails(emails)
}

// checkSMTPSubmissionEgressOpened refuses the plan's workloads that send
// through their own SMTP server (WorkloadSpec.SMTPServers, filled from a
// forge.EmailOnSMTP they read) unless the control plane opens that egress
// (release.CapabilityOpensSMTPSubmissionEgress). It asks the control plane
// only when a workload declares one, so every other deploy costs no call.
func checkSMTPSubmissionEgressOpened(ctx context.Context, c HostedCaller, plan []hostedPlanItem) error {
	var senders []string
	for _, item := range plan {
		if spec, ok := item.Spec.(v1alpha1.WorkloadSpec); ok && len(spec.SMTPServers) > 0 {
			senders = append(senders, item.Name)
		}
	}
	if len(senders) == 0 {
		return nil
	}
	reader, err := HostedBundleReader(ctx, c)
	if err != nil {
		return err
	}
	return reader.CheckSMTPSubmissionEgress(senders)
}

// checkKeyValueStoresRun refuses the plan's hosted key-value stores unless
// the control plane runs them (release.CapabilityManagesKeyValueStores). A
// reader of one names it through keyValueStoreRef, which the plan already
// requires to name a published store, so refusing the stores refuses their
// readers. It asks the control plane only when the env declares one, so
// every other deploy costs no call.
func checkKeyValueStoresRun(ctx context.Context, c HostedCaller, plan []hostedPlanItem) error {
	var stores []string
	for _, item := range plan {
		if item.Tier == HostedTierKeyValueStore {
			stores = append(stores, item.Name)
		}
	}
	if len(stores) == 0 {
		return nil
	}
	reader, err := HostedBundleReader(ctx, c)
	if err != nil {
		return err
	}
	return reader.CheckKeyValueStores(stores)
}

// hostedDatabaseFeatureUses is every optional managed-database feature the
// plan declares: each database's declared features, and each workload env
// var that reads a database pooled, in plan order.
func hostedDatabaseFeatureUses(plan []hostedPlanItem) []release.DatabaseFeatureUse {
	var uses []release.DatabaseFeatureUse
	for _, item := range plan {
		switch spec := item.Spec.(type) {
		case v1alpha1.ManagedDatabaseSpec:
			for _, f := range spec.Features() {
				uses = append(uses, release.DatabaseFeatureUse{Subject: fmt.Sprintf("managed database %q", item.Name), Feature: string(f)})
			}
		case v1alpha1.WorkloadSpec:
			for _, e := range spec.Env {
				if e.DatabaseRef != nil && e.DatabaseRef.Pooled {
					uses = append(uses, release.DatabaseFeatureUse{Subject: fmt.Sprintf("workload %q env var %s", item.Name, e.Name), Feature: string(v1alpha1.DatabaseFeaturePooledRef)})
				}
			}
		}
	}
	return uses
}

// checkDatabaseFeaturesApplied refuses the plan's optional managed-database
// features unless the control plane applies each: refused, never stripped,
// because an older control plane's CRD prunes the field and runs the
// database without it. It asks the control plane only when the plan uses
// one, so every other deploy costs no call.
func checkDatabaseFeaturesApplied(ctx context.Context, c HostedCaller, plan []hostedPlanItem) error {
	uses := hostedDatabaseFeatureUses(plan)
	if len(uses) == 0 {
		return nil
	}
	reader, err := HostedBundleReader(ctx, c)
	if err != nil {
		return err
	}
	return reader.CheckManagedDatabaseFeatures(uses)
}

func ensureHostedEnvironment(ctx context.Context, c HostedCaller, ref HostedEnvRef) (wireEnvironment, bool, error) {
	if ref.Kind == "" {
		// Never defaulted: the kind is immutable server-side, so a guess
		// here would be a permanent decision nobody made.
		return wireEnvironment{}, false, fmt.Errorf("ensure environment %q: no environment kind (local or persistent) was derived", ref.Name)
	}
	var ensured struct {
		Environment    wireEnvironment `json:"environment"`
		Created        bool            `json:"created"`
		DeliveryPolicy *PolicyOutcome  `json:"deliveryPolicy"`
	}
	spec := map[string]any{"name": ref.Name, "kind": string(ref.Kind)}
	if ref.Project != "" {
		spec["project"] = ref.Project
	}
	if ref.Shape != nil {
		// DeployEnvironmentSpec.shape is a google.protobuf.Struct, whose
		// proto3-JSON form is the object itself. So the shape rides as
		// its canonical JSON decoded back into a map: encoding it once
		// through Shape.Encode is what guarantees the server stores the
		// same bytes `forge env shape` printed, rather than whatever
		// Go's marshaller happened to emit for the struct.
		declared, err := limitDeclaredShape(ctx, c, ref, *ref.Shape)
		if err != nil {
			return wireEnvironment{}, false, err
		}
		shape, err := shapeWireFields(declared)
		if err != nil {
			return wireEnvironment{}, false, fmt.Errorf("ensure environment %q: %w", ref.Name, err)
		}
		spec["shape"] = shape
		if ref.DeclaredBy != nil {
			spec["declaredBy"] = ProvenanceWireFields(*ref.DeclaredBy)
		}
		// Sent explicitly when false: "forge applies this" is a decision
		// the control plane must record, not the absence of one.
		if ref.HubConverged != nil {
			spec["hubConverged"] = *ref.HubConverged
		}
		if ref.HubConvergedUnits != nil {
			units := append([]string{}, (*ref.HubConvergedUnits)...)
			spec["hubConvergedUnits"] = units
		}
	}
	if d := ref.DocumentObservability; d != nil {
		spec["documentObservability"] = d.wireFields()
	}
	if len(ref.ClusterBindings) > 0 {
		bindings := make([]map[string]any, 0, len(ref.ClusterBindings))
		for _, b := range ref.ClusterBindings {
			bindings = append(bindings, map[string]any{"cluster": b.Cluster, "clusterId": b.ClusterID})
		}
		spec["clusterBindings"] = bindings
	}
	if err := c.Call(ctx, procEnsureEnvironment, ensureRequest(ctx, spec, ref.Shape != nil), &ensured); err != nil {
		return wireEnvironment{}, false, fmt.Errorf("ensure environment %q: %w", ref.Name, err)
	}
	if ensured.Environment.ID == "" {
		return wireEnvironment{}, false, fmt.Errorf("ensure environment %q: the control plane returned no environment id", ref.Name)
	}
	ensured.DeliveryPolicy.Print(ctx, ref.Warn)
	return ensured.Environment, ensured.Created, nil
}

// DocumentObservability is what an env document declares about its env's
// observability (controlplane.v1.EnvDocumentObservability): today its
// genai_content, the GenAI content capture it opted in to.
type DocumentObservability struct {
	// GenAIContent is the document's genai_content; nil (or both switches
	// off) declares no capture, which clears a stored declaration.
	GenAIContent *release.ShapeGenAIContent
	// Analytics is the document's product-analytics ceiling; nil declares
	// none (identified), which clears a stored one. Send it only to a
	// control plane that advertises release.CapabilityEnforcesAnalyticsPrivacy.
	Analytics *release.ShapeAnalytics
	// DeclaredBy is the declaring run's provenance: a claim, like
	// HostedEnvRef.DeclaredBy.
	DeclaredBy *release.Provenance
	// Path is the env document's project-relative path.
	Path string
}

// wireFields is d in proto3 JSON. observability_policy is a
// google.protobuf.Struct in the release shape's own snake_case JSON.
func (d DocumentObservability) wireFields() map[string]any {
	policy := map[string]any{}
	if c := d.GenAIContent; !c.IsOff() {
		content := map[string]any{
			"messages": c.Messages, "tool_io": c.ToolIO, "sample": c.Sample,
			"max_attribute_bytes": c.MaxAttributeBytes, "retention_days": c.RetentionDays,
		}
		if len(c.Redact) > 0 {
			content["redact"] = append([]string{}, c.Redact...)
		}
		policy["genai_content"] = content
	}
	if a := d.Analytics; a != nil {
		analytics := map[string]any{"mode": a.Mode}
		if len(a.Properties) > 0 {
			analytics["properties"] = slices.Sorted(slices.Values(a.Properties))
		}
		policy["analytics"] = analytics
	}
	out := map[string]any{"observabilityPolicy": policy}
	if d.DeclaredBy != nil {
		if by := ProvenanceWireFields(*d.DeclaredBy); len(by) > 0 {
			out["declaredBy"] = by
		}
	}
	if d.Path != "" {
		out["documentPath"] = d.Path
	}
	return out
}

// EnvSleep is an env's declared sleep (kcl/schema.k Bundle.sleep, rendered as
// `sleep`): the environment's scale-to-zero setting on the control plane.
type EnvSleep struct {
	// Enabled false is a declaration too: it turns the setting off.
	Enabled bool `json:"enabled"`
	// IdleSeconds is the idle window, at least 300 (the KCL refuses less).
	IdleSeconds int32 `json:"idle_seconds"`
}

// checkEnvironmentSleepApplied refuses a declared sleep unless the control
// plane sleeps environments (release.CapabilitySleepsEnvironments). It asks
// only when the env declares one, so every other deploy costs no call. A
// declared `enabled = False` is checked too: converging it is an
// UpdateEnvironment all the same.
func checkEnvironmentSleepApplied(ctx context.Context, c HostedCaller, group ServiceGroup) error {
	if group.Hosted == nil || group.Hosted.Sleep == nil {
		return nil
	}
	reader, err := HostedBundleReader(ctx, c)
	if err != nil {
		return err
	}
	return reader.CheckEnvironmentSleep(group.Env, true)
}

// convergeEnvironmentSleep sets the environment's scale-to-zero setting to
// the declared one, when they differ. nil (nothing declared) leaves it as it
// is: the setting may have been turned on in the console, and an env whose
// checkout never mentions sleep must not turn it off.
//
// UpdateEnvironment REPLACES the environment's settings, so the ones this
// does not own (source ref, expiry) are sent back as the ensure returned
// them. A disabled declaration sends no idle window: the stored one is
// meaningless without the switch.
func convergeEnvironmentSleep(ctx context.Context, c HostedCaller, env wireEnvironment, want *EnvSleep) error {
	if want == nil {
		return nil
	}
	idle := want.IdleSeconds
	if !want.Enabled {
		idle = 0
	}
	if env.ScaleToZeroEnabled == want.Enabled && (!want.Enabled || env.ScaleToZeroIdleSeconds == idle) {
		return nil
	}
	spec := map[string]any{"scaleToZeroEnabled": want.Enabled, "scaleToZeroIdleSeconds": idle}
	if env.SourceRef != "" {
		spec["sourceRef"] = env.SourceRef
	}
	if env.ExpiresAt != "" {
		spec["expiresAt"] = env.ExpiresAt
	}
	if err := c.Call(ctx, procUpdateEnvironment, map[string]any{"environmentId": env.ID, "spec": spec}, nil); err != nil {
		return fmt.Errorf("set environment %q's sleep: %w", env.Name, err)
	}
	if want.Enabled {
		fmt.Printf("  sleep: on, after %s idle\n", time.Duration(idle)*time.Second)
	} else {
		fmt.Printf("  sleep: off\n")
	}
	return nil
}

// deployRebuildFix is the ONE remedy every "this release cannot ship" refusal
// below names: re-run the deploy, which builds, pushes, cuts and ships in one
// command, or name a release that already exists.
//
// It replaced five hand-written variants of `forge env build <env> --release
// <version> --no-build`, and the reason is that that advice was WRONG, not
// merely verbose. --no-build cuts a release over digests an earlier push left
// in .forge/state, so every one of these refusals — no promoted release, an
// artifact the release does not pin, an image nobody pushed — told the user to
// produce a release with no images in it. The second cut then failed its own
// completeness gate, or succeeded and deployed the same hole. O-15 makes the
// honest remedy a single verb.
func deployRebuildFix(env string) string {
	return fmt.Sprintf("forge env deploy %s (builds, pushes, cuts and deploys), "+
		"or forge env deploy %s <existing-version> to ship a release that is already cut", env, env)
}

// hostedPushBase is the group's declared push base, or "" when the group
// carries no hosted target.
func hostedPushBase(group ServiceGroup) string {
	if group.Hosted == nil {
		return ""
	}
	return group.Hosted.PushBase
}

// checkImagePushBase refuses every workload in the plan whose pinned image is
// not under the org's image push base — the subtree the platform's
// publish-time boundary admits. It runs BEFORE any EnsureDeployment or
// publish, so an image the platform will refuse costs no deployment write and
// no ledger entry. Every offending workload is reported together.
//
// The base is forge's own composition from the env's declaration, so this
// check runs with no dependence on what the server said. It is a PRE-FLIGHT
// for the real boundary rather than the boundary itself: ociregistry.Admit
// and the registry realm are what actually enforce the subtree, and they are
// the things that enforce the organization.
//
// An EMPTY base means the credential's org was not learned, so no base composes
// and there is no address any image could be under; that is refused too,
// unless the plan carries no workload.
//
// This is deliberately stricter than the server's own Contains, which lets an
// image OUTSIDE the platform registry through to the tier's registry
// allowlist: the hosted path ships only images forge can prove the platform
// will run, and the allowlist is not exposed.
func checkImagePushBase(envName, base string, plan []hostedPlanItem) error {
	base = strings.TrimSuffix(strings.TrimSpace(base), "/")
	var errs []error
	for _, item := range plan {
		if item.Tier != HostedTierWorkload {
			continue
		}
		spec, ok := item.Spec.(v1alpha1.WorkloadSpec)
		if !ok {
			continue
		}
		if base == "" {
			return fmt.Errorf("hosted env %q resolved no image push base, so the platform would refuse every workload image "+
				"(first: %s for %s).\n"+
				"  forge composes the base from the org your credential acts for; it could not learn it.\n"+
				"  fix: authenticate (%s, or the env's token_env) and re-run",
				envName, spec.Image, item.Name, cloud.SignInHint())
		}
		repo := HostedImageRepository(spec.Image)
		if !strings.HasPrefix(repo, base+"/") {
			errs = append(errs, fmt.Errorf("%s: image %s is not under this org's image push base %s, and the control plane "+
				"refuses to publish it.\n"+
				"  fix: drop the registry host from the workload's image (forge resolves a bare hosted image to %s/%s), "+
				"then %s",
				item.Name, spec.Image, base, base, HostedArtifactName(spec.Image), deployRebuildFix(envName)))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("hosted env %q: refusing to publish anything — %d image(s) are outside the registry the platform admits:\n  %w",
			envName, len(errs), errors.Join(errs...))
	}
	return nil
}

// ─── Artifact naming and digest pinning ──────────────────────────────────────

// HostedImageRepository is an image reference with its digest or tag removed.
func HostedImageRepository(image string) string {
	if i := strings.LastIndex(image, "@"); i >= 0 {
		image = image[:i]
	}
	if slash, colon := strings.LastIndex(image, "/"), strings.LastIndex(image, ":"); colon > slash {
		image = image[:colon]
	}
	return image
}

// HostedArtifactName is the release-ledger artifact name a hosted workload's
// image is recorded and bound under: the repository's LAST path segment
// ("ghcr.io/acme/api:v1" → "api"). That is the same key forge's own builds use
// (a registry-less image name, with the registry held separately as the
// artifact's URI), so a workload whose image forge builds and one whose image
// CI pushes resolve through one rule.
func HostedArtifactName(image string) string {
	repo := HostedImageRepository(image)
	return repo[strings.LastIndex(repo, "/")+1:]
}

// hostedWorkloadRepository is the repository a workload's bound digest is pinned
// under.
//
//   - A spec image that names its registry (ghcr.io/acme/api:v1) is an image
//     built elsewhere: its own repository, as declared — unless it lies
//     outside the push base, where forge mirrored it at release time and the
//     artifact key is the mirror's address under the base.
//   - A registry-less spec image (`api`) is one THIS project builds. Its
//     repository is where the release recorded pushing it: the artifact's
//     registry + "/" + the artifact name — the same coordinates
//     `forge env build --push` wrote the digest under.
//
// A registry-less image whose release recorded no registry was built without
// --push, so there are no addressable bytes to pin: refused, naming the fix.
func hostedWorkloadRepository(image, artifact string, group ServiceGroup) (string, error) {
	repo := HostedImageRepository(image)
	if hostedImageNamesRegistry(repo) {
		// A THIRD-PARTY image outside the push base was mirrored into it
		// at release time, and its artifact key IS the mirror's address
		// (hostedimage.MirrorRepository). Pin the copy: the declared
		// registry is one the platform does not pull from.
		if base := strings.TrimSuffix(hostedPushBase(group), "/"); base != "" &&
			!strings.HasPrefix(repo+"/", base+"/") && strings.HasPrefix(artifact, base+"/") {
			return artifact, nil
		}
		return repo, nil
	}
	// AN ARTIFACT KEY THAT NAMES A REGISTRY IS THE REPOSITORY. A bare hosted
	// image is keyed by the address it was pushed to (hostedArtifactKey:
	// `<push base>/<name>`), and releaseRegistries maps that key to itself,
	// so composing `registry + "/" + artifact` would write the repository
	// twice — `<base>/hounders/<base>/hounders@…`, which the control plane
	// refuses as ImageRejected. The static-site branch already reads its key
	// this way; this is the same rule. Only a legacy registry-less key still
	// composes below.
	if hostedImageNamesRegistry(artifact) {
		return artifact, nil
	}
	var registry string
	if group.Hosted != nil {
		registry = strings.TrimSuffix(group.Hosted.Registries[artifact], "/")
	}
	if registry == "" {
		return "", fmt.Errorf("image %q names no registry, and release %s recorded none for artifact %q — it was built without a push.\n"+
			"  fix: %s",
			image, group.Hosted.Release, artifact, deployRebuildFix(group.Env))
	}
	return registry + "/" + artifact, nil
}

// hostedImageNamesRegistry reports whether an image repository's first path
// component is a registry host — the same rule v1alpha1.ValidateImage applies.
func hostedImageNamesRegistry(repo string) bool {
	host, _, found := strings.Cut(repo, "/")
	return found && (strings.ContainsAny(host, ".:") || host == "localhost")
}

// HostedImageDigest is the digest an image reference is pinned by, or "".
func HostedImageDigest(image string) string {
	if i := strings.LastIndex(image, "@"); i >= 0 {
		return image[i+1:]
	}
	return ""
}

// ─── Planning (pure: no RPCs) ────────────────────────────────────────────────

// hostedPlanItem is one workload ready to publish: its name, tier and the
// exact spec document the control plane will store.
type hostedPlanItem struct {
	Name          string
	Tier          HostedTier
	Spec          any
	DesiredDigest string
	// Artifact is the release artifact key this workload's digest is bound
	// under, as hostedArtifactOf computed it — EMPTY for a managed
	// database, which is never release-bound.
	//
	// It is carried on the plan rather than recomputed at publish time so
	// the key forge SENDS is provably the key it looked the digest up
	// under. Two computations of "the artifact" could disagree, and the
	// symptom would be a server pairing a workload with a digest
	// differently from the client — exactly what sending the key from the
	// client exists to prevent.
	Artifact string
	// EdgeLogsOffIfHonoured is HostedWorkload.EdgeLogsOffIfHonoured, carried
	// so the deploy (applyStaticSiteCapabilities) and a bundle's records
	// (EdgeLogsOffIfHonouredAnnotation) can resolve it against the reader.
	EdgeLogsOffIfHonoured bool
}

// planHosted pins, validates and shape-checks every workload in a hosted
// group, returning the specs to publish. It makes no calls, so a refusal here
// provably wrote nothing. EVERY workload is checked and every problem is
// reported together: a deploy refused one error at a time is a deploy that
// takes N attempts to learn N things.
func planHosted(group ServiceGroup) ([]hostedPlanItem, error) {
	return planHostedWith(group, groupDigests(group))
}

// canonicalSourceCIDRPorts returns ports with every allowedSourceCIDRs entry in
// canonical form, so the control plane stores and enforces one spelling. It
// copies rather than editing the caller's slice. An entry that does not
// normalize is left for Validate to refuse.
func canonicalSourceCIDRPorts(ports []v1alpha1.Port) []v1alpha1.Port {
	out := ports
	for i, p := range ports {
		if len(p.AllowedSourceCIDRs) == 0 {
			continue
		}
		if &out[0] == &ports[0] {
			out = append([]v1alpha1.Port(nil), ports...)
		}
		out[i].AllowedSourceCIDRs = v1alpha1.NormalizeSourceCIDRs(p.AllowedSourceCIDRs)
	}
	return out
}

func groupDigests(group ServiceGroup) map[string]string {
	if group.Hosted == nil {
		return nil
	}
	return group.Hosted.Digests
}

func planHostedWith(group ServiceGroup, digests map[string]string) ([]hostedPlanItem, error) { //nolint:funlen // one switch over the hosted tiers (workload, static, database), each case a short projection, then one cross-item namespace check.
	if group.Hosted == nil {
		return nil, errors.New("hosted deploy: the group carries no hosted target")
	}
	if group.Hosted.Release == "" && hostedGroupHasPinnedArtifact(group) {
		return nil, fmt.Errorf("hosted env %q has no promoted release, so there is no digest to deploy.\n"+
			"A hosted deploy ships only the digests a promotion froze — never a tag, never a local build.\n"+
			"  fix: %s",
			group.Env, deployRebuildFix(group.Env))
	}
	var (
		out  []hostedPlanItem
		errs []error
		seen = map[string]string{}
	)
	for _, svc := range group.Services {
		w := svc.Hosted
		if w == nil {
			errs = append(errs, fmt.Errorf("%s: not a hosted tier workload", svc.Name))
			continue
		}
		switch w.Tier {
		case HostedTierWorkload:
			if w.Workload == nil {
				errs = append(errs, fmt.Errorf("%s: hosted workload has no spec", svc.Name))
				continue
			}
			spec := *w.Workload
			spec.Ports = canonicalSourceCIDRPorts(spec.Ports)
			artifact := hostedArtifactOf(svc.Name, w)
			if other, dup := seen[artifact]; dup && HostedImageRepository(spec.Image) != other {
				errs = append(errs, fmt.Errorf("%s: image %q and %q share the release artifact name %q, so one binding cannot pin both; rename one repository",
					svc.Name, spec.Image, other, artifact))
				continue
			}
			seen[artifact] = HostedImageRepository(spec.Image)
			digest, ok := digests[artifact]
			if !ok || digest == "" {
				errs = append(errs, fmt.Errorf("%s: release %s pins no artifact %q (the workload's image %s).\n"+
					"  fix: %s",
					svc.Name, group.Hosted.Release, artifact, spec.Image, deployRebuildFix(group.Env)))
				continue
			}
			repo, rerr := hostedWorkloadRepository(spec.Image, artifact, group)
			if rerr != nil {
				errs = append(errs, fmt.Errorf("%s: %w", svc.Name, rerr))
				continue
			}
			spec.Image = repo + "@" + digest
			// The admission entrypoint the control plane itself runs, under
			// the profile of the destination: the author sees the refusal
			// here, before anything is written.
			cr := v1alpha1.Workload{Spec: spec}
			cr.Name = svc.Name
			if err := cr.Validate(v1alpha1.ProfileRestricted); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", svc.Name, err))
				continue
			}
			// The plan's resource rule: the shape band (a billing rule) for
			// the standard plan, the caps for the never-billed claimable plan
			// (the control plane exempts it from the band, control-plane#1359).
			if err := deploy.CheckHostedWorkloadResourcesWithin(group.HostedPlan, group.ClaimableCaps(), spec); err != nil {
				errs = append(errs, hostedResourcesError(group, svc.Name, err))
				continue
			}
			out = append(out, hostedPlanItem{Name: svc.Name, Tier: w.Tier, Spec: spec, DesiredDigest: digest, Artifact: artifact})
		case HostedTierStatic:
			if w.Static == nil {
				errs = append(errs, fmt.Errorf("%s: static site workload has no spec", svc.Name))
				continue
			}
			spec := *w.Static
			artifact := hostedArtifactOf(svc.Name, w)
			// The artifact key IS the repository the site was pushed to,
			// so it must be an ADDRESS. A key naming no registry host
			// cannot be pulled by anyone, and publishing it would hand the
			// platform a digest it has no way to locate — the failure this
			// whole field exists to prevent, arriving one layer later.
			// buildHostedGroup always supplies one (the render requires a
			// registry-bearing `image` on forge.OnHosted), so this is
			// reachable only from a hand-built group.
			if !hostedImageNamesRegistry(artifact) {
				errs = append(errs, fmt.Errorf("%s: the release artifact key %q names no registry host, so the site release has no "+
					"pullable address.\n"+
					"  fix: declare the frontend's full image reference (image = \"ghcr.io/<owner>/%s\"); forge appends the "+
					"platform's static.v1 layout and records the result as the release's repository",
					svc.Name, artifact, svc.Name))
				continue
			}
			digest, ok := digests[artifact]
			if !ok || digest == "" {
				errs = append(errs, fmt.Errorf("%s: release %s pins no static site artifact %q.\n"+
					"  fix: %s",
					svc.Name, group.Hosted.Release, artifact, deployRebuildFix(group.Env)))
				continue
			}
			// A release is a REFERENCE plus a digest, and both are
			// published. The artifact key IS the repository the site was
			// pushed to (HostedStaticRepository of the frontend's declared
			// image), so the spec carries the exact address the platform
			// must pull — never a path it recomposes from a registry base
			// and an org id, which is a second derivation free to disagree
			// with where the bytes actually went.
			spec.ReleaseRepository = artifact
			spec.LiveDigest = digest
			if err := spec.Validate(); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", svc.Name, err))
				continue
			}
			out = append(out, hostedPlanItem{Name: svc.Name, Tier: w.Tier, Spec: spec, DesiredDigest: digest, Artifact: artifact,
				EdgeLogsOffIfHonoured: w.EdgeLogsOffIfHonoured})
		case HostedTierDatabase:
			if w.Database == nil {
				errs = append(errs, fmt.Errorf("%s: database workload has no spec", svc.Name))
				continue
			}
			spec := w.Database.WithDefaults()
			if err := spec.Validate(); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", svc.Name, err))
				continue
			}
			out = append(out, hostedPlanItem{Name: svc.Name, Tier: w.Tier, Spec: spec})
		case HostedTierBucket, HostedTierEmail, HostedTierKeyValueStore:
			item, err := planProvisionedTier(svc.Name, w)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			out = append(out, item)
		default:
			errs = append(errs, fmt.Errorf("%s: unknown hosted tier %q", svc.Name, w.Tier))
		}
	}
	errs = append(errs, hostedReferenceErrors(group)...)
	// Every hosted item lands in the environment's one namespace, so a
	// workload and a database of one name would share a ServiceAccount.
	// So, too, does what a database's pooler creates there.
	var workloadNames, databaseNames, pooledNames []string
	for _, item := range out {
		switch spec := item.Spec.(type) {
		case v1alpha1.WorkloadSpec:
			workloadNames = append(workloadNames, item.Name)
		case v1alpha1.ManagedDatabaseSpec:
			databaseNames = append(databaseNames, item.Name)
			if spec.Pooler != nil {
				pooledNames = append(pooledNames, item.Name)
			}
		}
	}
	if err := deploy.CheckDatabaseIdentityNames(workloadNames, databaseNames); err != nil {
		errs = append(errs, err)
	}
	if err := deploy.CheckDatabasePoolerNames(workloadNames, databaseNames, pooledNames); err != nil {
		errs = append(errs, err)
	}
	if len(errs) == 0 {
		if err := renderHostedSet(out); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return nil, fmt.Errorf("hosted env %q: refusing to publish anything — %d workload(s) are not admissible:\n  %w",
			group.Env, len(errs), errors.Join(errs...))
	}
	return out, nil
}

// hostedResourcesError is a plan's resources refusal of one workload, with
// the exact KCL that fixes it. The binding is where the scaffold declares a
// hosted workload's resources (the env's `_hosted` binder, or the workload's
// own line), so that is where the fix points.
func hostedResourcesError(group ServiceGroup, name string, err error) error {
	var r *deploy.ResourcesRefusal
	if !errors.As(err, &r) {
		return fmt.Errorf("%s: %w", name, err)
	}
	return fmt.Errorf("%s: %w.\n  fix: in deploy/kcl/%s/main.k, set on workload %q (its binding, e.g. `_hosted(...) | {...}`):\n      %s",
		name, err, group.Env, name, r.Fix())
}

// hostedArtifactOf is the release artifact a pinned workload's digest is
// bound under: the declared Artifact, else HostedArtifactName(image) for a
// workload and the workload's own name for a static site (the frontend name
// `forge build` records its site release under). One rule, read by both the
// plan and PreflightHosted, so the preflight can never pin a key the deploy
// would not look up.
//
// A MANAGED DATABASE IS NEVER RELEASE-BOUND, and that is the one case worth
// stating here. A promotion moves a Workload's digest or a StaticSite's
// release and nothing else, so a database has no artifact — the empty string
// is its answer, not a missing one.
//
// This used to fall through to `return name` for any non-Workload tier,
// which handed a database the deployment's own NAME. Nothing caught it
// because the plan only asked about the two release-bound tiers, so the
// wrong answer was latent rather than wrong-on-screen. It stops being latent
// the moment the artifact is actually SENT (F1): the control plane refuses
// an artifact on a database row twice over — InvalidArgument in
// EnsureDeployment, and the schema's
// ck_cp_deployments_artifact_release_bound_tier behind it — so the fallback
// would turn every env with a hosted database into a failed deploy.
//
// The refusal is the right behaviour and this is the right fix: a name that
// coincides with an artifact key is a convention, not a guarantee, and a
// converger handed that pairing would silently repoint the wrong workload
// the first time the two differed.
func hostedArtifactOf(name string, w *HostedWorkload) string {
	// Checked BEFORE the declared Artifact, deliberately. A declaration
	// that names an artifact for a database is a declaration the platform
	// will refuse, and honouring it here would only move the failure to
	// the far side of the wire where the message is worse.
	if w.Tier == HostedTierDatabase || w.Tier == HostedTierBucket || w.Tier == HostedTierEmail || w.Tier == HostedTierKeyValueStore {
		return ""
	}
	if w.Artifact != "" {
		return w.Artifact
	}
	if w.Tier == HostedTierWorkload && w.Workload != nil {
		return HostedArtifactName(w.Workload.Image)
	}
	return name
}

// planProvisionedTier plans a tier the control plane provisions from its spec
// alone — a bucket, a mail sender or a key-value store: never release-bound,
// its name and its defaulted spec each validated.
func planProvisionedTier(name string, w *HostedWorkload) (hostedPlanItem, error) {
	var (
		spec      any
		hasSpec   bool
		what      string
		validName func(string) error
		validSpec func() error
	)
	switch w.Tier {
	case HostedTierBucket:
		what, validName, hasSpec = "bucket", v1alpha1.ValidateBucketName, w.Bucket != nil
		if hasSpec {
			d := w.Bucket.WithDefaults()
			spec, validSpec = d, d.Validate
		}
	case HostedTierEmail:
		what, validName, hasSpec = "email", v1alpha1.ValidateEmailName, w.Email != nil
		if hasSpec {
			d := w.Email.WithDefaults()
			spec, validSpec = d, d.Validate
		}
	default: // HostedTierKeyValueStore
		what, validName, hasSpec = "key-value store", v1alpha1.ValidateKeyValueStoreName, w.KeyValueStore != nil
		if hasSpec {
			d := w.KeyValueStore.WithDefaults()
			spec, validSpec = d, d.Validate
		}
	}
	if !hasSpec {
		return hostedPlanItem{}, fmt.Errorf("%s: %s has no spec", name, what)
	}
	if err := validName(name); err != nil {
		return hostedPlanItem{}, fmt.Errorf("%s: %w", name, err)
	}
	if err := validSpec(); err != nil {
		return hostedPlanItem{}, fmt.Errorf("%s: %w", name, err)
	}
	return hostedPlanItem{Name: name, Tier: w.Tier, Spec: spec}, nil
}

// hostedResources is what of an env's hosted resources a workload's env can
// reference by name, for hostedReferenceErrors.
type hostedResources struct {
	databases map[string]bool
	pooled    map[string]bool // database → it declares a pooler
	buckets   map[string]bool
	stores    map[string]bool
	emails    map[string]*v1alpha1.ManagedEmailSpec
}

// envRefErrors is every resource reference of env var e (of workload svc)
// the control plane can never satisfy.
func (r hostedResources) envRefErrors(svc string, e v1alpha1.EnvVar) []error {
	var errs []error
	if e.DatabaseRef != nil && !r.databases[e.DatabaseRef.Name] {
		errs = append(errs, fmt.Errorf("%s: env var %s reads databaseRef %q, but this env declares no ManagedDatabase of that name — "+
			"its credential Secret will never exist and the pod will never start", svc, e.Name, e.DatabaseRef.Name))
	}
	if e.DatabaseRef != nil && e.DatabaseRef.Pooled && r.databases[e.DatabaseRef.Name] && !r.pooled[e.DatabaseRef.Name] {
		errs = append(errs, fmt.Errorf("%s: env var %s reads databaseRef %q pooled, but that ManagedDatabase declares no pooler — "+
			"its pooled credential Secret %s will never exist and the pod will never start; "+
			"declare `pooler = {}` in its spec, or drop pooled", svc, e.Name, e.DatabaseRef.Name, deploy.DatabasePoolerCredentialSecretName(e.DatabaseRef.Name)))
	}
	if e.BucketRef != nil && !r.buckets[e.BucketRef.Name] {
		errs = append(errs, fmt.Errorf("%s: env var %s references a bucket the env does not declare (bucketRef %q names no ManagedBucket) — "+
			"its credential Secret %s will never exist and the pod will never start", svc, e.Name, e.BucketRef.Name, deploy.BucketCredentialSecretName(e.BucketRef.Name)))
	}
	if e.KeyValueStoreRef != nil && !r.stores[e.KeyValueStoreRef.Name] {
		errs = append(errs, fmt.Errorf("%s: env var %s references a key-value store the env does not declare (keyValueStoreRef %q names no ManagedKeyValueStore) — "+
			"its credential Secret %s will never exist and the pod will never start", svc, e.Name, e.KeyValueStoreRef.Name, deploy.KeyValueStoreCredentialSecretName(e.KeyValueStoreRef.Name)))
	}
	if e.EmailRef != nil {
		switch m, ok := r.emails[e.EmailRef.Name]; {
		case !ok:
			errs = append(errs, fmt.Errorf("%s: env var %s references a mail sender the env does not declare (emailRef %q names no ManagedEmail) — "+
				"its credential Secret %s will never exist and the pod will never start", svc, e.Name, e.EmailRef.Name, deploy.EmailCredentialSecretName(e.EmailRef.Name)))
		case m.Domain == "":
			errs = append(errs, fmt.Errorf("%s: env var %s reads emailRef %q, a ManagedEmail with no domain — app mail needs a From domain of your own "+
				"(set domain on the forge.Email)", svc, e.Name, e.EmailRef.Name))
		}
	}
	return errs
}

// hostedReferenceErrors refuses the cross-workload references the control
// plane can never satisfy. Each spec validates alone, so these are invisible
// to Validate, and the platform does not refuse them either: it publishes
// the spec and the workload waits forever.
//
//   - a databaseRef naming no ManagedDatabase in this env reads a
//     "<name>-app" Secret nothing will ever publish, so the pod never
//     starts (CreateContainerConfigError, no application log); a pooled
//     one naming a database that declares no pooler reads a
//     "<name>-pooler-app" Secret nothing will ever compose, the same way;
//   - a bucketRef naming no ManagedBucket in this env reads a
//     "forge-bucket-<name>" Secret nothing will ever write, the same way;
//   - an emailRef naming no ManagedEmail reads a "forge-email-<name>"
//     Secret nothing will ever write, the same way; and one naming a
//     ManagedEmail with no domain has no From to send app mail as;
//   - a keyValueStoreRef naming no ManagedKeyValueStore reads a
//     "forge-kvs-<name>" Secret nothing will ever write, the same way;
//   - a workloadURL naming a workload the env does not publish, or a
//     Workload that exposes no port, has no URL the control plane can
//     allocate — its resolver refuses such a target permanently, and the
//     referring workload waits on it forever.
func hostedReferenceErrors(group ServiceGroup) []error {
	res := hostedResources{databases: map[string]bool{}, pooled: map[string]bool{}, buckets: map[string]bool{},
		stores: map[string]bool{}, emails: map[string]*v1alpha1.ManagedEmailSpec{}}
	urls := map[string]string{} // workload → "" (has a URL) or why it has none
	for _, svc := range group.Services {
		w := svc.Hosted
		if w == nil {
			continue
		}
		switch {
		case w.Tier == HostedTierDatabase:
			res.databases[svc.Name] = true
			res.pooled[svc.Name] = w.Database != nil && w.Database.Pooler != nil
		case w.Tier == HostedTierBucket:
			res.buckets[svc.Name] = true
		case w.Tier == HostedTierEmail && w.Email != nil:
			res.emails[svc.Name] = w.Email
		case w.Tier == HostedTierKeyValueStore:
			res.stores[svc.Name] = true
		case w.Tier == HostedTierStatic:
			urls[svc.Name] = ""
		case w.Tier == HostedTierWorkload && w.Workload != nil:
			if w.Workload.ExposedPort() == nil {
				urls[svc.Name] = "it exposes no port, and only a workload with an exposed port has a URL"
			} else {
				urls[svc.Name] = ""
			}
		}
	}
	urlRef := func(from, field, target string) error {
		why, known := urls[target]
		switch {
		case !known:
			return fmt.Errorf("%s: %s references workload %q, which this env does not publish to the control plane", from, field, target)
		case why != "":
			return fmt.Errorf("%s: %s references workload %q, but %s — the control plane can never resolve it", from, field, target, why)
		}
		return nil
	}

	var errs []error
	for _, svc := range group.Services {
		w := svc.Hosted
		if w == nil {
			continue
		}
		if w.Workload != nil {
			for _, e := range w.Workload.Env {
				errs = append(errs, res.envRefErrors(svc.Name, e)...)
				if e.WorkloadURL != nil {
					if err := urlRef(svc.Name, "env var "+e.Name, e.WorkloadURL.Name); err != nil {
						errs = append(errs, err)
					}
				}
			}
		}
		if w.Static != nil {
			keys := make([]string, 0, len(w.Static.RuntimeConfig))
			for k := range w.Static.RuntimeConfig {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if ref := w.Static.RuntimeConfig[k].WorkloadURL; ref != nil {
					if err := urlRef(svc.Name, "runtimeConfig."+k, ref.Name); err != nil {
						errs = append(errs, err)
					}
				}
			}
		}
	}
	return errs
}

// renderHostedSet renders the admitted hosted Workloads as ONE set, under
// ProfileRestricted, exactly as the control plane's operator will. Each spec
// validated alone; this is what catches the cross-workload refusals the
// platform would otherwise discover after the publish succeeded — a `before`
// naming a workload the set does not contain, a job cycle, a duplicate name.
//
// workloadURL references are resolved to a placeholder first, as the
// operator resolves them before it renders: hostedReferenceErrors already
// proved every reference resolvable, and the value the platform allocates is
// not knowable here.
func renderHostedSet(plan []hostedPlanItem) error {
	var set []v1alpha1.Workload
	for _, item := range plan {
		spec, ok := item.Spec.(v1alpha1.WorkloadSpec)
		if !ok {
			continue
		}
		env, err := deploy.ResolveEnvWorkloadURLs(spec.Env, func(name string) (string, error) {
			return "https://" + name + ".hosted.invalid", nil
		})
		if err != nil {
			return fmt.Errorf("%s: %w", item.Name, err)
		}
		spec.Env = env
		w := v1alpha1.Workload{Spec: spec}
		w.Name = item.Name
		set = append(set, w)
	}
	if len(set) == 0 {
		return nil
	}
	if _, err := deploy.RenderWorkloads(set, v1alpha1.ProfileRestricted, deploy.Context{Namespace: HostedPreflightNamespace}); err != nil {
		return fmt.Errorf("the platform could not render the hosted workload set: %w", err)
	}
	return nil
}

// HostedPreflightNamespace stands in for the namespace the control plane
// allocates. It only has to be well-formed: what renders into it is read,
// never applied.
const HostedPreflightNamespace = "hosted-platform"

// HostedPreflightItem is one workload PreflightHosted admitted: its name,
// tier and the spec the control plane would store — pinned to a PLACEHOLDER
// digest, because no release is involved. Exactly one spec is set.
type HostedPreflightItem struct {
	Name     string
	Tier     HostedTier
	Workload *v1alpha1.WorkloadSpec
	Database *v1alpha1.ManagedDatabaseSpec
	Bucket   *v1alpha1.ManagedBucketSpec
	Email    *v1alpha1.ManagedEmailSpec
	Static   *v1alpha1.StaticSiteSpec
	// KeyValueStore is a hosted key-value store's spec, defaulted.
	KeyValueStore *v1alpha1.ManagedKeyValueStoreSpec
}

// preflightDigest and preflightRegistry stand in for what a promotion
// supplies. They are well-formed, so every rule that does not depend on WHICH
// bytes ship still runs, and obviously not real, so a placeholder can never be
// mistaken for a pin.
const (
	preflightDigest   = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
	preflightRegistry = "preflight.forge.invalid"
)

// PreflightHosted answers "would the control plane admit this env's
// workloads?" WITHOUT a release, a credential or a control plane — the
// question CI asks of a checkout (`forge ci validate-kcl`, `forge doctor`)
// before anything is built, pushed or promoted.
//
// It is planHostedWith, not a re-statement of it: every artifact the plan
// would pin is bound to a placeholder digest (and a registry-less image to a
// placeholder registry), and the plan then runs every rule it runs at deploy
// time — spec validation, the shape band, the artifact collision rule and the
// cross-workload references. What it cannot check is what only a live deploy
// knows: that the promoted release pins these artifacts, and that the org's
// image push base admits the image.
func PreflightHosted(group ServiceGroup) ([]HostedPreflightItem, error) {
	plan, err := preflightHostedPlan(group)
	if err != nil {
		return nil, err
	}
	out := make([]HostedPreflightItem, 0, len(plan))
	for _, item := range plan {
		p := HostedPreflightItem{Name: item.Name, Tier: item.Tier}
		switch spec := item.Spec.(type) {
		case v1alpha1.WorkloadSpec:
			p.Workload = &spec
		case v1alpha1.ManagedDatabaseSpec:
			p.Database = &spec
		case v1alpha1.ManagedBucketSpec:
			p.Bucket = &spec
		case v1alpha1.ManagedEmailSpec:
			p.Email = &spec
		case v1alpha1.ManagedKeyValueStoreSpec:
			p.KeyValueStore = &spec
		case v1alpha1.StaticSiteSpec:
			p.Static = &spec
		}
		out = append(out, p)
	}
	return out, nil
}

// preflightHostedPlan supplies obviously fake release facts for display and
// author-time validation only. Copy the group so no placeholder can leak into
// a later live deploy, which still requires the actual, addressed artifact.
func preflightHostedPlan(group ServiceGroup) ([]hostedPlanItem, error) {
	group.Services = append([]ResolvedService(nil), group.Services...)
	for i := range group.Services {
		svc := &group.Services[i]
		if svc.Hosted == nil || svc.Hosted.Tier != HostedTierStatic {
			continue
		}
		artifact := hostedArtifactOf(svc.Name, svc.Hosted)
		if !hostedImageNamesRegistry(artifact) {
			w := *svc.Hosted
			w.Artifact = preflightRegistry + "/" + artifact
			svc.Hosted = &w
		}
	}
	digests := map[string]string{}
	registries := map[string]string{}
	for _, svc := range group.Services {
		w := svc.Hosted
		if w == nil || (w.Tier != HostedTierWorkload && w.Tier != HostedTierStatic) {
			continue
		}
		artifact := hostedArtifactOf(svc.Name, w)
		digests[artifact] = preflightDigest
		registries[artifact] = preflightRegistry
	}
	g := group
	// The push base is kept: a third-party image is previewed at the mirror
	// address the release will pin (hostedWorkloadRepository), not at its
	// upstream registry, which the platform would refuse.
	g.Hosted = &HostedTarget{Release: "(preflight: no release)", Digests: digests, Registries: registries, PushBase: hostedPushBase(group)}
	return planHostedWith(g, digests)
}

// hostedGroupHasPinnedArtifact reports whether any workload ships bytes a
// release must pin — a workload image or a static site. A database-only env
// needs no release.
func hostedGroupHasPinnedArtifact(group ServiceGroup) bool {
	for _, s := range group.Services {
		if s.Hosted != nil && (s.Hosted.Tier == HostedTierWorkload || s.Hosted.Tier == HostedTierStatic) {
			return true
		}
	}
	return false
}

// ─── The provider ────────────────────────────────────────────────────────────

// HostedProvider ships a hosted group through a control plane.
//
// The zero value is registered in NewRegistry so the observation audit covers
// it; the deploy dispatcher re-registers a configured one (Client set), the
// same pattern K8sClusterProvider uses for its ApplyOptsBuilder.
type HostedProvider struct {
	Client HostedCaller
	// Rollout bounds and shapes the readiness wait: mode skip waits for
	// nothing, warn reports without failing, wait (the default) fails on a
	// workload that never becomes ready. Timeout is the WHOLE wait.
	Rollout cluster.RolloutPolicy
	// PollInterval is the GetStatus cadence. Zero means 3s.
	PollInterval time.Duration
	// ApplyBudget is the shortest wait for the platform to report the
	// recorded bundle applied; the wait is the longer of it and
	// Rollout.Timeout. Zero means HostedApplyBudget.
	ApplyBudget time.Duration
	// FirstDeployFailureGrace is how long a workload of an env the platform
	// has never applied a revision to may report a failure before the
	// deploy ends as failed. Zero means HostedFirstDeployFailureGrace.
	FirstDeployFailureGrace time.Duration
	// OnRollout, when set, receives one outcome per published workload.
	OnRollout func(cluster.RolloutObservation)
	// OnEnvironment, when set, receives the control plane's environment id
	// as soon as it is known, so a report can carry it even if a later step
	// fails.
	OnEnvironment func(id string)
	// RecordBundle builds, pushes and records the env's bundle once the
	// environment exists. The provider cannot do it itself: building needs
	// the project render, which only the CLI can drive.
	// It returns the recorded bundle's digest, which the readiness wait
	// uses to confirm the platform applied THIS bundle before judging
	// workloads ("" skips that confirmation).
	RecordBundle func(ctx context.Context, environmentID string) (bundleDigest string, err error)
}

// Name is the provider's registry id.
func (HostedProvider) Name() string { return HostedProviderID }

func (p HostedProvider) client() (HostedCaller, error) {
	if p.Client == nil {
		return nil, errors.New("hosted provider has no control-plane client (the deploy dispatcher must register a configured one)")
	}
	return p.Client, nil
}

// Deploy runs the fixed order in the file header.
func (p HostedProvider) Deploy(ctx context.Context, group ServiceGroup) (err error) {
	plan, err := planHosted(group)
	if err != nil {
		return err
	}
	if group.DryRun {
		printHostedPlan(group, plan)
		if group.Hosted != nil && group.Hosted.Sleep != nil {
			if group.Hosted.Sleep.Enabled {
				fmt.Printf("  sleep: would be on, after %s idle\n", time.Duration(group.Hosted.Sleep.IdleSeconds)*time.Second)
			} else {
				fmt.Printf("  sleep: would be off\n")
			}
		}
		return nil
	}
	// The publish (the environment ensured, the bundle recorded, the
	// workloads published) is its own span, so a deploy record says how
	// long it took before the platform-apply wait began: ~20-30s that no
	// span covered.
	_, publish := phasehook.Start(ctx, "publish")
	defer func() { publish.End(err) }()
	c, err := p.client()
	if err != nil {
		return err
	}
	// Before the environment is ensured or the bundle recorded: a control
	// plane that predates a static site's well-known files would prune them,
	// and the app's association would fail to verify with nothing saying so.
	if err := RequireHostedResourceFeatures(ctx, c, RequiredHostedResourceFeatures(group)); err != nil {
		return err
	}
	// Likewise a control plane that predates autoscale would run the
	// workload at one replica.
	if err := checkAutoscaleApplied(ctx, c, plan); err != nil {
		return err
	}
	// Likewise for a workload's scratch volume: an older control plane
	// refuses it at admission, after the release is recorded.
	if err := checkScratchVolumesAdmitted(ctx, c, plan); err != nil {
		return err
	}
	// Likewise for a job's backoffLimit: an older control plane refuses it
	// when it converges, after the promotion is recorded.
	if err := checkJobBackoffLimitsTaken(ctx, c, plan); err != nil {
		return err
	}
	// Likewise for a hosted Email: a control plane that does not deliver
	// hosted mail would refuse the kind, or start its readers with their
	// mail settings empty.
	if err := checkManagedEmailsDelivered(ctx, c, plan); err != nil {
		return err
	}
	// Likewise for a workload sending through its own SMTP server: a
	// control plane that does not open that egress would prune the field
	// and start it with no route to the server.
	if err := checkSMTPSubmissionEgressOpened(ctx, c, plan); err != nil {
		return err
	}
	// Likewise for a hosted key-value store: a control plane that does not
	// run them would refuse the kind, or start its readers with their
	// connection settings empty.
	if err := checkKeyValueStoresRun(ctx, c, plan); err != nil {
		return err
	}
	// Likewise for a managed database's optional features (retention,
	// autogrow, pooler, synchronous replication) and pooled references: an
	// older control plane's CRD would prune them.
	if err := checkDatabaseFeaturesApplied(ctx, c, plan); err != nil {
		return err
	}
	// Likewise for a static site's markdown negotiation or edge-log opt-out:
	// a control plane that predates either would ignore it.
	if err := applyStaticSiteCapabilities(ctx, c, plan); err != nil {
		return err
	}
	// Likewise for a declared env sleep: a control plane that does not sleep
	// environments would store the setting and keep the env running.
	if err := checkEnvironmentSleepApplied(ctx, c, group); err != nil {
		return err
	}
	// The env's kind is the CLI's derivation over the WHOLE env, carried on
	// the group. Never assumed from the fact that this group is hosted: a
	// hosted group is one placement of an env that may also hold cluster
	// parts (docs/design/per-workload-placement.md), and a hard-coded
	// PERSISTENT here told the control plane a self-managed env had become a
	// different env. PERSISTENT remains the answer only for a caller that
	// rendered nothing to derive from.
	ref := HostedEnvRef{Project: groupProject(group), Name: group.Env, Kind: HostedEnvPersistent}
	if group.Hosted != nil {
		ref.Shape, ref.DeclaredBy = group.Hosted.Shape, group.Hosted.DeclaredBy
		if group.Hosted.Kind != "" {
			ref.Kind = group.Hosted.Kind
		}
	}
	env, created, err := ensureHostedEnvironment(ctx, c, ref)
	if err != nil {
		return err
	}
	envID := env.ID
	if p.OnEnvironment != nil {
		p.OnEnvironment(envID)
	}
	verb := "exists"
	if created {
		verb = "created"
	}
	fmt.Printf("  environment %s %s (id %s)\n", group.Env, verb, envID)
	if group.Hosted != nil {
		if err := convergeEnvironmentSleep(ctx, c, env, group.Hosted.Sleep); err != nil {
			return err
		}
	}
	if err := checkImagePushBase(group.Env, hostedPushBase(group), plan); err != nil {
		return err
	}
	// Before the first EnsureDeployment: on hosted a domain is a bound
	// control-plane resource, so one carried in spec must not reach a
	// published document, where it is indistinguishable from a binding
	// that simply has not converged yet.
	if err := checkCustomDomains(group.Env, plan); err != nil {
		return err
	}
	// THE BUNDLE, NOT A PER-DEPLOYMENT PUBLISH. The env's hosted tiers ride
	// the same recorded bundle every other env ships; the control plane's hub
	// Flux applies it when the promotion lands. forge writes no deployment row
	// and no config artifact.
	bundleDigest := ""
	if p.RecordBundle != nil {
		d, err := p.RecordBundle(ctx, envID)
		if err != nil {
			return err
		}
		bundleDigest = d
	}
	promotionID := ""
	if group.Hosted != nil {
		promotionID = group.Hosted.PromotionID
	}
	p.reportNotWaited(plan)
	publish.End(nil)
	return p.wait(ctx, c, group.Env, envID, promotionID, bundleDigest, observedItems(plan))
}

// reportNotWaited records every published ManagedBucket, ManagedEmail and
// ManagedKeyValueStore as not waited, and says so. The control plane reports
// no deployment status for any of them, so this deploy cannot prove a bucket
// provisioned, credentialed or allowed CORS, a sender credentialed, nor a
// store running: a workload reading one proves the Secret exists when it
// turns ready, and nothing proves it for one no workload reads. Reporting it
// as absent would let a bucket-only env read as fully observed.
func (p HostedProvider) reportNotWaited(plan []hostedPlanItem) {
	for _, item := range plan {
		var kind string
		switch item.Tier {
		case HostedTierBucket:
			kind = "ManagedBucket"
			fmt.Printf("  bucket %s: published; provisioning is not observed by this deploy (verify it: the storage/blobstore skill, \"Verify a hosted bucket\")\n", item.Name)
		case HostedTierEmail:
			kind = "ManagedEmail"
			fmt.Printf("  email %s: published; its credential and sending domain are not observed by this deploy (a workload reading it starts once its Secret exists)\n", item.Name)
		case HostedTierKeyValueStore:
			kind = "ManagedKeyValueStore"
			fmt.Printf("  key-value store %s: published; its Valkey is not observed by this deploy (a workload reading it starts once its credential Secret exists)\n", item.Name)
		default:
			continue
		}
		if p.OnRollout != nil {
			p.OnRollout(cluster.RolloutObservation{Kind: kind, Name: item.Name, State: cluster.RolloutStateNotWaited})
		}
	}
}

// observedItems is the plan less what the control plane keeps no deployment
// row for: a ManagedBucket, a ManagedEmail or a ManagedKeyValueStore.
// Waiting on one would wait for a status that is never reported; a workload
// reading one is held until its Secret exists, so its readiness is observed
// through that workload.
func observedItems(plan []hostedPlanItem) []hostedPlanItem {
	out := make([]hostedPlanItem, 0, len(plan))
	for _, item := range plan {
		if item.Tier != HostedTierBucket && item.Tier != HostedTierEmail && item.Tier != HostedTierKeyValueStore {
			out = append(out, item)
		}
	}
	return out
}

// wait polls until every published workload is confirmed running the bytes
// this deploy published, or the budget expires. Timing out is reported as
// TIMED OUT, never as success.
//
// WHICH READ DECIDES "DONE" depends on whether this deploy published a
// promotion's pins.
//
// With a promotion (the normal case for a released env), the verdict comes
// from **GetRollout**, the control plane's one server-computed rollout phase,
// scoped to THAT promotion's frozen pins. That is what makes the answer
// trustworthy: a promote of v7 landing mid-wait cannot make a wait on v6
// succeed on bytes it was never asked about, a mid-rollout DIVERGED is not
// read as drift, and an observation claiming the new digest while the new
// ReplicaSet crash-loops is caught by the updated/desired replica pair. The
// CLI's `forge env status --wait` reads the same RPC, so deploy and wait share ONE
// definition of done rather than two that drift (§3.2).
//
// Without one — an unbound env, or a control plane that does not serve
// GetRollout — it falls back to the GetStatus poll: per workload, verdict
// CONVERGED or observed READY on the desired digest.
//
// THE DEPLOY THRESHOLD IS "PUBLISHED AND SERVING", NOT "STABLE". Both paths
// complete on a workload that is serving the right bytes without sitting out
// the server's stability window (STABILIZING counts; see
// rolloutPhaseServing). A deploy that waited for the window would be two
// minutes slower every time, to answer a question `forge env status --wait` is the
// verb for.
func (p HostedProvider) wait(ctx context.Context, c HostedCaller, envName, envID, promotionID, bundleDigest string, plan []hostedPlanItem) (err error) {
	policy := p.Rollout.Normalize()
	if policy.Mode == cluster.RolloutSkip {
		for _, item := range plan {
			p.observe(item.Name, cluster.RolloutStateNotWaited, nil)
		}
		fmt.Println("  readiness: not waited (--rollout skip)")
		return nil
	}
	spans := &hostedWaitSpans{ctx: ctx}
	defer func() { spans.end(err) }()
	return p.waitTimed(ctx, c, spans, envName, envID, promotionID, bundleDigest, plan)
}

// hostedWaitSpans times a hosted wait's two halves (phasehook): the
// platform applying the recorded bundle, then the workloads becoming ready.
type hostedWaitSpans struct {
	ctx       context.Context
	cur       *phasehook.Span
	readiness bool
}

func (w *hostedWaitSpans) start(applied bool) {
	name := "platform-apply"
	if applied {
		name, w.readiness = "readiness", true
	}
	_, w.cur = phasehook.Start(w.ctx, name)
}

// landed is the bundle applied: the apply half ends and readiness begins.
func (w *hostedWaitSpans) landed() {
	if w.readiness {
		return
	}
	w.cur.End(nil)
	w.readiness = true
	_, w.cur = phasehook.Start(w.ctx, "readiness")
}

func (w *hostedWaitSpans) end(err error) { w.cur.End(err) }

// waitTimed is wait's loop, with its halves timed by spans.
func (p HostedProvider) waitTimed(ctx context.Context, c HostedCaller, spans *hostedWaitSpans, envName, envID, promotionID, bundleDigest string, plan []hostedPlanItem) error {
	policy := p.Rollout.Normalize()
	interval := p.PollInterval
	if interval <= 0 {
		interval = 3 * time.Second
	}
	deadline := time.Now().Add(policy.Timeout)
	var last map[string]string
	var shown readinessShown
	// rollout is sticky-off: once this wait has given up on the rollout
	// read, every later poll goes straight to GetStatus. Re-asking each
	// time would spend a call per poll re-learning the same answer.
	rollout := promotionID != ""
	rolloutFailures := 0
	// heldChecked: whether this wait has asked if the promotion is QUEUED.
	// A queued promotion is never applied, so the question is asked once,
	// the first time the platform reports the bundle NOT applied — never on
	// the ordinary path, where the bundle lands and the loop's own rollout
	// read (which also recognises HELD) takes over.
	heldChecked := !rollout
	// applied gates every readiness read: until the platform reports the
	// recorded bundle applied, workload status describes the PREVIOUS
	// revision and must not be judged (or reported) as this deploy's.
	applied := bundleDigest == ""
	spans.start(applied)
	var progress applyProgress
	// The apply wait has its OWN budget, and readiness gets a fresh one once
	// the bundle lands. The platform re-observes an env every
	// EnvironmentInterval (2m, control-plane reconcile/worker.go); a promote
	// nudges it within one 15s sweep, but if that wake is missed the apply
	// alone can take ~2m, and Flux's own apply and health checks come on top.
	// Charging that to the readiness budget would spend the (default 5m)
	// timeout before any workload was looked at, so the apply budget is at
	// least HostedApplyBudget.
	applyBudget := p.applyWaitBudget(policy.Timeout)
	applyDeadline := time.Now().Add(applyBudget)
	for {
		if !applied {
			state, perr := pollBundleApplied(ctx, c, envID, promotionID, bundleDigest)
			// NOT APPLIED: is that because the control plane is HOLDING it?
			// A queued promotion (accepted, recorded, waiting on billing) is
			// never applied until a person acts, so waiting would spend the
			// whole budget and report a timeout for a release nothing is
			// wrong with. Asked once; the caller renders the hold.
			// (`forge env deploy` usually knows already — the Promote
			// response says so — and publishes with skip; this is the check
			// for every path that does not.)
			held := heldWhileUnapplied(ctx, c, &heldChecked, state, perr, envName, envID, promotionID)
			switch {
			case held != nil:
				return p.reportHeld(plan, held)
			case perr != nil && !state.known:
				fmt.Printf("  readiness: could not read the platform's applied revision (%v); judging workloads directly\n", perr)
				applied = true
				spans.landed()
			case state.applied:
				applied = true
				spans.landed()
				deadline = time.Now().Add(policy.Timeout)
			default:
				progress.announce(state, bundleDigest)
				if ferr := p.firstDeployFailure(ctx, c, envID, state, plan, &progress, time.Now()); ferr != nil {
					return p.firstDeployFailed(envName, ferr, plan, policy.Mode)
				}
				progress.heartbeat(time.Now(), state, bundleDigest, applyBudget)
				if time.Now().After(applyDeadline) || ctx.Err() != nil {
					return p.applyNotLanded(envName, promotionID, bundleDigest, state, time.Since(progress.started).Round(time.Second), plan, policy.Mode)
				}
				select {
				case <-ctx.Done():
				case <-time.After(interval):
				}
				continue
			}
		}
		pending, reasons, published, err := p.pollOnce(ctx, c, envID, plan)
		var stopped []StoppedApp
		if rollout {
			rolloutPending, rolloutReasons, rolloutStopped, rerr := p.pollRolloutOnce(ctx, c, envID, promotionID, plan)
			var held *HeldError
			switch {
			case errors.As(rerr, &held):
				// QUEUED (phase HELD): accepted and recorded, waiting on a
				// person. Terminal for this wait — no amount of polling
				// moves it — and not a timeout.
				held.Env = envName
				return p.reportHeld(plan, held)
			case errors.Is(rerr, errRolloutUnavailable):
				// Said once, because the fallback is a WEAKER
				// completion check and an operator reading a
				// green deploy should know which question was
				// actually answered.
				fmt.Printf("  readiness: %s cannot report this promotion's rollout; falling back to the status poll\n", envName)
				rollout = false
			case errors.Is(rerr, errRolloutSuperseded):
				// TERMINAL, and deliberately not a timeout: the
				// bytes being waited on are no longer what the
				// env wants, so no amount of further waiting
				// can make this deploy's question answerable.
				return p.rolloutSuperseded(envName, rerr, plan, policy)
			case rerr != nil:
				// Any other failure is retried a FEW times and
				// then abandoned in favour of the status poll.
				//
				// Retried, because a control plane restarting
				// mid-rollout should not weaken the completion
				// check for the rest of the deploy. Abandoned
				// rather than retried forever, because the
				// alternative is worse in both directions: a
				// rollout read that keeps failing would
				// otherwise consume the entire rollout budget
				// and time the deploy out with "last status
				// read failed", even though GetStatus was
				// answering perfectly well the whole time. A
				// weaker completion check, announced, beats a
				// deploy that fails for a reason that has
				// nothing to do with the deploy.
				rolloutFailures++
				if rolloutFailures >= rolloutReadAttempts {
					fmt.Printf("  readiness: could not read this promotion's rollout (%v); falling back to the status poll\n", rerr)
					rollout = false
					break
				}
				// Only err == nil below updates `last`, so a
				// retried tick keeps the previous reasons.
				pending, reasons, err = nil, nil, rerr
			default:
				// The rollout decides readiness; the status read
				// above contributes only its URLs and domains.
				pending, reasons, err = rolloutPending, rolloutReasons, nil
				stopped = rolloutStopped
			}
		}
		if err == nil && len(pending) == 0 {
			return p.nothingPending(envName, promotionID, stopped, plan, published)
		}
		if err == nil {
			last = reasons
			shown.print(hostedPendingText(pending, reasons), hostedDomainsText(plan, published))
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return p.readinessTimedOut(envName, last, err, plan, policy)
		}
		select {
		case <-ctx.Done():
		case <-time.After(interval):
		}
	}
}

// nothingPending ends a wait in which every item is ready or stopped: nil when
// none is stopped, else an *AppsStoppedError, with each stopped item observed
// NOT WAITED and why. That is returned under --rollout warn too: the caller
// downgrades it there, and must still know that the release does not run
// everywhere.
func (p HostedProvider) nothingPending(envName, promotionID string, stopped []StoppedApp, plan []hostedPlanItem, published map[string]hostedPublished) error {
	why := make(map[string]string, len(stopped))
	for _, app := range stopped {
		why[app.Name] = app.Reason
	}
	out := &AppsStoppedError{Env: envName, PromotionID: promotionID, Stopped: stopped}
	for _, item := range plan {
		if reason, isStopped := why[item.Name]; isStopped {
			p.observe(item.Name, cluster.RolloutStateNotWaited, errors.New(reason))
			continue
		}
		p.observe(item.Name, cluster.RolloutStateReady, nil)
		out.Running = append(out.Running, item.Name)
	}
	if len(stopped) == 0 {
		fmt.Printf("  readiness: all %d workload(s) ready\n", len(plan))
	} else {
		fmt.Printf("  readiness: %d of %d workload(s) ready, %d stopped\n", len(out.Running), len(plan), len(stopped))
	}
	printHostedURLs(plan, published)
	printHostedDomains(plan, published)
	if len(stopped) == 0 {
		return nil
	}
	return out
}

// applyWaitBudget allows the platform's apply phase at least its own budget,
// independently of the readiness timeout.
func (p HostedProvider) applyWaitBudget(readinessTimeout time.Duration) time.Duration {
	floor := p.ApplyBudget
	if floor <= 0 {
		floor = HostedApplyBudget
	}
	return max(readinessTimeout, floor)
}

// rolloutSuperseded ends a wait whose promotion was replaced by a newer one:
// every workload is observed NOT WAITED, and the error is returned, or only
// printed under --rollout warn.
func (p HostedProvider) rolloutSuperseded(envName string, cause error, plan []hostedPlanItem, policy cluster.RolloutPolicy) error {
	for _, item := range plan {
		p.observe(item.Name, cluster.RolloutStateNotWaited, cause)
	}
	err := fmt.Errorf("hosted env %q: %w", envName, cause)
	if policy.Mode == cluster.RolloutWarn {
		fmt.Printf("  Warning: %v\n", err)
		return nil
	}
	return err
}

// readinessTimedOut ends a wait whose readiness budget ran out. last is the
// most recent successful read's not-ready reasons (nil if no read succeeded,
// in which case nothing is known ready); readErr is the latest read's error,
// if it failed. Each workload is observed TIMED OUT or ready accordingly.
// Under --rollout warn the error is printed and nil returned.
func (p HostedProvider) readinessTimedOut(envName string, last map[string]string, readErr error, plan []hostedPlanItem, policy cluster.RolloutPolicy) error {
	var lines []string
	for _, item := range plan {
		if r, notReady := last[item.Name]; notReady || last == nil {
			p.observe(item.Name, cluster.RolloutStateTimedOut, errors.New(r))
			lines = append(lines, fmt.Sprintf("%s: %s", item.Name, emptyOr(r, "no status reported")))
		} else {
			p.observe(item.Name, cluster.RolloutStateReady, nil)
		}
	}
	sort.Strings(lines)
	werr := fmt.Errorf("hosted env %q: TIMED OUT after %s waiting for readiness (published, not confirmed running):\n  %s",
		envName, policy.Timeout, strings.Join(lines, "\n  "))
	if readErr != nil {
		werr = fmt.Errorf("%w\n  last status read failed: %v", werr, readErr)
	}
	if policy.Mode == cluster.RolloutWarn {
		fmt.Printf("  Warning: %v\n", werr)
		return nil
	}
	return werr
}

// applyProgress is what wait has already printed about the platform's apply,
// so each change is announced once rather than on every poll, plus the
// periodic "still waiting" line that shows a long apply is still being watched.
type applyProgress struct {
	current, failure string
	// workloadFailures is, per workload of a first deploy, the failure it
	// currently reports and since when (see firstDeployFailure).
	workloadFailures map[string]workloadFailure
	// started is when the apply wait began; lastBeat when the last "still
	// waiting" line was printed (or the wait began).
	started, lastBeat time.Time
}

// applyHeartbeat is how often a still-unapplied bundle is reported while
// nothing about it changes.
const applyHeartbeat = time.Minute

// heartbeat prints one "still waiting" line per applyHeartbeat, naming the
// elapsed time against the apply budget.
func (a *applyProgress) heartbeat(now time.Time, state bundleApplyState, bundleDigest string, budget time.Duration) {
	if a.started.IsZero() {
		a.started, a.lastBeat = now, now
		return
	}
	if now.Sub(a.lastBeat) < applyHeartbeat {
		return
	}
	a.lastBeat = now
	fmt.Printf("  still waiting for the platform to apply %s (currently %s; %s elapsed, waiting up to %s)\n",
		shortDigest(bundleDigest), emptyOr(shortDigest(state.current), "none"),
		now.Sub(a.started).Round(time.Second), budget)
}

// HostedApplyBudget is the shortest time a hosted deploy waits for the
// platform to report its bundle applied, whatever the readiness timeout. The
// apply is the platform's work, not the workloads': the control plane
// re-points Flux, Flux fetches and applies the bundle and runs its health
// checks, and the control plane records the result. A readiness timeout tuned
// for the workloads must not cut that short. A longer --timeout extends it.
const HostedApplyBudget = 10 * time.Minute

// announce prints what changed since the last poll: a reconciler failure of
// this promotion, and the revision the platform currently has applied.
func (a *applyProgress) announce(state bundleApplyState, bundleDigest string) {
	if state.failure != "" && a.failure != state.failure {
		a.failure = state.failure
		fmt.Printf("  platform reports the apply of %s failed: %s (still waiting; the reconciler retries)\n", shortDigest(bundleDigest), state.failure)
	}
	if cur := shortDigest(state.current); a.current != cur {
		a.current = cur
		fmt.Printf("  waiting for the platform to apply %s (currently %s)\n", shortDigest(bundleDigest), emptyOr(cur, "none"))
	}
}

// applyNotLanded ends a wait whose apply budget ran out before the platform
// applied the recorded bundle. The error names the missing or failed apply
// rather than any workload's state, which still describes the previous
// revision. Under --rollout warn the error is printed and nil returned.
//
// A FAILED APPLY AND A SLOW ONE END DIFFERENTLY. When the reconciler reported
// a failure for this promotion, the deploy failed: every workload is observed
// TIMED OUT carrying the reconciler's words. When it reported nothing, nothing
// is known to be wrong. The platform accepted the bundle and is still
// applying it, so the wait returns an *ApplyPendingError ("still applying").
// The CLI renders that as its own outcome, not as a failure.
func (p HostedProvider) applyNotLanded(envName, promotionID, bundleDigest string, state bundleApplyState, waited time.Duration, plan []hostedPlanItem, mode cluster.RolloutMode) error {
	var werr error
	if state.failure != "" {
		cause := fmt.Errorf("the platform failed to apply this release: %s", state.failure)
		for _, item := range plan {
			p.observe(item.Name, cluster.RolloutStateTimedOut, cause)
		}
		werr = fmt.Errorf("hosted env %q: the platform failed to apply this release (%s, currently %s): %s",
			envName, shortDigest(bundleDigest), emptyOr(shortDigest(state.current), "none"), state.failure)
	} else {
		pending := &ApplyPendingError{Env: envName, PromotionID: promotionID, Bundle: bundleDigest, Current: state.current, Waited: waited}
		for _, item := range plan {
			p.observe(item.Name, cluster.RolloutStateNotWaited, pending)
		}
		werr = pending
	}
	if mode == cluster.RolloutWarn {
		fmt.Printf("  Warning: %v\n", werr)
		return nil
	}
	return werr
}

// errRolloutSuperseded ends the wait immediately: a newer promotion replaced
// the one this deploy published, so the bytes being waited on are no longer
// what the environment wants. Sitting out the timeout would report "this
// deploy failed" for a deploy that was simply overtaken, and the operator's
// next step is to look at the newer promotion rather than at this one.
var errRolloutSuperseded = errors.New("a newer promotion replaced the one this deploy published")

// pollRolloutOnce reads the promotion's rollout once and returns the plan
// items not yet confirmed serving its pins, with a reason for each, and the
// stopped ones (rolloutPendingOf).
func (p HostedProvider) pollRolloutOnce(ctx context.Context, c HostedCaller, envID, promotionID string, plan []hostedPlanItem) ([]string, map[string]string, []StoppedApp, error) {
	rollout, err := readHostedRollout(ctx, c, envID, promotionID)
	if err != nil {
		return nil, nil, nil, err
	}
	if rollout.Phase == wireRolloutPhaseSuperseded {
		return nil, nil, nil, fmt.Errorf("%w: %s", errRolloutSuperseded, emptyOr(rollout.Reason, "promotion "+promotionID+" was superseded"))
	}
	if rollout.Phase == WireRolloutPhaseHeld {
		return nil, nil, nil, &HeldError{PromotionID: promotionID, Release: rollout.Promotion.ReleaseVersion, Holds: rollout.Holds}
	}
	pending, reasons, stopped := rolloutPendingOf(plan, rollout)
	return pending, reasons, stopped, nil
}

// heldWhileUnapplied asks — once per wait, tracked in *checked, and only when
// the platform positively reports the bundle NOT applied — whether the
// promotion is QUEUED. Nil when it is not, when it was already asked, when
// the apply state is unknown or applied, or when the rollout read fails (an
// unreadable rollout is not evidence of a hold; the apply wait carries on and
// its own deadline decides).
func heldWhileUnapplied(
	ctx context.Context, c HostedCaller, checked *bool, state bundleApplyState, pollErr error,
	envName, envID, promotionID string,
) *HeldError {
	if *checked || state.applied || (pollErr != nil && !state.known) {
		return nil
	}
	*checked = true
	r, err := readHostedRollout(ctx, c, envID, promotionID)
	if err != nil || r.Phase != WireRolloutPhaseHeld {
		return nil
	}
	return &HeldError{Env: envName, PromotionID: promotionID, Release: r.Promotion.ReleaseVersion, Holds: r.Holds}
}

// reportHeld ends a wait on a queued promotion: every workload is recorded as
// not waited on, with the hold as the reason, and the hold is the result.
func (p HostedProvider) reportHeld(plan []hostedPlanItem, held *HeldError) error {
	for _, item := range plan {
		p.observe(item.Name, cluster.RolloutStateNotWaited, held)
	}
	return held
}

// hostedPublished is where one workload answers: its platform URL, the path
// that URL's DNS reaches, and its custom domains, as of one status read.
type hostedPublished struct {
	URL         string
	ServingPath string
	Domains     []HostedCustomDomain
}

// pollOnce reads status once and returns the names still not ready, with a
// reason for each, and where each workload in the status answers.
func (p HostedProvider) pollOnce(ctx context.Context, c HostedCaller, envID string, plan []hostedPlanItem) ([]string, map[string]string, map[string]hostedPublished, error) {
	var resp wireStatusResponse
	if err := c.Call(ctx, procGetStatus, map[string]any{"environmentId": envID}, &resp); err != nil {
		return nil, nil, nil, err
	}
	envConverged := resp.EnvironmentVerdict == wireVerdictConverged
	byName := map[string]wireDeploymentStatus{}
	for _, d := range resp.Deployments {
		byName[d.Deployment.Name] = d
	}
	var pending []string
	reasons := map[string]string{}
	published := map[string]hostedPublished{}
	for _, item := range plan {
		st, ok := byName[item.Name]
		if !ok {
			pending = append(pending, item.Name)
			reasons[item.Name] = "not in the environment's status yet"
			continue
		}
		pub := hostedPublished{Domains: customDomainsOf(st.Deployment.Observed)}
		if obs := st.Deployment.Observed; obs != nil {
			pub.URL, pub.ServingPath = obs.URL, ServingPathName(obs.URLServingPath)
		}
		published[item.Name] = pub
		if envConverged || hostedDeploymentReady(st, item.DesiredDigest) {
			continue
		}
		pending = append(pending, item.Name)
		reasons[item.Name] = describeHostedStatus(st)
	}
	return pending, reasons, published, nil
}

// printHostedURLs is the deploy summary's answer to "where is it?": the
// platform URL of every workload that has one, in plan order, then the
// same-origin API address of each site the platform serves its API on
// (planSiteAPIURLs) — the line `forge env status` prints too. Printed once,
// when the deploy is ready — a URL printed mid-rollout may still serve the
// previous release.
func printHostedURLs(plan []hostedPlanItem, published map[string]hostedPublished) {
	fmt.Print(formatHostedDeployURLs(plan, published))
}

// formatHostedDeployURLs is printHostedURLs' text.
func formatHostedDeployURLs(plan []hostedPlanItem, published map[string]hostedPublished) string {
	ws := make([]HostedWorkloadStatus, 0, len(plan))
	for _, item := range plan {
		pub := published[item.Name]
		ws = append(ws, HostedWorkloadStatus{Name: item.Name, URL: pub.URL, ServingPath: pub.ServingPath})
	}
	return FormatHostedURLs("  ", ws) + FormatSiteAPIURLs("  ", planSiteAPIURLs(plan, published))
}

// FormatHostedURLs renders one "url <name>: <url>" line per workload that has
// a platform URL, in the order given; "" when none has one. It is the one
// spelling `forge env deploy` and `forge env status` share, so the line an
// author copies a URL from reads the same in both.
func FormatHostedURLs(indent string, workloads []HostedWorkloadStatus) string {
	var b strings.Builder
	for _, w := range workloads {
		if w.URL == "" {
			continue
		}
		fmt.Fprintf(&b, "%surl %s: %s", indent, w.Name, w.URL)
		if path := DescribeServingPath(w.ServingPath); path != "" {
			fmt.Fprintf(&b, " (%s)", path)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// printHostedDomains is the deploy summary's custom-domain block: per
// workload, each declared hostname's state and the DNS records still to be
// set. Silent for a deploy that declares none, and printed in plan order so
// it reads alongside the readiness line above it.
//
// A domain that is not yet live is NOT a deploy failure — the author has to
// go and edit DNS at their registrar, which forge cannot do and must not
// block on. Printing the exact record is what turns "not live" into a next
// step.
func printHostedDomains(plan []hostedPlanItem, published map[string]hostedPublished) {
	fmt.Print(hostedDomainsText(plan, published))
}

// hostedDomainsText is the custom-domain block printHostedDomains prints, or
// "" when no workload of plan has a domain.
func hostedDomainsText(plan []hostedPlanItem, published map[string]hostedPublished) string {
	var b strings.Builder
	for _, item := range plan {
		d := published[item.Name].Domains
		if len(d) == 0 {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("  custom domains:\n")
		}
		fmt.Fprintf(&b, "    %s:\n", item.Name)
		b.WriteString(FormatCustomDomains("      ", d))
	}
	return b.String()
}

// readinessShown is what a readiness wait last printed on the way past, so
// each part is printed again only when it changes.
//
// The pending line says what the wait is on: without it a slow readiness
// wait (control-plane prod: minutes on three static sites) left no trace of
// which workload held it, or why. The domain block is printed on the way
// past, not only at the end: a domain waiting on a DNS record the author has
// not set yet is exactly what a deploy that looks stuck is waiting for, and
// the record is actionable right now. Printed on every 3s poll, an unchanged
// block of live domains was most of a long deploy's output and pushed its
// start out of the log tail its control plane keeps.
type readinessShown struct{ pending, domains string }

func (s *readinessShown) print(pending, domains string) {
	if pending != s.pending {
		s.pending = pending
		fmt.Print(pending)
	}
	if domains != s.domains {
		s.domains = domains
		fmt.Print(domains)
	}
}

// hostedPendingText is one readiness line naming the workloads a wait is
// still on and why, in name order, or "" when none is pending.
func hostedPendingText(pending []string, reasons map[string]string) string {
	if len(pending) == 0 {
		return ""
	}
	names := slices.Clone(pending)
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s (%s)", name, emptyOr(reasons[name], "no status reported")))
	}
	return fmt.Sprintf("  readiness: waiting on %s\n", strings.Join(parts, ", "))
}

func hostedDeploymentReady(st wireDeploymentStatus, desiredDigest string) bool {
	if st.Verdict == wireVerdictConverged {
		return true
	}
	obs := st.Deployment.Observed
	if obs == nil || obs.State != wireObservedReady {
		return false
	}
	want := desiredDigest
	if st.DesiredDigest != "" {
		want = st.DesiredDigest
	}
	return want == "" || obs.ImageDigest == want
}

func describeHostedStatus(st wireDeploymentStatus) string {
	parts := []string{"verdict " + VerdictName(st.Verdict)}
	if obs := st.Deployment.Observed; obs != nil {
		parts = append(parts, "observed "+observedName(obs.State))
		if obs.LastError != "" {
			parts = append(parts, "error: "+obs.LastError)
		}
	}
	if st.VerdictReason != "" {
		parts = append(parts, st.VerdictReason)
	}
	return strings.Join(parts, ", ")
}

func (p HostedProvider) observe(name string, state cluster.RolloutState, err error) {
	if p.OnRollout != nil {
		p.OnRollout(cluster.RolloutObservation{Kind: "HostedDeployment", Name: name, State: state, Err: err})
	}
}

func printHostedPlan(group ServiceGroup, plan []hostedPlanItem) {
	endpoint := ""
	if group.Hosted != nil {
		endpoint = group.Hosted.Endpoint
	}
	fmt.Printf("  [dry-run] would publish %d workload(s) to %s (release %s):\n", len(plan), endpoint, group.Hosted.Release)
	for _, item := range plan {
		raw, _ := json.Marshal(item.Spec)
		fmt.Printf("    %s (%s): %s\n", item.Name, item.Tier, raw)
	}
	// --dry-run must not be the one path that hides a refusal a real
	// deploy produces, so it names the same spec-carried domains and says
	// they are refused.
	if claims := hostedDomainClaims(plan); len(claims) > 0 {
		fmt.Println("  [dry-run] custom domains carried in spec (a real deploy REFUSES these; use `forge domain add` + `forge domain bind`):")
		for _, c := range claims {
			fmt.Printf("    %s (%s): %s\n", c.Workload, c.Tier, strings.Join(c.Domains, ", "))
		}
	}
}

// ─── Status (shared by Observe and the CLI's topology/status JSON) ───────────

// HostedWorkloadStatus is one deployment as the console contract reports it.
// The type is forge/pkg/topology's, so a control plane assembling the same
// report names it without reaching into forge's internals.
type HostedWorkloadStatus = topology.Workload

// HostedEnvStatus is one environment's hosted status.
type HostedEnvStatus struct {
	EnvironmentID string
	// Verdict is the environment-level verdict, lower-case.
	Verdict         string
	ReconcilePolicy string
	Workloads       []HostedWorkloadStatus
}

// ReadHostedStatus reads an environment's status by (project, NAME). An
// environment the control plane has never heard of returns
// ErrHostedEnvironmentNotFound.
func ReadHostedStatus(ctx context.Context, c HostedCaller, project, envName string) (HostedEnvStatus, error) {
	envID, err := LookupHostedEnvironment(ctx, c, project, envName)
	if err != nil {
		return HostedEnvStatus{}, err
	}
	var resp wireStatusResponse
	if err := c.Call(ctx, procGetStatus, map[string]any{"environmentId": envID}, &resp); err != nil {
		return HostedEnvStatus{EnvironmentID: envID}, err
	}
	out := HostedEnvStatus{
		EnvironmentID:   envID,
		Verdict:         VerdictName(resp.EnvironmentVerdict),
		ReconcilePolicy: strings.ToLower(strings.TrimPrefix(resp.ReconcilePolicy, "DEPLOY_RECONCILE_POLICY_")),
	}
	for _, d := range resp.Deployments {
		ws := HostedWorkloadStatus{
			Name:          d.Deployment.Name,
			Tier:          hostedTierName(d.Deployment.Tier),
			Verdict:       VerdictName(d.Verdict),
			VerdictReason: d.VerdictReason,
			DesiredDigest: d.DesiredDigest,
			Drifted:       d.Drifted,
			ObservedState: "unknown",
		}
		if obs := d.Deployment.Observed; obs != nil {
			ws.ObservedState = observedName(obs.State)
			ws.ObservedDigest = obs.ImageDigest
			ws.LastError = obs.LastError
			ws.URL = obs.URL
			ws.ServingPath = ServingPathName(obs.URLServingPath)
			if u, perr := url.Parse(obs.URL); perr == nil {
				ws.Hostname = u.Hostname()
			}
			ws.Domains = customDomainsOf(obs)
			ws.Backup = backupOf(obs)
		}
		out.Workloads = append(out.Workloads, ws)
	}
	sort.Slice(out.Workloads, func(i, j int) bool { return out.Workloads[i].Name < out.Workloads[j].Name })
	return out, nil
}

// hostedTierName is the forge vocabulary for a wire DeployTier:
// DEPLOY_TIER_BACKEND carries a Workload (see wireTier), so it reads back as
// "workload".
func hostedTierName(wire string) string {
	t := strings.ToLower(strings.TrimPrefix(wire, "DEPLOY_TIER_"))
	if t == "backend" {
		return string(HostedTierWorkload)
	}
	return t
}

// VerdictName renders a DeployVerdict value name in the lower-case vocabulary
// forge's deploystate uses. Unset and unrecognised values are "unknown" —
// never defaulted toward health.
func VerdictName(wire string) string {
	switch v := strings.ToLower(strings.TrimPrefix(wire, wireVerdictPrefix)); v {
	case "converging", "converged", "diverged", "degraded":
		return v
	default:
		return "unknown"
	}
}

func observedName(wire string) string {
	switch v := strings.ToLower(strings.TrimPrefix(wire, wireObservedPrefix)); v {
	case "pending", "progressing", "ready", "degraded", "suspended", "deleted":
		return v
	default:
		return "unknown"
	}
}

// groupProject is the project a hosted group's environment is addressed
// under, or "" when the group carries no hosted target.
func groupProject(group ServiceGroup) string {
	if group.Hosted == nil {
		return ""
	}
	return group.Hosted.Project
}

func emptyOr(s, alt string) string {
	if s == "" {
		return alt
	}
	return s
}
