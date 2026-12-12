package cli

// Migrations as a recorded deploy step (Bundle.migration_steps).
//
// A project whose database forge does not run — Supabase, RDS, a Rails, Prisma
// or Alembic app — keeps its own migration tool. `forge env deploy` runs that
// tool BEFORE any workload of the env moves, against a database URL the env
// names by secret, and records what it did as a gate on the promotion:
// `{tool, ledger head, argv, exit, duration}` (name `migrations` unless the
// step names another), readable by `forge gate list`, `env history` and the
// release timeline.
//
// WHY A STEP AND NOT A JOB WORKLOAD. A job workload bound to forge.OnExternal
// is ordered by declaration only: the external provider ignores `before` (one
// group per env, hooks in the order declared), and it records nothing about
// the schema it left. A step is a fact about a DATABASE, so it names one and
// reuses what forge already knows of it (database.migrations: the tool, its
// argv, its ledger), with the connection string never on an argv
// (migrationhook.Preset).
//
// FAIL-CLOSED, AND RECORD-HONEST. A step that fails stops the deploy before
// anything is applied. Its gate is filed whatever happened: passed when the
// tool exited 0, failed when it exited non-zero or left a dirty ledger, error
// when it could not run at all. The head is read from the tool's own history
// table where forge knows it (every built-in tool); a custom tool's is
// "unknown" and says so — never a guessed version.
//
// WHAT THE GATE IS NOT. It is post-promote evidence: the promotion is written
// before the apply, and delivery_policy.required_gates is judged at that
// write, so this deploy's own gate cannot satisfy it. The gate is what the
// NEXT stage reads (`forge gate list <env> --json` into `--gate` on the
// promotion to the following env).

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/database"
	"github.com/reliant-labs/forge/internal/migrationhook"
	"github.com/reliant-labs/forge/pkg/release"
)

// DefaultMigrationGateName is the gate a step records under unless it names
// another (kcl MigrationStep.gate).
const DefaultMigrationGateName = "migrations"

// defaultMigrationStepTimeoutSeconds is MigrationStep.timeout_seconds'
// default, repeated for an entity that reached forge without the KCL.
const defaultMigrationStepTimeoutSeconds = 900

// MigrationStepEntity is one Bundle.migration_steps entry as rendered.
type MigrationStepEntity struct {
	// Database names a database of the env that declares `migrations`
	// (databases, external_databases or schema_only_databases): its tool,
	// directory and argv are the step's.
	Database string `json:"database"`
	// DatabaseURL is the NAME of the secret (the env's secret provider) or
	// process environment variable holding the postgres URL to migrate. The
	// URL itself is never rendered, logged or recorded.
	DatabaseURL string `json:"database_url"`
	// Gate is the gate name the verdict is recorded under.
	Gate string `json:"gate,omitempty"`
	// TimeoutSeconds bounds the tool; 0 is the default.
	TimeoutSeconds int `json:"timeout_seconds,omitempty"`
}

func (s MigrationStepEntity) gateName() string {
	if s.Gate != "" {
		return s.Gate
	}
	return DefaultMigrationGateName
}

func (s MigrationStepEntity) timeout() time.Duration {
	if s.TimeoutSeconds > 0 {
		return time.Duration(s.TimeoutSeconds) * time.Second
	}
	return defaultMigrationStepTimeoutSeconds * time.Second
}

// migrationLog accumulates the gates the steps of one deploy produced, for the
// follow-through to file on the promotion. Nil-safe, like shipLog.
type migrationLog struct {
	mu    sync.Mutex
	gates []release.Gate
}

func (l *migrationLog) add(g release.Gate) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.gates = append(l.gates, g)
}

func (l *migrationLog) all() []release.Gate {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]release.Gate(nil), l.gates...)
}

