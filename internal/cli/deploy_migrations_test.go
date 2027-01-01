package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/ledgerfile"
	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/release"
)

func TestDeployRelease_RefusesRemoteMigrationStepsBeforeRecord(t *testing.T) {
	for _, delivery := range []string{"flux", "hub", "mixed hub", "hosted"} {
		t.Run(delivery, func(t *testing.T) {
			_, store := hostedPromoteFixture(t, "v1")
			e, step := stepEntities(nil, "custom")
			e.MigrationSteps = []MigrationStepEntity{step}
			ledger := envLedger{Bindings: store, Releases: store, Hosted: true, Rendered: e}
			switch delivery {
			case "flux":
				ledger.Hosted = false
				e.FluxDelivery = &FluxDeliveryEntity{}
				ledger.FluxEntities = e
			case "hub":
				ledger.Units = allHubUnits()
			case "mixed hub":
				ledger.Mixed = true
				ledger.Units = unitSplit{Hub: []string{"api"}, Forge: []string{"infra"}, Source: unitSplitDeclared}
			}
			_, err := runHostedPromote(t, store, "v2", promoteOptions{Ledger: ledger, Follow: waitByDefault()})
			if err == nil || !strings.Contains(err.Error(), "migration_steps") {
				t.Fatalf("want migration delivery refusal, got %v", err)
			}
			cur, _, err := store.Current(context.Background(), "prod")
			if err != nil || cur.Release != "v1" {
				t.Fatalf("refusal moved the binding: %+v, %v", cur, err)
			}
		})
	}
}

