package cli

// `forge db query <env> "<sql>"` runs one read-only statement against an
// environment's app database and prints the rows.
//
// The env is a required positional argument, dev included: a query names the
// database it reads, so there is no implicit default (owner decision D3).
//
// Execution is forge/pkg/dbquery's, the same core the control plane runs for a
// hosted env: a READ ONLY transaction with statement, lock and idle timeouts,
// one statement over the extended protocol, row/cell/response caps, and a
// lexical guard in front for readable refusals. This file only chooses the
// connection (the transport) and renders the result.
//
// Transports, by where the workload's database lives:
//
//	OnHost / OnCompose   direct: the workload's resolved DATABASE_URL, exactly
//	                     what `forge env exec` would hand the process
//	OnCluster            a port-forward to the CNPG Cluster, as the read-only
//	                     forge_ro role, on a scratch env (db_query_cluster.go)
//	OnHosted             the control plane's AppDatabaseService.QueryDatabase,
//	                     which runs the same core inside the platform as
//	                     forge_ro and audits the call (db_query_cloud.go)
//	ExternalDatabase     a port-forward to the Service in front of a database
//	                     forge does not run, as the role it declares, on any
//	                     env: declaring it is the opt-in (db_query_cluster.go).
//	                     With query_via = "control_plane" it is the control
//	                     plane's call instead, as for OnHosted
//	--addr host:port     the user's own route (a VPN, a kubectl port-forward, a
//	                     bastion): forge dials that address and nothing else,
//	                     for any database it cannot route to itself. Not for a
//	                     hosted env: the control plane executes those
//	                     (db_query_addr.go)
//
// Policy is the env's forge.DataAccess db_query: open (a local or ephemeral
// env's default), audited (any other env's default: the query needs
// --confirm-env <env> and a --reason, so nobody reads a real database by
// mistyping an env name) or deny. For a hosted env the control plane enforces
// it from the env's RECORDED shape and forge only passes the confirmation on;
// for the other transports this checkout's declaration is the rule.

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/pkg/dbgrants"
	"github.com/reliant-labs/forge/pkg/dbquery"
	"github.com/reliant-labs/forge/pkg/release"
)

// dbQuerySchema names the JSON document's shape.
const dbQuerySchema = "forge.db.query/v1"

// maxDBQueryReason bounds --reason, as the control plane does.
const maxDBQueryReason = 500

type dbQueryOptions struct {
	env      string
	sql      string
	file     string
	workload string
	// workloadSet is whether --workload was given: without it, a query of an
	// env whose database is external needs no workload at all.
	workloadSet bool
	database    string
	maxRows     int
	timeout     time.Duration
	format      string
	jsonOut     bool
	confirmEnv  string
	reason      string
	addr        string
	sslmode     string
	// allowWritableRole lets a real env be read as a role that can do more
	// than read (checkDBQueryRole).
	allowWritableRole bool
	// member is --member: which data_access.component member to query as.
	member string
	// appRole reads a direct-transport env as the app's own role instead of
	// switching to the read-only role (readAsReadOnlyRole).
	appRole bool
	// progress is where a transport says what it is waiting on (stderr): a
	// hosted database that is waking up. Nil says nothing.
	progress io.Writer
}

