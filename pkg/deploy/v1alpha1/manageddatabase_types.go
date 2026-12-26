package v1alpha1

import (
	"errors"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Engine is a database engine. A closed set with one member: the tier
// provisions CloudNativePG Clusters, and CNPG runs Postgres. The field exists
// so that adding an engine later widens an enum instead of migrating a
// resource that already has rows.
//
// +kubebuilder:validation:Enum=postgres
type Engine string

// EnginePostgres is PostgreSQL, run by CloudNativePG: the only engine.
const EnginePostgres Engine = "postgres"

// DeletionPolicy decides what deleting the resource does to the DATA.
//
// THE DEFAULT IS RETAIN, and it is the most consequential default on this
// type. A resource is configuration and can be deleted by a kubectl delete, a
// pruning GitOps sync, a namespace teardown or a typo. None of those are
// statements about whether the data should continue to exist.
//
// +kubebuilder:validation:Enum=retain;delete
type DeletionPolicy string

const (
	// DeletionPolicyRetain leaves the Cluster and its volumes in place,
	// unowned. The data survives.
	DeletionPolicyRetain DeletionPolicy = "retain"
	// DeletionPolicyDelete deletes the Cluster and therefore its volumes.
	// This is irreversible, and it is only ever reached because someone
	// typed it.
	DeletionPolicyDelete DeletionPolicy = "delete"
)

// ManagedDatabaseSpec is a dedicated Postgres, rendered as a CloudNativePG
// Cluster in the workload's own namespace.
//
// MERGE DECISIONS. control-plane's type wins, because forge had no schema.
// It ran live (the `threetier` database, Ready, backing a backend through
// DatabaseRef). Two changes on merit:
//
//   - StorageGiB, not control-plane's StorageGB. The value was always
//     rendered as "<n>Gi", so the field name claimed decimal gigabytes
//     while the volume was sized in binary GiB. The units now agree with
//     Workload.StorageGiB and with what is actually provisioned.
//   - OrgID, EnvironmentID, DeploymentID and Namespace are gone from the
//     spec: identity is labels and the namespace is the target. The
//     database's name is metadata.name. control-plane's DatabaseName field
//     duplicated it, and the two could disagree.
//
// CLOSED SCALARS AND ENUMS ONLY. There is no postgresql.conf passthrough, no
// extension list, no version selector and no raw CNPG object, and the backup
// stanza holds only retention. A field the tier would have to REJECT is a
// field it does not declare.
//
// OPTIONAL FEATURES ARE POINTERS. Backup, StorageAutogrow, Pooler and
// Synchronous are nil unless declared, and their defaults apply only inside a
// declared block, so a declaration written before they existed renders
// exactly as it did. Each is a [DatabaseFeature]: a platform that runs
// databases applies it only once it says so, and forge refuses a declaration
// that uses one where it is not applied rather than let it be dropped.
//
// +kubebuilder:validation:AtMostOneOf=restore;branchFrom
type ManagedDatabaseSpec struct {
	// Engine is the database engine. Default postgres.
	// +optional
	// +kubebuilder:default=postgres
	Engine Engine `json:"engine,omitempty"`

	// Instances is how many Postgres instances run: one primary plus
	// (Instances-1) hot standbys. Default 1, ceiling MaxDatabaseInstances.
	// A standby buys failover, not durability.
	// +optional
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=3
	Instances int32 `json:"instances,omitempty"`

	// StorageGiB sizes EACH instance's volume, so the cluster provisions
	// Instances × StorageGiB. Default DefaultDatabaseStorageGiB.
	// +optional
	// +kubebuilder:default=10
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=500
	StorageGiB int32 `json:"storageGiB,omitempty"`

	// DeletionPolicy is what deleting this resource does to the data.
	// Default retain.
	// +optional
	// +kubebuilder:default=retain
	DeletionPolicy DeletionPolicy `json:"deletionPolicy,omitempty"`

	// Restore, when set, bootstraps this database from a backup instead of
	// from an empty initdb. DECLARING it is the whole restore procedure:
	// there is no imperative RPC, because a restore that only exists as a
	// command is one nobody can review, repeat, or run at 3am from a git
	// revert.
	//
	// It is honoured ONCE, at bootstrap. A Cluster that already holds data
	// is never re-bootstrapped, so adding this to a live database does
	// nothing — restoring over a running database means declaring a NEW
	// one that names the old as its source, which is also what keeps a
	// mistaken restore from destroying the original.
	// +optional
	Restore *DatabaseRestore `json:"restore,omitempty"`

	// Dashboards opts the database into live dashboard panels: it lets the
	// dashboard role (forge_dash) log in. The role reads only what the
	// project's migrations GRANT it. Nil means disabled, and a disabled
	// database renders the role NOLOGIN with no password, so declaring
	// nothing never leaves a login behind.
	// +optional
	Dashboards *DatabaseDashboards `json:"dashboards,omitempty"`

	// Backup tunes this database's backups on a target that backs it up
	// (Reliant Cloud). Nil keeps the target's own retention. On a cluster
	// you run it applies only beside a declared backup store, and is refused
	// without one.
	// +optional
	Backup *DatabaseBackupSpec `json:"backup,omitempty"`

	// StorageAutogrow lets the platform raise each instance's volume, in
	// steps, before it fills, never past MaxGiB and never shrinking.
	// StorageGiB stays the floor. Hosted only: on a cluster you run no
	// controller could act on it, so declaring it there is refused.
	// +optional
	StorageAutogrow *DatabaseStorageAutogrow `json:"storageAutogrow,omitempty"`

	// Pooler runs PgBouncer in front of the database (a CloudNativePG
	// Pooler). A workload reaches it through a DatabaseRef with pooled set.
	// +optional
	Pooler *DatabasePooler `json:"pooler,omitempty"`

	// Synchronous makes a commit wait for a standby, so an acknowledged
	// write survives the loss of the primary. Needs instances >= 2, and
	// dataDurability required needs instances >= 3.
	// +optional
	Synchronous *DatabaseSynchronous `json:"synchronous,omitempty"`

	// BranchFrom bootstraps this database as a branch of a database in
	// ANOTHER environment of the same app: a full copy, a masked copy or the
	// schema alone. Like Restore it is honoured once, at bootstrap, and the
	// two are exclusive. The source must offer the branch (its Branching);
	// the platform checks the source's recorded declaration, never this one.
	// +optional
	BranchFrom *DatabaseBranchFrom `json:"branchFrom,omitempty"`

	// Branching is what other environments may branch from this database,
	// in which forms, and how a masked copy is made. Absent, nobody may.
	// +optional
	Branching *DatabaseBranching `json:"branching,omitempty"`
}

// DatabaseBackupSpec is a database's backup tuning: how far back a
// point-in-time restore can reach.
type DatabaseBackupSpec struct {
	// RetentionDays is how far back a point-in-time restore can reach, in
	// days. Default DefaultDatabaseRetentionDays, at most
	// MaxDatabaseRetentionDays. Raising it grows the window only as history
	// accumulates; lowering it prunes at the next retention run.
	// +optional
	// +kubebuilder:default=7
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=35
	RetentionDays int32 `json:"retentionDays,omitempty"`
}

// DatabaseStorageAutogrow is the ceiling of a database's storage autogrow.
// The threshold and the step are platform constants, not fields: a field is
// forever, and there is no data yet on what to tune.
type DatabaseStorageAutogrow struct {
	// MaxGiB is the most each instance's volume may grow to. At least
	// StorageGiB, at most MaxDatabaseStorageGiB. It is required: an
	// autogrow without a stated ceiling is an unbounded bill.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=500
	MaxGiB int32 `json:"maxGiB"`
}

// DatabasePoolerMode is PgBouncer's pool_mode.
//
// +kubebuilder:validation:Enum=session;transaction
type DatabasePoolerMode string

const (
	// DatabasePoolerSession holds a server connection for the whole client
	// session: every Postgres feature works, and pooling only bounds the
	// number of connections.
	DatabasePoolerSession DatabasePoolerMode = "session"
	// DatabasePoolerTransaction holds a server connection for one
	// transaction: many clients share few connections. Session state (SET,
	// advisory locks, LISTEN) does not survive a transaction; protocol-level
	// prepared statements do (PgBouncer >= 1.21). The default.
	DatabasePoolerTransaction DatabasePoolerMode = "transaction"
)

// DatabasePooler is a PgBouncer pool in front of a database.
type DatabasePooler struct {
	// Mode is the pool mode. Default transaction.
	// +optional
	// +kubebuilder:default=transaction
	Mode DatabasePoolerMode `json:"mode,omitempty"`

	// Instances is how many PgBouncer pods run. Default 1, at most
	// MaxDatabasePoolerInstances.
	// +optional
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=3
	Instances int32 `json:"instances,omitempty"`
}

// DatabaseDataDurability is what a synchronous commit does while no standby
// is up.
//
// +kubebuilder:validation:Enum=preferred;required
type DatabaseDataDurability string

const (
	// DatabaseDurabilityPreferred waits for one standby while one is up,
	// and keeps accepting writes (with a recovery point above zero) while
	// none is. The default.
	DatabaseDurabilityPreferred DatabaseDataDurability = "preferred"
	// DatabaseDurabilityRequired blocks commits while no standby is up. It
	// needs instances >= 3, so that one failure still leaves a standby and
	// writes continue.
	DatabaseDurabilityRequired DatabaseDataDurability = "required"
)

// DatabaseSynchronous is synchronous replication: a commit waits for one
// standby.
type DatabaseSynchronous struct {
	// DataDurability is what a commit does while no standby is up. Default
	// preferred.
	// +optional
	// +kubebuilder:default=preferred
	DataDurability DatabaseDataDurability `json:"dataDurability,omitempty"`
}

// DatabaseFeature names an optional feature a ManagedDatabase declaration
// can use. A platform that runs databases applies each one only once it says
// so (the hosted control plane advertises a capability per feature,
// release.ManagedDatabaseFeatureCapability), and forge refuses a declaration
// that uses one where it would not be applied, never strips it: an older
// control plane's CRD prunes an unknown field without a word.
type DatabaseFeature string

const (
	// DatabaseFeatureBackupRetention is ManagedDatabaseSpec.Backup.
	DatabaseFeatureBackupRetention DatabaseFeature = "backup.retentionDays"
	// DatabaseFeatureStorageAutogrow is ManagedDatabaseSpec.StorageAutogrow.
	DatabaseFeatureStorageAutogrow DatabaseFeature = "storageAutogrow"
	// DatabaseFeaturePooler is ManagedDatabaseSpec.Pooler.
	DatabaseFeaturePooler DatabaseFeature = "pooler"
	// DatabaseFeatureSynchronous is ManagedDatabaseSpec.Synchronous.
	DatabaseFeatureSynchronous DatabaseFeature = "synchronous"
	// DatabaseFeaturePooledRef is DatabaseRef.Pooled on a workload's env
	// var: the workload reads the pooler's credential.
	DatabaseFeaturePooledRef DatabaseFeature = "databaseRef.pooled"
	// DatabaseFeatureBranchFrom is ManagedDatabaseSpec.BranchFrom: the
	// database bootstraps as a branch of another env's database.
	DatabaseFeatureBranchFrom DatabaseFeature = "branchFrom"
	// DatabaseFeatureBranchFromMasked is a BranchFrom of form masked: the
	// branch reads the source's masked base.
	DatabaseFeatureBranchFromMasked DatabaseFeature = "branchFrom.masked"
	// DatabaseFeatureBranching is ManagedDatabaseSpec.Branching: the
	// database offers branches to other envs.
	DatabaseFeatureBranching DatabaseFeature = "branching"
	// DatabaseFeatureBranchingMasked is a Branching that offers the masked
	// form: the platform keeps a masked base of the database.
	DatabaseFeatureBranchingMasked DatabaseFeature = "branching.masked"
)

// DatabaseFeatures is every DatabaseFeature, in a stable order.
var DatabaseFeatures = []DatabaseFeature{
	DatabaseFeatureBackupRetention,
	DatabaseFeatureStorageAutogrow,
	DatabaseFeaturePooler,
	DatabaseFeatureSynchronous,
	DatabaseFeaturePooledRef,
	DatabaseFeatureBranchFrom,
	DatabaseFeatureBranchFromMasked,
	DatabaseFeatureBranching,
	DatabaseFeatureBranchingMasked,
}

// Features is the optional features this spec declares, in DatabaseFeatures
// order. A spec that declares none returns nil.
func (s ManagedDatabaseSpec) Features() []DatabaseFeature {
	var out []DatabaseFeature
	if s.Backup != nil {
		out = append(out, DatabaseFeatureBackupRetention)
	}
	if s.StorageAutogrow != nil {
		out = append(out, DatabaseFeatureStorageAutogrow)
	}
	if s.Pooler != nil {
		out = append(out, DatabaseFeaturePooler)
	}
	if s.Synchronous != nil {
		out = append(out, DatabaseFeatureSynchronous)
	}
	if b := s.BranchFrom; b != nil {
		out = append(out, DatabaseFeatureBranchFrom)
		if b.WithDefaults().Form == DatabaseBranchMasked {
			out = append(out, DatabaseFeatureBranchFromMasked)
		}
	}
	if b := s.Branching; b != nil {
		out = append(out, DatabaseFeatureBranching)
		if b.Offers(DatabaseBranchMasked) {
			out = append(out, DatabaseFeatureBranchingMasked)
		}
	}
	return out
}

// DatabaseDashboards is the opt-in dashboard role and the limits its queries
// run under. The limits are enforced by whoever queries as the role (the
// control plane, pkg/dbquery); the role itself is bounded by Postgres: the
// column SELECTs the project's migrations grant it (and nothing but read
// privileges, which the migrator enforces), a connection limit, and a
// read-only transaction. See pkg/dbgrants.
type DatabaseDashboards struct {
	// Enabled lets the dashboard role log in. False renders it NOLOGIN.
	// +optional
	Enabled bool `json:"enabled,omitempty"`

	// RowCap is the most rows one panel query returns.
	// +optional
	// +kubebuilder:default=1000
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=10000
	RowCap int32 `json:"rowCap,omitempty"`

	// TimeoutMs is the statement timeout of one panel query, in
	// milliseconds.
	// +optional
	// +kubebuilder:default=5000
	// +kubebuilder:validation:Minimum=100
	// +kubebuilder:validation:Maximum=10000
	TimeoutMs int32 `json:"timeoutMs,omitempty"`

	// MaxConcurrency is how many panel queries run at once. The role's
	// connection limit is one more than this, so a query that is being
	// cancelled never starves the next.
	// +optional
	// +kubebuilder:default=2
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=4
	MaxConcurrency int32 `json:"maxConcurrency,omitempty"`
}

// Defaults and ceilings of [DatabaseDashboards]. The KCL schema
// (kcl/schema.k DatabaseDashboards) and the release shape
// (release.DefaultDatabaseDashboards) hold the same numbers separately;
// TestDatabaseDashboardsDefaultsAgreeWithKCL keeps the three from drifting.
const (
	DefaultDashboardRowCap         int32 = 1000
	MaxDashboardRowCap             int32 = 10000
	DefaultDashboardTimeoutMs      int32 = 5000
	MinDashboardTimeoutMs          int32 = 100
	MaxDashboardTimeoutMs          int32 = 10000
	DefaultDashboardMaxConcurrency int32 = 2
	MaxDashboardMaxConcurrency     int32 = 4
)

// WithDefaults fills every unset limit.
func (d DatabaseDashboards) WithDefaults() DatabaseDashboards {
	if d.RowCap == 0 {
		d.RowCap = DefaultDashboardRowCap
	}
	if d.TimeoutMs == 0 {
		d.TimeoutMs = DefaultDashboardTimeoutMs
	}
	if d.MaxConcurrency == 0 {
		d.MaxConcurrency = DefaultDashboardMaxConcurrency
	}
	return d
}

// Validate refuses a limit outside its range rather than clamping it.
func (d DatabaseDashboards) Validate() error {
	var errs []error
	w := d.WithDefaults()
	if w.RowCap < 1 || w.RowCap > MaxDashboardRowCap {
		errs = append(errs, fmt.Errorf("dashboards.rowCap %d must be 1-%d", d.RowCap, MaxDashboardRowCap))
	}
	if w.TimeoutMs < MinDashboardTimeoutMs || w.TimeoutMs > MaxDashboardTimeoutMs {
		errs = append(errs, fmt.Errorf("dashboards.timeoutMs %d must be %d-%d (at most 10s: a panel query that needs longer belongs in a report, not a dashboard)", d.TimeoutMs, MinDashboardTimeoutMs, MaxDashboardTimeoutMs))
	}
	if w.MaxConcurrency < 1 || w.MaxConcurrency > MaxDashboardMaxConcurrency {
		errs = append(errs, fmt.Errorf("dashboards.maxConcurrency %d must be 1-%d", d.MaxConcurrency, MaxDashboardMaxConcurrency))
	}
	return errors.Join(errs...)
}

// DatabaseRestore is a declarative recovery: which database's backups to
// read, and optionally how far to replay them.
//
// WHY SourceDatabase IS NOT OPTIONAL. Defaulting it to "this database" would
// make the common typo — declaring a restore on the database you meant to
// restore INTO, with the source left blank — silently mean "recover myself
// from my own backups", which is indistinguishable from a working restore
// until you look for the data that is missing.
type DatabaseRestore struct {
	// SourceDatabase is the ManagedDatabase whose backups are read. It may
	// be this database's own name (recreating it in place) or another in
	// the same environment — never one in another environment, which the
	// platform enforces by scoping the object-store prefix, not by
	// checking a string here.
	// +kubebuilder:validation:MinLength=1
	SourceDatabase string `json:"sourceDatabase"`

	// PointInTime stops recovery at an RFC3339 timestamp instead of
	// replaying every archived WAL. Unset recovers as far as the archive
	// goes.
	//
	// This is the field that makes the difference between "we have
	// backups" and "we can undo what happened at 14:05", and it is the
	// only reason continuous WAL archiving is worth its cost.
	// +optional
	PointInTime string `json:"pointInTime,omitempty"`
}

// Defaults and ceilings. THE CEILING IS THE POINT: a default only helps the
// author who declared nothing, while a declaration of 50 instances describes a
// capacity event.
const (
	DefaultDatabaseInstances  int32 = 1
	MaxDatabaseInstances      int32 = 3
	DefaultDatabaseStorageGiB int32 = 10
	MaxDatabaseStorageGiB     int32 = 500

	// DefaultDatabaseRetentionDays is a declared backup block's retention,
	// the platform's own default; MaxDatabaseRetentionDays its ceiling.
	MinDatabaseRetentionDays     int32 = 1
	DefaultDatabaseRetentionDays int32 = 7
	MaxDatabaseRetentionDays     int32 = 35

	DefaultDatabasePoolerInstances int32 = 1
	MaxDatabasePoolerInstances     int32 = 3

	// MinSynchronousInstances is the fewest instances synchronous
	// replication runs on (a primary and one standby);
	// MinRequiredDurabilityInstances the fewest for dataDurability
	// required, so one failure still leaves a standby to commit to.
	MinSynchronousInstances        int32 = 2
	MinRequiredDurabilityInstances int32 = 3
)

// WithDefaults fills an unset retention.
func (b DatabaseBackupSpec) WithDefaults() DatabaseBackupSpec {
	if b.RetentionDays == 0 {
		b.RetentionDays = DefaultDatabaseRetentionDays
	}
	return b
}

// WithDefaults fills an unset mode and instance count.
func (p DatabasePooler) WithDefaults() DatabasePooler {
	if p.Mode == "" {
		p.Mode = DatabasePoolerTransaction
	}
	if p.Instances == 0 {
		p.Instances = DefaultDatabasePoolerInstances
	}
	return p
}

// WithDefaults fills an unset data durability.
func (s DatabaseSynchronous) WithDefaults() DatabaseSynchronous {
	if s.DataDurability == "" {
		s.DataDurability = DatabaseDurabilityPreferred
	}
	return s
}

// StorageIsDefault reports whether s leaves its volume to forge: no
// storageGiB, or exactly DefaultDatabaseStorageGiB, which the generated KCL
// renders for a database that declares none, with no autogrow. A plan that
// provisions its own volume (the claimable plan) reads it as undeclared, as
// Resources.IsDefault does for a workload.
func (s ManagedDatabaseSpec) StorageIsDefault() bool {
	return s.StorageAutogrow == nil && (s.StorageGiB == 0 || s.StorageGiB == DefaultDatabaseStorageGiB)
}

// WithDefaults fills every unset field. Out-of-range values are left for
// Validate to refuse rather than silently clamped. control-plane clamped
// them, which meant a declaration of 50 instances deployed as 3 with no
// error. A declaration the platform cannot honour should fail, not
// quietly shrink.
func (s ManagedDatabaseSpec) WithDefaults() ManagedDatabaseSpec {
	if s.Engine == "" {
		s.Engine = EnginePostgres
	}
	if s.Instances == 0 {
		s.Instances = DefaultDatabaseInstances
	}
	if s.StorageGiB == 0 {
		s.StorageGiB = DefaultDatabaseStorageGiB
	}
	if s.DeletionPolicy == "" {
		s.DeletionPolicy = DeletionPolicyRetain
	}
	if s.Dashboards != nil {
		d := s.Dashboards.WithDefaults()
		s.Dashboards = &d
	}
	// Optional features default INSIDE a declared block only: an absent
	// block stays absent, so an older declaration is unchanged.
	if s.Backup != nil {
		b := s.Backup.WithDefaults()
		s.Backup = &b
	}
	if s.Pooler != nil {
		p := s.Pooler.WithDefaults()
		s.Pooler = &p
	}
	if s.Synchronous != nil {
		y := s.Synchronous.WithDefaults()
		s.Synchronous = &y
	}
	if s.BranchFrom != nil {
		b := s.BranchFrom.WithDefaults()
		s.BranchFrom = &b
	}
	if s.Branching != nil {
		b := s.Branching.WithDefaults()
		s.Branching = &b
	}
	return s
}

// ManagedDatabaseStatus is the observed state of a ManagedDatabase.
type ManagedDatabaseStatus struct {
	// +optional
	Phase Phase `json:"phase,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// ClusterName, DatabaseName and RoleName are the identifiers actually
	// created. They are RECORDED rather than re-derived, so that a later
	// change to the naming rule cannot re-point a name that already holds
	// data.
	// +optional
	ClusterName string `json:"clusterName,omitempty"`
	// +optional
	DatabaseName string `json:"databaseName,omitempty"`
	// +optional
	RoleName string `json:"roleName,omitempty"`

	// SecretName is the credential Secret CNPG published, in the Cluster's
	// namespace.
	// +optional
	SecretName string `json:"secretName,omitempty"`

	// EngineVersion is the Postgres version CNPG reports running. It is
	// read back rather than declared, because the version is a platform
	// decision.
	// +optional
	EngineVersion string `json:"engineVersion,omitempty"`

	// ReadyAt is nil until the Cluster has been healthy, with a published
	// credential, at least once.
	// +optional
	ReadyAt *metav1.Time `json:"readyAt,omitempty"`

	// +optional
	Message string `json:"message,omitempty"`

	// Backup is what the executor observed about this database's backups,
	// nil when the environment configures no object store.
	//
	// NIL AND "UNHEALTHY" ARE DIFFERENT ANSWERS, which is why this is a
	// pointer rather than a value. A database nobody is backing up by
	// design must not report the same state as one whose archiving has
	// broken.
	// +optional
	Backup *DatabaseBackupStatus `json:"backup,omitempty"`

	// Storage is what the executor observed about the instances' volumes,
	// nil when it measures nothing. It is how a grown volume shows: the
	// declared size is the floor, the live size can be larger.
	// +optional
	Storage *DatabaseStorageStatus `json:"storage,omitempty"`

	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// DatabaseBackupStatus answers one question for whoever owns the data: if
// this database broke right now, what would come back?
//
// THREE INDEPENDENT FACTS, NOT A BOOLEAN. A single "backups: ok" hides all
// three of the ways this goes wrong:
//
//   - A recent base backup with dead WAL archiving restores, but only to
//     whenever that backup was taken.
//   - Healthy archiving with no base backup restores to NOTHING. WAL is
//     replayed on top of a base backup; an archive alone is not a backup.
//   - Both healthy, while the retention floor is newer than the incident
//     being investigated, means the moment you want is already gone.
type DatabaseBackupStatus struct {
	// LastSuccessfulAt is when the last base backup completed. Nil means
	// none ever has.
	// +optional
	LastSuccessfulAt *metav1.Time `json:"lastSuccessfulAt,omitempty"`

	// WALArchivingHealthy is whether WAL is currently reaching the object
	// store. THIS IS THE SILENT FAILURE: a database whose archiving has
	// stopped keeps serving traffic normally, and every minute it does is a
	// minute that cannot be recovered to.
	// +optional
	WALArchivingHealthy bool `json:"walArchivingHealthy,omitempty"`

	// EarliestRestorableAt is the oldest point recovery can reach — the
	// floor set by the retention policy. Nil until a first backup exists.
	// +optional
	EarliestRestorableAt *metav1.Time `json:"earliestRestorableAt,omitempty"`

	// LastError is the last archiving or backup error, cleared on success.
	// It is surfaced verbatim: someone who can see "no bucket permission"
	// fixes it, while someone who sees only a false boolean files a ticket.
	// +optional
	LastError string `json:"lastError,omitempty"`
}

// DatabaseStorageStatus is the observed size and fill of a database's
// volumes. Every field is optional: unset is not zero.
type DatabaseStorageStatus struct {
	// DeclaredGiB is the spec's storageGiB the executor applied.
	// +optional
	DeclaredGiB int32 `json:"declaredGiB,omitempty"`

	// GrownGiB is the size storage autogrow raised each volume to, zero
	// until it has grown one. A volume never shrinks, so a later, smaller
	// declaration does not undo it.
	// +optional
	GrownGiB int32 `json:"grownGiB,omitempty"`

	// UsedBytes and CapacityBytes are the fullest instance volume's use and
	// size, from the last fill sample.
	// +optional
	UsedBytes int64 `json:"usedBytes,omitempty"`
	// +optional
	CapacityBytes int64 `json:"capacityBytes,omitempty"`

	// LastGrownAt is when autogrow last raised the volumes. Nil means never.
	// +optional
	LastGrownAt *metav1.Time `json:"lastGrownAt,omitempty"`
}

// ManagedDatabase is a dedicated Postgres.
//
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=mdb,categories=forge
// +kubebuilder:printcolumn:name="Engine",type=string,JSONPath=`.spec.engine`
// +kubebuilder:printcolumn:name="Instances",type=integer,JSONPath=`.spec.instances`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type ManagedDatabase struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ManagedDatabaseSpec   `json:"spec,omitempty"`
	Status ManagedDatabaseStatus `json:"status,omitempty"`
}

// ManagedDatabaseList contains a list of ManagedDatabase.
//
// +kubebuilder:object:root=true
type ManagedDatabaseList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ManagedDatabase `json:"items"`
}
