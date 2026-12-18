package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// The scaffolded shape: a top-level _db, read by the workloads through
// `_db.name`, plus a hand-written forge.DatabaseRef and a databaseRef entry.
const dbAdoptScaffold = `import forge

_db = forge.ManagedDatabase {
    name = "shop"
    runtime = forge.OnHosted {}
    spec = {storageGiB = 10}
}

_hosted = lambda w: forge.Workload -> forge.Workload {
    envbase.hosted(w, cfg, _db.name)
}

_worker = forge.Workload {
    name = "worker"
    env = {
        DATABASE_URL = forge.DatabaseRef {name = "shop"}
        AUDIT_URL = forge.DatabaseRef {name = "audit"}
    }
}

_job = {env = [{name = "DATABASE_URL", databaseRef = {name = "shop", key = "uri"}}]}

bundle = forge.Bundle {
    project = "shop"
    databases = [_db]
}
`

func TestAdoptionDeclaresTheRestoredCopyBesideItsSource(t *testing.T) {
	got, source, _, err := declareRestoreInKCL(dbRestoreScaffold, &dbRestoreEdit{
		name: "shop-restore-202612081500", pointInTime: "2026-12-08T14:30:00Z", storageGiB: 20, adopt: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := `# shop as it was at 2026-12-08T14:30:00Z: the restored copy the platform made, adopted into the app
# (forge db restore --adopt). The restore block records where it came from; it is never replayed.
_shop_restore_202612081500 = forge.ManagedDatabase {
    name = "shop-restore-202612081500"
    runtime = forge.OnHosted {}
    spec = {
        storageGiB = 20
        restore = {
            sourceDatabase = "shop"
            pointInTime = "2026-12-08T14:30:00Z"
        }
    }
}
`
	if source != "shop" || !strings.Contains(got, want) || !strings.Contains(got, "databases = [_db, _shop_restore_202612081500]") {
		t.Errorf("source %q, got:\n%s", source, got)
	}
	// An adoption of a name main.k already declares is answered as such.
	if _, _, _, err := declareRestoreInKCL(got, &dbRestoreEdit{name: "shop-restore-202612081500", adopt: true, source: "shop"}); !errors.As(err, new(errDBAdoptDeclared)) {
		t.Errorf("re-adopting a declared copy: err = %v, want errDBAdoptDeclared", err)
	}
}

// --repoint rewrites every reference it can see, and nothing inside either
// database's own declaration: the copy's restore block keeps naming the
// source, and the Bundle still lists both.
func TestRepointInKCLRewritesEveryReferenceToTheSource(t *testing.T) {
	declared, _, _, err := declareRestoreInKCL(dbAdoptScaffold, &dbRestoreEdit{name: "shop-restored", adopt: true})
	if err != nil {
		t.Fatal(err)
	}
	got, err := repointInKCL(declared, "shop", "shop-restored")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"envbase.hosted(w, cfg, _shop_restored.name)",
		`DATABASE_URL = forge.DatabaseRef {name = "shop-restored"}`,
		`AUDIT_URL = forge.DatabaseRef {name = "audit"}`,
		`databaseRef = {name = "shop-restored", key = "uri"}`,
		`sourceDatabase = "shop"`,
		"databases = [_db, _shop_restored]",
		"_db = forge.ManagedDatabase {\n    name = \"shop\"",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("repointed file lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "_db.name") || strings.Contains(got, `DatabaseRef {name = "shop"}`) {
		t.Errorf("a reference to the source is left:\n%s", got)
	}
	// Nothing to rewrite: refused, nothing returned.
	if _, err := repointInKCL(dbRestoreScaffold, "shop", "shop-restored"); err == nil {
		t.Error("a file with no reference to the source was repointed")
	}
}

// fakeAdoptPlane is a control plane answering ListDatabaseRestores (unless
// unserved) and GetManagedDatabase.
type fakeAdoptPlane struct {
	restores []wireDatabaseRestore
	unserved bool
	dbs      map[string]wireManagedDatabaseRef
	dbErr    error
	calls    []string
}

func (f *fakeAdoptPlane) Call(_ context.Context, proc string, req, out any) error {
	f.calls = append(f.calls, proc)
	var body any
	switch proc {
	case procListDatabaseRestores:
		if f.unserved {
			return &cloud.Error{Code: cloud.CodeUnimplemented, HTTPStatus: 404}
		}
		body = map[string]any{"restores": f.restores}
	case procGetManagedDatabaseRPC:
		if f.dbErr != nil {
			return f.dbErr
		}
		name, _ := req.(map[string]any)["database"].(string)
		db, ok := f.dbs[name]
		if !ok {
			return &cloud.Error{Code: cloud.CodeNotFound, HTTPStatus: 404, Message: "no such database"}
		}
		body = map[string]any{"database": db}
	default:
		return &cloud.Error{Code: cloud.CodeUnimplemented}
	}
	b, _ := json.Marshal(body)
	return json.Unmarshal(b, out)
}

// adoptHarness writes main.k, and stubs the control plane and the render. The
// render answers what the file on disk declares: a database per declared
// name, and each workload reading what the file's references name.
func adoptHarness(t *testing.T, src string, plane *fakeAdoptPlane) (dir string, read func() string) {
	t.Helper()
	dir = t.TempDir()
	path := filepath.Join(dir, "deploy", "kcl", "prod", "main.k")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	read = func() string {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	origOpen, origRender, origProject := dbAdoptOpen, dbAdoptRender, hostedProjectName
	t.Cleanup(func() { dbAdoptOpen, dbAdoptRender, hostedProjectName = origOpen, origRender, origProject })
	hostedProjectName = func() string { return "shop" }
	dbAdoptOpen = func(context.Context, string) (dbAdoptCaller, error) { return plane, nil }
	dbAdoptRender = func(context.Context, string, string) (*KCLEntities, error) { return renderAdoptFixture(read()), nil }
	return dir, read
}

// renderAdoptFixture is a stand-in for the KCL render of dbAdoptScaffold and
// its edits: the declared databases, and workload "api" reading whatever
// `_<x>.name` names, "worker" whatever its DatabaseRef names.
func renderAdoptFixture(src string) *KCLEntities {
	e := &KCLEntities{}
	for _, name := range []string{"shop", "shop-restored", "audit"} {
		if strings.Contains(src, `name = "`+name+`"`+"\n    runtime = forge.OnHosted {}") {
			e.Databases = append(e.Databases, DatabaseEntity{Name: name, Runtime: RuntimeHosted})
		}
	}
	ref := func(db string) deployv1alpha1.EnvVar {
		return deployv1alpha1.EnvVar{Name: "DATABASE_URL", DatabaseRef: &deployv1alpha1.DatabaseRef{Name: db}}
	}
	api := "shop"
	if strings.Contains(src, "_shop_restored.name") {
		api = "shop-restored"
	}
	e.Workloads = append(e.Workloads, WorkloadEntity{Name: "api", Spec: deployv1alpha1.WorkloadSpec{Env: []deployv1alpha1.EnvVar{ref(api)}}})
	if strings.Contains(src, `DATABASE_URL = forge.DatabaseRef {name = "shop-restored"}`) {
		e.Workloads = append(e.Workloads, WorkloadEntity{Name: "worker", Spec: deployv1alpha1.WorkloadSpec{Env: []deployv1alpha1.EnvVar{ref("shop-restored")}}})
	} else if strings.Contains(src, `DATABASE_URL = forge.DatabaseRef {name = "shop"}`) {
		e.Workloads = append(e.Workloads, WorkloadEntity{Name: "worker", Spec: deployv1alpha1.WorkloadSpec{Env: []deployv1alpha1.EnvVar{ref("shop")}}})
	}
	return e
}

func readyRestore() wireDatabaseRestore {
	return wireDatabaseRestore{
		ID: "r-1", SourceDatabase: "shop", PointInTime: "2026-12-08T14:30:00.500Z", TargetDatabase: "shop-restored",
		State: restoreStateReady, CreatedAt: "2026-12-08T15:00:00Z", ExpiresAt: "2026-12-22T15:10:00Z",
	}
}

// By restore id, with --repoint: the declaration (at the copy's size, with
// its provenance) and every reference switched, kept because the render
// shows every reader of the source now reading the copy.
func TestRunDBRestoreAdoptDeclaresAndRepoints(t *testing.T) {
	plane := &fakeAdoptPlane{
		restores: []wireDatabaseRestore{readyRestore()},
		dbs:      map[string]wireManagedDatabaseRef{"shop-restored": {Name: "shop-restored", Origin: managedDatabaseOriginRestore, StorageGiBBound: 20}},
	}
	dir, read := adoptHarness(t, dbAdoptScaffold, plane)

	// --dry-run: the diff, nothing written.
	var out bytes.Buffer
	doc := &dbAdoptDocument{}
	if err := runDBRestoreAdopt(context.Background(), &out, dir, "prod", dbRestoreOptions{adopt: "r-1", repoint: true, dryRun: true}, doc); err != nil {
		t.Fatal(err)
	}
	if read() != dbAdoptScaffold || !strings.Contains(doc.Diff, "+    envbase.hosted(w, cfg, _shop_restored.name)") ||
		!strings.Contains(out.String(), "nothing written") {
		t.Fatalf("dry run wrote, or showed no diff:\n%s", out.String())
	}

	out.Reset()
	doc = &dbAdoptDocument{}
	if err := runDBRestoreAdopt(context.Background(), &out, dir, "prod", dbRestoreOptions{adopt: "r-1", repoint: true}, doc); err != nil {
		t.Fatal(err)
	}
	got := read()
	for _, want := range []string{`name = "shop-restored"`, "storageGiB = 20", `pointInTime = "2026-12-08T14:30:00Z"`, "_shop_restored.name"} {
		if !strings.Contains(got, want) {
			t.Errorf("main.k lacks %q:\n%s", want, got)
		}
	}
	if !doc.Declared || len(doc.Repointed) != 2 || doc.Restore == nil || doc.Restore.ID != "r-1" || doc.Restore.State != "ready" ||
		doc.Restore.Source != adoptSourceRestores || doc.Restore.StorageGiB != 20 {
		t.Errorf("document = %+v (restore %+v)", doc, doc.Restore)
	}
	if !strings.Contains(out.String(), "repointed api DATABASE_URL, worker DATABASE_URL from shop to shop-restored") {
		t.Errorf("output:\n%s", out.String())
	}

	// Again: main.k declares it and nothing reads the source any more.
	out.Reset()
	if err := runDBRestoreAdopt(context.Background(), &out, dir, "prod", dbRestoreOptions{adopt: "shop-restored", repoint: true}, nil); err != nil {
		t.Fatal(err)
	}
	if read() != got || !strings.Contains(out.String(), "already declares shop-restored") {
		t.Errorf("a second adoption changed main.k, or said nothing:\n%s", out.String())
	}
}

// A restore to the latest archived point records when it was asked for: the
// moment its copy holds, in the comment and the document, never as a
// pointInTime the restore did not have.
func TestRunDBRestoreAdoptRecordsWhenALatestRestoreRan(t *testing.T) {
	latest := readyRestore()
	latest.PointInTime, latest.ReadyAt = "", "2026-12-08T15:04:00Z"
	plane := &fakeAdoptPlane{
		restores: []wireDatabaseRestore{latest},
		dbs:      map[string]wireManagedDatabaseRef{"shop-restored": {Name: "shop-restored", Origin: managedDatabaseOriginRestore, StorageGiBBound: 20}},
	}
	dir, read := adoptHarness(t, dbAdoptScaffold, plane)
	var out bytes.Buffer
	doc := &dbAdoptDocument{}
	if err := runDBRestoreAdopt(context.Background(), &out, dir, "prod", dbRestoreOptions{adopt: "r-1"}, doc); err != nil {
		t.Fatal(err)
	}
	got := read()
	if !strings.Contains(got, "# shop as it was at its newest archived point when restored (requested 2026-12-08T15:00:00Z)") || strings.Contains(got, "pointInTime") {
		t.Errorf("main.k does not record when the latest restore ran, or claims a pointInTime:\n%s", got)
	}
	if r := doc.Restore; r == nil || !r.RestoredToLatest || r.RequestedAt != "2026-12-08T15:00:00Z" || r.ReadyAt != "2026-12-08T15:04:00Z" {
		t.Errorf("restore = %+v", doc.Restore)
	}
	if !strings.Contains(out.String(), "newest archived point when restored (requested 2026-12-08T15:00:00Z)") {
		t.Errorf("output:\n%s", out.String())
	}
}

// A repoint the render does not confirm (a reader the codemod cannot see) is
// refused and main.k put back.
func TestRunDBRestoreAdoptPutsTheFileBackOnAnIncompleteRepoint(t *testing.T) {
	plane := &fakeAdoptPlane{restores: []wireDatabaseRestore{readyRestore()}, dbs: map[string]wireManagedDatabaseRef{
		"shop-restored": {Name: "shop-restored", StorageGiBBound: 20},
	}}
	dir, read := adoptHarness(t, dbAdoptScaffold, plane)
	render := dbAdoptRender
	dbAdoptRender = func(ctx context.Context, d, env string) (*KCLEntities, error) {
		e, err := render(ctx, d, env)
		e.Workloads = append(e.Workloads, WorkloadEntity{Name: "cron", Spec: deployv1alpha1.WorkloadSpec{Env: []deployv1alpha1.EnvVar{
			{Name: "DB", DatabaseRef: &deployv1alpha1.DatabaseRef{Name: "shop"}}}}})
		return e, err
	}
	doc := &dbAdoptDocument{}
	err := runDBRestoreAdopt(context.Background(), &bytes.Buffer{}, dir, "prod", dbRestoreOptions{adopt: "r-1", repoint: true}, doc)
	if err == nil || !strings.Contains(err.Error(), "cron DB") || !strings.Contains(err.Error(), "is unchanged") || read() != dbAdoptScaffold {
		t.Fatalf("err = %v; main.k:\n%s", err, read())
	}
	if doc.Reason != adoptReasonRepointMissed {
		t.Errorf("reason = %q", doc.Reason)
	}
}

// On a control plane that does not serve ListDatabaseRestores, the restored
// database is named by its name, GetManagedDatabase vouches it is a restored
// copy, and the source is the env's only database.
func TestRunDBRestoreAdoptFallsBackToGetManagedDatabase(t *testing.T) {
	plane := &fakeAdoptPlane{unserved: true, dbs: map[string]wireManagedDatabaseRef{
		"shop-restored": {Name: "shop-restored", Phase: "MANAGED_DATABASE_PHASE_READY", Origin: managedDatabaseOriginRestore, StorageGiBBound: 10},
		"shop":          {Name: "shop", Origin: managedDatabaseOriginBundle},
	}}
	dir, read := adoptHarness(t, dbAdoptScaffold, plane)
	doc := &dbAdoptDocument{}
	if err := runDBRestoreAdopt(context.Background(), &bytes.Buffer{}, dir, "prod", dbRestoreOptions{adopt: "shop-restored"}, doc); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(), "sourceDatabase = \"shop\"") || strings.Contains(read(), "pointInTime") ||
		doc.Restore.Source != adoptSourceManagedDatabase || doc.Restore.SourceDatabase != "shop" {
		t.Errorf("doc %+v; main.k:\n%s", doc.Restore, read())
	}

	// A declared database, and a name the env does not have, are refused.
	for ref, reason := range map[string]string{"shop": adoptReasonNotRestored, "r-1": adoptReasonNotFound} {
		doc := &dbAdoptDocument{}
		err := runDBRestoreAdopt(context.Background(), &bytes.Buffer{}, dir, "prod", dbRestoreOptions{adopt: ref}, doc)
		if err == nil || doc.Reason != reason || exitCodeForError(err) != exitWrong {
			t.Errorf("--adopt %s: err %v reason %q, want %s (exit 1)", ref, err, doc.Reason, reason)
		}
	}
}

func TestRunDBRestoreAdoptFallbackRequiresReadyPhase(t *testing.T) {
	for _, tc := range []struct {
		phase  string
		reason string
	}{
		{"MANAGED_DATABASE_PHASE_PROVISIONING", adoptReasonNotReady},
		{"MANAGED_DATABASE_PHASE_FAILED", adoptReasonGone},
		{"MANAGED_DATABASE_PHASE_DELETING", adoptReasonGone},
		{"MANAGED_DATABASE_PHASE_DEGRADED", adoptReasonNotReady},
		{"", adoptReasonNotReady},
		{"MANAGED_DATABASE_PHASE_READY", ""},
	} {
		t.Run(tc.phase, func(t *testing.T) {
			plane := &fakeAdoptPlane{unserved: true, dbs: map[string]wireManagedDatabaseRef{
				"shop-restored": {Name: "shop-restored", Origin: managedDatabaseOriginRestore, Phase: tc.phase, StorageGiBBound: 100},
			}}
			dir, read := adoptHarness(t, dbAdoptScaffold, plane)
			doc := &dbAdoptDocument{}
			err := runDBRestoreAdopt(context.Background(), &bytes.Buffer{}, dir, "prod", dbRestoreOptions{adopt: "shop-restored", repoint: true}, doc)
			if tc.reason == "" {
				if err != nil || !doc.Declared || !strings.Contains(read(), "storageGiB = 100") {
					t.Fatalf("ready copy: err %v, doc %+v, main.k:\n%s", err, doc, read())
				}
				return
			}
			if err == nil || doc.Reason != tc.reason || exitCodeForError(err) != exitWrong || read() != dbAdoptScaffold {
				t.Fatalf("err %v, reason %q, want %s; main.k:\n%s", err, doc.Reason, tc.reason, read())
			}
		})
	}
}

func TestRunDBRestoreAdoptRequiresObservedSize(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		for _, tc := range []struct {
			name string
			err  error
			size int
		}{
			{"read-failed", errors.New("size read unavailable"), 100},
			{"zero-size", nil, 0},
			{"observed", nil, 100},
		} {
			name := adoptSourceRestores
			if fallback {
				name = adoptSourceManagedDatabase
			}
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				plane := &fakeAdoptPlane{unserved: fallback, restores: []wireDatabaseRestore{readyRestore()}, dbErr: tc.err,
					dbs: map[string]wireManagedDatabaseRef{
						"shop-restored": {Name: "shop-restored", Origin: managedDatabaseOriginRestore, Phase: "MANAGED_DATABASE_PHASE_READY", StorageGiBBound: tc.size},
					}}
				dir, read := adoptHarness(t, dbAdoptScaffold, plane)
				doc := &dbAdoptDocument{}
				err := runDBRestoreAdopt(context.Background(), &bytes.Buffer{}, dir, "prod", dbRestoreOptions{adopt: "shop-restored", repoint: true}, doc)
				if tc.err == nil && tc.size > 0 {
					if err != nil || !strings.Contains(read(), "storageGiB = 100") {
						t.Fatalf("err %v; main.k:\n%s", err, read())
					}
					return
				}
				if err == nil || read() != dbAdoptScaffold || doc.Declared {
					t.Fatalf("unobserved size adopted: err %v, doc %+v; main.k:\n%s", err, doc, read())
				}
				if tc.err != nil {
					if exitCodeForError(err) != exitUndetermined || !strings.Contains(err.Error(), "size read unavailable") {
						t.Fatalf("read failure: %v", err)
					}
				} else if doc.Reason != adoptReasonNotReady || !strings.Contains(err.Error(), "bound storage size") {
					t.Fatalf("zero size: err %v, reason %q", err, doc.Reason)
				}
			})
		}
	}
}