func newDBQueryCommand() *cobra.Command {
	var o dbQueryOptions
	cmd := &cobra.Command{
		Use:   `query <env> ["<sql>" | -f FILE]`,
		Short: "Run one read-only SQL statement against an environment's app database",
		Long: `Run one read-only statement against an environment's app database and print
the rows. The env is required, dev included.

Every query runs in a READ ONLY transaction with a statement timeout, as one
statement, under row and size caps. Writes, nextval() and a second statement
are refused: by a lexical guard first (so the message is readable), and by
Postgres itself regardless.

The connection follows the workload (` + "`--workload`" + `, default "api"):
  OnHost / OnCompose  its resolved DATABASE_URL, the same value
                      ` + "`" + Name() + ` env exec` + "`" + ` gives the process
                      — on a local env, switched to the read-only forge_ro
                      role once its grants are applied, so forge:secret
                      columns stay hidden in dev too (--app-role keeps the
                      app's own role)
  OnCluster           a port-forward with your kube context to the env's
                      ManagedDatabase (` + "`--database`" + ` when it has several), as
                      the read-only forge_ro role; scratch envs only
                      (lifecycle local or ephemeral)
  OnHosted            the control plane runs it inside the platform
                      (AppDatabaseService.QueryDatabase), as forge_ro, and
                      records it in the audit log and the activity feed
  forge.ExternalDatabase  a database forge does not run (Cloud SQL, RDS, one
                      behind a pooler), declared on the env with the Service
                      in front of it and the role and Secret to sign in with:
                      a port-forward to that Service with your kube context.
                      Reachable on a real env too (declaring it is the
                      opt-in); --database <name> picks it, no --workload
                      needed. One that declares query_via = "control_plane"
                      is queried by the env's control plane instead, as for
                      OnHosted: it checks the db:query grant, --confirm-env
                      and --reason and keeps the audit log, and you need no
                      kube access. forge never falls back to the port-forward
Where forge reads a real env itself (no server query route), one line on stderr
says so: the grant is not checked there and the audit record is local.

An env with data_access.component = forge.QueryComponent {} runs its cluster
and external databases' queries in that component, which holds their
credentials: forge reads no Secret and opens no port-forward. With a
control_plane, forge asks the control plane, which does not call the component
yet. Without one, forge mints a ten-minute
token for your member ServiceAccount and reaches it through the Kubernetes API
server; --member picks the member when you are more than one.

A ManagedDatabase of a real (not scratch) cluster env with no component is not
reachable from forge (exit 2), unless you bring your own route: --addr.

--addr <host:port> dials that address directly instead of any transport above,
for a database forge cannot route to itself. The route (a VPN, a kubectl
port-forward, a bastion) is yours; forge builds none. Credentials and policy are
the transport's own: a cluster database's read-only forge_ro role is read from
its Secret through your kube context, an OnHost / OnCompose workload keeps its
DATABASE_URL with the host and port replaced. TLS is sslmode=verify-full against
the cluster CA (<database>-ca) with server name <database>-rw.<namespace>.svc, a
name CloudNativePG's certificate carries, so it verifies through a tunnel to
localhost; --sslmode require|disable overrides it. A hosted env, and an external
database with query_via = "control_plane", refuse --addr: the control plane
executes their queries.

The env's data_access policy (forge.DataAccess) decides who may query:
open (the default of a local or ephemeral env), audited (the default of any
other env: pass --confirm-env <env> and a --reason) or deny. A hosted env is
judged by the control plane from the policy its deployed release recorded, and
an audited one is open to people only (and to a db:query grant). A hosted
database the platform put to sleep (scale-to-zero) is woken by the query:
forge says so on stderr and retries for up to 90s while it wakes.

A real env (lifecycle neither local nor ephemeral) is read only as a role that
cannot write: forge asks the server what the role it signed in as can do, and
refuses one with a write grant, an owned relation, a sequence it may advance,
a SECURITY DEFINER function it may execute, CREATE on a schema or the
database, a role attribute or a predefined role such as pg_signal_backend. forge_ro and a SELECT-only
ExternalDatabase username pass; a workload's own DATABASE_URL does not.
--allow-writable-role reads as such a role anyway.

Every query forge runs itself is recorded: who, the env, the reason, the
statement, its sha256, the outcome and the row count, as one line appended to
.forge/audit/<env>.jsonl, one structured log line on stderr, and the record's
id in the connection's application_name. A hosted env's query is recorded by
the control plane instead. A record that cannot be written withholds the rows.

Output: a table, or --format json|csv. --json is --format json; the document
carries ok, exit_code and error like every other forge --json verb, plus
schema "` + dbQuerySchema + `", scope, columns[{name,pg_type}], rows, row_count,
truncated, truncated_by, cells_truncated, duration_ms, bytes and audit{id,
sql_sha256}: a hosted query's adds replica, a local one's record (the file).
The table's footer says when a cap cut the result; csv keeps stdout pure and
says it on stderr.

Exit codes: 0 rows returned; 1 the statement or the request is wrong (refused
by the guard or the read-only transaction, a SQL error, a permission error, a
policy refusal); 2 forge could not look (no database reachable, timeout,
connection lost).

  ` + Name() + ` db query dev "select count(*) from jobs where crew_id is null"
  ` + Name() + ` db query dev -f report.sql --format csv > report.csv
  ` + Name() + ` db query staging "select * from jobs limit 5" --confirm-env staging --reason "ISS-7f3a"
  kubectl -n app-prod port-forward svc/ledger-rw 5432:5432 &
  ` + Name() + ` db query prod "select 1" --addr localhost:5432 --confirm-env prod --reason "ISS-7f3a"
  ` + Name() + ` db query prod "select count(*) from chats" --database reliant --confirm-env prod --reason "ISS-7f3a"`,
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || len(args) > 2 {
				return fmt.Errorf("use: %s db query <env> \"<sql>\" | -f FILE", Name())
			}
			return nil
		},
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if f := cmd.Flags().Lookup("db"); f != nil && f.Changed {
				return fmt.Errorf("forge db query reads an env's database: name it with --database <name>, not --db (which picks the project database the migration verbs act on)")
			}
			o.env = args[0]
			o.workloadSet = cmd.Flags().Changed("workload")
			if len(args) == 2 {
				o.sql = args[1]
			}
			if o.jsonOut {
				o.format = "json"
			}
			return runDBQuery(cmd.Context(), cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr(), o)
		},
	}
	cmd.Flags().StringVarP(&o.file, "file", "f", "", "Read the statement from FILE (- for stdin)")
	cmd.Flags().StringVar(&o.workload, "workload", "api", "Workload whose database to query")
	cmd.Flags().StringVar(&o.database, "database", "", "ManagedDatabase or ExternalDatabase to query, when a cluster env declares several")
	cmd.Flags().IntVar(&o.maxRows, "max-rows", dbquery.DefaultMaxRows, fmt.Sprintf("Row cap (at most %d)", dbquery.MaxRowsLimit))
	cmd.Flags().DurationVar(&o.timeout, "timeout", dbquery.DefaultTimeout, fmt.Sprintf("Statement timeout (at most %s)", dbquery.MaxTimeout))
	cmd.Flags().StringVar(&o.format, "format", "table", "Output format: table, json or csv")
	cmd.Flags().BoolVar(&o.jsonOut, "json", false, "Same as --format json")
	cmd.Flags().StringVar(&o.confirmEnv, "confirm-env", "", "Required on a real env: the env name again")
	cmd.Flags().StringVar(&o.reason, "reason", "", "Required on a real env: why you are reading it (at most 500 characters)")
	cmd.Flags().StringVar(&o.addr, "addr", "", "Dial host:port directly (your VPN, kubectl port-forward or bastion) instead of forge's own transport; not for a hosted env")
	cmd.Flags().StringVar(&o.sslmode, "sslmode", "", "With --addr on a cluster database: verify-full (default, against the cluster CA), require or disable")
	cmd.Flags().StringVar(&o.member, "member", "", "query as this data_access.component member (default: the one the cluster says you are)")
	cmd.Flags().BoolVar(&o.appRole, "app-role", false, "On a local env reached by the workload's DATABASE_URL, read as the app's own role instead of switching to "+dbgrants.RoleName+" (forge:secret columns become readable)")
	cmd.Flags().BoolVar(&o.allowWritableRole, "allow-writable-role", false, "On a real env, read as a role that can do more than read (still in a READ ONLY transaction; the audit record says so)")
	return cmd
}

