package cli

import (
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/semver"

	"github.com/reliant-labs/forge/internal/codemod"
	"github.com/reliant-labs/forge/internal/generator"
)

// A template fix (an Advise codemod, internal/codemod/templatefix.go) carries
// a template change into the files a project owns. The old shape stays in the
// project after any release, so the fix runs on an upgrade whose baseline
// predates its Version (upgradeCodemods) — and its Version must be the
// release it SHIPS in. Keyed to a release already cut when it merged, it
// never runs for a project past that release: pre-push-pushed-refs was keyed
// v1.15.0 and first shipped in v1.19.0, so ranger's v1.18.1 → v1.20.0
// upgrade skipped it and kept the hook that refuses a release tag. Eight
// other template fixes were keyed the same way, each to the NEXT_VERSION of
// the day its PR was written rather than the release it merged into. A new one
// declares releasekey.Next, and the release that ships it names itself.
//
// (A codemod for a breaking change, operatorkit's rename, is keyed to the
// release that broke the code: a project already past it compiles, and has
// nothing left to rewrite. These guards are for template fixes alone.)
//
// They are the lint rollout table's (lint_rollout_test.go): a change that
// adds a template fix declares it releasekey.Next, and one keyed to a
// release already cut names a release whose tag carries it.

// templateFixesInSource are the template fixes (Upgrade and Advise codemods)
// whose name is a string literal in this tree's non-test Go source: forge's
// own, not a test's fake.
func templateFixesInSource(t *testing.T) []codemod.Codemod {
	t.Helper()
	isFix := func(c codemod.Codemod) bool { return c.Upgrade && c.Advise }
	var names []string
	for _, c := range codemod.All() {
		if isFix(c) {
			names = append(names, c.Name)
		}
	}
	here := codemodsCarriedBy(t, "", names)
	var out []codemod.Codemod
	for _, c := range codemod.All() {
		if isFix(c) && here[c.Name] {
			out = append(out, c)
		}
	}
	return out
}

// A template fix this change adds (its name is in the tree's source but not
// the base's) declares releasekey.Next. A release named by hand can be tagged
// before the change merges, while VERSION still names the one before it
// (forge#3805). Needs no tag, only the base commit, so it runs in a tagless clone.
func TestTemplateFixesThisChangeAddsAreKeyedToAReleaseNotYetCut(t *testing.T) {
	if testing.Short() {
		t.Skip("execs git against the base commit, which Go's test cache cannot see; runs in task test")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	base := codemodChangeBase(t)
	mods := templateFixesInSource(t)
	names := make([]string, 0, len(mods))
	for _, c := range mods {
		names = append(names, c.Name)
	}
	carried := codemodsCarriedBy(t, base, names)
	for _, c := range mods {
		if !carried[c.Name] && !c.Unreleased() {
			t.Errorf("template fix %s: this change adds it (base %.12s does not carry it), but it is keyed to %s, which may be tagged before this merges: "+
				"an upgrade from a project past %s would never run it. Declare its version releasekey.Next",
				c.Name, base, c.Version, c.Version)
		}
	}
}

// A template fix keyed to a release already cut names one whose tag carries
// it. Needs the tags: each fix whose tag is missing is unchecked.
func TestTemplateFixesNameAReleaseThatCarriesThem(t *testing.T) {
	if testing.Short() {
		t.Skip("execs git against the checkout's tags, which Go's test cache cannot see; runs in task test")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on PATH")
	}
	last := repoVersionFile(t, "VERSION")
	byTag := map[string][]string{}
	for _, c := range templateFixesInSource(t) {
		if semver.Compare(c.Version, last) > 0 {
			continue // not cut yet
		}
		byTag[c.Version] = append(byTag[c.Version], c.Name)
	}
	var missing []string
	checked := 0
	for _, tag := range slices.Sorted(maps.Keys(byTag)) {
		if err := gitInRepo("rev-parse", "-q", "--verify", "refs/tags/"+tag).Run(); err != nil {
			missing = append(missing, tag)
			continue
		}
		checked++
		carried := codemodsCarriedBy(t, tag, byTag[tag])
		for _, name := range byTag[tag] {
			if !carried[name] {
				t.Errorf("template fix %s is keyed to %s, but that tag does not carry it (no %q in its Go source): "+
					"an upgrade from a project already past %s never runs it. Declare its version releasekey.Next, for the release it reaches projects in",
					name, tag, name, tag)
			}
		}
	}
	if len(missing) > 0 {
		t.Logf("tag(s) %s not in this checkout: their codemods are unchecked; fetch tags to check them", strings.Join(missing, ", "))
	}
	if checked == 0 && len(missing) > 0 {
		t.Skip("no tag a codemod names is in this checkout; fetch tags to run this check")
	}
}

// Ranger's case: pinned at v1.21.0, its .githooks/pre-push still the hook
// v1.0.16 to v1.18 wrote. The next upgrade runs the fix.
func TestUpgradeCodemods_PrePushFixReachesAProjectPastItsFirstRelease(t *testing.T) {
	has := func(from, to string) bool {
		for _, c := range upgradeCodemods(from, to) {
			if c.Name == "pre-push-pushed-refs" {
				return true
			}
		}
		return false
	}
	c, ok := codemod.Lookup("pre-push-pushed-refs")
	if !ok {
		t.Fatal("pre-push-pushed-refs is not registered")
	}
	if !has("v1.21.0", c.Version) {
		t.Errorf("an upgrade v1.21.0 → %s does not run pre-push-pushed-refs", c.Version)
	}
	if has(c.Version, c.Version) {
		t.Errorf("an upgrade that crosses no release runs pre-push-pushed-refs")
	}
}

func gitInRepo(args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Dir = filepath.Join("..", "..") // the module root
	return cmd
}

func repoVersionFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", name))
	if err != nil {
		t.Fatal(err)
	}
	v := strings.TrimSpace(string(b))
	if !semver.IsValid(v) {
		t.Fatalf("%s holds %q, not a vX.Y.Z version", name, v)
	}
	return v
}