// Only a ready restore is adopted; a missing one lists the env's restores.
func TestRunDBRestoreAdoptRefusesWhatIsNotReady(t *testing.T) {
	restoring := readyRestore()
	restoring.ID, restoring.TargetDatabase, restoring.State = "r-2", "shop-later", restoreStateRestoring
	failed := readyRestore()
	failed.ID, failed.TargetDatabase, failed.State, failed.FailureReason = "r-3", "shop-bad", restoreStateFailed, "RestoreSourceUncovered"
	plane := &fakeAdoptPlane{restores: []wireDatabaseRestore{readyRestore(), restoring, failed}, dbs: map[string]wireManagedDatabaseRef{
		"shop-restored": {Name: "shop-restored", StorageGiBBound: 20},
	}}
	dir, read := adoptHarness(t, dbAdoptScaffold, plane)
	for ref, want := range map[string]string{
		"r-2":      adoptReasonNotReady,
		"shop-bad": adoptReasonGone,
		"nope":     adoptReasonNotFound,
	} {
		doc := &dbAdoptDocument{}
		err := runDBRestoreAdopt(context.Background(), &bytes.Buffer{}, dir, "prod", dbRestoreOptions{adopt: ref}, doc)
		if err == nil || doc.Reason != want {
			t.Errorf("--adopt %s: err %v reason %q, want %s", ref, err, doc.Reason, want)
		}
		if ref == "nope" && (err == nil || !strings.Contains(err.Error(), "shop-later (r-2, restoring)")) {
			t.Errorf("--adopt nope does not list the env's restores: %v", err)
		}
	}
	if read() != dbAdoptScaffold {
		t.Error("a refused adoption wrote main.k")
	}
	// --database may confirm the source, never contradict it.
	doc := &dbAdoptDocument{}
	if err := runDBRestoreAdopt(context.Background(), &bytes.Buffer{}, dir, "prod", dbRestoreOptions{adopt: "r-1", database: "audit"}, doc); err == nil || doc.Reason != adoptReasonSourceDiffers {
		t.Errorf("--database audit for a restore of shop: err %v reason %q", err, doc.Reason)
	}
}