// dbQueryScope says what the query ran against.
type dbQueryScope struct {
	Env       string `json:"env"`
	Transport string `json:"transport"`
	Workload  string `json:"workload"`
	Database  string `json:"database,omitempty"`
	// Policy is the declared db_query policy forge applied. Absent on the
	// control-plane transport, which applies the env's recorded one.
	Policy string `json:"policy,omitempty"`
}

// dbQueryDocument is the --format json document.
type dbQueryDocument struct {
	jsonEnvelope
	Schema string        `json:"schema"`
	Scope  *dbQueryScope `json:"scope,omitempty"`
	// Reason is dbquery's machine-readable refusal subcode, when there is one.
	Reason string `json:"reason,omitempty"`
	// Release is the release live in the env when the query ran; absent when
	// nothing was promoted yet or the ledger could not be read.
	Release *liveRelease `json:"release,omitempty"`
	// Audit is what the control plane recorded about a hosted query.
	Audit *dbQueryAudit `json:"audit,omitempty"`
	*dbquery.Result
}

// dbQueryTarget is where a query goes: a DSN, or a connection config for a
// transport that dials itself (the port-forward), and the facts the output
// reports.
type dbQueryTarget struct {
	dsn        string
	connConfig *pgx.ConnConfig
	scope      dbQueryScope
	// close releases the transport, or is nil.
	close func()
	// remote runs the statement elsewhere (the control plane); set instead
	// of dsn.
	remote dbQueryRemote
	// scratch is whether the env declares itself scratch (lifecycle local
	// or ephemeral). Any other env's database is real, and is read only as
	// a role that cannot write (checkDBQueryRole).
	scratch bool
	// kubeContext is the identity a port-forward transport dials with, for
	// the audit record; empty on the others.
	kubeContext string
	// rendered is the env's declaration as resolving the target read it, so
	// the release lookup does not render it again.
	rendered *KCLEntities
}

