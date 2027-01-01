package cli

// `forge db backups <env>`: what a restore of a hosted managed database could
// give back, before anyone runs `forge db restore`. It joins two
// control-plane reads:
//
//   - DeployService.GetManagedDatabase, per database: its phase and size, its
//     recent base backups (time, status, kind, size), the next scheduled run
//     and the retention. A newer control plane adds the restorable window and
//     WAL health to it (earliest_restorable_time, wal_archiving_healthy,
//     last_backup_error, effective_retention_days, backup_bytes); they are
//     decoded when present and preferred.
//   - DeployService.GetStatus, once: each database's DeployBackupStatus,
//     which carries the floor of point-in-time recovery and whether WAL is
//     reaching the object store now on every control plane that serves
//     GetManagedDatabase. A window absent from both is reported as unknown,
//     never guessed.
//
// It is a read: nothing is written. An answer with no backups (a free
// claimable database has none; a new one has none until its first completes)
// is a successful answer that says so. forge vendors none of the control
// plane's protos, so the replies are declared here as their protojson shapes.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/topology"
)

const (
	procGetManagedDatabase = "controlplane.v1.DeployService/GetManagedDatabase"

	// dbBackupsSchema names the --json document. A v1 shape: fields are
	// added, never renamed or removed (TestDBBackupsDocumentShape pins it).
	dbBackupsSchema = "forge.db.backups/v1"
)

// The reasons a refusal forge decides itself carries in the document's
// `reason`. A control-plane refusal carries the control plane's instead.
const (
	dbBackupsNoManagedDatabase = "no_managed_database"
	dbBackupsDatabaseNotFound  = "database_not_found"
	dbBackupsNotManaged        = "database_not_managed"
	dbBackupsNotHosted         = "not_hosted"
	dbBackupsNotDeployed       = "not_deployed"
)

// The latest_restorable_basis values.
const (
	// dbRestoreLatestContinuous: WAL is archived continuously, so recovery
	// reaches the moment of the read (less the last few minutes of WAL not
	// yet archived).
	dbRestoreLatestContinuous = "continuous"
	// dbRestoreLatestLastBackup: WAL archiving is not healthy, so the newest
	// completed base backup is the latest moment forge can vouch for.
	dbRestoreLatestLastBackup = "last_backup"
)

// dbBackupsRefusal is a refusal forge decides from the env's render, or a
// control-plane answer it names, with its stable reason.
type dbBackupsRefusal struct {
	reason string
	msg    string
}

func (e dbBackupsRefusal) Error() string { return e.msg }
func (e dbBackupsRefusal) ExitCode() int { return exitWrong }

// dbBackupsCloudFailure is a control-plane call that failed, with its exit
// code. The *cloud.Error stays reachable so the document carries the control
// plane's code and reason (json_error_facts.go).
type dbBackupsCloudFailure struct {
	code int
	msg  string
	err  error
}

func (e dbBackupsCloudFailure) Error() string { return e.msg }
func (e dbBackupsCloudFailure) Unwrap() error { return e.err }
func (e dbBackupsCloudFailure) ExitCode() int { return e.code }

// dbBackupsRender renders the env; a var so a test states the render instead
// of evaluating KCL.
var dbBackupsRender = RenderKCL

// dbBackupsOpen builds the env's control-plane client from its own
// declaration and the credential precedence every hosted read uses. A var so
// a test substitutes a fake control plane.
var dbBackupsOpen = func(env string, e *KCLEntities) (deploytarget.HostedCaller, error) {
	ep, err := cloud.ResolveEndpoint(env, declarationFromEntities(e))
	if err != nil {
		return nil, err
	}
	cred, err := cloud.ResolveCredential("", ep)
	if err != nil {
		return nil, err
	}
	return hostedDeployClient(ep, cred), nil
}

type dbBackupsOptions struct {
	env      string
	database string
	jsonOut  bool
	now      func() time.Time
}

