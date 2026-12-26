package deploy

import (
	"errors"
	"fmt"
	"net"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	"github.com/reliant-labs/forge/pkg/dbgrants"
	"github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/telemetry"
	"github.com/reliant-labs/forge/pkg/telemetry/collector"
)

// Context carries the TARGET facts a spec deliberately does not: where the
// objects land, which project and environment they belong to, and the
// env-wide network policy.
//
// Nothing hosted is in here. There is no org, no customer, no allocated
// hostname and no image allowlist. The control plane stamps those AROUND the
// renderer's output. If the renderer took them as inputs it would stop being
// the same function for both destinations.
type Context struct {
	// Namespace every rendered object lands in. Required.
	Namespace string
	// PartOf is the app.kubernetes.io/part-of value (the project). Empty
	// falls back to each object's own name (kcl/lib/labels.k:185-191).
	PartOf string
	// Env is the forge.dev/env ownership stamp (kcl/lib/labels.k). It is
	// written to every object's labels and every pod template's labels,
	// never to a selector. Empty emits no label, matching labels.k's
	// "no -D env= binding" case.
	Env string
	// Version is the release being deployed, stamped as
	// app.kubernetes.io/version on pod templates (never a selector) so log
	// lines file-scraped from the node carry the version the pod runs. It is
	// set from the release, so the label — and the rollout it causes — moves
	// only when the release does. Empty emits no label.
	Version string
	// Network, when set, adds the ENV-WIDE NetworkPolicy bundle
	// (kcl/lib/netpol.k): default-deny plus the DNS, same-namespace,
	// external-egress, telemetry and ingress-controller allows.
	//
	// WHY IT IS HERE, AND OPTIONAL. The per-workload ingress policy is a
	// fact about one workload (which of ITS ports may be dialled, and from
	// where), so RenderWorkloads always emits it. The bundle is a fact about
	// the NAMESPACE: which egress the environment's database, collector and
	// gateway need. RenderWorkloads already renders a whole env's set, which
	// is the one place that knows every workload shares the namespace, so
	// the bundle rides the same call instead of a second KCL renderer
	// (kcl/workloads/render.k:171 today). It is a pointer because the two
	// executors want different answers: a self-hosted env declares its
	// egress here, while the hosted control plane passes nil and layers its
	// own per-customer egress rules on the namespace it owns.
	Network *EnvNetworkPolicy

	// Databases are the ManagedDatabases rendered into this namespace. Only
	// the Network bundle reads them: its default-deny selects their instance
	// pods too, so it admits what they need. Empty adds nothing.
	Databases []string
	// ImagePullSecrets are names of EXISTING image-pull Secrets in Namespace
	// (a private registry's credentials, e.g. ghcr-creds). An environment
	// fact, not a workload one: the same workload pulls anonymously from a
	// local registry in dev and with a credential in prod.
	//
	// PLACEMENT, as lib/rbac.k and lib/services.k:487 had it: on every
	// ServiceAccount forge generates (so every pod, Job and CronJob bound to
	// it pulls with them, and the pod spec stays untouched), and on the POD
	// SPEC only for a workload with a serviceAccount override, because forge
	// does not own that ServiceAccount and Kubernetes unions pod-level pull
	// secrets with the SA's own.
	ImagePullSecrets []string

	// DatabaseOwner names a ManagedDatabase's owner role and the Secret
	// holding its password. Nil keeps the derived role and the Secret
	// CloudNativePG generates.
	DatabaseOwner *DatabaseOwner

	// DatabaseRoles are roles CloudNativePG keeps beside the owner.
	DatabaseRoles []DatabaseRole

	// DatabaseBackup, when set, is the object store a ManagedDatabase
	// archives WAL and base backups to. Nil renders a Cluster with no
	// backup stanza — see RenderManagedDatabase for why that stayed the
	// default rather than becoming an error.
	//
	// IT IS A TARGET FACT, NOT A SPEC FIELD, for the same reason Namespace
	// is: which bucket a database backs up to, and with which identity, is
	// decided by whoever runs the environment. A hosted user declares that
	// they want a database and (via spec.Restore) where to recover it
	// from; they never name a bucket, and a spec field would let them name
	// somebody else's.
	DatabaseBackup *DatabaseBackup

	// DatabasePlacement pins a ManagedDatabase's instances onto the nodes
	// that may hold data, spreads them across zones, and picks their
	// StorageClass. Empty renders no placement, which is what a single-pool
	// cluster wants.
	DatabasePlacement *DatabasePlacement

	// DatabaseServer is how a ManagedDatabase's instances run: image,
	// resources, locale, failover quorum and Postgres settings. Nil leaves
	// each at CloudNativePG's default.
	DatabaseServer *DatabaseServer

	// Telemetry, when set, is the declared telemetry (forge.Telemetry) of
	// the workloads being rendered and the collector that pulls it: each
	// Workload target that admits its collector (Target.AdmitCollector) adds
	// one ingress rule to the workload's own NetworkPolicy, admitting only
	// that collector on only the pulled ports. nil adds nothing, so a render
	// with no declared telemetry is unchanged.
	Telemetry *WorkloadTelemetry

	// AdminSourceCIDRs are the networks that may dial a workload's internal
	// admin listener (the v1alpha1.AdminPortName port, which serves the
	// app's admin actions to operators): the control plane's executor range
	// on a hosted env. The workload's NetworkPolicy admits that port from
	// these CIDRs and nothing else — not even its own namespace. Empty admits
	// no one, which is right for an env whose control plane reaches the port
	// by a kube port-forward (forge admin call), as the kubelet's
	// port-forward is not subject to NetworkPolicy.
	AdminSourceCIDRs []string
}

// WorkloadTelemetry is Context.Telemetry: the env's telemetry targets (only
// Workload attachments are read, matched by Source "workload:<name>") and
// the collector their pulls come from.
type WorkloadTelemetry struct {
	Collector collector.Ref
	Targets   []telemetry.Target
}