// connect opens the connection, named application (application_name) so the
// database's own logs name the audit record.
func (t dbQueryTarget) connect(ctx context.Context, application string) (*pgx.Conn, error) {
	cfg := t.connConfig
	if cfg == nil {
		var err error
		if cfg, err = pgx.ParseConfig(t.dsn); err != nil {
			return nil, err
		}
	} else {
		cfg = cfg.Copy()
	}
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = map[string]string{}
	}
	cfg.RuntimeParams["application_name"] = application
	return pgx.ConnectConfig(ctx, cfg)
}

func runDBQuery(ctx context.Context, stdin io.Reader, out, errOut io.Writer, o dbQueryOptions) error {
	o.progress = errOut
	var (
		scope    *dbQueryScope
		ranAt    time.Time
		release  *liveRelease
		audit    *dbQueryAudit
		rendered *KCLEntities
	)
	res, err := func() (*dbquery.Result, error) {
		if err := validateDBQueryFlags(o); err != nil {
			return nil, err
		}
		sql, err := dbQueryStatement(stdin, o)
		if err != nil {
			return nil, err
		}
		target, err := resolveDBQueryTarget(ctx, o)
		if err != nil {
			return nil, err
		}
		if target.close != nil {
			defer target.close()
		}
		scope, rendered = &target.scope, target.rendered
		if target.remote != nil {
			// The control plane was reached at resolve; the remote is the
			// call itself.
			ranAt = time.Now().UTC()
			res, a, database, err := target.remote(ctx, sql)
			if database != "" {
				scope.Database = database
			}
			audit = a
			return res, err
		}
		if err := checkDBQueryPolicy(o, target.scope.Policy); err != nil {
			return nil, err
		}
		// A real env forge reads itself has no server in the way: say that
		// the policy and the record are this machine's word only.
		if !target.scratch {
			fmt.Fprintf(errOut, "note: %s has no server query route for this database, so forge reads it from this machine: no db:query grant is checked and the audit record is local (advisory)\n", o.env)
		}
		auditPath, err := dbQueryAuditPath(projectDirForKCL(), o.env)
		if err != nil {
			return nil, exitCodeError{code: exitWrong, msg: err.Error()}
		}
		auditID := newDBQueryAuditID()
		conn, err := target.connect(ctx, Name()+" db query "+auditID)
		if err != nil {
			// The DSN can carry a password; never echo it.
			if o.addr != "" {
				return nil, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("cannot connect to %s's database at %s (workload %q): %s; is your route to it up (VPN, kubectl port-forward)?", o.env, o.addr, target.scope.Workload, redactDSNError(err, target.dsn))}
			}
			if target.scope.Workload == "" {
				// An external database, reached through its own service.
				return nil, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("cannot connect to %s's database %q: %s", o.env, target.scope.Database, redactDSNError(err, target.dsn))}
			}
			return nil, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("cannot connect to %s's database (workload %q): %s; is it running? (%s env up %s)", o.env, target.scope.Workload, redactDSNError(err, target.dsn), Name(), o.env)}
		}
		defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
		if err := readAsReadOnlyRole(ctx, conn, o, target, errOut); err != nil {
			return nil, err
		}
		role, err := checkDBQueryRole(ctx, conn, o, target)
		if err != nil {
			return nil, err
		}
		auditor := newDBQueryAuditor(auditPath, dbQueryAuditRecord{
			ID: auditID, Env: o.env, Transport: target.scope.Transport, Workload: target.scope.Workload,
			Database: target.scope.Database, Policy: target.scope.Policy,
			Who: currentDBQueryActor(target.kubeContext), Reason: strings.TrimSpace(o.reason),
			Role: role.Name, RoleWrites: role.Writes, AllowWritableRole: o.allowWritableRole,
		}, errOut)
		ranAt = time.Now().UTC()
		res, err := dbquery.Run(ctx, conn, sql, dbquery.Options{MaxRows: o.maxRows, Timeout: o.timeout, Auditor: auditor})
		if err != nil {
			return nil, dbQueryError(err)
		}
		audit = &dbQueryAudit{ID: auditID, SQLSHA256: auditor.sqlSHA256, Record: auditPath}
		return res, nil
	}()

	if !ranAt.IsZero() {
		rctx, cancel := context.WithTimeout(withRenderedEnv(ctx, o.env, rendered), dbQueryReleaseTimeout)
		release = stampRelease(rctx, liveReleaseAt, errOut, o.env, ranAt)
		cancel()
	}
	if o.format == "json" {
		doc := dbQueryDocument{Schema: dbQuerySchema, Scope: scope, Release: release, Audit: audit, Result: res}
		doc.stamp(err)
		doc.Reason = dbQueryErrorReason(err)
		if werr := writeJSONDocument(out, doc); werr != nil {
			return werr
		}
		return err
	}
	if err != nil {
		return err
	}
	if o.format == "csv" {
		return writeDBQueryCSV(out, errOut, res)
	}
	return writeDBQueryTable(out, res, release, audit)
}