func newDBBackupsCommand() *cobra.Command {
	opts := dbBackupsOptions{now: time.Now}
	cmd := &cobra.Command{
		Use:   "backups <env>",
		Short: "List a hosted managed database's backups and the window a restore can reach",
		Long: `List the base backups of an env's hosted managed databases and the
point-in-time window ` + "`" + Name() + ` db restore` + "`" + ` can reach, as the control plane reports them.

  ` + Name() + ` db backups prod
  ` + Name() + ` db backups prod --database shop
  ` + Name() + ` db backups prod --json

For each database: the recent base backups (when, kind, status, size), the
next scheduled one, the retention, whether WAL archiving is healthy, the
earliest and latest restorable time, and the ` + "`" + Name() + ` db restore` + "`" + ` command that declares
a restore into that window. Then the env's restored copies (made in the
Reliant web app, or by the control plane's RestoreManagedDatabase): each one's
name, source, state, the moment it was restored to and when it expires
unadopted, with the ` + "`" + Name() + ` db restore --adopt` + "`" + ` command that makes a ready one part
of the app. It reads; it changes nothing.

  --database  one managed database; default every one of the env on Reliant
              hosting

A database must be a forge.ManagedDatabase bound to Reliant hosting
(forge.OnHosted), and deployed. A cluster database's backups are
CloudNativePG's (kubectl get backups.postgresql.cnpg.io). A free (claimable)
database has no backups: the answer says so and exits 0, as it does for a new
database whose first backup has not completed yet. A value the control plane
has not observed prints as -.

--json prints one document: ok, exit_code and error like every forge --json
verb, plus schema "` + dbBackupsSchema + `", environment, reason (on a refusal),
databases[{name, phase, message, instances, storage_gib, backups_active,
backups_activity_unknown, retention_days, earliest_restorable_at, latest_restorable_at,
latest_restorable_basis, wal_archiving_healthy, last_backup_error,
last_backup, last_successful_backup_at, next_backup_at, backup_bytes,
backups[{at, kind, status, size_bytes, error}], restore_command}],
skipped[{name, reason, message}], and the env's restored copies (of
--database, when set), newest first: restores[{id, name, source_database,
state, restored_to, restored_to_latest, requested_at, ready_at, expires_at,
latest_expires_at, adopted_at, discarded_at, failure_reason, adopt_command}]
(restores_error when they could not be read). A field is absent when unset.

Exit codes: 0 answered (backups or none); 1 the request is wrong (no such
managed database, one not on Reliant hosting, an env never deployed, a refusal
by the control plane); 2 forge could not look (signed out, the control plane
unreachable or not serving the read).`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if f := cmd.Flags().Lookup("db"); f != nil && f.Changed {
				return fmt.Errorf("%s db backups reads an env's database: name it with --database <name>, not --db (which picks the project database the migration verbs act on)", Name())
			}
			projectDir, err := requireProjectDir(Name() + " db backups")
			if err != nil {
				return err
			}
			opts.env = args[0]
			return runDBBackups(cmd.Context(), cmd.OutOrStdout(), projectDir, opts)
		},
	}
	cmd.Flags().StringVar(&opts.database, "database", "", "One managed database (default: every one of the env on Reliant hosting)")
	cmd.Flags().BoolVar(&opts.jsonOut, "json", false, "Print one JSON document ("+dbBackupsSchema+")")
	return cmd
}

// dbBackupsDocument is the --json document (schema forge.db.backups/v1).
type dbBackupsDocument struct {
	jsonEnvelope
	Schema      string `json:"schema"`
	Environment string `json:"environment"`
	// Reason is the refusal's stable reason: forge's (no_managed_database,
	// database_not_found, database_not_managed, not_hosted, not_deployed)
	// or the control plane's. Absent on success.
	Reason string `json:"reason,omitempty"`
	// Databases are the answers, in the render's order; absent on a refusal.
	Databases []*dbBackupsDatabase `json:"databases,omitempty"`
	// Skipped are the env's databases not listed, and why.
	Skipped []dbBackupsSkipped `json:"skipped,omitempty"`
	// Restores are the env's restored copies (db_backups_restores.go),
	// newest first, of --database when it is set; absent on a control plane
	// that does not list them, or when the read failed (RestoresError).
	Restores []dbBackupsRestore `json:"restores,omitempty"`
	// RestoresError says why the restored copies could not be read; the
	// backups answer stands without them.
	RestoresError string `json:"restores_error,omitempty"`
}