// DatabaseBackup is the object store behind the managed-database tier, as the
// CNPG-I Barman Cloud plugin consumes it.
//
// THE PLUGIN, NOT spec.backup.barmanObjectStore. CNPG deprecated the in-tree
// stanza in 1.26 and is removing it; a data tier that has to be migrated off
// its backup mechanism after it holds customer rows is strictly worse than
// one that adopts the replacement while it holds none.
type DatabaseBackup struct {
	// Bucket is the destination, as a barman destinationPath WITHOUT the
	// per-database suffix: "s3://forge-db-backups/<org>/<env>" or
	// "gs://...". RenderManagedDatabase appends the database's own segment,
	// so two databases can never share a prefix.
	// +required
	Bucket string `json:"bucket"`

	// EndpointURL overrides the object store endpoint (an in-cluster
	// S3-compatible store in dev and e2e). Empty uses the provider's real
	// endpoint, which is what prod wants.
	EndpointURL string `json:"endpointURL,omitempty"`

	// CredentialSecret names a Secret in the database's namespace holding
	// ACCESS_KEY_ID and ACCESS_SECRET_KEY. Empty means NO static
	// credential: on GCS the instance authenticates with Workload Identity
	// (googleCredentials.gkeEnvironment), which is the prod mode and the
	// reason this is not required.
	CredentialSecret string `json:"credentialSecret,omitempty"`

	// RetentionPolicy is a barman retention window ("30d"). Empty keeps
	// backups forever, which is a cost decision rather than a safe default,
	// so environments set it. It is the environment's default: a database
	// that declares spec.backup.retentionDays gets its own window instead.
	RetentionPolicy string `json:"retentionPolicy,omitempty"`

	// ServerName overrides the WAL stream this database archives under,
	// inside the bucket prefix. Empty derives one from the database name
	// (see databaseServerName).
	//
	// THE PLATFORM OWNS STREAM IDENTITY BECAUSE THE DERIVED NAME IS NOT
	// ENOUGH FOR A REPEATED IN-PLACE RESTORE. Restoring "app" from "app"
	// derives the stream "app-restored". Do it a SECOND time — the first
	// restore picked the wrong timestamp, which is the single most likely
	// reason to restore twice — and the derived name is unchanged, so the
	// new cluster tries to archive into a prefix that already has WAL in
	// it. barman refuses ("Expected empty archive"), the recovery job
	// crash-loops, and the failure arrives during an incident.
	//
	// An executor that can restore more than once must therefore allocate
	// a fresh stream per restore (a counter, the deployment generation, a
	// timestamp) and pass it here. forge cannot derive it: the number of
	// times this database has been restored is not in the spec.
	ServerName string `json:"serverName,omitempty"`

	// RestoreServerName overrides the WAL stream spec.restore READS. Empty
	// reads the stream named after the source database, which is wrong once
	// the source archives under a ServerName of its own, as a database that
	// was itself restored in place does.
	RestoreServerName string `json:"restoreServerName,omitempty"`

	// Schedule, when set, renders a ScheduledBackup that takes a base backup
	// on it, and one at once: a six-field cron expression, seconds first.
	// Empty renders none, for an executor that schedules base backups itself.
	// WAL is archived either way, and without a base backup it restores
	// nothing.
	Schedule string `json:"schedule,omitempty"`

	// ServiceAccountAnnotations are put on the ServiceAccount the instances
	// run as (CNPG names it after the Cluster): where a cloud's workload
	// identity reads which account the instances may act as.
	ServiceAccountAnnotations map[string]string `json:"serviceAccountAnnotations,omitempty"`
}

// DatabasePlacement is where a database's instances may run. A data tier's
// placement is not the same question as a stateless workload's: these pods
// own persistent volumes, so the nodes they land on decide where the data
// physically lives and whether it survives a pool being recycled.
//
// Every field is a platform decision, never a spec one, and each renders only
// when set: a nil or zero placement renders a Cluster with none of these keys.
type DatabasePlacement struct {
	// NodeSelector restricts instances to matching nodes. It renders at
	// spec.affinity.nodeSelector, where CNPG's v1 Cluster reads it.
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// Tolerations let instances onto tainted nodes. They render at
	// spec.affinity.tolerations.
	Tolerations []v1alpha1.Toleration `json:"tolerations,omitempty"`

	// ZoneSpread spreads instances across zones and requires them on
	// separate hosts: CNPG's pod anti-affinity becomes required on
	// kubernetes.io/hostname, and a topology spread constraint over
	// topology.kubernetes.io/zone (maxSkew 1, ScheduleAnyway) prefers zones.
	//
	// ZONE IS PREFERRED, HOST IS REQUIRED, because a required zone rule
	// cannot place a third instance in a two-zone pool and would leave it
	// Pending, while two instances on one host share every failure. A
	// single-instance database is unaffected. Changing it on an existing
	// Cluster moves no running instance; new or rescheduled ones follow it.
	ZoneSpread bool `json:"zoneSpread,omitempty"`

	// StorageClass names the StorageClass of the instances' PVCs
	// (spec.storage.storageClass). Empty uses the cluster's default class,
	// as before. Pinning the class an existing Cluster's PVCs already have
	// changes nothing for them; a different class applies to new PVCs only.
	StorageClass string `json:"storageClass,omitempty"`

	// ResizeInUseVolumes writes spec.storage.resizeInUseVolumes: true, so a
	// raised storage size grows the bound PVCs online. CNPG defaults it to
	// true today; it is written explicitly, like enableSuperuserAccess, for
	// a platform that grows volumes and must not depend on that default.
	// False writes nothing (CNPG's default), never false.
	ResizeInUseVolumes bool `json:"resizeInUseVolumes,omitempty"`
}

// Label keys CNPG puts on a Cluster's instance pods, which a placement's
// spread constraint selects on.
const (
	cnpgClusterLabel = "cnpg.io/cluster"
	cnpgPodRoleLabel = "cnpg.io/podRole"
)

// EnvNetworkPolicy is the input to the env-wide NetworkPolicy bundle
// (kcl/lib/netpol.k:53, WorkloadEnv's egress_ports / telemetry_namespace /
// ingress_namespace, kcl/workloads/render.k:96-116).
type EnvNetworkPolicy struct {
	// EgressPorts are TCP ports every pod may dial anywhere: 443 for HTTPS,
	// 5432 for a managed Postgres outside the cluster. Empty omits the
	// allow-egress-external policy.
	EgressPorts []int32
	// TelemetryNamespace runs the OTLP collector. Empty omits the policy.
	TelemetryNamespace string
	// IngressNamespace runs the Gateway / ingress controller. Empty omits
	// the policy.
	IngressNamespace string
	// DatabaseOperatorNamespace runs the CloudNativePG operator, which
	// reaches the instances of a namespace's ManagedDatabases
	// (Context.Databases). Empty omits the policy.
	DatabaseOperatorNamespace string
}

func (c Context) validate() error {
	if c.Namespace == "" {
		return errors.New("render context has no namespace: every tier object is namespaced, and guessing one is how a workload lands in another customer's namespace")
	}
	for _, cidr := range c.AdminSourceCIDRs {
		if _, _, err := net.ParseCIDR(cidr); err != nil {
			return fmt.Errorf("render context AdminSourceCIDRs: %q is not a CIDR: a malformed range would be rejected by the API server, or worse, admit what it did not mean to", cidr)
		}
	}
	return nil
}

// RunAsUser is the identity every rendered pod runs under. It is forge's value
// (lib/services.k) and control-plane's (Config.RunAsUser) alike.
const RunAsUser int64 = 65532