func validateDBQueryFlags(o dbQueryOptions) error {
	switch o.format {
	case "table", "json", "csv":
	default:
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("--format %q: use table, json or csv", o.format)}
	}
	if o.sql != "" && o.file != "" {
		return exitCodeError{code: exitWrong, msg: "give the statement as an argument or with -f, not both"}
	}
	if o.sql == "" && o.file == "" {
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("no statement: %s db query %s \"<sql>\" | -f FILE", Name(), o.env)}
	}
	if err := validateDBQueryAddr(o); err != nil {
		return err
	}
	if utf8.RuneCountInString(o.reason) > maxDBQueryReason {
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("--reason is longer than %d characters", maxDBQueryReason)}
	}
	return nil
}

// dbQueryStatement reads the statement from the argument, a file, or stdin.
func dbQueryStatement(stdin io.Reader, o dbQueryOptions) (string, error) {
	if o.file == "" {
		return o.sql, nil
	}
	var (
		b   []byte
		err error
	)
	if o.file == "-" {
		b, err = io.ReadAll(io.LimitReader(stdin, 1<<20))
	} else {
		b, err = os.ReadFile(o.file)
	}
	if err != nil {
		return "", exitCodeError{code: exitWrong, msg: fmt.Sprintf("read statement: %v", err)}
	}
	return string(b), nil
}

// resolveDBQueryTarget picks the transport for the env's workload and resolves
// its DATABASE_URL the way `forge env exec` does.
func resolveDBQueryTarget(ctx context.Context, o dbQueryOptions) (dbQueryTarget, error) {
	projectDir := projectDirForKCL()
	e, unstarted, err := readEnvStackEntities(ctx, projectDir, o.env)
	if err != nil {
		return dbQueryTarget{}, exitCodeError{code: exitUndetermined, msg: err.Error()}
	}
	t, err := resolveDBQueryTransport(withRenderedEnv(ctx, o.env, e), o, projectDir, e)
	// A direct read of a linked worktree whose stack never started would
	// read the PRIMARY checkout's database: its DATABASE_URL names a port
	// only a preview produced. There is nothing of this worktree's to look
	// at yet, so it is undetermined, not wrong; --addr names the server.
	if err == nil && t.scope.Transport == "direct" && unstarted.previewsDSN(t.dsn) {
		return dbQueryTarget{}, exitCodeError{code: exitUndetermined, msg: unstarted.refusal("its database", "pass --addr to name the server explicitly").Error()}
	}
	t.rendered = e
	t.scratch = e != nil && (e.Lifecycle == lifecycleLocal || e.Lifecycle == lifecycleEphemeral)
	return t, err
}

