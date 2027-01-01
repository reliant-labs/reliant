package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/buildtarget"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// A partial cut reads the repositories it built from; what the base recorded
// for any other repository belongs to a carried image and is kept.
func TestCarryMigrations(t *testing.T) {
	set := func(source, file string) release.MigrationSet {
		return release.NewMigrationSet(source, "", []string{file})
	}
	floor := func(source, id string) release.FloorDeclaration {
		return release.FloorDeclaration{Source: source, ID: id, Kind: release.DeclarationAPI, Reason: "r"}
	}
	built := &release.MigrationManifest{Sets: []release.MigrationSet{set("github.com/acme/app/db/migrations", "2_b.up.sql")}, DeclarationsRecorded: true}
	base := &release.MigrationManifest{
		Sets: []release.MigrationSet{set("github.com/acme/app/db/migrations", "1_a.up.sql"), set("github.com/acme/lib/db/migrations", "7_x.up.sql")},
		Declarations: []release.FloorDeclaration{
			floor("github.com/acme/app/deploy/rollback-floors", "removed"),
			floor("github.com/acme/lib/deploy/rollback-floors", "kept"),
		},
		DeclarationsRecorded: true,
	}
	got, err := carryMigrations(built, base, []string{"github.com/acme/app"})
	if err != nil {
		t.Fatal(err)
	}
	want := &release.MigrationManifest{
		Sets:                 []release.MigrationSet{built.Sets[0], base.Sets[1]},
		Declarations:         base.Declarations[1:],
		DeclarationsRecorded: true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if len(built.Sets) != 1 || len(base.Sets) != 2 {
		t.Error("an input was changed")
	}

	// A base that never read declarations leaves the question open.
	base.Declarations, base.DeclarationsRecorded = nil, false
	if got, err := carryMigrations(built, base, []string{"github.com/acme/app"}); err != nil || got.DeclarationsRecorded {
		t.Errorf("declarations of the carried repository are unknown, got %+v, %v", got, err)
	}
	// Nothing to carry records what the cut read.
	if got, err := carryMigrations(nil, base, []string{"github.com/acme/app", "github.com/acme/lib"}); err != nil || got != nil {
		t.Errorf("got %+v, %v, want no manifest", got, err)
	}
}

func TestCompositionMigrationsCarriedProject(t *testing.T) {
	dir := t.TempDir()
	writeTreeFileT(t, filepath.Join(dir, "forge.yaml"), "name: app\n")
	writeTreeFileT(t, filepath.Join(dir, "db/migrations/20260201000000_drop.up.sql"), "-- forge:breaks-rollback removed old schema\nSELECT 1;\n")
	writeTreeFileT(t, filepath.Join(dir, release.FloorDeclarationsDir, "api.yaml"), "kind: api\nreason: removed old API\n")
	t.Chdir(dir)
	base := &release.MigrationManifest{
		Sets:                 []release.MigrationSet{release.NewMigrationSet("github.com/acme/app/db/migrations", "", []string{"20260101000000_init.up.sql"})},
		Declarations:         []release.FloorDeclaration{{Source: "github.com/acme/app/deploy/rollback-floors", ID: "old", Kind: release.DeclarationAPI, Reason: "previous change"}},
		DeclarationsRecorded: true,
	}
	ledger := &stubMigrationLedger{releases: map[string]release.Release{"v1": relWithMigrations("v1", base)}}
	run := &compositionRun{
		Base: &release.Promotion{Release: "v1"}, Ledger: ledger.ledger(),
		Selected:    []release.ConsumerKey{{Workload: "web"}},
		Declaration: release.Snapshot{Consumers: []release.Consumer{{Key: release.ConsumerKey{Workload: "web"}}, {Key: release.ConsumerKey{Workload: "api"}}}},
	}
	// Even when the full render includes the carried backend, it is not an
	// input to this frontend-only cut.
	entities := &KCLEntities{Workloads: []WorkloadEntity{{Name: "api", Build: BuildConfigEntity{Type: "go"}}}}
	var out bytes.Buffer
	got, err := compositionMigrations(context.Background(), &out, entities, buildOptions{release: "v2", composition: run}, release.Provenance{Repo: "github.com/acme/app"}, []buildResult{{name: "web", kind: "frontend"}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, base) {
		t.Fatalf("carried backend manifest changed: got %+v, want %+v", got, base)
	}
	// The same declarations must be captured when the project backend is built.
	run.Selected = []release.ConsumerKey{{Workload: "api"}}
	got, err = compositionMigrations(context.Background(), &out, entities, buildOptions{release: "v3", composition: run}, release.Provenance{Repo: "github.com/acme/app"}, []buildResult{{name: "api", kind: "service"}})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || len(got.Declarations) != 2 || got.Sets[0].Files[0] == base.Sets[0].Files[0] {
		t.Fatalf("rebuilt backend did not capture its inputs: %+v", got)
	}
}

// The commit that counts is the one the builder exported.
func TestAttestSources(t *testing.T) {
	old, exported := strings.Repeat("a", 40), strings.Repeat("b", 40)
	live := func(dir, repo string) sourceUse {
		return sourceUse{src: &buildtarget.Source{Dir: dir, Repo: repo, Commit: old, Dirty: true}}
	}
	uses := []sourceUse{live("/src/lib", "github.com/acme/lib"), live("/src/ctx", "github.com/acme/ctx"), live("/src/other", "github.com/acme/other")}
	before := uses[0].src
	attestSources(uses, []buildResult{
		{receipt: &release.BuildReceipt{Inputs: release.BuildInputs{Sources: []release.Source{{Repo: "github.com/acme/lib", Commit: exported}}}}},
		{source: &buildtarget.Source{Dir: "/src/ctx", Repo: "github.com/acme/ctx", Commit: exported}},
	})
	if got := []string{uses[0].src.Commit, uses[1].src.Commit, uses[2].src.Commit}; !reflect.DeepEqual(got, []string{exported, exported, old}) {
		t.Errorf("commits %v", got)
	}
	if before.Commit != old {
		t.Error("the captured checkout was changed in place")
	}
}

// Snapshot cuts passed without the migration guards, so what they would refuse
// is said and not refused. A declaration that does not parse stops the cut
// before its build.
func TestPreflightCompositionMigrations(t *testing.T) {
	testkit.Slow(t, "execs git over a temp repository")
	dir := t.TempDir()
	migGit(t, dir, "init", "-q", "-b", "main")
	migGit(t, dir, "remote", "add", "origin", "https://github.com/acme/app.git")
	writeTreeFileT(t, filepath.Join(dir, "forge.yaml"), "name: app\n")
	migGit(t, dir, "add", "-A")
	migGit(t, dir, "commit", "-q", "-m", "project")
	writeMigFile(t, dir, "20260101000000_late.up.sql")
	t.Chdir(dir)

	applied := release.MigrationManifest{Sets: []release.MigrationSet{release.NewMigrationSet("github.com/acme/app/db/migrations", "", []string{"20260201000000_head.up.sql"})}}
	ledger := &stubMigrationLedger{
		history:  []release.Promotion{{ID: "p1", Env: "prod", Release: "v1"}},
		releases: map[string]release.Release{"v1": relWithMigrations("v1", &applied)},
	}
	opts := buildOptions{env: "prod", release: "v2", composition: &compositionRun{Ledger: ledger.ledger(), Selected: []release.ConsumerKey{{Workload: "api"}}}}
	entities := &KCLEntities{Workloads: []WorkloadEntity{{Name: "api", Build: BuildConfigEntity{Type: "go"}}}}
	var out bytes.Buffer
	if err := preflightCompositionMigrations(context.Background(), &out, entities, opts); err != nil {
		t.Fatalf("a cut that passed before is refused: %v", err)
	}
	for _, want := range []string{"not on", "schema has already passed"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the warning lacks %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	opts.plan = true
	if err := preflightCompositionMigrations(context.Background(), &out, entities, opts); err != nil || out.Len() != 0 {
		t.Errorf("a plan reads no ledger: %v, %q", err, out.String())
	}

	bad := filepath.Join(dir, release.FloorDeclarationsDir, "hooks.yaml")
	writeTreeFileT(t, bad, "kind: api\n")
	for _, plan := range []bool{true, false} {
		opts.plan = plan
		if err := preflightCompositionMigrations(context.Background(), &out, entities, opts); err == nil || !strings.Contains(err.Error(), "reason") {
			t.Errorf("plan %v: a declaration with no reason must stop the cut, got %v", plan, err)
		}
	}
	if err := os.Remove(bad); err != nil {
		t.Fatal(err)
	}
}