// Label keys forge stamps on every object it renders (kcl/lib/labels.k
// managed_labels). Selectors use ONLY LabelName, because a selector is
// immutable on a Deployment and part-of must stay free to change.
const (
	LabelName      = "app.kubernetes.io/name"
	LabelManagedBy = "app.kubernetes.io/managed-by"
	LabelPartOf    = "app.kubernetes.io/part-of"
	// LabelVersion is the release a pod runs. Pod templates only: it is not
	// in any selector.
	LabelVersion = "app.kubernetes.io/version"
	// LabelEnv is the env-ownership stamp (kcl/lib/labels.k:84).
	LabelEnv = "forge.dev/env"
	// LabelKind is the forge role of the workload an object belongs to
	// (service, worker, operator, job, cron): what the Kubernetes kind
	// cannot say, since a service, a worker and an operator are all a
	// Deployment. See stampKind for where it is written.
	LabelKind = "forge.dev/kind"
	// LabelJobName is a Job's STABLE handle, since its metadata.name carries
	// a spec hash (kcl/workloads/expand.k:706-709).
	LabelJobName = "forge.dev/job-name"
	// LabelSpecHash answers "did this Job actually change?" without a YAML
	// diff.
	LabelSpecHash = "forge.dev/spec-hash"
)

// AnnotationDeployPhase places a standalone Job in the deploy
// (kcl/workloads/expand.k:714-718). internal/cluster reads it.
const AnnotationDeployPhase = "forge.dev/deploy-phase"

// AnnotationDeletionPolicy is stamped on a ManagedDatabase's Cluster so that
// whatever PRUNES rendered objects can see the author's retain decision
// without reading the spec. A retain-policy Cluster must never be pruned:
// deleting it deletes its volumes.
const AnnotationDeletionPolicy = "forge.dev/deletion-policy"

// managedLabels ports kcl/lib/labels.k:185-191.
func managedLabels(name, partOf string) map[string]string {
	if partOf == "" {
		partOf = name
	}
	return map[string]string{LabelName: name, LabelManagedBy: "forge", LabelPartOf: partOf}
}

// Render renders one StaticSite, ManagedDatabase, ManagedBucket or
// ManagedEmail or ManagedKeyValueStore. The object's metadata.name is the
// resource name and its spec is the declaration. Its metadata.namespace is
// NOT consulted: on hosted the CR lives where the control plane keeps it,
// not where the workload runs, so the target is always ctx.Namespace.
//
// A Workload is REFUSED here. Its `before` ordering and workloadURL
// references are relations between workloads, so one Workload cannot be
// rendered correctly on its own. Render the env's whole set with
// RenderWorkloads.
//
// StaticSite renders NO Kubernetes objects. Its executor is the release
// planner (bucket sync, retention, CDN invalidation), not an apply, so it
// returns an empty list rather than an error: a caller rendering a whole
// environment should not have to special-case it.
func Render(obj runtime.Object, ctx Context) ([]*unstructured.Unstructured, error) {
	switch o := obj.(type) {
	case *v1alpha1.ManagedDatabase:
		return RenderManagedDatabase(o.Name, o.Spec, ctx)
	case *v1alpha1.StaticSite:
		if err := o.Spec.Validate(); err != nil {
			return nil, fmt.Errorf("staticsite %s: %w", o.Name, err)
		}
		return nil, nil
	case *v1alpha1.ManagedBucket:
		// Like a StaticSite, a ManagedBucket renders NO Kubernetes objects:
		// its executor is the control plane's managedbucket operator, which
		// provisions the cloud bucket and writes the credential Secret.
		if err := v1alpha1.ValidateBucketName(o.Name); err != nil {
			return nil, fmt.Errorf("managedbucket: %w", err)
		}
		if err := o.Spec.Validate(); err != nil {
			return nil, fmt.Errorf("managedbucket %s: %w", o.Name, err)
		}
		return nil, nil
	case *v1alpha1.ManagedEmail:
		// Like a ManagedBucket, a ManagedEmail renders NO Kubernetes
		// objects: its executor is the control plane's managedemail
		// operator, which mints the sender's credential and writes the
		// Secret.
		if err := v1alpha1.ValidateEmailName(o.Name); err != nil {
			return nil, fmt.Errorf("managedemail: %w", err)
		}
		if err := o.Spec.Validate(); err != nil {
			return nil, fmt.Errorf("managedemail %s: %w", o.Name, err)
		}
		return nil, nil
	case *v1alpha1.ManagedKeyValueStore:
		return RenderManagedKeyValueStore(o.Name, o.Spec, ctx)
	case *v1alpha1.Workload:
		return nil, fmt.Errorf("deploy.Render: workload %s must be rendered with its environment's other workloads (deploy.RenderWorkloads): `before` and workloadURL are resolved across the set", o.Name)
	default:
		return nil, fmt.Errorf("deploy.Render: %T is not a forge.dev tier", obj)
	}
}

// DatabaseCredentialSecretName is the Secret CloudNativePG publishes for a
// Cluster's application role: "<cluster>-app", in the Cluster's namespace.
// This is a CONTRACT WITH CNPG, not a name forge chooses. A DatabaseRef env
// var reads it directly, because the Cluster renders into the same namespace
// as the workload that references it.
func DatabaseCredentialSecretName(databaseName string) string { return databaseName + "-app" }

// BucketCredentialSecretName is the Secret the hosted platform writes for a
// ManagedBucket: "forge-bucket-<bucket>", in the bucket's namespace, with one
// key per v1alpha1.BucketCredentialKey. It is the counterpart of
// DatabaseCredentialSecretName, but unlike CNPG's "<cluster>-app" this name
// IS forge's choice, and the control plane's managedbucket operator writes
// exactly it. A BucketRef env var reads it directly.
func BucketCredentialSecretName(bucketName string) string { return "forge-bucket-" + bucketName }

// EmailCredentialSecretName is the Secret the hosted platform writes for a
// ManagedEmail: "forge-email-<email>", in the sender's namespace, with one key
// per v1alpha1.EmailCredentialKey. Like BucketCredentialSecretName this name
// IS forge's choice, and the control plane's managedemail operator writes
// exactly it. An EmailRef env var reads it directly.
func EmailCredentialSecretName(emailName string) string { return "forge-email-" + emailName }

// DatabaseIdentifiers are the Postgres objects a ManagedDatabase creates. The
// Cluster name is the resource name unchanged. The database is that name with
// hyphens folded to underscores, so no reference ever has to remember to quote
// it. The role is the database plus "_app": it is distinct from the database
// and it is never `postgres`.
func DatabaseIdentifiers(name string) (database, role string) {
	database = strings.ReplaceAll(name, "-", "_")
	return database, database + "_app"
}

