package templates

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// mainCompatAllowlist names the kcl/tests/positive_*.k fixtures that exist at
// the merge-base with origin/main and are ALLOWED to render differently on
// this branch than they do on main, each with the reason. Every other one must
// render byte-identically: an existing env's declaration is a public contract,
// and a branch that changes what one renders changes what an upgraded project
// deploys. An entry is a deliberate, reviewed meaning change; the next silent
// one (a predicate that starts treating an old field as an opt-in) fails here.
//
// The key is the fixture's file name.
var mainCompatAllowlist = map[string]string{}

// mainCompatIgnored are the deliberate changes that reach many fixtures: each
// drops its one difference from a decoded render, on both sides, so the rest of
// every fixture is still held to main (an allowlist entry would let go of all of
// it). Once main renders the change too, the entry does nothing and can go.
var mainCompatIgnored = []func(render any){
	ignoreDerivedTargetStatuses,
	ignoreExecutorPinAssertions,
}

// ignoreDerivedTargetStatuses: the check derived for a hosted workload records
// that any answer below 500 is up, because an API that serves nothing at `/`
// answers 404 there and was reported down. A frontend's check that did so would
// be hidden here too; positive_uptime_defaults.k holds it to the default.
func ignoreDerivedTargetStatuses(render any) {
	switch v := render.(type) {
	case []any:
		for _, e := range v {
			ignoreDerivedTargetStatuses(e)
		}
	case map[string]any:
		_, target := v["target"].(string)
		if target && v["source"] == "default" && reflect.DeepEqual(v["expect_status"], []any{"2xx", "3xx", "4xx"}) {
			delete(v, "expect_status")
		}
		for _, e := range v {
			ignoreDerivedTargetStatuses(e)
		}
	}
}

// ignoreExecutorPinAssertions: a remediation policy that names no executor image
// renders no executor and is listed in ml_remediation_no_executor. Two fixtures
// asserted otherwise: positive_ml_remediation.k that the policy adds no other
// key, positive_ml_remediation_executor_offline.k that a pinned
// ML_REMEDIATOR_IMAGE starts the executor of a policy that names none. Only
// those two results are dropped, by fixture.
func ignoreExecutorPinAssertions(render any) {
	v, ok := render.(map[string]any)
	if !ok {
		return
	}
	if _, ok := v["assert_one_entry_per_declaring_stack"]; ok {
		delete(v, "assert_rest_unchanged")
	}
	delete(v, "assert_implied_renders_once_pinned")
}

// withoutIgnored is outcome with every mainCompatIgnored difference dropped. A
// refusal, or anything that is not JSON, is returned as it is.
func withoutIgnored(outcome string) string {
	body, ok := strings.CutPrefix(outcome, "ok\n")
	if !ok {
		return outcome
	}
	var render any
	if err := json.Unmarshal([]byte(body), &render); err != nil {
		return outcome
	}
	for _, ignore := range mainCompatIgnored {
		ignore(render)
	}
	b, err := json.MarshalIndent(render, "", "  ")
	if err != nil {
		return outcome
	}
	return "ok\n" + string(b)
}

// mainCompatBase is the commit the branch is compared with: the merge-base of
// HEAD and origin/main. It skips (never fails) when the checkout cannot say:
// no git, no origin/main, or a shallow clone without the merge-base.
func mainCompatBase(t *testing.T) (repo, base string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("main-compat guard needs git")
	}
	repo = filepath.Dir(kclModuleRoot(t))
	git := func(args ...string) (string, error) {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		var out, errb bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &errb
		if err := cmd.Run(); err != nil {
			return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
		}
		return strings.TrimSpace(out.String()), nil
	}
	if _, err := git("rev-parse", "--git-dir"); err != nil {
		t.Skipf("main-compat guard needs a git checkout: %v", err)
	}
	base, err := git("merge-base", "HEAD", "origin/main")
	if err != nil {
		t.Skipf("main-compat guard needs origin/main and its merge-base with HEAD (fetch it): %v", err)
	}
	return repo, base
}

// kclModuleEmbedPaths mirrors kcl/embed.go's go:embed list: what a project's
// `import forge` resolves.
var kclModuleEmbedRE = regexp.MustCompile(`^(kcl\.mod|[^/]+\.k|(workloads|lib|tiers|dashspec|platforms)/[^/]+\.k)$`)