// dbBackupsSkipped is a database of the env the listing leaves out.
type dbBackupsSkipped struct {
	Name string `json:"name"`
	// Reason is not_hosted (not on forge.OnHosted) or not_deployed (the
	// control plane has no such database in the env yet).
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

// dbBackupsDatabase is one managed database's backups. Times are RFC 3339 in
// UTC. UNSET IS NOT ZERO: a value the control plane has not observed is
// absent, never a zero that reads like a measurement.
type dbBackupsDatabase struct {
	Name string `json:"name"`
	// Phase is provisioning, ready, degraded, failed, deleting or unknown.
	Phase string `json:"phase"`
	// Message says why the database is in its phase, when not ready.
	Message    string `json:"message,omitempty"`
	Instances  int    `json:"instances,omitempty"`
	StorageGiB int    `json:"storage_gib,omitempty"`
	// BackupsActive means backup activity was observed. Without evidence,
	// BackupsActivityUnknown distinguishes unknown from known inactive.
	BackupsActive          bool `json:"backups_active"`
	BackupsActivityUnknown bool `json:"backups_activity_unknown,omitempty"`
	RetentionDays          int  `json:"retention_days,omitempty"`
	// EarliestRestorableAt and LatestRestorableAt bound the window
	// `forge db restore --to` can reach; both absent while nothing is
	// restorable or the control plane reports no floor. Latest remains
	// absent when WAL health is unknown.
	EarliestRestorableAt string `json:"earliest_restorable_at,omitempty"`
	LatestRestorableAt   string `json:"latest_restorable_at,omitempty"`
	// LatestRestorableBasis says what LatestRestorableAt is: continuous
	// (the moment of the read: WAL is archived continuously) or last_backup
	// (WAL archiving is not healthy: the newest completed base backup).
	LatestRestorableBasis string `json:"latest_restorable_basis,omitempty"`
	// WALArchivingHealthy is whether WAL is reaching the object store now;
	// absent when the control plane reports no backup state. False is the
	// silent failure: writes since the last archived WAL cannot be
	// recovered.
	WALArchivingHealthy *bool `json:"wal_archiving_healthy,omitempty"`
	// LastBackupError is the last archiving or backup error, verbatim.
	LastBackupError string `json:"last_backup_error,omitempty"`
	// LastBackup is the newest base backup, whatever its outcome.
	LastBackup *dbBackupEntry `json:"last_backup,omitempty"`
	// LastSuccessfulBackupAt is when the newest base backup completed.
	LastSuccessfulBackupAt string `json:"last_successful_backup_at,omitempty"`
	NextBackupAt           string `json:"next_backup_at,omitempty"`
	// BackupBytes is what the database's backups store, when metered.
	BackupBytes int64 `json:"backup_bytes,omitempty"`
	// Backups are the recent base backups, newest first; [] when none.
	Backups []dbBackupEntry `json:"backups"`
	// RestoreCommand declares a restore into the window, <time> standing
	// for the moment; absent while nothing is restorable.
	RestoreCommand string `json:"restore_command,omitempty"`
}

// dbBackupEntry is one base backup.
type dbBackupEntry struct {
	At string `json:"at,omitempty"`
	// Kind is scheduled, first or manual; absent when not reported.
	Kind string `json:"kind,omitempty"`
	// Status is running, completed, failed or unknown.
	Status string `json:"status"`
	// SizeBytes is absent when not reported (a running or failed backup).
	SizeBytes int64 `json:"size_bytes,omitempty"`
	// Error is why it failed, verbatim from the backup tool.
	Error string `json:"error,omitempty"`
}

// wireManagedDatabase is controlplane.v1.ManagedDatabase, the fields read.
// The C-1 fields (the window, WAL health, the effective retention, the
// metered bytes) are absent from an older control plane.
type wireManagedDatabase struct {
	Name                string                `json:"name"`
	Phase               string                `json:"phase,omitempty"`
	Message             string                `json:"message,omitempty"`
	StorageGibBound     int                   `json:"storageGibBound,omitempty"`
	Instances           int                   `json:"instances,omitempty"`
	NextBackupAt        *time.Time            `json:"nextBackupAt,omitempty"`
	BackupRetentionDays int                   `json:"backupRetentionDays,omitempty"`
	LastBackup          *wireManagedDBBackup  `json:"lastBackup,omitempty"`
	RecentBackups       []wireManagedDBBackup `json:"recentBackups,omitempty"`

	EarliestRestorableTime *time.Time `json:"earliestRestorableTime,omitempty"`
	WALArchivingHealthy    *bool      `json:"walArchivingHealthy,omitempty"`
	LastBackupError        string     `json:"lastBackupError,omitempty"`
	EffectiveRetentionDays int        `json:"effectiveRetentionDays,omitempty"`
	BackupBytes            wireInt64  `json:"backupBytes,omitempty"`
}

type wireManagedDBBackup struct {
	At        *time.Time `json:"at,omitempty"`
	Status    string     `json:"status,omitempty"`
	SizeBytes wireInt64  `json:"sizeBytes,omitempty"`
	Kind      string     `json:"kind,omitempty"`
	Error     string     `json:"error,omitempty"`
}

func runDBBackups(ctx context.Context, out io.Writer, projectDir string, opts dbBackupsOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.now == nil {
		opts.now = time.Now
	}
	dbs, skipped, rs, err := readDBBackups(ctx, projectDir, opts)
	if opts.jsonOut {
		doc := dbBackupsDocument{Schema: dbBackupsSchema, Environment: opts.env, Databases: dbs, Skipped: skipped,
			Restores: rs.restores, RestoresError: rs.err}
		doc.stamp(err)
		doc.Reason = dbBackupsReason(err)
		if werr := writeJSONDocument(out, doc); werr != nil {
			return werr
		}
		return err
	}
	if err != nil {
		return err
	}
	writeDBBackups(out, opts.env, dbs, skipped, opts.now())
	writeDBBackupsRestores(out, rs.restores, rs.err, opts.now())
	return nil
}

// dbBackupsRestoresRead is the restored copies' read: what it listed, or why
// it could not.
type dbBackupsRestoresRead struct {
	restores []dbBackupsRestore
	err      string
}

// readDBBackups selects the env's hosted databases from its render and reads
// each one's backups, and the env's restored copies, from the control plane.
func readDBBackups(ctx context.Context, projectDir string, opts dbBackupsOptions) ([]*dbBackupsDatabase, []dbBackupsSkipped, dbBackupsRestoresRead, error) {
	dbs, skipped, r, err := readDBBackupsOnly(ctx, projectDir, opts)
	if err != nil {
		return nil, nil, dbBackupsRestoresRead{}, err
	}
	var rs dbBackupsRestoresRead
	restores, _, rerr := r.readRestores(ctx, opts.database)
	if rerr != nil {
		rs.err = rerr.Error()
	} else {
		rs.restores = restores
	}
	return dbs, skipped, rs, nil
}

func readDBBackupsOnly(ctx context.Context, projectDir string, opts dbBackupsOptions) ([]*dbBackupsDatabase, []dbBackupsSkipped, *hostedDBBackups, error) {
	env := opts.env
	if env == "" || strings.ContainsAny(env, `/\`) || strings.HasPrefix(env, ".") {
		return nil, nil, nil, exitCodeError{code: exitWrong, msg: fmt.Sprintf("%q is not an env name", env)}
	}
	e, err := dbBackupsRender(ctx, projectDir, env)
	if err != nil {
		return nil, nil, nil, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("read deploy/kcl/%s/: %v", env, err)}
	}
	sel, skipped, err := selectBackupsDatabases(e, env, opts.database)
	if err != nil {
		return nil, nil, nil, err
	}
	r, err := openHostedDBBackups(ctx, env, e)
	if err != nil {
		return nil, nil, nil, err
	}
	several := len(e.Databases) > 1
	var dbs []*dbBackupsDatabase
	for _, d := range sel {
		db, err := r.read(ctx, d.Name, opts.now())
		var notDeployed dbBackupsRefusal
		if errors.As(err, &notDeployed) && notDeployed.reason == dbBackupsNotDeployed && len(sel) > 1 {
			// Listing several: one declared since the last deploy is named,
			// not fatal to the others.
			skipped = append(skipped, dbBackupsSkipped{Name: d.Name, Reason: notDeployed.reason, Message: notDeployed.msg})
			continue
		}
		if err != nil {
			return nil, nil, nil, err
		}
		if db.LatestRestorableAt != "" {
			db.RestoreCommand = dbRestoreCommand(env, db.Name, several)
		}
		dbs = append(dbs, db)
	}
	if len(dbs) == 0 {
		return nil, nil, nil, dbBackupsRefusal{reason: dbBackupsNotDeployed, msg: fmt.Sprintf("env %s has none of its managed databases on its control plane yet: deploy it first (%s env deploy %s)", env, Name(), env)}
	}
	return dbs, skipped, r, nil
}

// selectBackupsDatabases picks the databases: --database, or every managed
// database of the env on Reliant hosting (the others are skipped, named).
func selectBackupsDatabases(e *KCLEntities, env, name string) ([]DatabaseEntity, []dbBackupsSkipped, error) {
	var dbs []DatabaseEntity
	var external []ExternalDatabaseEntity
	if e != nil {
		dbs, external = e.Databases, e.ExternalDatabases
	}
	if name != "" {
		i := slices.IndexFunc(dbs, func(d DatabaseEntity) bool { return d.Name == name })
		if i < 0 {
			if slices.ContainsFunc(external, func(x ExternalDatabaseEntity) bool { return x.Name == name }) {
				return nil, nil, dbBackupsRefusal{reason: dbBackupsNotManaged, msg: fmt.Sprintf("database %s in %s is a forge.ExternalDatabase: forge does not run it, so its backups are its operator's (Cloud SQL, RDS, your own), not Reliant hosting's", name, env)}
			}
			names := make([]string, 0, len(dbs))
			for _, d := range dbs {
				names = append(names, d.Name)
			}
			slices.Sort(names)
			declares := "no forge.ManagedDatabase"
			if len(names) > 0 {
				declares = strings.Join(names, ", ")
			}
			return nil, nil, dbBackupsRefusal{reason: dbBackupsDatabaseNotFound, msg: fmt.Sprintf("env %s declares no managed database %q; it declares %s", env, name, declares)}
		}
		if !dbs[i].Hosted() {
			return nil, nil, dbBackupsRefusal{reason: dbBackupsNotHosted, msg: notHostedMessage(dbs[i], env)}
		}
		return []DatabaseEntity{dbs[i]}, nil, nil
	}
	if len(dbs) == 0 {
		return nil, nil, dbBackupsRefusal{reason: dbBackupsNoManagedDatabase, msg: fmt.Sprintf("env %s declares no managed database (forge.ManagedDatabase): there are no backups to list", env)}
	}
	var hosted []DatabaseEntity
	var skipped []dbBackupsSkipped
	for _, d := range dbs {
		if d.Hosted() {
			hosted = append(hosted, d)
		} else {
			skipped = append(skipped, dbBackupsSkipped{Name: d.Name, Reason: dbBackupsNotHosted, Message: notHostedMessage(d, env)})
		}
	}
	if len(hosted) == 0 {
		msgs := make([]string, len(skipped))
		for i, s := range skipped {
			msgs[i] = s.Message
		}
		return nil, nil, dbBackupsRefusal{reason: dbBackupsNotHosted, msg: strings.Join(msgs, "\n")}
	}
	return hosted, skipped, nil
}

func notHostedMessage(d DatabaseEntity, env string) string {
	where := d.Runtime
	if where == "" {
		where = "a runtime forge does not host"
	}
	msg := fmt.Sprintf("database %s in %s runs %s, not on Reliant hosting (forge.OnHosted): backups are listed for hosted databases", d.Name, env, where)
	if d.Runtime == RuntimeCluster {
		ns := d.Namespace
		if ns == "" {
			ns = "<namespace>"
		}
		msg += fmt.Sprintf("; on a cluster you run, read CloudNativePG's: kubectl get backups.postgresql.cnpg.io -n %s", ns)
	}
	return msg
}

// hostedDBBackups reads hosted databases' backups from one env's control
// plane: GetStatus once (the backup status of every database), then
// GetManagedDatabase per database. Shared with `forge db restore`, which
// reads the source's window from it.
type hostedDBBackups struct {
	client  deploytarget.HostedCaller
	project string
	env     string
	status  deploytarget.HostedEnvStatus
}

// openHostedDBBackups resolves env's control plane and reads its status.
func openHostedDBBackups(ctx context.Context, env string, e *KCLEntities) (*hostedDBBackups, error) {
	client, err := dbBackupsOpen(env, e)
	if err != nil {
		return nil, dbBackupsCloudFailure{code: exitUndetermined, msg: fmt.Sprintf("env %s: cannot reach its control plane: %v", env, err), err: err}
	}
	r := &hostedDBBackups{client: client, project: hostedProjectName(), env: env}
	r.status, err = deploytarget.ReadHostedStatus(ctx, client, r.project, env)
	if errors.Is(err, deploytarget.ErrHostedEnvironmentNotFound) {
		return nil, dbBackupsRefusal{reason: dbBackupsNotDeployed, msg: fmt.Sprintf("env %s does not exist on its control plane yet: nothing has been deployed to it, so it has no backups (%s env deploy %s)", env, Name(), env)}
	}
	if err != nil {
		return nil, dbBackupsCallError(err, "GetStatus")
	}
	return r, nil
}

// read reads one database. A NotFound for a database the env declares is
// not_deployed: the control plane has not been given it yet.
func (r *hostedDBBackups) read(ctx context.Context, name string, now time.Time) (*dbBackupsDatabase, error) {
	var w struct {
		Database wireManagedDatabase `json:"database"`
	}
	req := map[string]any{"project": r.project, "environment": r.env, "database": name}
	if err := r.client.Call(ctx, procGetManagedDatabase, req, &w); err != nil {
		var ce *cloud.Error
		if errors.As(err, &ce) && ce.Code == cloud.CodeNotFound && ce.Reason == "" {
			return nil, dbBackupsRefusal{reason: dbBackupsNotDeployed, msg: fmt.Sprintf("database %s is not on %s's control plane yet (%s): deploy the env that declares it (%s env deploy %s)", name, r.env, ce.Message, Name(), r.env)}
		}
		return nil, dbBackupsCallError(err, "GetManagedDatabase")
	}
	var bk *topology.Backup
	for _, ws := range r.status.Workloads {
		if ws.Name == name && ws.Tier == string(deploytarget.HostedTierDatabase) {
			bk = ws.Backup
		}
	}
	db := dbBackupsOf(w.Database, bk, now)
	if db.Name == "" {
		db.Name = name
	}
	return db, nil
}

// dbBackupsCallError maps a failed control-plane read onto the exit table:
// 1 when the request is wrong (not found, invalid, refused), 2 when forge
// could not look (unreachable, signed out, unavailable, not served).
func dbBackupsCallError(err error, rpc string) error {
	if errors.Is(err, cloud.ErrHostedProjectUnavailable) {
		return dbBackupsCloudFailure{code: exitWrong, msg: err.Error(), err: err}
	}
	if rpcUnserved(err) {
		return dbBackupsCloudFailure{code: exitUndetermined, msg: fmt.Sprintf("the control plane does not serve DeployService/%s: it is older than %s db backups needs, or does not read managed databases", rpc, Name()), err: err}
	}
	var ce *cloud.Error
	if !errors.As(err, &ce) {
		return dbBackupsCloudFailure{code: exitUndetermined, msg: fmt.Sprintf("the control plane could not be reached: %v", err), err: err}
	}
	msg := ce.Message
	if _, missingScope := ce.MissingScope(); msg == "" || ce.Unauthenticated() || ce.Code == cloud.CodeUnauthenticated || missingScope {
		msg = ce.Error()
	}
	code := exitUndetermined
	switch ce.Code {
	case cloud.CodeInvalidArgument, cloud.CodePermissionDenied, cloud.CodeNotFound, "out_of_range", "already_exists":
		code = exitWrong
	}
	return dbBackupsCloudFailure{code: code, msg: msg, err: err}
}

// dbBackupsReason is the document's reason: forge's own, or the control
// plane's.
func dbBackupsReason(err error) string {
	var r dbBackupsRefusal
	if errors.As(err, &r) {
		return r.reason
	}
	return errorFactsOf(err).ErrorReason
}

// dbBackupsOf joins GetManagedDatabase's answer with the database's
// DeployBackupStatus from GetStatus (nil when it reports none). The window
// and WAL health GetManagedDatabase carries itself (a newer control plane)
// win. now is the moment of the read: the window's top end while WAL
// archives continuously.
func dbBackupsOf(w wireManagedDatabase, bk *topology.Backup, now time.Time) *dbBackupsDatabase {
	db := &dbBackupsDatabase{
		Name:          w.Name,
		Phase:         wireEnumName(w.Phase, "MANAGED_DATABASE_PHASE_"),
		Message:       w.Message,
		Instances:     w.Instances,
		StorageGiB:    w.StorageGibBound,
		RetentionDays: w.BackupRetentionDays,
		NextBackupAt:  wireTimeOrEmpty(w.NextBackupAt),
		BackupBytes:   w.BackupBytes.Int64(),
		Backups:       []dbBackupEntry{},
	}
	if w.EffectiveRetentionDays > 0 {
		db.RetentionDays = w.EffectiveRetentionDays
	}
	// Partial responses may omit the schedule: backup history or observed
	// WAL state also demonstrates activity. Absence of evidence is unknown,
	// not proof that this is a free claimable database without backups.
	db.BackupsActive = db.RetentionDays > 0 || w.NextBackupAt != nil ||
		w.LastBackup != nil || len(w.RecentBackups) > 0 || bk != nil ||
		w.WALArchivingHealthy != nil || w.EarliestRestorableTime != nil ||
		w.LastBackupError != "" || db.BackupBytes > 0
	db.BackupsActivityUnknown = !db.BackupsActive
	for _, b := range w.RecentBackups {
		db.Backups = append(db.Backups, dbBackupEntryOf(b))
	}
	// Newest first, whatever order the reply came in (RFC 3339 in UTC sorts
	// as text).
	slices.SortStableFunc(db.Backups, func(a, b dbBackupEntry) int { return strings.Compare(b.At, a.At) })
	switch {
	case w.LastBackup != nil:
		last := dbBackupEntryOf(*w.LastBackup)
		db.LastBackup = &last
	case len(db.Backups) > 0:
		last := db.Backups[0]
		db.LastBackup = &last
	}
	var earliest string
	if bk != nil {
		earliest = bk.EarliestRestorableTime
		db.LastSuccessfulBackupAt = bk.LastSuccessfulBackup
		db.LastBackupError = bk.LastError
		healthy := bk.WALArchivingHealthy
		db.WALArchivingHealthy = &healthy
	}
	if w.EarliestRestorableTime != nil {
		earliest = wireTimeOrEmpty(w.EarliestRestorableTime)
	}
	if w.WALArchivingHealthy != nil {
		db.WALArchivingHealthy = w.WALArchivingHealthy
	}
	if w.LastBackupError != "" {
		db.LastBackupError = w.LastBackupError
	}
	// The reads are separate: status may lag behind the completed backup
	// history. Compare instants rather than preferring a nonempty status.
	lastSuccessful, _ := time.Parse(time.RFC3339, db.LastSuccessfulBackupAt)
	completed := append([]dbBackupEntry{}, db.Backups...)
	if db.LastBackup != nil {
		completed = append(completed, *db.LastBackup)
	}
	for _, b := range completed {
		if at, err := time.Parse(time.RFC3339, b.At); err == nil && b.Status == "completed" && at.After(lastSuccessful) {
			lastSuccessful = at
			db.LastSuccessfulBackupAt = b.At
		}
	}
	// A window needs a valid floor and a completed base backup. Publish
	// neither bound unless the reported backup/WAL state reaches that floor.
	floor, floorErr := time.Parse(time.RFC3339, earliest)
	if floorErr == nil && !lastSuccessful.IsZero() {
		if db.WALArchivingHealthy == nil {
			// The floor is observed, but no WAL observation establishes a cap.
			db.EarliestRestorableAt = earliest
			return db
		}
		latest, basis := lastSuccessful, dbRestoreLatestLastBackup
		if *db.WALArchivingHealthy {
			latest, basis = now.UTC().Truncate(time.Second), dbRestoreLatestContinuous
		}
		if !latest.Before(floor) {
			db.EarliestRestorableAt = earliest
			db.LatestRestorableAt = latest.UTC().Format(time.RFC3339)
			db.LatestRestorableBasis = basis
		}
	}
	return db
}

func dbBackupEntryOf(b wireManagedDBBackup) dbBackupEntry {
	kind := wireEnumName(b.Kind, "MANAGED_DATABASE_BACKUP_KIND_")
	if kind == "unknown" {
		kind = ""
	}
	return dbBackupEntry{
		At:        wireTimeOrEmpty(b.At),
		Kind:      kind,
		Status:    wireEnumName(b.Status, "MANAGED_DATABASE_BACKUP_STATUS_"),
		SizeBytes: b.SizeBytes.Int64(),
		Error:     b.Error,
	}
}

// dbRestoreCommand is the `forge db restore` that declares a restore into the
// window; --database only when the env has several, as restore's default
// picks the only one.
func dbRestoreCommand(env, name string, several bool) string {
	cmd := fmt.Sprintf("%s db restore %s --to <time>", Name(), env)
	if several {
		cmd += " --database " + name
	}
	return cmd
}

// wireEnumName is a protojson enum value name in forge's lower-case
// vocabulary: the prefix dropped, UNSPECIFIED (or unset) as "unknown".
func wireEnumName(v, prefix string) string {
	s := strings.ToLower(strings.TrimPrefix(v, prefix))
	if s == "" || s == "unspecified" {
		return "unknown"
	}
	return s
}

// wireTimeOrEmpty is an optional protojson timestamp as RFC 3339 in UTC, ""
// when unset.
func wireTimeOrEmpty(t *time.Time) string {
	if t == nil {
		return ""
	}
	return rfc3339OrEmpty(*t)
}

// dbBackupsDash is how an unset value prints: unset is not zero.
const dbBackupsDash = "-"

// writeDBBackups prints the answer for a person, one block per database.
func writeDBBackups(out io.Writer, env string, dbs []*dbBackupsDatabase, skipped []dbBackupsSkipped, now time.Time) {
	for i, db := range dbs {
		if i > 0 {
			fmt.Fprintln(out)
		}
		writeDBBackupsBlock(out, env, db, now)
	}
	for _, s := range skipped {
		fmt.Fprintf(out, "\nnot listed: %s\n", s.Message)
	}
}

func writeDBBackupsBlock(out io.Writer, env string, db *dbBackupsDatabase, now time.Time) {
	head := fmt.Sprintf("%s (%s)  %s", db.Name, env, db.Phase)
	if db.Instances > 0 {
		head += fmt.Sprintf(" · %d instance", db.Instances)
		if db.Instances > 1 {
			head += "s"
		}
	}
	if db.StorageGiB > 0 {
		head += fmt.Sprintf(" · %d GiB", db.StorageGiB)
	}
	if db.Message != "" {
		head += " (" + db.Message + ")"
	}
	fmt.Fprintln(out, head)

	wal := "WAL archiving " + dbBackupsDash
	if h := db.WALArchivingHealthy; h != nil {
		wal = "WAL archiving ok"
		if !*h {
			wal = "WAL archiving NOT ARCHIVING: writes since the last archived WAL cannot be recovered"
		}
	}
	switch {
	case db.BackupsActivityUnknown:
		fmt.Fprintln(out, "  restorable   -: the control plane reports no backup activity state (a free claimable database has none)")
	case !db.BackupsActive:
		fmt.Fprintln(out, "  restorable   nothing: backups are not active for this database (a free claimable database has none)")
	case db.EarliestRestorableAt != "":
		since := humanTime(db.EarliestRestorableAt)
		reach := ""
		if t, err := time.Parse(time.RFC3339, db.EarliestRestorableAt); err == nil && db.RetentionDays > 0 {
			reach = fmt.Sprintf(" (%dd of %dd retention)", int(now.Sub(t)/(24*time.Hour)), db.RetentionDays)
		}
		to := "unknown (no WAL health observation)"
		if db.LatestRestorableBasis == dbRestoreLatestContinuous {
			to = "now"
		}
		if db.LatestRestorableBasis == dbRestoreLatestLastBackup {
			to = humanTime(db.LatestRestorableAt) + ", the newest completed base backup"
		}
		fmt.Fprintf(out, "  restorable   any point from %s to %s%s   %s\n", since, to, reach, wal)
	case db.LastSuccessfulBackupAt == "":
		fmt.Fprintf(out, "  restorable   nothing yet: no base backup has completed (a new database's first runs once it is up)   %s\n", wal)
	default:
		fmt.Fprintf(out, "  restorable   %s: the control plane reports no earliest restorable time   %s\n", dbBackupsDash, wal)
	}
	if db.LastBackupError != "" {
		fmt.Fprintf(out, "  last error   %s\n", db.LastBackupError)
	}
	if db.BackupsActive {
		last := dbBackupsDash
		if b := db.LastBackup; b != nil {
			last = fmt.Sprintf("%s (%s, %s", humanTime(b.At), dashIfEmpty(b.Kind), b.Status)
			if b.SizeBytes > 0 {
				last += ", " + dbBackupSize(b.SizeBytes)
			}
			last += ")"
		}
		next := dbBackupsDash
		if db.NextBackupAt != "" {
			next = humanTime(db.NextBackupAt)
		}
		fmt.Fprintf(out, "  last backup  %s   next %s\n", last, next)
		fmt.Fprintf(out, "  retention    %d days\n", db.RetentionDays)
	}
	if db.BackupBytes > 0 {
		fmt.Fprintf(out, "  backups      %s stored\n", dbBackupSize(db.BackupBytes))
	}
	if len(db.Backups) > 0 {
		fmt.Fprintln(out, "  history")
		tw := tabwriter.NewWriter(out, 0, 0, 3, ' ', 0)
		fmt.Fprintln(tw, "    AT\tKIND\tSTATUS\tSIZE\tERROR")
		for _, b := range db.Backups {
			size := dbBackupsDash
			if b.SizeBytes > 0 {
				size = dbBackupSize(b.SizeBytes)
			}
			fmt.Fprintf(tw, "    %s\t%s\t%s\t%s\t%s\n", humanTime(b.At), dashIfEmpty(b.Kind), b.Status, size, dashIfEmpty(b.Error))
		}
		_ = tw.Flush()
	}
	if db.RestoreCommand != "" {
		fmt.Fprintf(out, "  restore      %s\n", db.RestoreCommand)
		fmt.Fprintf(out, "               <time>: RFC 3339, from %s to %s; declares a NEW database beside %s, never touching it\n",
			db.EarliestRestorableAt, db.LatestRestorableAt, db.Name)
	}
}

// humanTime renders an RFC 3339 time as "2006-01-02 15:04 UTC", "-" when
// unset.
func humanTime(s string) string {
	if s == "" {
		return dbBackupsDash
	}
	return wireTime(s)
}

// dbBackupSize renders a size in bytes.
func dbBackupSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 4; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTP"[exp])
}