// ManagedDatabaseIdentifiers are the Postgres database and owner role that
// hold the data of the ManagedDatabase called name: DatabaseIdentifiers of
// the name for a database bootstrapped empty, and of spec.restore's SOURCE
// for a restored one.
//
// A RESTORED DATABASE KEEPS ITS SOURCE'S NAMES. Recovery replays the source's
// files, so the data is in the source's database, owned by the source's role;
// nothing renames them. The Cluster's bootstrap.recovery and the credential
// CNPG publishes from it (DatabaseCredentialSecretName) name these, and so
// must every client that connects by name. Deriving them from the restored
// database's own name instead points the credential at an empty database
// CNPG creates beside the recovered one: verified live, where a copy restored
// as smokedb-pit held all 24 rows in smokedb while its credential named app.
//
// A copy restored from a database that was itself restored under another name
// still derives from its declared source, so it is right only when that
// source holds its data under its own name; spec.restore records one hop.
func ManagedDatabaseIdentifiers(name string, spec v1alpha1.ManagedDatabaseSpec) (database, role string) {
	if r := spec.Restore; r != nil && r.SourceDatabase != "" {
		return DatabaseIdentifiers(r.SourceDatabase)
	}
	return DatabaseIdentifiers(name)
}

// ReadOnlyRoleConnectionLimit caps the read-only role's concurrent sessions.
// It bounds the load an agent's or the platform's queries can put on a primary
// the application is serving from.
const ReadOnlyRoleConnectionLimit int64 = 10

// readOnlyRole is the CNPG managed-role entry for dbgrants.RoleName.
//
// WHAT THE ROLE IS NOT: a superuser, a creator of roles or databases, a
// replication or RLS-bypassing role, or a member of any role (pg_read_all_data
// would make the column grants moot). What it MAY read is decided by the
// grants the migrator applies (pkg/dbgrants), not here; this entry only makes
// it exist and log in. CNPG converges it, so nobody runs a setup step.
//
// The password is a Secret the EXECUTOR mints (ReadOnlyRoleSecret): a render is
// pure, and a random password is not.
func readOnlyRole(database string) map[string]any {
	return map[string]any{
		"name":            dbgrants.RoleName,
		"ensure":          "present",
		"comment":         "forge read-only role: column grants only, no forge:secret column, no write privilege",
		"login":           true,
		"superuser":       false,
		"createdb":        false,
		"createrole":      false,
		"replication":     false,
		"bypassrls":       false,
		"inherit":         false,
		"connectionLimit": ReadOnlyRoleConnectionLimit,
		"passwordSecret":  map[string]any{"name": dbgrants.SecretName(database)},
	}
}

// dashboardRole is the CNPG managed-role entry for dbgrants.DashboardRoleName.
//
// OFF IS A ROLE THAT CANNOT LOG IN, NOT AN ABSENT ONE. d nil or not Enabled
// renders `ensure: present, login: false, disablePassword: true`. `ensure:
// absent` looks like the obvious spelling and does not work: CNPG removes a
// role with a plain DROP ROLE, Postgres refuses that (2BP01) once the role
// holds a grant, and the role would stay, with its login and its password. A
// NOLOGIN role with a NULL password is off whatever it was granted, CNPG
// reverts drift in these attributes, and its grants (the project's
// migrations) stay in place, unusable while it cannot log in. Enabling later
// flips the same entry back.
// The migrator creates the role NOLOGIN before the first migration when CNPG
// has not yet (pkg/dbgrants, EnsureRole); CNPG adopts an existing role,
// ALTERing it to this entry rather than creating it.
//
// There is no passwordSecret while off (CNPG refuses one beside
// disablePassword); the Secret the executor minted stays, unused, so
// re-enabling does not rotate the password under a client that kept it.
//
// Enabled renders a login role like forge_ro: no superuser, no role or
// database creation, no replication, no RLS bypass, and no membership (inRoles
// is not written: pg_read_all_data would make the column grants moot). Its
// connection limit is MaxConcurrency+1, so a panel query being cancelled never
// starves the next one.
//
// What it may read is what the project's migrations grant it, not this entry.
func dashboardRole(database string, d *v1alpha1.DatabaseDashboards) map[string]any {
	role := map[string]any{
		"name":        dbgrants.DashboardRoleName,
		"ensure":      "present",
		"superuser":   false,
		"createdb":    false,
		"createrole":  false,
		"replication": false,
		"bypassrls":   false,
		"inherit":     false,
	}
	if d == nil || !d.Enabled {
		role["comment"] = "forge dashboard role: OFF (cannot log in, no password); dashboards are not enabled on this database"
		role["login"] = false
		role["disablePassword"] = true
		return role
	}
	role["comment"] = "forge dashboard role: reads only what migrations grant it, no write privilege"
	role["login"] = true
	role["connectionLimit"] = int64(d.WithDefaults().MaxConcurrency) + 1
	role["passwordSecret"] = map[string]any{"name": dbgrants.DashboardSecretName(database)}
	return role
}

// DashboardRoleSecret is [ReadOnlyRoleSecret] for the dashboard role: the
// kubernetes.io/basic-auth Secret named dbgrants.DashboardSecretName(name)
// holding forge_dash's credentials. The same rules apply: the caller supplies
// the password and creates the Secret only if absent.
func DashboardRoleSecret(name, password string, ctx Context) (*unstructured.Unstructured, error) {
	return roleSecret(name, password, ctx, dbgrants.DashboardSecretName(name), dbgrants.DashboardRoleName)
}

// ReadOnlyRoleSecret renders the kubernetes.io/basic-auth Secret that carries
// the read-only role's credentials for the ManagedDatabase called name, in
// ctx.Namespace. CNPG reads it as the managed role's passwordSecret, and a
// client that queries the database as the role (`forge db query`, the control
// plane) reads the same Secret.
//
// THE CALLER SUPPLIES THE PASSWORD and must create the Secret only if absent:
// rotating it on every apply would lock out a client that has the old one, and
// a render that invented a password could not be byte-identical twice. The
// `cnpg.io/reload` label makes CNPG apply a changed password immediately
// rather than at its next reconcile.
func ReadOnlyRoleSecret(name, password string, ctx Context) (*unstructured.Unstructured, error) {
	return roleSecret(name, password, ctx, dbgrants.SecretName(name), dbgrants.RoleName)
}

func roleSecret(name, password string, ctx Context, secretName, role string) (*unstructured.Unstructured, error) {
	if err := ctx.validate(); err != nil {
		return nil, err
	}
	if err := v1alpha1.ValidateDatabaseName(name); err != nil {
		return nil, err
	}
	if password == "" {
		return nil, fmt.Errorf("deploy: the %s role needs a password", role)
	}
	labels := map[string]any{"cnpg.io/reload": "true"}
	for k, v := range managedLabels(name, ctx.PartOf) {
		labels[k] = v
	}
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Secret",
		"type":       "kubernetes.io/basic-auth",
		"metadata": map[string]any{
			"name":      secretName,
			"namespace": ctx.Namespace,
			"labels":    labels,
		},
		"stringData": map[string]any{"username": role, "password": password},
	}}
	stampEnv([]*unstructured.Unstructured{obj}, ctx.Env)
	return obj, nil
}

