package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/mod/semver"

	"github.com/reliant-labs/forge/internal/codemod"
)

// The codemods an upgrade runs are keyed by the release that broke the
// shape, exactly as migration skills are: a baseline below the release (or
// no baseline at all) crosses it, one at or past it does not, and a target
// below it (a downgrade) never runs it.
func TestUpgradeCodemods_KeyedByRelease(t *testing.T) {
	names := func(from, to string) string {
		var out []string
		for _, c := range upgradeCodemods(from, to) {
			out = append(out, c.Name)
		}
		return strings.Join(out, ",")
	}
	for _, tc := range []struct {
		from, to string
		want     bool
	}{
		{"v0.1.45", "v1.0.0", true},
		{"v0.1.46-0.20261019044744-357579470b0d", "v1.0.0", true}, // control-plane's pin: a pre-release of v0.1.46
		{"", "v1.0.0", true},
		{"dev", "v0.1.46", true},
		{"v0.1.46", "v1.0.0", false},
		{"v0.1.45", "v0.1.45", false},
		{"v0.1.40", "v0.1.45", false},
	} {
		got := strings.Contains(names(tc.from, tc.to), "operatorkit")
		if got != tc.want {
			t.Errorf("upgrade %q → %q runs operatorkit = %v, want %v", tc.from, tc.to, got, tc.want)
		}
	}
}

func TestUpgradeCodemods_CoverageOffUnderRaceReachesV123Projects(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		want     bool
	}{
		// It first shipped in v1.23.0, keyed v1.20.0, so a project already
		// past v1.20.0 never ran it; keyed v1.24.0 it reaches them.
		{"v1.21.0", "v1.24.0", true},
		{"v1.23.0", "v1.24.0", true},
		{"v1.23.0", "v1.23.0", false},
		{"v1.24.0", "v1.24.0", false},
	} {
		found := false
		for _, c := range upgradeCodemods(tc.from, tc.to) {
			if c.Name == "taskfile-coverage-off-under-race" {
				found = true
			}
		}
		if found != tc.want {
			t.Errorf("upgrade %s → %s selects coverage fix = %v, want %v", tc.from, tc.to, found, tc.want)
		}
	}
}

func TestUpgradeCodemods_MobileRepairsReachV139Projects(t *testing.T) {
	for _, tc := range []struct {
		from, to string
		want     bool
	}{
		{"v1.37.0", "v1.49.0", true},
		{"v1.38.0", "v1.49.0", true},
		{"v1.39.0", "v1.49.0", true},
		{"v1.40.0", "v1.49.0", true},
		{"v1.41.0", "v1.49.0", true},
		{"v1.42.0", "v1.49.0", true},
		{"v1.43.0", "v1.49.0", true},
		{"v1.44.0", "v1.49.0", true},
		{"v1.45.0", "v1.49.0", true},
		{"v1.46.0", "v1.49.0", true},
		{"v1.47.0", "v1.49.0", true},
		{"v1.48.0", "v1.49.0", true},
		{"v1.49.0", "v1.49.0", false},
		{"v1.39.0", "v1.48.0", false},
		{"v1.48.0", "v1.48.0", false},
		{"v1.39.0", "v1.47.0", false},
		{"v1.47.0", "v1.47.0", false},
		{"v1.39.0", "v1.46.0", false},
		{"v1.46.0", "v1.46.0", false},
		{"v1.39.0", "v1.45.0", false},
		{"v1.39.0", "v1.44.0", false},
		{"v1.45.0", "v1.45.0", false},
		{"v1.39.0", "v1.43.0", false},
		{"v1.44.0", "v1.44.0", false},
		{"v1.39.0", "v1.39.0", false},
		{"v1.39.0", "v1.40.0", false},
		{"v1.39.0", "v1.41.0", false},
		{"v1.40.0", "v1.40.0", false},
		{"v1.41.0", "v1.41.0", false},
		{"v1.39.0", "v1.42.0", false},
		{"v1.42.0", "v1.42.0", false},
		{"v1.43.0", "v1.43.0", false},
	} {
		selected := map[string]bool{}
		for _, c := range upgradeCodemods(tc.from, tc.to) {
			selected[c.Name] = true
		}
		for _, name := range []string{
			"dev-log-forged-lines", "native-portable-runtime-imports", "workspace-hooks-lazy-transport",
			"native-input-ref", "native-metro-config", "native-expo-sdk-58",
		} {
			if selected[name] != tc.want {
				t.Errorf("upgrade %s → %s selects %s = %v, want %v", tc.from, tc.to, name, selected[name], tc.want)
			}
		}
	}
}

func TestMobilePlaybooksReachV139Projects(t *testing.T) {
	metas, err := loadMigrationMetas()
	if err != nil {
		t.Fatal(err)
	}
	evals := evaluatePlaybookMetas(metas, "v1.39.0", "v1.40.0", migrationsState{}, func(string) bool { return true })
	found := false
	for _, ev := range evals {
		if ev.Meta.ID == "v1.40.0" {
			found = true
			if !ev.applies {
				t.Errorf("mobile playbook not applicable: %s", ev.reason)
			}
		}
	}
	if !found {
		t.Fatal("v1.39.0 upgrade did not discover the v1.40.0 mobile playbook")
	}
}

