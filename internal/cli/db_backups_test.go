package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/exitcode"
	"github.com/reliant-labs/forge/pkg/topology"
)

var updateDBBackupsGolden = flag.Bool("update-db-backups-golden", false, "rewrite testdata/db_backups/*.json from the current document")

// backupsFakeCP answers the reads `forge db backups` makes with canned
// protojson, or the error set for a procedure.
type backupsFakeCP struct {
	envs, status string
	// databases answers GetManagedDatabase by the requested database name.
	databases map[string]string
	errs      map[string]error
	calls     []string
	requests  []map[string]any
}

func (f *backupsFakeCP) Call(_ context.Context, procedure string, req, out any) error {
	f.calls = append(f.calls, procedure)
	if err := f.errs[procedure]; err != nil {
		return err
	}
	var body string
	switch procedure {
	case "controlplane.v1.DeployService/ListEnvironments":
		body = f.envs
	case "controlplane.v1.DeployService/GetStatus":
		body = f.status
	case procListDatabaseRestores:
		// A control plane older than restored copies (backupsFakeCP's
		// default); restoresFakeCP answers it.
		return &cloud.Error{HTTPStatus: 404, Code: cloud.CodeUnimplemented}
	case procGetManagedDatabase:
		r, _ := req.(map[string]any)
		f.requests = append(f.requests, r)
		name, _ := r["database"].(string)
		if err := f.errs[procGetManagedDatabase+"/"+name]; err != nil {
			return err
		}
		var ok bool
		if body, ok = f.databases[name]; !ok {
			return &cloud.Error{HTTPStatus: 404, Code: cloud.CodeNotFound, Message: fmt.Sprintf("managed database %q not found", name)}
		}
	default:
		return fmt.Errorf("unexpected call %s", procedure)
	}
	return json.Unmarshal([]byte(body), out)
}

const (
	backupsEnvs = `{"environments":[{"id":"env-1","name":"prod","project":"shop"}]}`
	// The status of a control plane on main today: the window lives in
	// DeployBackupStatus only.
	backupsStatus = `{"deployments":[
 {"deployment":{"id":"dep-db","name":"shop","tier":"DEPLOY_TIER_DATABASE",
  "observed":{"state":"DEPLOY_OBSERVED_STATE_READY","backup":{"lastSuccessfulBackup":"2026-11-30T03:12:05Z","walArchivingHealthy":true,"earliestRestorableTime":"2026-11-23T03:10:00Z"}}},
  "verdict":"DEPLOY_VERDICT_CONVERGED"}]}`
	backupsShop = `{"database":{"name":"shop","environmentId":"env-1","deploymentId":"dep-db","phase":"MANAGED_DATABASE_PHASE_READY",
 "tier":"single-instance","storageGibBound":10,"postgresVersion":"16","instances":1,
 "nextBackupAt":"2026-12-01T03:12:00Z","backupRetentionDays":7,
 "lastBackup":{"at":"2026-11-30T03:12:05Z","status":"MANAGED_DATABASE_BACKUP_STATUS_COMPLETED","sizeBytes":"432013312","kind":"MANAGED_DATABASE_BACKUP_KIND_SCHEDULED"},
 "recentBackups":[
  {"at":"2026-11-28T03:12:03Z","status":"MANAGED_DATABASE_BACKUP_STATUS_FAILED","kind":"MANAGED_DATABASE_BACKUP_KIND_SCHEDULED","error":"no bucket permission"},
  {"at":"2026-11-30T03:12:05Z","status":"MANAGED_DATABASE_BACKUP_STATUS_COMPLETED","sizeBytes":"432013312","kind":"MANAGED_DATABASE_BACKUP_KIND_SCHEDULED"},
  {"at":"2026-11-23T03:10:00Z","status":"MANAGED_DATABASE_BACKUP_STATUS_COMPLETED","sizeBytes":"1048576","kind":"MANAGED_DATABASE_BACKUP_KIND_FIRST"}]}}`
)

var backupsNow = time.Date(2026, 11, 30, 10, 4, 7, 0, time.UTC)

func hostedDB(name string) DatabaseEntity { return DatabaseEntity{Name: name, Runtime: RuntimeHosted} }

// stubDBBackups states the env's render and its control plane.
func stubDBBackups(t *testing.T, e *KCLEntities, cp *backupsFakeCP) {
	t.Helper()
	prevRender, prevOpen, prevProject := dbBackupsRender, dbBackupsOpen, hostedProjectName
	dbBackupsRender = func(context.Context, string, string) (*KCLEntities, error) { return e, nil }
	dbBackupsOpen = func(string, *KCLEntities) (deploytarget.HostedCaller, error) { return cp, nil }
	hostedProjectName = func() string { return "shop" }
	t.Cleanup(func() { dbBackupsRender, dbBackupsOpen, hostedProjectName = prevRender, prevOpen, prevProject })
}