// migrationStepsFor are the steps a deploy with opts runs, and the flag that
// scopes them away when it does. `forge env up` migrates with its own jobs,
// and a scoped deploy (--target, --frontends-only) is a repair of part of the
// env, not a reason to touch its schema.
func migrationStepsFor(e *KCLEntities, opts deployOptions) (steps []MigrationStepEntity, scopedBy string) {
	if e == nil || len(e.MigrationSteps) == 0 || opts.purpose == renderToLaunch {
		return nil, ""
	}
	switch {
	case opts.frontendsOnly:
		return nil, "--frontends-only"
	case len(opts.targets) > 0:
		return nil, "--target"
	}
	return e.MigrationSteps, ""
}

// validateMigrationStepDelivery runs before recording a promotion: a remote
// converger can move workloads as soon as the binding is written, before a
// client-side migration step has had a chance to run (even in a mixed env).
func validateMigrationStepDelivery(env string, ledger envLedger) error {
	e := ledger.Rendered
	if e == nil {
		e = ledger.FluxEntities
	}
	if e == nil || len(e.MigrationSteps) == 0 {
		return nil
	}
	if ledger.flux() || ledger.Units.AnyHub() || (ledger.Hosted && (!ledger.Mixed || len(ledger.HostedTiers) > 0)) {
		return fmt.Errorf("env %q declares migration_steps but uses remote workload delivery (Flux, hub or hosted): migrations cannot be guaranteed before workloads move. Run the migration tool in the pipeline before `forge env deploy` instead; nothing was recorded", env)
	}
	return nil
}

// runDeployMigrationSteps runs every migration step of the env, in order,
// before anything is applied. A failure is returned and stops the deploy; the
// gate of every step that ran, failed or not, is left in opts.migrations.
func runDeployMigrationSteps(ctx context.Context, envName string, e *KCLEntities, prov hookSecretResolver, opts deployOptions, out io.Writer) error {
	steps, scopedBy := migrationStepsFor(e, opts)
	if scopedBy != "" {
		fmt.Fprintf(out, "[deploy] migration steps not run (%s scopes this deploy): the schema is left as it is\n", scopedBy)
		return nil
	}
	for _, s := range steps {
		if opts.dryRun {
			fmt.Fprintf(out, "[deploy] would run the migration step for database %s (gate %s) before any workload\n", s.Database, s.gateName())
			continue
		}
		gate, err := runMigrationStep(ctx, envName, e, s, prov, projectDirForKCL(), out)
		opts.migrations.add(gate)
		if err != nil {
			return fmt.Errorf("migration step for database %s failed — no workload of %s was deployed: %w", s.Database, envName, err)
		}
	}
	return nil
}

// runMigrationStep runs one step and returns the gate that records it. The
// gate is complete even when err is not nil.
func runMigrationStep(ctx context.Context, envName string, e *KCLEntities, s MigrationStepEntity, prov hookSecretResolver, projectDir string, out io.Writer) (release.Gate, error) {
	started := time.Now()
	gate := release.Gate{Name: s.gateName()}
	details := map[string]any{"database": s.Database, "env": envName}
	finish := func(status release.GateStatus, summary string, err error) (release.Gate, error) {
		finished := time.Now()
		gate.Status, gate.Summary, gate.Details = status, summary, details
		details["duration_ms"] = finished.Sub(started).Milliseconds()
		gate = gateWindow(gate, started, finished)
		if run := runFromEnvironment(osGetenv); !run.Zero() {
			gate.RunID, gate.URL = run.ID, run.URL
		}
		return gate, err
	}

	h, err := migrationStepHook(e, s, projectDir)
	if err != nil {
		return finish(release.GateStatusError, oneLine(err.Error(), 300), err)
	}
	details["tool"] = h.Tool
	details["argv"] = h.Apply
	dsn, err := migrationStepDSN(s, prov)
	if err != nil {
		return finish(release.GateStatusError, oneLine(err.Error(), 300), err)
	}

	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	before, _ := readMigrationHead(ctx, h, dsn)
	fmt.Fprintf(out, "[deploy] migrations: running %s for database %s (before any workload)\n", h.Tool, s.Database)
	stdout := newMigrationRedactor(out, dsn)
	stderr := newMigrationRedactor(os.Stderr, dsn)
	runErr := migrationhook.Apply(ctx, h, migrationhook.Invocation{DSN: dsn, Phase: migrationhook.PhaseDeploy, Stdout: stdout, Stderr: stderr})
	// Flush only after the child has exited and both output copiers finished:
	// the pending suffix may be a credential split across writes.
	_ = stdout.flush()
	_ = stderr.flush()
	after, note := readMigrationHead(ctx, h, dsn)

	var ee *migrationhook.ExitError
	switch {
	case errors.As(runErr, &ee):
		details["exit_code"] = ee.Code
	case runErr == nil:
		details["exit_code"] = 0
	}
	if before.known {
		details["head_before"] = before.version
	}
	headSummary := "head unknown (" + note + ")"
	details["head_known"] = after.known
	if after.known {
		details["head"] = after.version
		headSummary = "head " + emptyAs(after.version, "none recorded")
	} else {
		details["head_unknown_reason"] = note
	}
	if after.dirty != "" {
		details["dirty"] = after.dirty
	}
	switch {
	case ee != nil:
		return finish(release.GateStatusFailed, fmt.Sprintf("%s exited %d; %s", h.Tool, ee.Code, headSummary), runErr)
	case runErr != nil:
		return finish(release.GateStatusError, oneLine(runErr.Error(), 300), runErr)
	case after.dirty != "":
		err := fmt.Errorf("%s exited 0 but its history records migration %s as failed part-way", h.Tool, after.dirty)
		return finish(release.GateStatusFailed, oneLine(err.Error(), 300), err)
	}
	return finish(release.GateStatusPassed, fmt.Sprintf("%s applied; %s", h.Tool, headSummary), nil)
}