// RenderManagedDatabase renders a ManagedDatabase into a CloudNativePG Cluster.
//
// This is control-plane's closed shape (manageddatabase.BuildClusterPlan),
// the one that ran live. enableSuperuserAccess is written as false rather
// than left to CNPG's default: the value is the difference between a customer
// holding an owner role and holding `postgres`, and a CNPG release changing
// its default must not change that.
//
// # Backups are rendered when, and only when, the target offers a store
//
// ctx.DatabaseBackup nil still renders a Cluster with NO backup stanza, and
// that remains deliberate: a Cluster carrying a backup section it cannot
// reach would LOOK backed up while archiving nothing. What changed is that it
// is no longer the ONLY thing this renders — an environment that has declared
// an object store gets continuous WAL archiving, scheduled base backups and a
// retention window, which is what the gate in control-plane's
// manageddatabase/doc.go was waiting for.
//
// The stanza is the CNPG-I Barman Cloud plugin (`spec.plugins`), not
// `spec.backup.barmanObjectStore`: the in-tree form is deprecated from CNPG
// 1.26 and slated for removal, and moving a tier off its backup mechanism
// after it holds customer data is the migration nobody wants to schedule.
//
// # serverName, and why a restore may not reuse one
//
// Each database archives under its OWN serverName inside the bucket prefix,
// and a RESTORED database is given a fresh one (`<name>-r<n>`). This is not
// tidiness. barman-cloud refuses to archive into a non-empty prefix: a
// restored Cluster pointed at its source's serverName fails
// barman-cloud-check-wal-archive with "Expected empty archive", the recovery
// job crash-loops, and the restore never completes. Verified against CNPG
// 1.30.0 with plugin v0.15.0 — the first restore attempt failed exactly this
// way, and giving the restored cluster its own serverName fixed it.
//
// A fresh serverName also means a restore never writes into the WAL stream it
// is reading, so a botched restore cannot corrupt the backups it came from.
//
// The Cluster is unstructured on purpose. Importing CNPG's typed API would
// pull the whole operator module into every forge consumer to type-check six
// fields.
//
// A declared spec.pooler adds a CNPG Pooler (PgBouncer) after the Cluster;
// see renderDatabasePooler.
//
// Self-hosted, applying this requires the CNPG operator in the cluster (and,
// for backups, the Barman Cloud plugin). The executor should detect the
// postgresql.cnpg.io CRD and fail with a runbook if it is missing.
func RenderManagedDatabase(name string, spec v1alpha1.ManagedDatabaseSpec, ctx Context) ([]*unstructured.Unstructured, error) {
	if err := ctx.validate(); err != nil {
		return nil, err
	}
	if err := v1alpha1.ValidateDatabaseName(name); err != nil {
		return nil, err
	}
	if err := spec.Validate(); err != nil {
		return nil, fmt.Errorf("manageddatabase %s: %w", name, err)
	}
	spec = spec.WithDefaults()
	database, role := ManagedDatabaseIdentifiers(name, spec)

	labels := map[string]any{}
	for k, v := range managedLabels(name, ctx.PartOf) {
		labels[k] = v
	}
	clusterSpec := map[string]any{
		"instances":             int64(spec.Instances),
		"enableSuperuserAccess": false,
		"bootstrap": map[string]any{
			"initdb": map[string]any{"database": database, "owner": role},
		},
		"storage": map[string]any{"size": fmt.Sprintf("%dGi", spec.StorageGiB)},
		"managed": map[string]any{"roles": []any{readOnlyRole(name), dashboardRole(name, spec.Dashboards)}},
	}
	if p := ctx.DatabasePlacement; p != nil {
		applyDatabasePlacement(name, clusterSpec, *p)
	}
	if y := spec.Synchronous; y != nil {
		clusterSpec["postgresql"] = map[string]any{"synchronous": synchronousReplication(*y)}
	}
	// Before spec.restore, which replaces the initdb bootstrap the locale
	// is written into: a restored database keeps its source's locale.
	if s := ctx.DatabaseServer; s != nil {
		if err := applyDatabaseServer(clusterSpec, spec, *s); err != nil {
			return nil, fmt.Errorf("manageddatabase %s: %w", name, err)
		}
	}

	objs := []*unstructured.Unstructured{}
	var scheduled *unstructured.Unstructured
	if b := ctx.DatabaseBackup; b != nil {
		store, err := renderObjectStore(name, ctx, *b, spec.Backup)
		if err != nil {
			return nil, err
		}
		objs = append(objs, store)

		// The archiving serverName. A restored database gets its own, so
		// it never writes into the stream it recovered from — barman
		// refuses a non-empty archive outright.
		clusterSpec["plugins"] = []any{map[string]any{
			"name":          barmanPluginName,
			"isWALArchiver": true,
			"parameters": map[string]any{
				"barmanObjectName": name,
				"serverName":       databaseServerName(name, spec.Restore, b.ServerName),
			},
		}}
		if len(b.ServiceAccountAnnotations) > 0 {
			annotations := map[string]any{}
			for k, v := range b.ServiceAccountAnnotations {
				annotations[k] = v
			}
			clusterSpec["serviceAccountTemplate"] = map[string]any{"metadata": map[string]any{"annotations": annotations}}
		}
		if b.Schedule != "" {
			scheduled = renderScheduledBackup(name, b.Schedule, ctx)
		}
	}

	if r := spec.Restore; r != nil {
		if ctx.DatabaseBackup == nil {
			return nil, fmt.Errorf("manageddatabase %s: spec.restore needs an object store, and this environment declares none; a restore cannot read backups that were never taken", name)
		}
		recoveryTarget := map[string]any{}
		if r.PointInTime != "" {
			recoveryTarget["targetTime"] = r.PointInTime
		}
		// database and owner are the SOURCE's (ManagedDatabaseIdentifiers):
		// left unset, CNPG publishes a credential for a new, empty `app`
		// database beside the recovered one, and an app given it sees none
		// of the restored data.
		recovery := map[string]any{"source": restoreSourceName, "database": database, "owner": role}
		if len(recoveryTarget) > 0 {
			recovery["recoveryTarget"] = recoveryTarget
		}
		// REPLACES initdb. A Cluster bootstraps one way or the other, and
		// declaring both is how you get an empty database that reports success.
		clusterSpec["bootstrap"] = map[string]any{"recovery": recovery}

		// Recovery reads the SOURCE's location. This database's own store
		// points at <bucket>/<name>/, which is the source's location only
		// when the restore is in place. Under a new name it is empty — the
		// source's backups are at <bucket>/<source>/ — so a cross-name
		// restore reads through a store of its own aimed there.
		sourceStore := name
		if r.SourceDatabase != name {
			read, err := renderRestoreSourceStore(name, r.SourceDatabase, ctx, *ctx.DatabaseBackup)
			if err != nil {
				return nil, err
			}
			objs = append(objs, read)
			sourceStore = read.GetName()
		}
		clusterSpec["externalClusters"] = []any{map[string]any{
			"name": restoreSourceName,
			"plugin": map[string]any{
				"name": barmanPluginName,
				"parameters": map[string]any{
					"barmanObjectName": sourceStore,
					// The SOURCE's stream, which is what makes this a restore.
					"serverName": restoreServerName(r.SourceDatabase, ctx.DatabaseBackup.RestoreServerName),
				},
			},
		}}
	}

	// After spec.restore, which replaces the bootstrap the owner is named in.
	if err := applyDatabaseRoles(clusterSpec, ctx.DatabaseOwner, ctx.DatabaseRoles); err != nil {
		return nil, fmt.Errorf("manageddatabase %s: %w", name, err)
	}

	cluster := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "postgresql.cnpg.io/v1",
		"kind":       "Cluster",
		"metadata": map[string]any{
			"name":        name,
			"namespace":   ctx.Namespace,
			"labels":      labels,
			"annotations": map[string]any{AnnotationDeletionPolicy: string(spec.DeletionPolicy)},
		},
		"spec": clusterSpec,
	}}
	objs = append(objs, cluster)
	if scheduled != nil {
		objs = append(objs, scheduled)
	}
	// A declared pooler renders beside its Cluster on every binding; a
	// database that declares none renders exactly as before.
	if p := spec.Pooler; p != nil {
		objs = append(objs, renderDatabasePooler(name, *p, ctx))
	}
	// Sets spec.certificates on the Cluster above and adds the Certificate
	// it names.
	if s := ctx.DatabaseServer; s != nil && s.Certificate != nil {
		certificate, err := databaseCertificate(name, clusterSpec, *s.Certificate, ctx)
		if err != nil {
			return nil, fmt.Errorf("manageddatabase %s: %w", name, err)
		}
		objs = append(objs, certificate)
	}
	stampEnv(objs, ctx.Env)
	return objs, nil
}