func TestMigrationRedactor_SplitWrites(t *testing.T) {
	const dsn = "postgres://app:p%40ssword@localhost/db?password=other-secret"
	var out bytes.Buffer
	r := newMigrationRedactor(&out, dsn)
	for _, b := range []byte("before " + dsn + " p@ssword other-secret after") {
		if _, err := r.Write([]byte{b}); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.flush(); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "before <redacted> <redacted> <redacted> after" {
		t.Fatalf("redacted output = %q", got)
	}
}

func TestRunMigrationStep_RedactsToolOutput(t *testing.T) {
	const dsn = "postgres://app:secret-password@localhost/db"
	e, step := stepEntities([]string{"sh", "-c", `printf 'stdout %s password %s\\n' "$DATABASE_URL" "$PGPASSWORD"; printf 'stderr %s password %s\\n' "$DATABASE_URL" "$PGPASSWORD" >&2`}, "custom")
	var out bytes.Buffer
	stderr, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer stderr.Close()
	old := os.Stderr
	os.Stderr = stderr
	t.Cleanup(func() { os.Stderr = old })
	gate, err := runMigrationStep(context.Background(), "prod", e, step, mapResolver{"APP_DB_URL": dsn}, t.TempDir(), &out)
	if err != nil || gate.Status != release.GateStatusPassed {
		t.Fatalf("gate %+v, err %v", gate, err)
	}
	data, err := os.ReadFile(stderr.Name())
	if err != nil {
		t.Fatal(err)
	}
	for _, got := range []string{out.String(), string(data)} {
		if strings.Contains(got, dsn) || strings.Contains(got, "secret-password") || !strings.Contains(got, "<redacted>") {
			t.Fatalf("tool output not redacted: %q", got)
		}
	}
}

// stepEntities is an env declaring one database whose migrations the given
// tool applies, and a step for it.
func stepEntities(apply []string, driver string) (*KCLEntities, MigrationStepEntity) {
	m := &DatabaseMigrationsEntity{Dir: "migrations", Driver: driver, Apply: apply}
	return &KCLEntities{SchemaOnlyDatabases: []SchemaOnlyDatabaseEntity{{
			Name: "app", DatabaseSchemaEntity: DatabaseSchemaEntity{Migrations: m},
		}}},
		MigrationStepEntity{Database: "app", DatabaseURL: "APP_DB_URL"}
}

func stepProject(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "migrations"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, "migrations", name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func skipIfShort(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("applies migrations to a real postgres through a subprocess; runs in task test")
	}
}

// A passing step applies the project's own tool, and the gate records the tool
// and the head its history table holds.
func TestMigrationStep_PassedRecordsToolAndHead(t *testing.T) {
	skipIfShort(t)
	t.Setenv(fakeMigrationToolEnv, "1")
	dir := stepProject(t, map[string]string{
		"1_widgets.up.sql": `CREATE TABLE widgets (id TEXT PRIMARY KEY)`,
		"2_gadgets.up.sql": `CREATE TABLE gadgets (id TEXT PRIMARY KEY)`,
	})
	_, dsn := seedTarget(t)
	t.Setenv("APP_DB_URL", dsn)
	e, step := stepEntities([]string{testExecutable(t), "-database", "postgres://h/db", "up"}, "golang-migrate")

	var out bytes.Buffer
	gate, err := runMigrationStep(context.Background(), "prod", e, step, nil, dir, &out)
	if err != nil {
		t.Fatalf("step: %v\n%s", err, out.String())
	}
	if gate.Name != "migrations" || gate.Status != release.GateStatusPassed {
		t.Fatalf("gate = %+v, want migrations/passed", gate)
	}
	if gate.Details["tool"] != "golang-migrate" || gate.Details["head"] != "2" || gate.Details["head_known"] != true || gate.Details["exit_code"] != 0 {
		t.Errorf("details = %v, want tool golang-migrate, head 2 (known), exit 0", gate.Details)
	}
	if gate.Details["head_before"] != "" {
		t.Errorf("head_before = %v, want empty: the database had nothing applied", gate.Details["head_before"])
	}
	if gate.StartedAt == nil || gate.FinishedAt == nil || gate.Details["duration_ms"] == nil {
		t.Errorf("the gate carries no window: %+v", gate)
	}
	if err := gate.Validate(); err != nil {
		t.Errorf("the gate cannot be recorded: %v", err)
	}
	if strings.Contains(fmt.Sprint(gate.Details, gate.Summary), dsn) {
		t.Errorf("the gate records a connection string: %v", gate.Details)
	}
}

// A tool that exits non-zero fails the step, and the gate says so with the
// exit code and the half-applied migration.
func TestMigrationStep_FailureIsAFailedGateAndAnError(t *testing.T) {
	skipIfShort(t)
	t.Setenv(fakeMigrationToolEnv, "1")
	dir := stepProject(t, map[string]string{"1_bad.up.sql": `THIS IS NOT SQL`})
	_, dsn := seedTarget(t)
	t.Setenv("APP_DB_URL", dsn)
	e, step := stepEntities([]string{testExecutable(t), "-database", "postgres://h/db", "up"}, "golang-migrate")

	gate, err := runMigrationStep(context.Background(), "prod", e, step, nil, dir, &bytes.Buffer{})
	if err == nil {
		t.Fatal("a failing tool did not fail the step")
	}
	if gate.Status != release.GateStatusFailed || gate.Details["exit_code"] != 1 {
		t.Errorf("gate = %s %v, want failed with exit 1", gate.Status, gate.Details)
	}
	if gate.Details["head_known"] != true || gate.Details["dirty"] != "1" {
		t.Errorf("the half-applied migration is not on the record: %v", gate.Details)
	}
}

// A custom tool forge cannot read the history of records its gate from the
// exit code and says the head is unknown: it invents none.
func TestMigrationStep_CustomToolHeadIsUnknownNotGuessed(t *testing.T) {
	skipIfShort(t)
	dir := stepProject(t, nil)
	_, dsn := seedTarget(t)
	t.Setenv("APP_DB_URL", dsn)
	e, step := stepEntities([]string{"true"}, "custom")

	gate, err := runMigrationStep(context.Background(), "prod", e, step, nil, dir, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if gate.Status != release.GateStatusPassed {
		t.Errorf("status = %s, want passed from the exit code", gate.Status)
	}
	if gate.Details["head_known"] != false || gate.Details["head"] != nil {
		t.Errorf("a custom tool's head was invented: %v", gate.Details)
	}
	if !strings.Contains(gate.Summary, "head unknown") {
		t.Errorf("summary %q does not say the head is unknown", gate.Summary)
	}
}

// A step that cannot run is an error gate, not a pass and not a failure of
// the migrations: nothing looked at the schema.
func TestMigrationStep_MissingURLIsAnErrorGate(t *testing.T) {
	e, step := stepEntities([]string{"true"}, "custom")
	step.DatabaseURL = "NO_SUCH_DB_URL_FOR_TEST"
	gate, err := runMigrationStep(context.Background(), "prod", e, step, mapResolver{}, t.TempDir(), &bytes.Buffer{})
	if err == nil || gate.Status != release.GateStatusError {
		t.Fatalf("gate %s, err %v: want an error gate", gate.Status, err)
	}
	if !strings.Contains(err.Error(), "NO_SUCH_DB_URL_FOR_TEST") {
		t.Errorf("the error does not name the secret to set: %v", err)
	}
}

// The URL comes from the env's secret provider first.
func TestMigrationStepDSN_PrefersTheSecretProvider(t *testing.T) {
	t.Setenv("APP_DB_URL", "postgres://env")
	got, err := migrationStepDSN(MigrationStepEntity{DatabaseURL: "APP_DB_URL"}, mapResolver{"APP_DB_URL": "postgres://store"})
	if err != nil || got != "postgres://store" {
		t.Fatalf("dsn = %q, %v", got, err)
	}
}

func TestMigrationStepHook_RefusesForgesOwnMigrator(t *testing.T) {
	e, step := stepEntities(nil, "forge")
	if _, err := migrationStepHook(e, step, t.TempDir()); err == nil || !strings.Contains(err.Error(), "forge's own migrator") {
		t.Fatalf("a forge-driver database was accepted: %v", err)
	}
}

// --target and --frontends-only leave the schema alone, `env up` never runs a
// step, and an env with none runs none.
func TestMigrationStepsFor_Scope(t *testing.T) {
	e := &KCLEntities{MigrationSteps: []MigrationStepEntity{{Database: "app"}}}
	if steps, by := migrationStepsFor(e, deployOptions{}); len(steps) != 1 || by != "" {
		t.Errorf("a whole-env deploy: %v %q", steps, by)
	}
	if steps, by := migrationStepsFor(e, deployOptions{targets: []string{"api"}}); len(steps) != 0 || by != "--target" {
		t.Errorf("--target: %v %q", steps, by)
	}
	if steps, by := migrationStepsFor(e, deployOptions{frontendsOnly: true}); len(steps) != 0 || by != "--frontends-only" {
		t.Errorf("--frontends-only: %v %q", steps, by)
	}
	if steps, _ := migrationStepsFor(e, deployOptions{purpose: renderToLaunch}); len(steps) != 0 {
		t.Errorf("env up ran a migration step: %v", steps)
	}
	if steps, _ := migrationStepsFor(&KCLEntities{}, deployOptions{}); len(steps) != 0 {
		t.Errorf("an env with no step ran one: %v", steps)
	}
}

// A dry run says what it would do and runs nothing: the tool is not on PATH
// and the URL is unset, and it still succeeds.
func TestRunDeployMigrationSteps_DryRunRunsNothing(t *testing.T) {
	e, step := stepEntities([]string{"/no/such/tool"}, "custom")
	e.MigrationSteps = []MigrationStepEntity{step}
	log := &migrationLog{}
	var out bytes.Buffer
	if err := runDeployMigrationSteps(context.Background(), "prod", e, nil, deployOptions{dryRun: true, migrations: log}, &out); err != nil {
		t.Fatal(err)
	}
	if len(log.all()) != 0 || !strings.Contains(out.String(), "would run the migration step") {
		t.Errorf("gates %v, out %q", log.all(), out.String())
	}
}

// A failing step stops the deploy before any workload, and its gate is kept
// for the follow-through to file.
func TestRunDeployMigrationSteps_FailureStopsTheDeployAndKeepsTheGate(t *testing.T) {
	e, step := stepEntities([]string{"false"}, "custom")
	e.MigrationSteps = []MigrationStepEntity{step}
	t.Setenv("APP_DB_URL", "postgres://u:pw@127.0.0.1:1/x")
	log := &migrationLog{}
	err := runDeployMigrationSteps(context.Background(), "prod", e, nil, deployOptions{migrations: log}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "no workload of prod was deployed") {
		t.Fatalf("err = %v, want the step to stop the deploy", err)
	}
	gates := log.all()
	if len(gates) != 1 || gates[0].Status != release.GateStatusFailed {
		t.Fatalf("gates = %+v, want one failed gate", gates)
	}
}

// The gates ride onto the promotion the deploy recorded, in the machine
// ledger, where `forge gate list`, `env history` and the timeline read them.
func TestRecordMigrationGates_FilesThemOnTheMachineLedger(t *testing.T) {
	store, err := ledgerfile.Open(t.TempDir(), "proj")
	if err != nil {
		t.Fatal(err)
	}
	ledger := envLedger{Bindings: machineBindingStore{store: store}}
	plan := promotePlan{Recorded: &release.Promotion{ID: "p-1", Env: "prod", Release: "v2"}}
	log := &migrationLog{}
	log.add(release.Gate{Name: "migrations", Status: release.GateStatusPassed, Summary: "goose applied; head 7"})

	recordMigrationGates(context.Background(), "prod", plan, ledger, log, promoteFollowOptions{jsonOut: true})
	got, err := store.Gates("prod", "p-1")
	if err != nil || len(got) != 1 || got[0].Name != "migrations" || got[0].Status != release.GateStatusPassed {
		t.Fatalf("gates on p-1 = %+v, %v", got, err)
	}
	recordMigrationGates(context.Background(), "prod", promotePlan{}, ledger, log, promoteFollowOptions{jsonOut: true})
	if again, _ := store.Gates("prod", "p-1"); len(again) != 1 {
		t.Errorf("a plan with no recorded promotion filed gates: %v", again)
	}
}

// A hosted ledger files the gate through its gate store.
func TestRecordMigrationGates_FilesThemOnAControlPlane(t *testing.T) {
	fake, store := hostedPromoteFixture(t, "v1")
	gstore := newGateTestStore(t, fake)
	useGateBackend(t, gateBackend{hosted: true, store: gstore, bindings: store})
	cur, _, _ := store.Current(context.Background(), "prod")
	log := &migrationLog{}
	log.add(release.Gate{Name: "migrations", Status: release.GateStatusFailed, Summary: "goose exited 1; head 6"})

	recordMigrationGates(context.Background(), "prod", promotePlan{Recorded: &cur},
		envLedger{Bindings: store, Releases: store, Hosted: true}, log, promoteFollowOptions{jsonOut: true})
	gates, err := gstore.listGates(context.Background(), cur.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(gates) != 1 || gates[0].Name != "migrations" || gates[0].Status != release.GateStatusFailed {
		t.Fatalf("gates on the control plane = %+v", gates)
	}
}

// The ordering contract, pinned where it is decided: before = [BEFORE_ALL] on
// a job bound to forge.OnExternal does NOT order it (the external provider
// runs its one group in declaration order and never reads `before`). That is
// why a migration is a step and not a job workload.
func TestExternalGroupsIgnoreBefore_WhyMigrationsAreAStep(t *testing.T) {
	ext := func(name, kind string, before []string) WorkloadEntity {
		w := externalWL(name)
		w.Kind = kind
		w.Spec.Kind = deployv1alpha1.WorkloadKind(kind)
		w.Spec.Before = before
		return w
	}
	e := &KCLEntities{Workloads: []WorkloadEntity{ext("api", "service", nil), ext("migrate", "job", []string{"*"})}}
	groups, err := buildDeployGroups("prod", e, "ns")
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) != 1 || groups[0].ProviderID != "external" {
		t.Fatalf("groups = %+v", groups)
	}
	var names []string
	for _, s := range groups[0].Services {
		names = append(names, s.Name)
	}
	if strings.Join(names, ",") != "api,migrate" {
		t.Fatalf("order = %v: the external group is in declaration order, so the gating job runs AFTER the service it gates", names)
	}
}

// migrationOrderProject is an env with one workload bound to forge.OnExternal,
// whose deploy hook appends "workload" to a log, and a migration step whose
// tool appends "migrate" (and exits migrateExit). Returns the project and log.
func migrationOrderProject(t *testing.T, migrateExit int) (dir, log string) {
	t.Helper()
	bin := t.TempDir()
	log = filepath.Join(bin, "order.log")
	script := func(name, line string, exit int) string {
		p := filepath.Join(bin, name)
		body := fmt.Sprintf("#!/bin/sh\necho %s >> '%s'\nexit %d\n", line, log, exit)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	migrate := script("migrate.sh", "migrate", migrateExit)
	deploy := script("deploy.sh", "workload", 0)
	dir = workloadURLProject(t, "prod", fmt.Sprintf(`    project = "acme"
    env = "prod"
    schema_only_databases = [forge.Database {
        name = "app"
        migrations = forge.DatabaseMigrations {driver = "custom", dir = "migrations", apply = [%q]}
    }]
    migration_steps = [forge.MigrationStep {database = "app", database_url = "APP_DB_URL"}]
    workloads = [fw.Workload {
        name = "api"
        image = "ghcr.io/acme/api:v1"
        runtime = forge.OnExternal {deploy = [%q]}
    }]`, migrate, deploy))
	return dir, log
}

// THE POINT OF THE STEP, end to end through `forge env deploy`'s own path: the
// project's migration tool runs BEFORE the external workload's deploy hook,
// and the gate the follow-through files carries the tool.
func TestRunDeploy_MigrationStepRunsBeforeTheWorkloadHook(t *testing.T) {
	if testing.Short() {
		t.Skip("evaluates KCL and runs the deploy; runs in task test")
	}
	kclplugin.Register()
	dir, log := migrationOrderProject(t, 0)
	t.Chdir(dir)
	useLedgerHome(t, t.TempDir())
	writeProjectName(t, dir, "acme")
	t.Setenv("APP_DB_URL", "postgres://u:pw@127.0.0.1:1/x")

	mig := &migrationLog{}
	var err error
	captureStdout(t, func() {
		err = runDeploy(context.Background(), "prod", deployOptions{imageTag: "v1", migrations: mig})
	})
	if err != nil {
		t.Fatalf("deploy: %v", err)
	}
	got, _ := os.ReadFile(log)
	if strings.TrimSpace(string(got)) != "migrate\nworkload" {
		t.Fatalf("order = %q, want the migration tool before the workload's deploy hook", got)
	}
	gates := mig.all()
	if len(gates) != 1 || gates[0].Name != "migrations" || gates[0].Status != release.GateStatusPassed || gates[0].Details["tool"] != "custom" {
		t.Fatalf("gates = %+v, want one passed migrations gate from the custom tool", gates)
	}
}

// A failing step refuses the deploy before ANY workload moves: the external
// workload's hook never runs, and the failed gate is kept for the ledger.
func TestRunDeploy_FailedMigrationStepStopsBeforeTheWorkloadHook(t *testing.T) {
	if testing.Short() {
		t.Skip("evaluates KCL and runs the deploy; runs in task test")
	}
	kclplugin.Register()
	dir, log := migrationOrderProject(t, 3)
	t.Chdir(dir)
	useLedgerHome(t, t.TempDir())
	writeProjectName(t, dir, "acme")
	t.Setenv("APP_DB_URL", "postgres://u:pw@127.0.0.1:1/x")

	mig := &migrationLog{}
	var err error
	captureStdout(t, func() {
		err = runDeploy(context.Background(), "prod", deployOptions{imageTag: "v1", migrations: mig})
	})
	if err == nil || !strings.Contains(err.Error(), "no workload of prod was deployed") {
		t.Fatalf("err = %v, want the failed step to refuse the deploy", err)
	}
	got, _ := os.ReadFile(log)
	if strings.TrimSpace(string(got)) != "migrate" {
		t.Fatalf("order = %q: the workload's hook ran although the migration failed", got)
	}
	gates := mig.all()
	if len(gates) != 1 || gates[0].Status != release.GateStatusFailed || gates[0].Details["exit_code"] != 3 {
		t.Fatalf("gates = %+v, want one failed gate with exit 3", gates)
	}
}