// migrationRedactor retains only a possible secret prefix between writes, so
// even tools writing credentials one byte at a time cannot leak them.
type migrationRedactor struct {
	out     io.Writer
	secrets []string
	pending string
}

func newMigrationRedactor(out io.Writer, dsn string) *migrationRedactor {
	r := &migrationRedactor{out: out, secrets: []string{dsn}}
	if u, err := url.Parse(dsn); err == nil {
		if pw, ok := u.User.Password(); ok && pw != "" {
			r.secrets = append(r.secrets, pw, url.QueryEscape(pw), url.PathEscape(pw))
		}
		if pw := u.Query().Get("password"); pw != "" {
			r.secrets = append(r.secrets, pw, url.QueryEscape(pw), url.PathEscape(pw))
		}
	}
	return r
}

func (r *migrationRedactor) Write(p []byte) (int, error) {
	r.pending += string(p)
	var safe strings.Builder
	for r.pending != "" {
		matched, prefix := "", false
		for _, secret := range r.secrets {
			if secret == "" {
				continue
			}
			if strings.HasPrefix(r.pending, secret) && len(secret) > len(matched) {
				matched = secret
			}
			if strings.HasPrefix(secret, r.pending) && len(secret) > len(r.pending) {
				prefix = true
			}
		}
		if prefix {
			break
		}
		if matched != "" {
			safe.WriteString("<redacted>")
			r.pending = r.pending[len(matched):]
		} else {
			safe.WriteByte(r.pending[0])
			r.pending = r.pending[1:]
		}
	}
	_, err := io.WriteString(r.out, safe.String())
	return len(p), err
}

func (r *migrationRedactor) flush() error {
	if r.pending == "" {
		return nil
	}
	r.pending = ""
	_, err := io.WriteString(r.out, "<redacted>")
	return err
}

// migrationStepHook is the tool a step runs: the declared database's
// migrations, as database.migrations resolves them.
func migrationStepHook(e *KCLEntities, s MigrationStepEntity, projectDir string) (migrationhook.Hook, error) {
	var schema *DatabaseMigrationsEntity
	for _, d := range schemasOf(e) {
		if d.name == s.Database {
			schema = d.schema.Migrations
		}
	}
	if schema == nil {
		return migrationhook.Hook{}, fmt.Errorf("migration_steps names database %q, which declares no `migrations` in this env", s.Database)
	}
	m := normalizedSchema(DatabaseSchemaEntity{Migrations: schema}).Migrations
	h, ok := migrationhook.Resolve(projectDir, config.DatabaseConfig{Migrations: config.MigrationsConfig{
		Dir: m.Dir, Tool: m.Driver, Apply: m.Apply, Status: m.Status, Check: m.Check,
	}})
	if !ok {
		return migrationhook.Hook{}, fmt.Errorf("database %q applies its migrations with forge's own migrator (driver forge): a migration step runs YOUR tool, so set `driver` (goose, atlas, flyway, dbmate, golang-migrate or custom) on its forge.DatabaseMigrations", s.Database)
	}
	return h, nil
}