// codemodChangeBase is the commit the change is measured from: $CI_BASE,
// else the merge base with origin/main (skips without one).
func codemodChangeBase(t *testing.T) string {
	t.Helper()
	if base := os.Getenv("CI_BASE"); base != "" {
		out, err := gitInRepo("rev-parse", "-q", "--verify", base+"^{commit}").Output()
		if err != nil {
			t.Fatalf("CI_BASE=%s does not resolve to a commit in this checkout (fetch it): %v", base, err)
		}
		return strings.TrimSpace(string(out))
	}
	out, err := gitInRepo("merge-base", "origin/main", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		t.Skip("no merge base with origin/main in this checkout (a shallow clone?); set CI_BASE to the commit the change is measured from")
	}
	return strings.TrimSpace(string(out))
}

// codemodsCarriedBy reports which names are a string literal in the non-test
// Go source of rev, or of the working tree (untracked files included) when
// rev is "".
func codemodsCarriedBy(t *testing.T, rev string, names []string) map[string]bool {
	t.Helper()
	carried := map[string]bool{}
	if len(names) == 0 {
		return carried
	}
	args := []string{"grep", "-h", "-o", "-F"}
	if rev == "" {
		args = append(args, "--untracked")
	}
	for _, n := range names {
		args = append(args, "-e", `"`+n+`"`)
	}
	if rev != "" {
		args = append(args, rev)
	}
	args = append(args, "--", "*.go", ":!*_test.go")
	out, err := gitInRepo(args...).Output()
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			t.Fatalf("git grep for codemod names in %q: %v", rev, err)
		}
	}
	for _, line := range strings.Split(string(out), "\n") {
		if n := strings.Trim(line, `"`); n != "" {
			carried[n] = true
		}
	}
	return carried
}

// Ranger's layout, byte for byte (testdata/githooks_ranger, from its
// origin/main at v1.21.0): forge's hooks tracked in .githooks/, activated by
// core.hooksPath, the pre-push one still the v1.0.16–v1.18 render. Its next
// upgrade replaces that hook with today's and leaves the other two, which
// only their header comment separates from today's, alone.
func TestUpgradeCodemods_ReplaceRangersTrackedPrePushHook(t *testing.T) {
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "forge.yaml"), "name: ranger\nmodule_path: github.com/reliant-labs/ranger\nforge_version: v1.21.0\n")
	writeTestFile(t, filepath.Join(dir, "go.mod"), "module github.com/reliant-labs/ranger\n\ngo 1.24\n")
	hooks := map[string][]byte{}
	for _, name := range []string{"pre-commit", "pre-push", "commit-msg"} {
		b, err := os.ReadFile(filepath.Join("testdata", "githooks_ranger", name))
		if err != nil {
			t.Fatal(err)
		}
		hooks[name] = b
		p := filepath.Join(dir, ".githooks", name)
		writeTestFile(t, p, string(b))
		if err := os.Chmod(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c, _ := codemod.Lookup("pre-push-pushed-refs")
	runs, err := runCodemodSteps(dir, "v1.21.0", c.Version, true)
	if err != nil {
		t.Fatal(err)
	}
	ran := false
	for _, r := range runs {
		if r.Name == "pre-push-pushed-refs" {
			ran = len(r.Rewrites) == 1 && strings.HasPrefix(r.Rewrites[0], ".githooks/pre-push: ")
		}
	}
	if !ran {
		t.Fatalf("the upgrade did not rewrite .githooks/pre-push: %+v", runs)
	}
	got, err := os.ReadFile(filepath.Join(dir, ".githooks", "pre-push"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != generator.PrePushHook {
		t.Errorf(".githooks/pre-push is not today's hook:\n%s", got)
	}
	// Windows has no executable bit: os.Stat reports 0o666 for every file.
	if st, err := os.Stat(filepath.Join(dir, ".githooks", "pre-push")); runtime.GOOS != "windows" && (err != nil || st.Mode().Perm()&0o100 == 0) {
		t.Errorf(".githooks/pre-push lost its executable bit: %v %v", st.Mode(), err)
	}
	for _, name := range []string{"pre-commit", "commit-msg"} {
		if b, _ := os.ReadFile(filepath.Join(dir, ".githooks", name)); string(b) != string(hooks[name]) {
			t.Errorf(".githooks/%s was rewritten", name)
		}
	}
}