// synchronousReplication is the Cluster's spec.postgresql.synchronous stanza
// for a declared spec.synchronous (already defaulted): quorum-based (method
// any) over ONE standby, with the declared dataDurability.
//
// ONE STANDBY, ANY OF THEM. The spec promises that a commit waits for a
// standby, not for every one: number 1 with method any (a quorum, Postgres's
// ANY 1) lets the fastest standby's acknowledgement set the commit latency,
// where method first would single out one standby by its position in
// synchronous_standby_names. With instances 3 one standby can fail without
// blocking writes, even under required.
//
// standbyNamesPre/Post are never set: CNPG accepts dataDurability preferred
// only while both are empty.
//
// The stanza is rendered only when declared, so a database that declares
// nothing renders exactly as before; it is the same on every binding (CNPG
// itself applies it), which is why a cluster you run renders it too.
// Validate already holds instances >= 2 (>= 3 for required), the condition
// under which CNPG accepts number 1.
func synchronousReplication(y v1alpha1.DatabaseSynchronous) map[string]any {
	return map[string]any{
		"method":         "any",
		"number":         int64(1),
		"dataDurability": string(y.DataDurability),
	}
}

// barmanPluginName is the CNPG-I plugin the Barman Cloud operator registers.
const barmanPluginName = "barman-cloud.cloudnative-pg.io"

// restoreSourceName is the externalClusters entry a recovery bootstrap reads.
// Internal to the rendered object, so it is a constant rather than a knob.
const restoreSourceName = "origin"

// databaseServerName is the prefix a database's WAL and base backups are
// written under, inside the environment's bucket.
//
// A restored database MUST NOT reuse its source's stream: barman-cloud's
// pre-flight refuses to archive into a non-empty prefix ("Expected empty
// archive") and the recovery job crash-loops. The restored database is also a
// different timeline, so sharing a stream would interleave two histories in
// one prefix even if barman allowed it.
//
// override wins when the platform allocated a stream itself, which an
// executor that can restore the same database twice MUST do — see
// DatabaseBackup.ServerName. The derived "-restored" suffix is correct for a
// first restore and collides on a second.
func databaseServerName(name string, restore *v1alpha1.DatabaseRestore, override string) string {
	if override != "" {
		return override
	}
	if restore == nil {
		return name
	}
	return name + "-restored"
}

// databaseDestinationPath is where a database's backups live: the
// environment's bucket prefix plus the database's own segment. Its WAL stream
// (serverName) is a further segment below it.
//
// A restore must read its SOURCE's path, not its own: a database restored
// under a new name archives to <bucket>/<new>/, while the backups it recovers
// from were written to <bucket>/<source>/.
func databaseDestinationPath(b DatabaseBackup, database string) string {
	return strings.TrimSuffix(b.Bucket, "/") + "/" + database
}

// renderObjectStore renders the plugin's ObjectStore: one per database, in the
// database's own namespace, under its own prefix.
//
// THE PREFIX IS THE ISOLATION BOUNDARY. It is composed from the environment's
// bucket and the database's name, both of which the platform controls — a
// hosted user cannot name a path, so they cannot name anyone else's.
//
// Its retention window is the database's own when it declares one
// (spec.backup.retentionDays, already defaulted), else the target's
// (DatabaseBackup.RetentionPolicy), else none. The DATABASE WINS because the
// target's value is the environment's default, and the spec is the one place
// an author says this database needs longer; a nil backup leaves the render
// exactly as it was before the field existed. Which bucket it lands in stays
// the target's alone.
func renderObjectStore(name string, ctx Context, b DatabaseBackup, backup *v1alpha1.DatabaseBackupSpec) (*unstructured.Unstructured, error) {
	store, err := objectStore(name, name, name, ctx, b)
	if err != nil {
		return nil, err
	}
	retention := b.RetentionPolicy
	if backup != nil {
		retention = fmt.Sprintf("%dd", backup.RetentionDays)
	}
	if retention != "" {
		if err := unstructured.SetNestedField(store.Object, retention, "spec", "retentionPolicy"); err != nil {
			return nil, err
		}
	}
	return store, nil
}

// restoreSourceStoreName names the ObjectStore a restore reads its SOURCE
// database's backups through, when the source is a different database.
//
// THE DOT IS WHAT MAKES IT COLLISION-FREE. A database name is an RFC-1123
// label (ValidateDatabaseName), which cannot contain one, so no database's
// own ObjectStore can ever carry this name. "<name>-restore-source" would be
// the archive store of a database someone happened to call that, and the two
// renders would fight over one object — one of them archiving into the other's
// prefix. ObjectStore names are DNS subdomains, which do allow dots.
func restoreSourceStoreName(name string) string {
	return name + ".restore-source"
}

// renderRestoreSourceStore renders the read side of a cross-name restore:
// an ObjectStore at the SOURCE database's prefix, owned (labelled) by the
// restoring database.
//
// It carries NO retention policy. Retention is enforced by whoever archives to
// a store; this one is only read, and a window on it would be a second,
// conflicting opinion about how long the source's backups live.
func renderRestoreSourceStore(name, source string, ctx Context, b DatabaseBackup) (*unstructured.Unstructured, error) {
	return objectStore(restoreSourceStoreName(name), name, source, ctx, b)
}