func TestRunCodemodChain_V139DevLogReceivers(t *testing.T) {
	for _, tc := range []struct {
		marker, rel, fixture string
	}{
		{"next.config.ts", "src/app/%5F_forge/log/route.ts", "route.ts/fc60d6f9"},
		{"vite.config.ts", "src/lib/devlog-plugin.ts", "devlog-plugin.ts/d2bc4acf"},
	} {
		t.Run(tc.marker, func(t *testing.T) {
			dir := t.TempDir()
			frontend := filepath.Join(dir, "frontends", "web")
			path := filepath.Join(frontend, filepath.FromSlash(tc.rel))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			old, err := os.ReadFile(filepath.Join("..", "codemod", "testdata", "mobile", filepath.FromSlash(tc.fixture)))
			if err != nil {
				t.Fatal(err)
			}
			for name, body := range map[string][]byte{
				filepath.Join(dir, "go.mod"):       []byte("module example.com/app\n\ngo 1.24\n"),
				filepath.Join(frontend, tc.marker): []byte("{}\n"),
				path:                               old,
			} {
				if err := os.WriteFile(name, body, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			report, err := runCodemodChain(dir, "v1.39.0", "v1.49.0", true)
			if err != nil {
				t.Fatal(err)
			}
			if len(report.Rewrites) != 1 || !strings.Contains(report.Rewrites[0], tc.rel) {
				t.Fatalf("want receiver repair, got %+v", report)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) == string(old) || !strings.Contains(string(got), "function sanitize") || strings.Contains(string(got), "${prefix}${msg}\\n") {
				t.Fatalf("receiver was not sanitized:\n%s", got)
			}
			again, err := runCodemodChain(dir, "v1.39.0", "v1.49.0", true)
			if err != nil || again.Changed() {
				t.Fatalf("second run = %+v, %v; want no changes", again, err)
			}
		})
	}
}

// A codemod names a release that shipped (at or before VERSION) or declares
// releasekey.Next: a release not cut yet can be tagged before the change that
// names it merges. Migration playbooks, whose directory is their key, are keyed
// to a release that shipped, to the minor NEXT_VERSION names, or to a patch release
// between them: the version is computed (scripts/semver-next.sh), so a
// fix-only release can ship before the next minor, and one already cut (an RC
// set in flight) carries its own playbooks. One keyed past NEXT_VERSION names
// a release that may never ship (v0.1.46 was followed by v1.0.0).
func TestReleaseKeyedUpgradesNameTheNextRelease(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		return strings.TrimSpace(string(b))
	}
	last, next := read("VERSION"), read("NEXT_VERSION")
	// The last release codemods were keyed to by hand before it was cut. A new
	// one keyed to it is still refused
	// (TestTemplateFixesThisChangeAddsAreKeyedToAReleaseNotYetCut).
	const lastHandKeyed = "v1.50.0"
	check := func(what, version string) {
		if semver.Compare(version, next) > 0 {
			t.Errorf("%s is keyed to %s, past the next feature release (VERSION is %s, NEXT_VERSION is %s)",
				what, version, last, next)
		}
	}
	for _, c := range codemod.All() {
		if !c.Unreleased() && semver.Compare(c.Version, last) > 0 && semver.Compare(c.Version, lastHandKeyed) > 0 {
			t.Errorf("codemod %s is keyed to %s, which is not cut yet (VERSION is %s): declare its version releasekey.Next", c.Name, c.Version, last)
		}
	}
	metas, err := loadMigrationMetas()
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range metas {
		check("migration playbook "+m.ID, m.Version)
	}
}

// Under --check the chain reports what it would rewrite and writes nothing;
// otherwise it rewrites, and a second run finds nothing.
func TestRunCodemodChain_CheckThenWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "internal", "app", "lifecycle.go")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	const src = "package app\n\nimport \"github.com/reliant-labs/forge/pkg/lifecyclekit\"\n\nvar _ lifecyclekit.Options\n"
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}

	dry, err := runCodemodChain(dir, "v0.1.45", "v1.0.0", false)
	if err != nil {
		t.Fatal(err)
	}
	if !dry.Changed() {
		t.Fatal("--check reported nothing to rewrite")
	}
	if got, _ := os.ReadFile(path); string(got) != src {
		t.Fatalf("--check wrote the file:\n%s", got)
	}

	wrote, err := runCodemodChain(dir, "v0.1.45", "v1.0.0", true)
	if err != nil {
		t.Fatal(err)
	}
	if len(wrote.Rewrites) != 1 {
		t.Fatalf("Rewrites = %q, want one", wrote.Rewrites)
	}
	if got, _ := os.ReadFile(path); !strings.Contains(string(got), "operatorkit.Options") {
		t.Fatalf("not rewritten:\n%s", got)
	}
	again, err := runCodemodChain(dir, "v0.1.45", "v1.0.0", true)
	if err != nil {
		t.Fatal(err)
	}
	if again.Changed() {
		t.Errorf("second run rewrote %q", again.Rewrites)
	}
}