// The --json document is a public, additive-forever shape: its keys are
// pinned, including the envelope's.
func TestDBAdoptDocumentShape(t *testing.T) {
	doc := dbAdoptDocument{
		Schema: dbAdoptSchema, Environment: "prod", Reason: "r", File: "f", Declared: true, DryRun: true, Diff: "d",
		Restore: &restoredDatabase{ID: "i", Name: "n", SourceDatabase: "s", PointInTime: "p", State: "ready", StorageGiB: 1, ExpiresAt: "e", Source: "x",
			RestoredToLatest: true, RequestedAt: "q", ReadyAt: "r"},
		Repointed: []dbAdoptReference{{Workload: "w", EnvVar: "v"}},
		Next:      []string{"n"},
	}
	doc.stamp(errors.New("boom"))
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	want := []string{"declared", "diff", "dry_run", "environment", "error", "exit_code", "file", "next", "ok", "reason", "repointed", "restore", "schema"}
	if !slices.Equal(keys, want) {
		t.Errorf("document keys = %v, want %v", keys, want)
	}
	var restoreKeys []string
	for k := range m["restore"].(map[string]any) {
		restoreKeys = append(restoreKeys, k)
	}
	slices.Sort(restoreKeys)
	if want := []string{"expires_at", "id", "name", "point_in_time", "ready_at", "requested_at", "restored_to_latest", "source", "source_database", "state", "storage_gib"}; !slices.Equal(restoreKeys, want) {
		t.Errorf("restore keys = %v, want %v", restoreKeys, want)
	}
	if ref := m["repointed"].([]any)[0].(map[string]any); ref["workload"] != "w" || ref["env_var"] != "v" {
		t.Errorf("repointed = %v", m["repointed"])
	}
}

// --repoint and --json belong to --adopt, which takes neither --to nor --as.
func TestDBRestoreAdoptFlagCombinations(t *testing.T) {
	for _, args := range [][]string{
		{"prod", "--to", "2026-11-20T15:02:00Z", "--repoint"},
		{"prod", "--to", "2026-11-20T15:02:00Z", "--json"},
		{"prod", "--adopt", "r-1", "--to", "2026-11-20T15:02:00Z"},
		{"prod", "--adopt", "r-1", "--as", "x"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			t.Chdir(t.TempDir())
			if err := os.WriteFile("forge.yaml", []byte("name: shop\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := newDBRestoreCommand()
			cmd.SetArgs(args)
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			if err := cmd.Execute(); err == nil || !(strings.Contains(err.Error(), "--adopt") || strings.Contains(err.Error(), "--repoint")) {
				t.Errorf("err = %v, want a refusal naming --adopt", err)
			}
		})
	}
}