// objectStore is the ObjectStore shape shared by the archive store and the
// restore-source store: storeName is the object's name, owner the database
// whose labels it carries, and prefixDatabase the database whose backups live
// at the destination path.
func objectStore(storeName, owner, prefixDatabase string, ctx Context, b DatabaseBackup) (*unstructured.Unstructured, error) {
	if b.Bucket == "" {
		return nil, fmt.Errorf("manageddatabase %s: backup bucket is empty; an object store with no destination archives nothing", owner)
	}
	configuration := map[string]any{
		"destinationPath": databaseDestinationPath(b, prefixDatabase),
		"wal":             map[string]any{"compression": "gzip"},
		"data":            map[string]any{"compression": "gzip"},
	}
	if b.EndpointURL != "" {
		configuration["endpointURL"] = b.EndpointURL
	}
	if b.CredentialSecret != "" {
		configuration["s3Credentials"] = map[string]any{
			"accessKeyId":     map[string]any{"name": b.CredentialSecret, "key": "ACCESS_KEY_ID"},
			"secretAccessKey": map[string]any{"name": b.CredentialSecret, "key": "ACCESS_SECRET_KEY"},
		}
	} else {
		// No secret at all: Workload Identity. The pod's own GCP identity
		// authenticates, so there is no key to rotate, leak or forget.
		configuration["googleCredentials"] = map[string]any{"gkeEnvironment": true}
	}

	storeSpec := map[string]any{"configuration": configuration}

	labels := map[string]any{}
	for k, v := range managedLabels(owner, ctx.PartOf) {
		labels[k] = v
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "barmancloud.cnpg.io/v1",
		"kind":       "ObjectStore",
		"metadata": map[string]any{
			"name":      storeName,
			"namespace": ctx.Namespace,
			"labels":    labels,
		},
		"spec": storeSpec,
	}}, nil
}

// applyDatabasePlacement writes a placement into a Cluster spec, each key only
// when its field is set.
//
// NODE SELECTOR AND TOLERATIONS LIVE UNDER spec.affinity. CNPG's v1 Cluster
// has no top-level nodeSelector or tolerations: its structural schema prunes
// them, so a Cluster that wrote them there applied cleanly and pinned nothing.
// They are AffinityConfiguration fields, beside the pod anti-affinity that
// ZoneSpread sets. topologySpreadConstraints, by contrast, IS a top-level
// Cluster field.
func applyDatabasePlacement(name string, clusterSpec map[string]any, p DatabasePlacement) {
	affinity := map[string]any{}
	if len(p.NodeSelector) > 0 {
		sel := map[string]any{}
		for k, v := range p.NodeSelector {
			sel[k] = v
		}
		affinity["nodeSelector"] = sel
	}
	if tols := databaseTolerations(p.Tolerations); len(tols) > 0 {
		affinity["tolerations"] = tols
	}
	if p.ZoneSpread {
		affinity["enablePodAntiAffinity"] = true
		affinity["topologyKey"] = "kubernetes.io/hostname"
		affinity["podAntiAffinityType"] = "required"
		clusterSpec["topologySpreadConstraints"] = []any{map[string]any{
			"maxSkew":           int64(1),
			"topologyKey":       "topology.kubernetes.io/zone",
			"whenUnsatisfiable": "ScheduleAnyway",
			// Instance pods only: a Pooler's pods are not the data.
			"labelSelector": map[string]any{"matchLabels": map[string]any{
				cnpgClusterLabel: name,
				cnpgPodRoleLabel: "instance",
			}},
		}}
	}
	if len(affinity) > 0 {
		clusterSpec["affinity"] = affinity
	}

	storage, ok := clusterSpec["storage"].(map[string]any)
	if !ok {
		storage = map[string]any{}
	}
	if p.StorageClass != "" {
		storage["storageClass"] = p.StorageClass
	}
	if p.ResizeInUseVolumes {
		storage["resizeInUseVolumes"] = true
	}
	if len(storage) > 0 {
		clusterSpec["storage"] = storage
	}
}

// databaseTolerations converts to the unstructured shape, omitting empty
// fields so the rendered object stays diff-stable against the API server's
// defaulting.
func databaseTolerations(in []v1alpha1.Toleration) []any {
	var out []any
	for _, t := range in {
		tol := map[string]any{}
		if t.Key != "" {
			tol["key"] = t.Key
		}
		if t.Operator != "" {
			tol["operator"] = string(t.Operator)
		}
		if t.Value != "" {
			tol["value"] = t.Value
		}
		if t.Effect != "" {
			tol["effect"] = string(t.Effect)
		}
		if t.TolerationSeconds != nil {
			tol["tolerationSeconds"] = *t.TolerationSeconds
		}
		out = append(out, tol)
	}
	return out
}

// toUnstructured converts typed objects and removes ONLY the noise the typed
// encoding carries for fields an applier never writes: nulls, the
// server-owned status, metadata.creationTimestamp (and a metadata block left
// empty by removing it), and the zero Deployment strategy.
//
// This is deliberately NOT a general "drop empty maps" prune. In Kubernetes
// an empty map is frequently the MEANING. `podSelector: {}` in a NetworkPolicy
// peer means "every pod in this namespace", and dropping it turns a private
// workload's policy into allow-from-anywhere. `emptyDir: {}` is the volume
// source. TestRenderKeepsSemanticEmptyMaps pins both.
func toUnstructured(objs []runtime.Object) ([]*unstructured.Unstructured, error) {
	out := make([]*unstructured.Unstructured, 0, len(objs))
	for _, o := range objs {
		m, err := toMap(o)
		if err != nil {
			return nil, err
		}
		delete(m, "status")
		if spec, ok := m["spec"].(map[string]any); ok {
			if s, ok := spec["strategy"].(map[string]any); ok && len(s) == 0 {
				delete(spec, "strategy")
			}
		}
		out = append(out, &unstructured.Unstructured{Object: m})
	}
	return out, nil
}

// toMap is the typed → map conversion shared by toUnstructured and the Job
// spec hash, so the hash is taken over exactly what is emitted.
func toMap(o any) (map[string]any, error) {
	m, err := runtime.DefaultUnstructuredConverter.ToUnstructured(o)
	if err != nil {
		return nil, fmt.Errorf("convert %T: %w", o, err)
	}
	dropNils(m)
	stripCreationTimestamps(m)
	return m, nil
}

func dropNils(v any) {
	switch t := v.(type) {
	case map[string]any:
		for k, val := range t {
			if val == nil {
				delete(t, k)
				continue
			}
			dropNils(val)
		}
	case []any:
		for _, val := range t {
			dropNils(val)
		}
	}
}

// stripCreationTimestamps removes metadata.creationTimestamp at every depth
// (the object's own, a pod template's, a CronJob's job template's). All are
// server-owned. A template metadata block that held nothing else is removed
// with it: an empty metadata map never means anything.
func stripCreationTimestamps(v any) {
	switch t := v.(type) {
	case map[string]any:
		if md, ok := t["metadata"].(map[string]any); ok {
			delete(md, "creationTimestamp")
			if len(md) == 0 {
				delete(t, "metadata")
			}
		}
		for _, val := range t {
			stripCreationTimestamps(val)
		}
	case []any:
		for _, val := range t {
			stripCreationTimestamps(val)
		}
	}
}