// migrationStepDSN reads the database URL a step names: the env's secret
// provider first, the process environment second (a CI secret).
func migrationStepDSN(s MigrationStepEntity, prov hookSecretResolver) (string, error) {
	if prov != nil {
		if v, ok := prov.Resolve(s.DatabaseURL); ok && v != "" {
			return v, nil
		}
	}
	if v := os.Getenv(s.DatabaseURL); v != "" {
		return v, nil
	}
	return "", fmt.Errorf("migration step for database %s: %s has no value in the env's secret provider or the process environment — set it (`forge secret set --env <env> %s`, or export it in CI)", s.Database, s.DatabaseURL, s.DatabaseURL)
}

// migrationHead is what a step read of the tool's history.
type migrationHead struct {
	known   bool
	version string
	dirty   string
}

// readMigrationHead reads the head of the tool's own history table. known is
// false, with the reason, when forge cannot read it: a custom tool, an
// unreachable database. The reason is recorded; a head is never guessed.
func readMigrationHead(ctx context.Context, h migrationhook.Hook, dsn string) (migrationHead, string) {
	if !h.HasLedger() {
		return migrationHead{}, fmt.Sprintf("forge cannot read %s's history", h.Tool)
	}
	db, err := database.ConnectDB(ctx, dsn)
	if err != nil {
		return migrationHead{}, "could not connect to read the history"
	}
	defer func() { _ = db.Close() }()
	l, exists, err := h.ReadLedger(ctx, db)
	if err != nil {
		return migrationHead{}, oneLine(err.Error(), 160)
	}
	if !exists {
		return migrationHead{known: true}, ""
	}
	return migrationHead{known: true, version: l.Head(), dirty: l.Dirty}, ""
}

// recordMigrationGates files the steps' gates on the promotion the deploy
// recorded. Best-effort, like the apply gate: the deploy's outcome is the
// apply's, and a ledger that cannot take the evidence must not change it.
func recordMigrationGates(ctx context.Context, env string, plan promotePlan, ledger envLedger, log *migrationLog, o promoteFollowOptions) {
	gates := log.all()
	if len(gates) == 0 || plan.Recorded == nil || o.clientDeploy.dryRun {
		return
	}
	for _, g := range gates {
		if err := fileMigrationGate(ctx, env, plan.Recorded.ID, ledger, g); err != nil {
			o.notice("[deploy] Note: the %s gate (%s) could not be recorded on promotion %s: %v\n", g.Name, g.Status, plan.Recorded.ID, err)
			continue
		}
		o.notice("[deploy] Recorded the %s gate (%s: %s) on promotion %s\n", g.Name, g.Status, g.Summary, plan.Recorded.ID)
	}
}

// fileMigrationGate records one gate through the ledger the env keeps: a
// control plane's gate store, the offline queue, or the machine ledger.
func fileMigrationGate(ctx context.Context, env, promotionID string, ledger envLedger, g release.Gate) error {
	if ledger.Offline != nil {
		return ledger.Offline.attachGate(env, g)
	}
	if ledger.Hosted {
		backend, err := resolveGateBackend(ctx, env)
		if err != nil {
			return err
		}
		if backend.store == nil {
			return fmt.Errorf("no gate store for %s", env)
		}
		_, _, err = backend.store.recordGate(ctx, promotionID, g)
		return err
	}
	m, ok := ledger.Bindings.(machineBindingStore)
	if !ok {
		return fmt.Errorf("the ledger at %s cannot hold post-promote evidence", ledgerLocation(ledger))
	}
	return m.store.AppendGates(env, promotionID, []release.Gate{g})
}