// exportMainKCL writes main's forge KCL module and its positive_*.k fixtures
// (with the tests' kcl.mod) as of base into dir, and returns the module and
// fixture directories and the fixture names.
func exportMainKCL(t *testing.T, repo, base, dir string) (module, tests string, fixtures []string) {
	t.Helper()
	list, err := exec.Command("git", "-C", repo, "ls-tree", "-r", "--name-only", base, "--", "kcl").Output()
	if err != nil {
		t.Fatalf("list kcl/ at %s: %v", base, err)
	}
	module, tests = filepath.Join(dir, "module"), filepath.Join(dir, "tests")
	for _, p := range strings.Split(strings.TrimSpace(string(list)), "\n") {
		rel := strings.TrimPrefix(p, "kcl/")
		var dest string
		switch {
		case strings.HasPrefix(rel, "tests/"):
			name := path.Base(rel)
			if path.Dir(rel) != "tests" || (!strings.HasPrefix(name, "positive_") || !strings.HasSuffix(name, ".k")) && name != "kcl.mod" && name != "kcl.mod.lock" {
				continue
			}
			if strings.HasPrefix(name, "positive_") {
				fixtures = append(fixtures, name)
			}
			dest = filepath.Join(tests, name)
		case kclModuleEmbedRE.MatchString(rel):
			dest = filepath.Join(module, filepath.FromSlash(rel))
		default:
			continue
		}
		body, err := exec.Command("git", "-C", repo, "show", base+":"+p).Output()
		if err != nil {
			t.Fatalf("read %s at %s: %v", p, base, err)
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sort.Strings(fixtures)
	if len(fixtures) == 0 {
		t.Fatalf("no kcl/tests/positive_*.k at %s: the guard would compare nothing", base)
	}
	return module, tests, fixtures
}

// renderOutcome is what a render did: its JSON, or its refusal's text without
// the file locations (they differ between two checkouts of the same rule).
func renderOutcome(out []byte, err error) string {
	if err == nil {
		return "ok\n" + string(out)
	}
	var keep []string
	for _, line := range strings.Split(kclDiagnostics(err), "\n") {
		// `--> <file>:<line>:<col>` names the module checkout and a line number
		// that moves with every edit; the refusal's text is what must agree.
		if strings.HasPrefix(line, "-->") || strings.HasPrefix(line, "kcl run ") {
			continue
		}
		keep = append(keep, line)
	}
	return "error\n" + strings.Join(keep, "\n")
}

// TestKCLMainCompat_PositiveFixturesRenderLikeMain: every
// kcl/tests/positive_*.k that exists at the merge-base with origin/main renders
// byte-identically on this branch, but for what mainCompatIgnored drops, unless
// it is on mainCompatAllowlist.
//
// Each fixture, as it is on main, is rendered twice under each of its
// `# kcl-args` sets: against main's forge KCL module and against this branch's.
// The inputs are the same bytes, so any difference is the module's.
func TestKCLMainCompat_PositiveFixturesRenderLikeMain(t *testing.T) {
	testkit.Slow(t, "renders every positive KCL fixture twice, against main's module and this branch's")
	t.Parallel()
	requireKCLRender(t)
	repo, base := mainCompatBase(t)
	module, tests, fixtures := exportMainKCL(t, repo, base, t.TempDir())

	for name := range mainCompatAllowlist {
		if !slices.Contains(fixtures, name) {
			t.Errorf("mainCompatAllowlist names %s, which is not a positive fixture at the merge-base %s", name, base[:12])
		}
	}
	for _, name := range fixtures {
		entry := filepath.Join(tests, name)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := readDirectives(t, entry)
			sets := argSets(d["kcl-args"])
			if len(d["reject-args"]) > 0 {
				sets = append(sets, argSets(d["reject-args"])...)
			}
			var diffs []string
			for _, args := range sets {
				mainOut, mainErr := runKCLInWorkerWithModule(t, module, tests, entry, args)
				stackOut, stackErr := runKCLInWorkerWithModule(t, "", tests, entry, args)
				want := renderOutcome(mainOut, mainErr)
				got := renderOutcome(stackOut, stackErr)
				if want != got {
					want, got = withoutIgnored(want), withoutIgnored(got)
				}
				if want != got {
					diffs = append(diffs, fmt.Sprintf("%v: renders differently than on main (%s):\n--- main\n%s\n--- this branch\n%s", args, base[:12], firstDifference(want, got), firstDifference(got, want)))
				}
			}
			if reason, ok := mainCompatAllowlist[name]; ok {
				if len(diffs) == 0 {
					t.Errorf("%s is on mainCompatAllowlist (%s) but renders like main: drop the entry", name, reason)
				}
				return
			}
			for _, d := range diffs {
				t.Errorf("%s %s\nA render that changed is a public meaning change. Make the old declaration render as before, or, if the change is deliberate, add the fixture to mainCompatAllowlist with the reason.", name, d)
			}
		})
	}
}

// firstDifference is a window of a around where it first departs from b.
func firstDifference(a, b string) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	lo, hi := max(i-200, 0), min(i+400, len(a))
	return "…" + a[lo:hi] + "…"
}