// stampEnv ports kcl/lib/labels.k stamp_env_all: forge.dev/env on every
// object's metadata.labels, and on the pod template of the kinds whose
// spec.template IS one (labels.k:97 _POD_TEMPLATE_KINDS) or a CronJob's
// spec.jobTemplate.spec.template. A CronJob's spec.jobTemplate.metadata gets
// it too, so each Job the CronJob spawns says which env it belongs to. Never a
// selector (labels.k:64-74). A key already present is left as written
// (labels.k:112-123).
func stampEnv(objs []*unstructured.Unstructured, env string) {
	if env == "" {
		return
	}
	add := func(meta map[string]any) {
		labels, _ := meta["labels"].(map[string]any)
		if labels == nil {
			labels = map[string]any{}
			meta["labels"] = labels
		}
		if _, ok := labels[LabelEnv]; !ok {
			labels[LabelEnv] = env
		}
	}
	templateMeta := func(parent map[string]any) {
		tmpl, ok := parent["template"].(map[string]any)
		if !ok {
			return
		}
		md, _ := tmpl["metadata"].(map[string]any)
		if md == nil {
			md = map[string]any{}
			tmpl["metadata"] = md
		}
		add(md)
	}
	for _, o := range objs {
		md, _ := o.Object["metadata"].(map[string]any)
		if md == nil {
			md = map[string]any{}
			o.Object["metadata"] = md
		}
		add(md)
		spec, _ := o.Object["spec"].(map[string]any)
		switch o.GetKind() {
		case "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "Job":
			if spec != nil {
				templateMeta(spec)
			}
		case "CronJob":
			if jt, ok := spec["jobTemplate"].(map[string]any); ok {
				jobTemplateMeta(jt, add)
				if js, ok := jt["spec"].(map[string]any); ok {
					templateMeta(js)
				}
			}
		}
	}
}

// stampKind writes forge.dev/kind (the workload's forge role) on every object
// one workload renders, and on the pod template of its Deployment or CronJob
// (and on a CronJob's jobTemplate, so each Job it spawns says cron),
// so a node agent reading pod labels can tell a service from a worker. Never a
// selector: selectors are immutable on a Deployment, and the kind is not part
// of a pod's identity. Never a standalone Job's pod template either: it is
// immutable, and a Job created by an earlier forge would refuse the new label
// on re-apply. The Job object carries it, and its pods are a Job's, which
// already says job. A label the author already set is left as written.
func stampKind(objs []*unstructured.Unstructured, kind v1alpha1.WorkloadKind) {
	v := labelValue(string(kind))
	if v == "" {
		return
	}
	add := func(meta map[string]any) {
		labels, _ := meta["labels"].(map[string]any)
		if labels == nil {
			labels = map[string]any{}
			meta["labels"] = labels
		}
		if _, ok := labels[LabelKind]; !ok {
			labels[LabelKind] = v
		}
	}
	templateMeta := func(parent map[string]any) {
		tmpl, ok := parent["template"].(map[string]any)
		if !ok {
			return
		}
		md, _ := tmpl["metadata"].(map[string]any)
		if md == nil {
			md = map[string]any{}
			tmpl["metadata"] = md
		}
		add(md)
	}
	for _, o := range objs {
		md, _ := o.Object["metadata"].(map[string]any)
		if md == nil {
			md = map[string]any{}
			o.Object["metadata"] = md
		}
		add(md)
		spec, _ := o.Object["spec"].(map[string]any)
		switch o.GetKind() {
		case "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet":
			if spec != nil {
				templateMeta(spec)
			}
		case "CronJob":
			if jt, ok := spec["jobTemplate"].(map[string]any); ok {
				jobTemplateMeta(jt, add)
				if js, ok := jt["spec"].(map[string]any); ok {
					templateMeta(js)
				}
			}
		}
	}
}

// jobTemplateMeta applies add to a CronJob's spec.jobTemplate.metadata, the
// metadata of every Job the CronJob controller creates. Labels there are
// mutable and reach only Jobs created after the change.
func jobTemplateMeta(jt map[string]any, add func(map[string]any)) {
	md, _ := jt["metadata"].(map[string]any)
	if md == nil {
		md = map[string]any{}
		jt["metadata"] = md
	}
	add(md)
}

// stampVersion writes app.kubernetes.io/version (the release) on the pod
// template of every workload kind that rolls with the release: Deployment,
// StatefulSet, DaemonSet, ReplicaSet and CronJob. Never a selector, and never
// a Job: a Job's spec.template is immutable and its name is a hash of the pod
// spec, so a per-release label would delete and re-run an unchanged one-shot
// on every release. A label the author already set is left as written.
func stampVersion(objs []*unstructured.Unstructured, version string) {
	version = labelValue(version)
	if version == "" {
		return
	}
	add := func(parent map[string]any) {
		tmpl, ok := parent["template"].(map[string]any)
		if !ok {
			return
		}
		md, _ := tmpl["metadata"].(map[string]any)
		if md == nil {
			md = map[string]any{}
			tmpl["metadata"] = md
		}
		labels, _ := md["labels"].(map[string]any)
		if labels == nil {
			labels = map[string]any{}
			md["labels"] = labels
		}
		if _, ok := labels[LabelVersion]; !ok {
			labels[LabelVersion] = version
		}
	}
	for _, o := range objs {
		spec, _ := o.Object["spec"].(map[string]any)
		if spec == nil {
			continue
		}
		switch o.GetKind() {
		case "Deployment", "StatefulSet", "DaemonSet", "ReplicaSet":
			add(spec)
		case "CronJob":
			if jt, ok := spec["jobTemplate"].(map[string]any); ok {
				if js, ok := jt["spec"].(map[string]any); ok {
					add(js)
				}
			}
		}
	}
}

// labelValue makes a release version a valid Kubernetes label value (at most
// 63 characters of [A-Za-z0-9._-], starting and ending alphanumeric). A
// semver "+build" suffix, for one, is not legal; it becomes "-". Returns ""
// when nothing usable is left, which omits the label.
func labelValue(v string) string {
	b := []byte(v)
	for i, c := range b {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
		default:
			b[i] = '-'
		}
	}
	if len(b) > 63 {
		b = b[:63]
	}
	isAlnum := func(c byte) bool {
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
	}
	for len(b) > 0 && !isAlnum(b[0]) {
		b = b[1:]
	}
	for len(b) > 0 && !isAlnum(b[len(b)-1]) {
		b = b[:len(b)-1]
	}
	return string(b)
}

func copyLabels(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func objectMeta(name, namespace string, labels map[string]string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: copyLabels(labels)}
}