func resolveDBQueryTransport(ctx context.Context, o dbQueryOptions, projectDir string, e *KCLEntities) (dbQueryTarget, error) {
	// An env that runs the query component queries its cluster databases
	// through it and nothing else: it holds the credentials.
	if queryComponentServes(o, e) {
		return resolveDBQueryComponent(ctx, o, e, "")
	}
	if o.member != "" && queryComponentOf(e) == nil {
		return dbQueryTarget{}, exitCodeError{code: exitWrong, msg: fmt.Sprintf("--member picks a data_access.component member, and %s runs no query component", o.env)}
	}
	// An external database is reached through its own Service, not through
	// a workload: --database naming one, or an env whose only database is
	// one, needs no --workload.
	if o.database != "" || !o.workloadSet {
		if x, ok, err := selectExternalDatabase(e, o.database); err != nil {
			return dbQueryTarget{}, err
		} else if ok {
			return resolveDBQueryExternal(ctx, o, e, x, "")
		}
	}
	w, err := selectExecWorkload(e, o.workload)
	if err != nil {
		return dbQueryTarget{}, exitCodeError{code: exitWrong, msg: err.Error()}
	}
	scope := dbQueryScope{Env: o.env, Workload: w.Name, Policy: dbQueryPolicy(e)}
	switch w.Runtime.Type {
	case RuntimeHost, RuntimeCompose:
		scope.Transport = "direct"
		if o.addr != "" {
			scope.Transport = dbQueryTransportAddr
			if o.sslmode != "" {
				return dbQueryTarget{}, exitCodeError{code: exitWrong, msg: fmt.Sprintf("--sslmode applies to a cluster database; workload %q in %s connects with its DATABASE_URL, so put sslmode there", w.Name, o.env)}
			}
		}
	case RuntimeCluster:
		if queryComponentOf(e) != nil {
			return resolveDBQueryComponent(ctx, o, e, w.Name)
		}
		return resolveDBQueryCluster(ctx, o, e, w)
	case RuntimeHosted:
		if o.addr != "" {
			return dbQueryTarget{}, errDBQueryAddrHosted(o)
		}
		scope.Policy = ""
		return resolveDBQueryHosted(ctx, o, scope)
	default:
		return dbQueryTarget{}, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("workload %q in %s runs %s: its database is not reachable from forge yet", w.Name, o.env, w.Runtime.Type)}
	}
	report, err := resolvedEnvConfigReport(ctx, projectDir, o.env, e, w.Name, secretsRequired)
	if err != nil {
		return dbQueryTarget{}, exitCodeError{code: exitUndetermined, msg: err.Error()}
	}
	if len(report.Workloads) != 1 {
		return dbQueryTarget{}, exitCodeError{code: exitWrong, msg: fmt.Sprintf("workload %q is ambiguous", w.Name)}
	}
	dsn := report.Workloads[0].Env["DATABASE_URL"]
	if dsn == "" {
		return dbQueryTarget{}, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("workload %q in %s declares no DATABASE_URL; pick the workload that owns the database with --workload", w.Name, o.env)}
	}
	if o.addr != "" {
		cfg, err := dsnAtAddr(dsn, o.addr)
		if err != nil {
			return dbQueryTarget{}, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("workload %q in %s: DATABASE_URL: %v", w.Name, o.env, err)}
		}
		return dbQueryTarget{dsn: dsn, connConfig: cfg, scope: scope}, nil
	}
	return dbQueryTarget{dsn: dsn, scope: scope}, nil
}

// dbQueryPolicy is the env's declared db_query policy (forge.DataAccess,
// resolved by the render: what the env declared, else open for a local or
// ephemeral env and audited for any other). Absent means audited, never open.
func dbQueryPolicy(e *KCLEntities) string {
	if e == nil {
		return string(release.DBQueryAudited)
	}
	return string(e.DataAccess.Resolved().DBQuery)
}

func checkDBQueryPolicy(o dbQueryOptions, policy string) error {
	switch release.DBQueryPolicy(policy) {
	case release.DBQueryOpen:
		return nil
	case release.DBQueryAudited:
		if o.confirmEnv != o.env || strings.TrimSpace(o.reason) == "" {
			return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s is a real environment (data_access db_query = audited): pass --confirm-env %s and --reason \"<why>\" to read its database", o.env, o.env)}
		}
		return nil
	default:
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s refuses database queries (data_access db_query = %s)", o.env, policy)}
	}
}

// readAsReadOnlyRole makes a local env read like every other one (NS FG-24).
// A direct transport (OnHost / OnCompose) connects with the workload's own
// DATABASE_URL, the app's owner role, so forge:secret columns were readable
// in dev — and the dev seeder fills them — while every cluster and hosted env
// reads as the read-only role, which the generated grants keep them from.
// The migrator creates that role NOLOGIN wherever it may (pkg/migratekit), so
// on a scratch env forge switches the session to it with SET ROLE. A database
// without the role or its grants reads as before, and says so; an app role
// that may not assume a granted role is refused (fail closed), never read as
// itself. --app-role keeps the app's role on purpose. Only a scratch env:
// a real env read through a DATABASE_URL is checkDBQueryRole's to judge.
func readAsReadOnlyRole(ctx context.Context, conn *pgx.Conn, o dbQueryOptions, t dbQueryTarget, errOut io.Writer) error {
	if o.appRole || !t.scratch || t.scope.Transport != "direct" {
		return nil
	}
	// Roles are cluster-wide and grants per database: a role another
	// project's migrations created, with no grants here, would refuse every
	// table. Switch only once this database's grants have been applied.
	var granted bool
	if err := conn.QueryRow(ctx, readOnlyRoleGrantedSQL, dbgrants.RoleName).Scan(&granted); err != nil || !granted {
		why := "it has no grants in this database"
		if err != nil {
			why = firstLine(err.Error())
		}
		fmt.Fprintf(errOut, "note: reading %s as the app's role %q, not %s (%s): forge:secret columns are readable here; the migrator creates the role and applies its grants\n",
			o.env, conn.Config().User, dbgrants.RoleName, why)
		return nil
	}
	if _, err := conn.Exec(ctx, "SET ROLE "+pgx.Identifier{dbgrants.RoleName}.Sanitize()); err != nil {
		if ctx.Err() != nil {
			return exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("switching to %s: %v", dbgrants.RoleName, err)}
		}
		// The role exists and holds this database's grants, so the read is
		// meant to be restricted: reading as the app's role instead would
		// expose forge:secret columns while appearing to hide them. Fail
		// closed; --app-role is how to read as the app's role on purpose.
		return exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s reads as %s, whose grants are applied here, but the app's role %q may not assume it (%s): forge did not fall back to %q, which can read forge:secret columns. Grant it (GRANT %s TO %s), or pass --app-role to read as %q on purpose",
			o.env, dbgrants.RoleName, conn.Config().User, firstLine(err.Error()), conn.Config().User,
			pgx.Identifier{dbgrants.RoleName}.Sanitize(), pgx.Identifier{conn.Config().User}.Sanitize(), conn.Config().User)}
	}
	return nil
}