func runBackupsJSON(t *testing.T, opts dbBackupsOptions) (dbBackupsDocument, []byte, error) {
	t.Helper()
	opts.jsonOut = true
	opts.now = func() time.Time { return backupsNow }
	var out bytes.Buffer
	err := runDBBackups(context.Background(), &out, t.TempDir(), opts)
	var doc dbBackupsDocument
	if jerr := json.Unmarshal(out.Bytes(), &doc); jerr != nil {
		t.Fatalf("not one JSON document: %v\n%s", jerr, out.String())
	}
	if doc.Schema != dbBackupsSchema || doc.Environment != opts.env {
		t.Fatalf("schema/environment = %q/%q", doc.Schema, doc.Environment)
	}
	if doc.ExitCode != exitcode.Of(err) || doc.OK != (err == nil) {
		t.Fatalf("envelope ok=%v exit_code=%d, process exits %d (%v)", doc.OK, doc.ExitCode, exitcode.Of(err), err)
	}
	return doc, out.Bytes(), err
}

func runBackupsText(t *testing.T, opts dbBackupsOptions) string {
	t.Helper()
	opts.now = func() time.Time { return backupsNow }
	var out bytes.Buffer
	if err := runDBBackups(context.Background(), &out, t.TempDir(), opts); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// checkGolden compares a --json document with testdata/db_backups/<name>.
// The document is a public v1 surface: a change here is a field added, never
// one renamed or removed.
func checkGolden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", "db_backups", name)
	// The command name follows the binary (forge, reliant forge); the golden
	// spells it forge.
	got = bytes.ReplaceAll(got, []byte(Name()+" db restore"), []byte("forge db restore"))
	if *updateDBBackupsGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update-db-backups-golden)", err)
	}
	if !bytes.Equal(want, got) {
		t.Errorf("the forge.db.backups/v1 document changed; fields may be added, never renamed or removed\n--- want %s\n%s\n--- got\n%s", path, want, got)
	}
}