// checkDBQueryRole is the role rule: a real env's database is read as a role
// that cannot write. The READ ONLY transaction refuses writes either way, but
// it binds this one transaction, not the role: a role that can write can also
// pg_terminate_backend the app's sessions and, in a session of its own, change
// anything. So on a real env forge asks the server what the role can do
// (dbquery.InspectRole: never a declaration it would have to trust) and
// refuses one that can do more than read, unless --allow-writable-role says
// to read as it anyway. A scratch env is not asked: its data is scratch.
//
// The read-only role is whichever the transport signs in as: forge_ro on a
// ManagedDatabase, the declared username of a forge.ExternalDatabase. A
// workload's DATABASE_URL (OnHost / OnCompose, with or without --addr) is the
// app's own role, so a real env read through one is refused unless the flag
// is given.
func checkDBQueryRole(ctx context.Context, conn *pgx.Conn, o dbQueryOptions, t dbQueryTarget) (dbquery.Role, error) {
	if t.scratch {
		return dbquery.Role{Name: sessionRole(ctx, conn)}, nil
	}
	role, err := dbquery.InspectRole(ctx, conn)
	if err != nil {
		return dbquery.Role{}, exitCodeError{code: exitUndetermined, msg: fmt.Sprintf("%s is a real environment and forge could not tell whether role %q can write, so it did not read as it: %v", o.env, conn.Config().User, err)}
	}
	if role.Writable() && !o.allowWritableRole {
		return role, exitCodeError{code: exitWrong, msg: fmt.Sprintf("%s is a real environment and role %q can do more than read (%s): forge reads a real env as a read-only role (forge_ro on a ManagedDatabase; for a forge.ExternalDatabase, a username with SELECT only). Point the declaration at one, or pass --allow-writable-role to read as %q anyway (still in a READ ONLY transaction, and the audit record says so)",
			o.env, role.Name, strings.Join(role.Writes, "; "), role.Name)}
	}
	return role, nil
}

// readOnlyRoleGrantedSQL reports whether the role ($1) may read any table or
// column of this database outside the system schemas.
const readOnlyRoleGrantedSQL = `SELECT EXISTS (
	SELECT 1 FROM pg_roles r, pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
	WHERE r.rolname = $1 AND c.relkind IN ('r', 'p', 'v', 'm')
	  AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg_toast%'
	  AND (has_table_privilege(r.oid, c.oid, 'SELECT') OR has_any_column_privilege(r.oid, c.oid, 'SELECT')))`

// sessionRole is the role the session reads as — current_user, which SET
// ROLE changes — falling back to the role it signed in as.
func sessionRole(ctx context.Context, conn *pgx.Conn) string {
	var name string
	if err := conn.QueryRow(ctx, "SELECT current_user").Scan(&name); err != nil || name == "" {
		return conn.Config().User
	}
	return name
}

// dbQueryError maps a dbquery failure onto the exit table: the request was
// wrong (1), or forge could not look (2).
func dbQueryError(err error) error {
	var de *dbquery.Error
	if !errors.As(err, &de) {
		return err
	}
	code := exitWrong
	switch de.Kind {
	case dbquery.KindTimeout, dbquery.KindCanceled, dbquery.KindUnavailable, dbquery.KindAudit:
		code = exitUndetermined
	}
	return dbQueryExitError{code: code, err: de}
}