func TestDBBackupsDocumentShape(t *testing.T) {
	cp := &backupsFakeCP{envs: backupsEnvs, status: backupsStatus, databases: map[string]string{"shop": backupsShop}}
	stubDBBackups(t, &KCLEntities{Databases: []DatabaseEntity{hostedDB("shop")}}, cp)
	doc, raw, err := runBackupsJSON(t, dbBackupsOptions{env: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "ready.json", raw)
	if len(cp.requests) != 1 || cp.requests[0]["project"] != "shop" || cp.requests[0]["environment"] != "prod" || cp.requests[0]["database"] != "shop" {
		t.Errorf("GetManagedDatabase requests = %v", cp.requests)
	}
	db := doc.Databases[0]
	if db.EarliestRestorableAt != "2026-11-23T03:10:00Z" || db.LatestRestorableAt != "2026-11-30T10:04:07Z" || db.LatestRestorableBasis != dbRestoreLatestContinuous {
		t.Errorf("window = %s .. %s (%s)", db.EarliestRestorableAt, db.LatestRestorableAt, db.LatestRestorableBasis)
	}
	// Newest first, whatever order the control plane sent.
	if db.Backups[0].At != "2026-11-30T03:12:05Z" || db.Backups[1].Status != "failed" || db.Backups[2].Kind != "first" {
		t.Errorf("backups = %+v", db.Backups)
	}

	out := runBackupsText(t, dbBackupsOptions{env: "prod"})
	for _, s := range []string{
		"shop (prod)  ready · 1 instance · 10 GiB",
		"restorable   any point from 2026-11-23 03:10 UTC to now (7d of 7d retention)   WAL archiving ok",
		"last backup  2026-11-30 03:12 UTC (scheduled, completed, 412.0 MiB)   next 2026-12-01 03:12 UTC",
		"retention    7 days",
		"no bucket permission", "1.0 MiB",
		"restore      " + Name() + " db restore prod --to <time>",
		"from 2026-11-23T03:10:00Z to 2026-11-30T10:04:07Z",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
}

// A control plane with C-1 reports the window on GetManagedDatabase itself;
// it wins over the status, and its additive fields are decoded.
func TestDBBackupsPrefersTheWindowGetManagedDatabaseReports(t *testing.T) {
	shop := strings.Replace(backupsShop, `"backupRetentionDays":7,`,
		`"backupRetentionDays":7,"effectiveRetentionDays":14,"earliestRestorableTime":"2026-11-16T03:10:00Z","lastBackupError":"slow upload","backupBytes":"2254857830",`, 1)
	cp := &backupsFakeCP{envs: backupsEnvs, status: backupsStatus, databases: map[string]string{"shop": shop}}
	stubDBBackups(t, &KCLEntities{Databases: []DatabaseEntity{hostedDB("shop")}}, cp)
	doc, _, err := runBackupsJSON(t, dbBackupsOptions{env: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	db := doc.Databases[0]
	if db.EarliestRestorableAt != "2026-11-16T03:10:00Z" || db.RetentionDays != 14 || db.LastBackupError != "slow upload" || db.BackupBytes != 2254857830 {
		t.Errorf("database = %+v", db)
	}
}

// The window is known only when a floor is reported: a status that carries
// none (and a GetManagedDatabase that predates C-1) leaves it unset rather
// than guessing one from the backup list.
func TestDBBackupsWindowAbsentWithoutAFloor(t *testing.T) {
	status := strings.Replace(backupsStatus, `,"earliestRestorableTime":"2026-11-23T03:10:00Z"`, ``, 1)
	cp := &backupsFakeCP{envs: backupsEnvs, status: status, databases: map[string]string{"shop": backupsShop}}
	stubDBBackups(t, &KCLEntities{Databases: []DatabaseEntity{hostedDB("shop")}}, cp)
	doc, _, err := runBackupsJSON(t, dbBackupsOptions{env: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	if db := doc.Databases[0]; db.EarliestRestorableAt != "" || db.LatestRestorableAt != "" || db.RestoreCommand != "" || len(db.Backups) != 3 {
		t.Errorf("database = %+v", db)
	}
	if out := runBackupsText(t, dbBackupsOptions{env: "prod"}); !strings.Contains(out, "restorable   -: the control plane reports no earliest restorable time") {
		t.Errorf("output:\n%s", out)
	}
}

func TestDBBackupsAbsentWALHealthDoesNotCapRecovery(t *testing.T) {
	status := `{"deployments":[]}`
	shop := strings.Replace(backupsShop, `"backupRetentionDays":7,`, `"earliestRestorableTime":"2026-11-23T03:10:00Z",`, 1)
	shop = strings.Replace(shop, `"nextBackupAt":"2026-12-01T03:12:00Z",`, ``, 1)
	cp := &backupsFakeCP{envs: backupsEnvs, status: status, databases: map[string]string{"shop": shop}}
	stubDBBackups(t, &KCLEntities{Databases: []DatabaseEntity{hostedDB("shop")}}, cp)
	doc, _, err := runBackupsJSON(t, dbBackupsOptions{env: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	db := doc.Databases[0]
	if !db.BackupsActive || db.BackupsActivityUnknown || db.EarliestRestorableAt != "2026-11-23T03:10:00Z" || db.LatestRestorableAt != "" || db.LatestRestorableBasis != "" || db.WALArchivingHealthy != nil {
		t.Fatalf("database = %+v", db)
	}
	if out := runBackupsText(t, dbBackupsOptions{env: "prod"}); !strings.Contains(out, "to unknown") || strings.Contains(out, "to now") || strings.Contains(out, "newest completed base backup") {
		t.Errorf("invented upper bound:\n%s", out)
	}
	obs := dbRestoreWindowOf(context.Background(), t.TempDir(), "prod", "shop", backupsNow)
	if obs.Earliest.IsZero() || !obs.Latest.IsZero() || obs.LatestBasis != "" || obs.Unknown != "" {
		t.Fatalf("restore observation = %+v", obs)
	}
	if warning := dbRestoreWindowWarning("shop", "2026-11-30T09:00:00Z", backupsNow, obs); warning != "" {
		t.Errorf("valid PIT warned against: %s", warning)
	}
}

func TestDBBackupsActivityFromPartialResponses(t *testing.T) {
	healthy := false
	for _, tt := range []struct {
		name   string
		wire   wireManagedDatabase
		backup *topology.Backup
	}{
		{name: "history", wire: wireManagedDatabase{RecentBackups: []wireManagedDBBackup{{Status: "MANAGED_DATABASE_BACKUP_STATUS_RUNNING"}}}},
		{name: "last backup", wire: wireManagedDatabase{LastBackup: &wireManagedDBBackup{}}},
		{name: "WAL observation", wire: wireManagedDatabase{WALArchivingHealthy: &healthy}},
		{name: "status", backup: &topology.Backup{}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			db := dbBackupsOf(tt.wire, tt.backup, backupsNow)
			if !db.BackupsActive || db.BackupsActivityUnknown {
				t.Errorf("backup evidence ignored: %+v", db)
			}
		})
	}
	db := dbBackupsOf(wireManagedDatabase{}, nil, backupsNow)
	if db.BackupsActive || !db.BackupsActivityUnknown {
		t.Errorf("absent evidence is not known-inactive: %+v", db)
	}
}

func TestDBBackupsWindowEndsAtTheLastBackupWhenWALIsNotArchiving(t *testing.T) {
	status := strings.Replace(backupsStatus, `"walArchivingHealthy":true,`, `"lastError":"archive command failed",`, 1)
	cp := &backupsFakeCP{envs: backupsEnvs, status: status, databases: map[string]string{"shop": backupsShop}}
	stubDBBackups(t, &KCLEntities{Databases: []DatabaseEntity{hostedDB("shop")}}, cp)
	doc, _, err := runBackupsJSON(t, dbBackupsOptions{env: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	db := doc.Databases[0]
	if db.LatestRestorableAt != "2026-11-30T03:12:05Z" || db.LatestRestorableBasis != dbRestoreLatestLastBackup ||
		db.WALArchivingHealthy == nil || *db.WALArchivingHealthy || db.LastBackupError != "archive command failed" {
		t.Errorf("database = %+v", db)
	}
	if out := runBackupsText(t, dbBackupsOptions{env: "prod"}); !strings.Contains(out, "NOT ARCHIVING") || !strings.Contains(out, "the newest completed base backup") {
		t.Errorf("output:\n%s", out)
	}
}

func TestDBBackupsNormalizesWindowAcrossReads(t *testing.T) {
	for _, tt := range []struct {
		name, statusBackup, floor, latest string
		healthy                           bool
	}{
		{"stale status", "2026-11-22T03:10:00Z", "2026-11-23T03:10:00Z", "2026-11-30T03:12:05Z", false},
		{"newer status", "2026-11-30T04:00:00Z", "2026-11-23T03:10:00Z", "2026-11-30T04:00:00Z", false},
		{"equal bounds", "2026-11-22T03:10:00Z", "2026-11-30T03:12:05Z", "2026-11-30T03:12:05Z", false},
		{"floor after backup", "2026-11-22T03:10:00Z", "2026-11-30T04:00:00Z", "", false},
		{"floor after now", "2026-11-22T03:10:00Z", "2026-12-01T00:00:00Z", "", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			status := strings.Replace(backupsStatus, "2026-11-30T03:12:05Z", tt.statusBackup, 1)
			status = strings.Replace(status, "2026-11-23T03:10:00Z", tt.floor, 1)
			status = strings.Replace(status, `"walArchivingHealthy":true`, fmt.Sprintf(`"walArchivingHealthy":%t`, tt.healthy), 1)
			cp := &backupsFakeCP{envs: backupsEnvs, status: status, databases: map[string]string{"shop": backupsShop}}
			stubDBBackups(t, &KCLEntities{Databases: []DatabaseEntity{hostedDB("shop")}}, cp)
			doc, _, err := runBackupsJSON(t, dbBackupsOptions{env: "prod"})
			if err != nil {
				t.Fatal(err)
			}
			db := doc.Databases[0]
			if db.LatestRestorableAt != tt.latest {
				t.Fatalf("latest = %q, want %q", db.LatestRestorableAt, tt.latest)
			}
			if tt.latest == "" {
				if db.EarliestRestorableAt != "" || db.LatestRestorableBasis != "" || db.RestoreCommand != "" {
					t.Errorf("inconsistent window advertised: %+v", db)
				}
				if out := runBackupsText(t, dbBackupsOptions{env: "prod"}); strings.Contains(out, "any point from") || strings.Contains(out, "db restore") {
					t.Errorf("inconsistent window advertised:\n%s", out)
				}
			} else if db.EarliestRestorableAt != tt.floor || db.LatestRestorableBasis != dbRestoreLatestLastBackup || db.RestoreCommand == "" || db.LastSuccessfulBackupAt != tt.latest {
				t.Errorf("database = %+v", db)
			}
		})
	}
}

// A free claimable database has no backups at all: a successful answer that
// says so, with no window and no restore command.
func TestDBBackupsClaimableDatabaseHasNone(t *testing.T) {
	status := `{"deployments":[{"deployment":{"id":"dep-db","name":"shop","tier":"DEPLOY_TIER_DATABASE","observed":{"state":"DEPLOY_OBSERVED_STATE_READY"}}}]}`
	cp := &backupsFakeCP{envs: backupsEnvs, status: status, databases: map[string]string{"shop": `{"database":{"name":"shop","phase":"MANAGED_DATABASE_PHASE_READY","instances":1,"storageGibBound":1}}`}}
	stubDBBackups(t, &KCLEntities{Databases: []DatabaseEntity{hostedDB("shop")}}, cp)
	doc, raw, err := runBackupsJSON(t, dbBackupsOptions{env: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "claimable.json", raw)
	if db := doc.Databases[0]; db.BackupsActive || db.WALArchivingHealthy != nil || db.Backups == nil || len(db.Backups) != 0 {
		t.Errorf("database = %+v", db)
	}
	if out := runBackupsText(t, dbBackupsOptions{env: "prod"}); !strings.Contains(out, "no backup activity state") || strings.Contains(out, "db restore") {
		t.Errorf("output:\n%s", out)
	}
}

// A new database before its first backup completes: active, nothing to
// restore yet.
func TestDBBackupsBeforeTheFirstBackupCompletes(t *testing.T) {
	status := `{"deployments":[{"deployment":{"id":"dep-db","name":"shop","tier":"DEPLOY_TIER_DATABASE","observed":{"state":"DEPLOY_OBSERVED_STATE_READY","backup":{"walArchivingHealthy":true}}}}]}`
	shop := `{"database":{"name":"shop","phase":"MANAGED_DATABASE_PHASE_READY","backupRetentionDays":7,"nextBackupAt":"2026-12-01T03:12:00Z",
 "recentBackups":[{"at":"2026-11-30T10:00:00Z","status":"MANAGED_DATABASE_BACKUP_STATUS_RUNNING","kind":"MANAGED_DATABASE_BACKUP_KIND_FIRST"}]}}`
	cp := &backupsFakeCP{envs: backupsEnvs, status: status, databases: map[string]string{"shop": shop}}
	stubDBBackups(t, &KCLEntities{Databases: []DatabaseEntity{hostedDB("shop")}}, cp)
	doc, _, err := runBackupsJSON(t, dbBackupsOptions{env: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	if db := doc.Databases[0]; !db.BackupsActive || db.LatestRestorableAt != "" || db.RestoreCommand != "" || db.LastBackup == nil || db.LastBackup.Status != "running" {
		t.Errorf("database = %+v", db)
	}
	if out := runBackupsText(t, dbBackupsOptions{env: "prod"}); !strings.Contains(out, "nothing yet: no base backup has completed") {
		t.Errorf("output:\n%s", out)
	}
}

// Every hosted database of the env, one block each; the others are named,
// and the restore command names its database.
func TestDBBackupsListsEveryHostedDatabase(t *testing.T) {
	ledger := strings.ReplaceAll(backupsShop, `"name":"shop"`, `"name":"ledger"`)
	cp := &backupsFakeCP{envs: backupsEnvs, status: backupsStatus, databases: map[string]string{"shop": backupsShop, "ledger": ledger}}
	cluster := DatabaseEntity{Name: "cache", Runtime: RuntimeCluster, Namespace: "shop-prod"}
	stubDBBackups(t, &KCLEntities{Databases: []DatabaseEntity{hostedDB("shop"), hostedDB("ledger"), hostedDB("audit"), cluster}}, cp)
	doc, _, err := runBackupsJSON(t, dbBackupsOptions{env: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Databases) != 2 || doc.Databases[0].Name != "shop" || doc.Databases[1].Name != "ledger" {
		t.Fatalf("databases = %+v", doc.Databases)
	}
	if got := doc.Databases[0].RestoreCommand; got != Name()+" db restore prod --to <time> --database shop" {
		t.Errorf("restore command = %q", got)
	}
	// ledger has no status row: no floor, so no window.
	if doc.Databases[1].RestoreCommand != "" {
		t.Errorf("ledger = %+v", doc.Databases[1])
	}
	skipped := map[string]string{}
	for _, s := range doc.Skipped {
		skipped[s.Name] = s.Reason
	}
	if skipped["cache"] != dbBackupsNotHosted || skipped["audit"] != dbBackupsNotDeployed || len(skipped) != 2 {
		t.Errorf("skipped = %+v", doc.Skipped)
	}
	// --database names one: not deployed is then the answer, not a skip.
	doc, _, err = runBackupsJSON(t, dbBackupsOptions{env: "prod", database: "audit"})
	if exitcode.Of(err) != exitWrong || doc.Reason != dbBackupsNotDeployed {
		t.Errorf("--database audit: exit %d reason %q (%v)", exitcode.Of(err), doc.Reason, err)
	}
}

func TestDBBackupsRefusesWhatItCannotList(t *testing.T) {
	cluster := DatabaseEntity{Name: "shop", Runtime: RuntimeCluster, Namespace: "shop-prod"}
	for _, tc := range []struct {
		name     string
		e        *KCLEntities
		database string
		reason   string
		inMsg    string
	}{
		{"none declared", &KCLEntities{}, "", dbBackupsNoManagedDatabase, "declares no managed database"},
		{"unknown name", &KCLEntities{Databases: []DatabaseEntity{hostedDB("shop")}}, "orders", dbBackupsDatabaseNotFound, "it declares shop"},
		{"external", &KCLEntities{ExternalDatabases: []ExternalDatabaseEntity{{Name: "warehouse"}}}, "warehouse", dbBackupsNotManaged, "forge.ExternalDatabase"},
		{"on a cluster", &KCLEntities{Databases: []DatabaseEntity{cluster}}, "", dbBackupsNotHosted, "kubectl get backups.postgresql.cnpg.io -n shop-prod"},
		{"named, on a cluster", &KCLEntities{Databases: []DatabaseEntity{hostedDB("ledger"), cluster}}, "shop", dbBackupsNotHosted, "not on Reliant hosting"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cp := &backupsFakeCP{}
			stubDBBackups(t, tc.e, cp)
			doc, _, err := runBackupsJSON(t, dbBackupsOptions{env: "prod", database: tc.database})
			if exitcode.Of(err) != exitWrong || doc.Reason != tc.reason || !strings.Contains(doc.Error, tc.inMsg) || doc.Databases != nil {
				t.Fatalf("exit %d reason %q error %q databases %+v; want exit 1, %q, %q", exitcode.Of(err), doc.Reason, doc.Error, doc.Databases, tc.reason, tc.inMsg)
			}
			if len(cp.calls) != 0 {
				t.Errorf("refused before the control plane, yet called %v", cp.calls)
			}
		})
	}
}

func TestDBBackupsControlPlaneAnswers(t *testing.T) {
	shop := map[string]string{"shop": backupsShop}
	for _, tc := range []struct {
		name   string
		cp     *backupsFakeCP
		exit   int
		reason string
		inMsg  string
	}{
		{"never deployed", &backupsFakeCP{envs: `{"environments":[]}`}, exitWrong, dbBackupsNotDeployed, "nothing has been deployed"},
		{"database not there", &backupsFakeCP{envs: backupsEnvs, status: backupsStatus}, exitWrong, dbBackupsNotDeployed, "deploy the env"},
		{"refused", &backupsFakeCP{envs: backupsEnvs, status: backupsStatus, databases: shop, errs: map[string]error{
			procGetManagedDatabase: &cloud.Error{HTTPStatus: 403, Code: cloud.CodePermissionDenied, Reason: "not_a_member", Message: "you are not a member of this organization"},
		}}, exitWrong, "not_a_member", "not a member"},
		{"older control plane", &backupsFakeCP{envs: backupsEnvs, status: backupsStatus, errs: map[string]error{
			procGetManagedDatabase: &cloud.Error{HTTPStatus: 501, Code: cloud.CodeUnimplemented},
		}}, exitUndetermined, "", "does not serve DeployService/GetManagedDatabase"},
		{"unavailable", &backupsFakeCP{envs: backupsEnvs, status: backupsStatus, errs: map[string]error{
			procGetManagedDatabase: &cloud.Error{HTTPStatus: 503, Code: "unavailable", Message: "the database's status could not be read; retry"},
		}}, exitUndetermined, "", "retry"},
		{"status unreachable", &backupsFakeCP{envs: backupsEnvs, errs: map[string]error{
			"controlplane.v1.DeployService/GetStatus": fmt.Errorf("dial tcp: connection refused"),
		}}, exitUndetermined, "", "could not be reached"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stubDBBackups(t, &KCLEntities{Databases: []DatabaseEntity{hostedDB("shop")}}, tc.cp)
			doc, _, err := runBackupsJSON(t, dbBackupsOptions{env: "prod"})
			if exitcode.Of(err) != tc.exit || doc.Reason != tc.reason || !strings.Contains(doc.Error, tc.inMsg) {
				t.Fatalf("exit %d reason %q error %q; want exit %d, %q, %q", exitcode.Of(err), doc.Reason, doc.Error, tc.exit, tc.reason, tc.inMsg)
			}
		})
	}
}

// `forge db restore` checks --to against the source's observed window, and
// falls back to the platform default only when it cannot read one.
func TestDBRestoreWindowWarning(t *testing.T) {
	now := backupsNow
	earliest := time.Date(2026, 11, 23, 3, 10, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		pit  string
		obs  dbRestoreObserved
		want string
	}{
		{"inside the observed window", "2026-11-24T00:00:00Z", dbRestoreObserved{Earliest: earliest, RetentionDays: 7}, ""},
		{"before the observed floor", "2026-11-23T03:00:00Z", dbRestoreObserved{Earliest: earliest, RetentionDays: 7}, "before shop's earliest restorable time, 2026-11-23T03:10:00Z"},
		// A floor later than the retention says (a new database): the floor wins.
		{"after retention, before a recent floor", "2026-11-29T00:00:00Z", dbRestoreObserved{Earliest: now.Add(-time.Hour), RetentionDays: 7}, "earliest restorable time"},
		{"before the floor within 14-day retention", now.Add(-10 * 24 * time.Hour).Format(time.RFC3339), dbRestoreObserved{Earliest: now.Add(-7 * 24 * time.Hour), RetentionDays: 14}, "earliest restorable time"},
		{"a 14-day retention keeps 10 days ago", "2026-11-20T10:00:00Z", dbRestoreObserved{RetentionDays: 14}, ""},
		{"past the observed retention", "2026-11-01T10:00:00Z", dbRestoreObserved{RetentionDays: 14}, "keeps 14 days of backups"},
		{"unknown: platform default", "2026-11-01T10:00:00Z", dbRestoreObserved{Unknown: "signed out"}, "(platform default; forge could not read shop's own window: signed out)"},
		{"unknown, recent", "2026-11-29T10:00:00Z", dbRestoreObserved{Unknown: "signed out"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := dbRestoreWindowWarning("shop", tc.pit, now, tc.obs)
			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Errorf("warning = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDBRestoreObservedUpperBound(t *testing.T) {
	for _, healthy := range []bool{false, true} {
		t.Run(fmt.Sprintf("WAL healthy=%t", healthy), func(t *testing.T) {
			status := strings.ReplaceAll(backupsStatus, `"walArchivingHealthy":true`, fmt.Sprintf(`"walArchivingHealthy":%t`, healthy))
			cp := &backupsFakeCP{envs: backupsEnvs, status: status, databases: map[string]string{"shop": backupsShop}}
			stubDBBackups(t, &KCLEntities{Databases: []DatabaseEntity{hostedDB("shop")}}, cp)
			obs := dbRestoreWindowOf(context.Background(), t.TempDir(), "prod", "shop", backupsNow)
			latest := "2026-11-30T03:12:05Z"
			basis := dbRestoreLatestLastBackup
			if healthy {
				latest = backupsNow.Format(time.RFC3339)
				basis = dbRestoreLatestContinuous
			}
			if obs.Latest.Format(time.RFC3339) != latest || obs.LatestBasis != basis {
				t.Fatalf("latest = %s (%s), want %s (%s)", obs.Latest, obs.LatestBasis, latest, basis)
			}
			// After the newest base backup but within retention: only continuous
			// WAL makes this point restorable.
			warning := dbRestoreWindowWarning("shop", "2026-11-30T04:00:00Z", backupsNow, obs)
			if healthy {
				if warning != "" {
					t.Fatalf("healthy WAL warning = %q", warning)
				}
			} else if !strings.Contains(warning, "after shop's latest restorable time, "+latest) || !strings.Contains(warning, "newest completed base backup") {
				t.Fatalf("unhealthy WAL warning = %q", warning)
			}
			if warning := dbRestoreWindowWarning("shop", latest, backupsNow, obs); warning != "" {
				t.Fatalf("warning at inclusive upper bound = %q", warning)
			}
		})
	}
}

func TestDBBackupSize(t *testing.T) {
	for n, want := range map[int64]string{512: "512 B", 1536: "1.5 KiB", 1 << 20: "1.0 MiB", 5 << 30: "5.0 GiB"} {
		if got := dbBackupSize(n); got != want {
			t.Errorf("dbBackupSize(%d) = %q, want %q", n, got, want)
		}
	}
}

// backupsRestores is a ListDatabaseRestores answer: a ready copy restored to
// a moment, one restoring to the latest point, a failed one, one adopted,
// and one of another database.
const backupsRestores = `{"restores":[
 {"id":"r-5","environmentId":"env-1","sourceDatabase":"audit","targetDatabase":"audit-restore-202611300900","state":"DATABASE_RESTORE_STATE_READY","createdAt":"2026-11-30T09:00:00Z","readyAt":"2026-11-30T09:06:00Z","expiresAt":"2026-12-14T09:06:00Z"},
 {"id":"r-4","environmentId":"env-1","sourceDatabase":"shop","targetDatabase":"shop-latest","state":"DATABASE_RESTORE_STATE_RESTORING","createdAt":"2026-11-30T10:00:00Z"},
 {"id":"r-3","environmentId":"env-1","sourceDatabase":"shop","pointInTime":"2026-11-29T12:00:00.250Z","targetDatabase":"shop-restore-202611291200","state":"DATABASE_RESTORE_STATE_READY","createdAt":"2026-11-30T08:00:00Z","readyAt":"2026-11-30T08:05:00Z","expiresAt":"2026-12-14T08:05:00Z","latestExpiresAt":"2027-01-29T08:00:00Z"},
 {"id":"r-2","environmentId":"env-1","sourceDatabase":"shop","targetDatabase":"shop-bad","state":"DATABASE_RESTORE_STATE_FAILED","failureReason":"point_in_time_out_of_window","createdAt":"2026-11-29T08:00:00Z"},
 {"id":"r-1","environmentId":"env-1","sourceDatabase":"shop","pointInTime":"2026-11-20T00:00:00Z","targetDatabase":"shop-old","state":"DATABASE_RESTORE_STATE_ADOPTED","createdAt":"2026-11-21T00:00:00Z","adoptedAt":"2026-11-22T00:00:00Z"}]}`

// restoresFakeCP is backupsFakeCP that also answers ListDatabaseRestores.
type restoresFakeCP struct {
	*backupsFakeCP
	restores string
	err      error
}

func (f *restoresFakeCP) Call(ctx context.Context, procedure string, req, out any) error {
	if procedure != procListDatabaseRestores {
		return f.backupsFakeCP.Call(ctx, procedure, req, out)
	}
	f.calls = append(f.calls, procedure)
	if f.err != nil {
		return f.err
	}
	if r, _ := req.(map[string]any); r["project"] != "shop" || r["environment"] != "prod" {
		return fmt.Errorf("ListDatabaseRestores request = %v", req)
	}
	return json.Unmarshal([]byte(f.restores), out)
}

func stubDBBackupsRestores(t *testing.T, e *KCLEntities, cp *restoresFakeCP) {
	t.Helper()
	stubDBBackups(t, e, cp.backupsFakeCP)
	dbBackupsOpen = func(string, *KCLEntities) (deploytarget.HostedCaller, error) { return cp, nil }
}

// The env's restored copies are listed beside its backups: name, source,
// state, the moment restored to and the expiry, with the adopt command of a
// ready one; --database narrows them to its own.
func TestDBBackupsListsRestoredCopies(t *testing.T) {
	cp := &restoresFakeCP{backupsFakeCP: &backupsFakeCP{envs: backupsEnvs, status: backupsStatus, databases: map[string]string{"shop": backupsShop}}, restores: backupsRestores}
	stubDBBackupsRestores(t, &KCLEntities{Databases: []DatabaseEntity{hostedDB("shop")}}, cp)

	doc, _, err := runBackupsJSON(t, dbBackupsOptions{env: "prod", database: "shop"})
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Restores) != 4 {
		t.Fatalf("restores of shop = %+v, want 4 (not audit's)", doc.Restores)
	}
	r3 := doc.Restores[1]
	if r3.ID != "r-3" || r3.Name != "shop-restore-202611291200" || r3.SourceDatabase != "shop" || r3.State != "ready" ||
		r3.RestoredTo != "2026-11-29T12:00:00Z" || r3.RestoredToLatest || r3.ExpiresAt != "2026-12-14T08:05:00Z" ||
		r3.LatestExpiresAt != "2027-01-29T08:00:00Z" || r3.AdoptCommand != Name()+" db restore prod --adopt r-3" {
		t.Errorf("ready restore = %+v", r3)
	}
	if r4 := doc.Restores[0]; !r4.RestoredToLatest || r4.RestoredTo != "" || r4.RequestedAt != "2026-11-30T10:00:00Z" || r4.AdoptCommand != "" {
		t.Errorf("latest restore = %+v", r4)
	}
	if r2 := doc.Restores[2]; r2.State != "failed" || r2.FailureReason != "point_in_time_out_of_window" {
		t.Errorf("failed restore = %+v", r2)
	}
	if r1 := doc.Restores[3]; r1.State != "adopted" || r1.AdoptedAt != "2026-11-22T00:00:00Z" {
		t.Errorf("adopted restore = %+v", r1)
	}

	out := runBackupsText(t, dbBackupsOptions{env: "prod"})
	for _, s := range []string{
		"restored copies",
		"latest archived (requested 2026-11-30 10:00 UTC)",
		"failed: point_in_time_out_of_window",
		"audit-restore-202611300900",
		"adopt shop-restore-202611291200: " + Name() + " db restore prod --adopt r-3",
		"1 finished (adopted, discarded or expired): --json lists them",
	} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	// The ready copy's row: its source, state, moment and expiry.
	row := ""
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "shop-restore-202611291200 ") {
			row = strings.Join(strings.Fields(l), " ")
		}
	}
	if row != "shop-restore-202611291200 shop ready 2026-11-29 12:00 UTC 2026-12-14 08:05 UTC (in 13d)" {
		t.Errorf("ready copy row = %q:\n%s", row, out)
	}
	if strings.Contains(out, "shop-old") {
		t.Errorf("an adopted copy is listed among the live ones:\n%s", out)
	}
}

// A failed restores read never fails the backups answer; it is named. A
// control plane that does not serve the read lists none and says nothing.
func TestDBBackupsRestoresReadFailures(t *testing.T) {
	cp := &restoresFakeCP{backupsFakeCP: &backupsFakeCP{envs: backupsEnvs, status: backupsStatus, databases: map[string]string{"shop": backupsShop}},
		err: &cloud.Error{HTTPStatus: 503, Code: cloud.CodeUnavailable, Message: "try later"}}
	stubDBBackupsRestores(t, &KCLEntities{Databases: []DatabaseEntity{hostedDB("shop")}}, cp)
	doc, _, err := runBackupsJSON(t, dbBackupsOptions{env: "prod"})
	if err != nil || len(doc.Databases) != 1 || doc.Restores != nil || !strings.Contains(doc.RestoresError, "try later") {
		t.Fatalf("err %v, document %+v", err, doc)
	}
	if out := runBackupsText(t, dbBackupsOptions{env: "prod"}); !strings.Contains(out, "restored copies: could not be read: try later") {
		t.Errorf("output:\n%s", out)
	}

	cp.err = &cloud.Error{HTTPStatus: 404, Code: cloud.CodeUnimplemented}
	doc, raw, err := runBackupsJSON(t, dbBackupsOptions{env: "prod"})
	if err != nil || doc.Restores != nil || doc.RestoresError != "" || strings.Contains(string(raw), "restores") {
		t.Fatalf("err %v, an unserved read left %s", err, raw)
	}
	if out := runBackupsText(t, dbBackupsOptions{env: "prod"}); strings.Contains(out, "restored copies") {
		t.Errorf("an unserved read printed restores:\n%s", out)
	}
}