// dbQueryExitError carries a dbquery failure with its exit code, keeping the
// *dbquery.Error reachable for the JSON reason field.
type dbQueryExitError struct {
	code int
	err  *dbquery.Error
}

func (e dbQueryExitError) Error() string { return e.err.Error() }
func (e dbQueryExitError) Unwrap() error { return e.err }
func (e dbQueryExitError) ExitCode() int { return e.code }

// redactDSNError removes the DSN, which may carry a password, from a
// connection error.
func redactDSNError(err error, dsn string) string {
	msg := err.Error()
	if dsn != "" {
		msg = strings.ReplaceAll(msg, dsn, "<DATABASE_URL>")
	}
	return msg
}

// cellText renders a cell for the table and csv formats: NULL as the empty
// string in csv and "NULL" in the table, json values as their text.
func cellText(v any, null string) string {
	switch c := v.(type) {
	case nil:
		return null
	case string:
		return c
	case json.Number:
		return c.String()
	case json.RawMessage:
		return string(c)
	case bool:
		if c {
			return "true"
		}
		return "false"
	default:
		return fmt.Sprint(c)
	}
}

// writeDBQueryCSV writes the result as CSV to out and, when a cap cut it,
// says so on errOut. A CSV has no footer to carry the table format's
// "truncated by" note, and a file of exactly --max-rows rows reads as the
// whole answer; stdout stays pure CSV, so `> out.csv` is still a valid file.
func writeDBQueryCSV(out, errOut io.Writer, res *dbquery.Result) error {
	if err := writeDBQueryCSVRows(out, res); err != nil {
		return err
	}
	if res.Truncated {
		fix := fmt.Sprintf("raise --max-rows (at most %d) or narrow the query", dbquery.MaxRowsLimit)
		if res.TruncatedBy == "bytes" {
			fix = "narrow the query (fewer columns or rows); --max-rows does not lift the response-size cap"
		}
		fmt.Fprintf(errOut, "⚠ the CSV holds only the first %d rows: the result was truncated by the %s cap; %s\n",
			res.RowCount, res.TruncatedBy, fix)
	}
	if res.CellsTruncated > 0 {
		fmt.Fprintf(errOut, "⚠ %d cells were cut to %d bytes; their text ends with a [truncated: …] marker\n",
			res.CellsTruncated, dbquery.MaxCellBytes)
	}
	return nil
}

func writeDBQueryCSVRows(out io.Writer, res *dbquery.Result) error {
	w := csv.NewWriter(out)
	header := make([]string, len(res.Columns))
	for i, c := range res.Columns {
		header[i] = c.Name
	}
	if err := w.Write(header); err != nil {
		return err
	}
	for _, row := range res.Rows {
		rec := make([]string, len(row))
		for i, v := range row {
			rec[i] = cellText(v, "")
		}
		if err := w.Write(rec); err != nil {
			return err
		}
	}
	w.Flush()
	return w.Error()
}

// maxTableCell bounds one cell's width in the table format; --format json
// carries the whole value.
const maxTableCell = 80

func writeDBQueryTable(out io.Writer, res *dbquery.Result, rel *liveRelease, audit *dbQueryAudit) error {
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	names := make([]string, len(res.Columns))
	for i, c := range res.Columns {
		names[i] = c.Name
	}
	fmt.Fprintln(tw, strings.Join(names, "\t"))
	for _, row := range res.Rows {
		cells := make([]string, len(row))
		for i, v := range row {
			s := strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(cellText(v, "NULL"))
			if utf8.RuneCountInString(s) > maxTableCell {
				s = string([]rune(s)[:maxTableCell-1]) + "…"
			}
			cells[i] = s
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	noun := "rows"
	if res.RowCount == 1 {
		noun = "row"
	}
	footer := fmt.Sprintf("(%d %s, %d ms", res.RowCount, noun, res.DurationMS)
	if rel != nil {
		footer += fmt.Sprintf("; release %s", rel.Version)
	}
	if audit != nil && audit.ID != "" {
		footer += fmt.Sprintf("; audit %s", audit.ID)
	}
	if res.Truncated {
		footer += fmt.Sprintf("; truncated by the %s cap, raise --max-rows or narrow the query", res.TruncatedBy)
	}
	if res.CellsTruncated > 0 {
		footer += fmt.Sprintf("; %d cells cut to %d bytes", res.CellsTruncated, dbquery.MaxCellBytes)
	}
	_, err := fmt.Fprintln(out, footer+")")
	return err
}
