//go:build !windows

// scripts/ci-golangci-changed.sh is bash over a Linux runner's tools, and the
// plan test drives it with real git and go, so the file builds for every OS
// but Windows rather than skipping there at run time.

package ciguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	yaml "gopkg.in/yaml.v3"

	"github.com/reliant-labs/forge/internal/goexec"
	"github.com/reliant-labs/forge/internal/templates"
)

var (
	golangciChangedScript = filepath.Join("..", "..", "scripts", "ci-golangci-changed.sh")
	golangciTagPasses     = filepath.Join("..", "..", "scripts", "golangci-tag-passes.sh")
)

// TestGolangciJobGatesTheMergeTier holds the merge tier's `golangci` job
// (owner, 2026-11-08; #1947) to what makes it a gate rather than a report: it
// runs in the merge queue, `CI gate` needs it and refuses a merge-queue run in
// which it skipped, it lints what the entry changed with the pinned
// golangci-lint, and it is its own job, needing nothing, so it starts beside
// test-short and checks instead of after them.
func TestGolangciJobGatesTheMergeTier(t *testing.T) {
	raw, err := os.ReadFile(ciWorkflow)
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			If    string   `yaml:"if"`
			Needs []string `yaml:"needs"`
			Steps []struct {
				Name string            `yaml:"name"`
				Uses string            `yaml:"uses"`
				Run  string            `yaml:"run"`
				With map[string]string `yaml:"with"`
			} `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	gl, ok := wf.Jobs["golangci"]
	if !ok {
		t.Fatalf("%s has no golangci job", ciWorkflow)
	}
	if strings.TrimSpace(gl.If) != queueTier {
		t.Errorf("golangci runs if %q, want the merge tier's %q", gl.If, queueTier)
	}
	if len(gl.Needs) != 0 {
		t.Errorf("golangci needs %v: it would start after them, on the merge tier's critical path", gl.Needs)
	}
	var installs, lints bool
	for _, s := range gl.Steps {
		if strings.HasSuffix(s.Uses, "/install-release-tool") && s.With["tool"] == "golangci-lint" {
			installs = true
		}
		if strings.Contains(s.Run, "scripts/ci-golangci-changed.sh HEAD^1") {
			lints = true
		}
	}
	if !installs {
		t.Error("golangci does not install golangci-lint through install-release-tool (the pinned, cached release)")
	}
	if !lints {
		t.Error("golangci never runs scripts/ci-golangci-changed.sh HEAD^1")
	}
	gate := wf.Jobs["gate"]
	if !slices.Contains(gate.Needs, "golangci") {
		t.Error("CI gate does not need golangci: a finding would merge")
	}
	var every string
	for _, s := range gate.Steps {
		if s.Name == "Every job passed" {
			every = s.Run
		}
	}
	if !strings.Contains(every, `.key == "golangci"`) {
		t.Error(`CI gate's "Every job passed" does not refuse a merge-queue run whose golangci job skipped`)
	}
}

// TestGolangciChangedPlan runs the script's --plan over a throwaway module:
// a changed package is linted under the root config and one under pkg/ under
// pkg/.golangci.yml; a deleted directory, testdata, a nested module, a
// directory the go tool ignores and a build-tag-only directory are not by
// the untagged runs; a changed directory holding build-tagged files is linted
// again under its tags (scripts/golangci-tag-passes.sh), from the root or
// pkg/, and an unchanged one is not; the lint (a fake golangci-lint) gets the
// base and --whole-files, fails on a finding in any pass and runs them all;
// --quick narrows each pass to the cheap linters the config enables; a
// failing go list fails the gate; and a diff with no Go package is a no-op
// that never looks for golangci-lint.
func TestGolangciChangedPlan(t *testing.T) {
	if testing.Short() {
		t.Skip("runs scripts/ci-golangci-changed.sh with real git and go list over a throwaway module; runs in task test")
	}
	requireBash4(t)
	for _, tool := range []string{"bash", "git", "go"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s not on PATH", tool)
		}
	}
	script, err := os.ReadFile(golangciChangedScript)
	if err != nil {
		t.Fatal(err)
	}
	passes, err := os.ReadFile(golangciTagPasses)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run := func(env []string, args ...string) (string, error) {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t",
			"GIT_COMMITTER_EMAIL=t@t", "GOFLAGS=-mod=mod", "GOWORK=off")
		cmd.Env = goexec.WithTrimpath(append(cmd.Env, env...))
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	sh := func(args ...string) string {
		t.Helper()
		out, err := run(nil, args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return out
	}
	write("go.mod", "module example.com/m\n\ngo 1.22\n")
	write("ci-golangci-changed.sh", string(script))
	write("scripts/golangci-tag-passes.sh", string(passes))
	if err := os.Chmod(filepath.Join(dir, "scripts", "golangci-tag-passes.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The pin the script reads: a golangci-lint at it is used from PATH.
	write(".github/actions/install-release-tool/action.yml", readText(t, filepath.Join(installReleaseToolDir, "action.yml")))
	write("gone/gone.go", "package gone\n")
	write("kept/kept.go", "package kept\n")
	write("pkg/lib/lib.go", "package lib\n")
	write("internal/x/testdata/fixture/go.mod", "module fixture\n\ngo 1.22\n")
	write("internal/x/testdata/fixture/f.go", "package fixture\n")
	write("nested/go.mod", "module example.com/nested\n\ngo 1.22\n")
	write("nested/n.go", "package nested\n")
	write("old/o_test.go", "//go:build e2e\n\npackage old\n")
	sh("git", "init", "-q", "-b", "main")
	sh("git", "add", "-A")
	sh("git", "commit", "-qm", "base")
	base := strings.TrimSpace(sh("git", "rev-parse", "HEAD"))

	sh("git", "rm", "-rq", "gone")
	write("kept/kept.go", "package kept\n\nfunc F() {}\n")
	write("kept/kept_test.go", "package kept\n")
	write("pkg/lib/lib.go", "package lib\n\nfunc F() {}\n")
	write("internal/x/testdata/fixture/f.go", "package fixture\n\nfunc F() {}\n")
	write("nested/n.go", "package nested\n\nfunc F() {}\n")
	write("_ignored/x.go", "package x\n")
	write("tagged/t.go", "//go:build e2e\n\npackage tagged\n")
	write("pkg/lib/lib_integration_test.go", "//go:build integration\n\npackage lib\n")
	write("nested/n_test.go", "//go:build e2e\n\npackage nested\n")
	write("README.md", "docs\n")
	sh("git", "add", "-A")
	sh("git", "commit", "-qm", "change")

	out := sh("bash", "ci-golangci-changed.sh", "--plan", base)
	var got []string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "  ") {
			got = append(got, strings.TrimSpace(l))
		}
	}
	if want := []string{"./kept", "pkg/lib", "./tagged (--build-tags=e2e)", "pkg/lib (--build-tags=integration)"}; !slices.Equal(got, want) {
		t.Errorf("planned %q, want %q:\n%s", got, want, out)
	}
	if !strings.Contains(out, "1 package(s) under .golangci.yml, 1 under pkg/.golangci.yml\nci-golangci-changed: and 2 build-tagged pass(es)") {
		t.Errorf("plan does not split the configs:\n%s", out)
	}

	// The lint itself, with a fake golangci-lint that records each run's
	// directory and arguments and fails the passes FAKE_FAIL names: a clean
	// lint passes, a finding in any pass fails the gate, and a failure still
	// runs every pass after it.
	bin := t.TempDir()
	calls := filepath.Join(bin, "calls")
	fake := "#!/bin/sh\n" +
		"[ \"$1\" = version ] && { echo 'golangci-lint has version " + strings.TrimPrefix(templates.GolangciLintVersion, "v") + " built with go1.27.0'; exit 0; }\n" +
		"[ \"$1\" = linters ] && { printf '%s\\n' 'Enabled by your configuration linters:' 'funlen: Checks for long functions. [fast]' " +
		"'revive: Fast, configurable linter for Go. [auto-fix]' 'staticcheck: The set of rules from staticcheck. [auto-fix]' '' " +
		"'Disabled by your configuration linters:' 'gofmt: Checks formatting. [fast, auto-fix]'; exit 0; }\n" +
		"pass=root; case \"$(pwd -P)\" in */pkg) pass=pkg ;; esac\n" +
		"echo \"$pass $*\" >>" + calls + "\n" +
		"[ \"$FAKE_FAIL\" = \"$pass\" ] && exit 1\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "golangci-lint"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	wantCalls := "root run --new-from-rev=" + base + " --whole-files ./kept\n" +
		"pkg run --new-from-rev=" + base + " --whole-files ./lib\n" +
		"root run --new-from-rev=" + base + " --whole-files --build-tags=e2e ./tagged\n" +
		"pkg run --new-from-rev=" + base + " --whole-files --build-tags=integration ./lib\n"
	for _, fail := range []string{"", "root", "pkg"} {
		_ = os.Remove(calls)
		out, err := run([]string{"PATH=" + bin + ":" + os.Getenv("PATH"), "FAKE_FAIL=" + fail},
			"bash", "ci-golangci-changed.sh", base)
		if (err != nil) != (fail != "") {
			t.Errorf("lint with the %q pass failing: err=%v\n%s", fail, err, out)
		}
		got, _ := os.ReadFile(calls)
		if string(got) != wantCalls {
			t.Errorf("lint with the %q pass failing ran\n%s\nwant\n%s", fail, got, wantCalls)
		}
	}

	// --quick: the same passes, each narrowed to the enabled linters that
	// need no whole-program analysis ([fast] ones and revive; not
	// staticcheck, and not gofmt, which the config disables).
	_ = os.Remove(calls)
	out, err = run([]string{"PATH=" + bin + ":" + os.Getenv("PATH")}, "bash", "ci-golangci-changed.sh", "--quick", base)
	if err != nil {
		t.Errorf("--quick: %v\n%s", err, out)
	}
	if got, _ := os.ReadFile(calls); string(got) != strings.ReplaceAll(wantCalls, " run ", " run --enable-only funlen,revive ") {
		t.Errorf("--quick ran\n%s\nwant each pass with --enable-only funlen,revive", got)
	}

	// A go list that fails (a toolchain it cannot load) fails the gate; it
	// never reads as "nothing to lint".
	badGo := t.TempDir()
	if err := os.WriteFile(filepath.Join(badGo, "go"), []byte("#!/bin/sh\necho 'go: toolchain not available' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err = run([]string{"PATH=" + badGo + ":" + bin + ":" + os.Getenv("PATH")}, "bash", "ci-golangci-changed.sh", base)
	if err == nil || strings.Contains(out, "nothing to lint") || !strings.Contains(out, "go list failed") {
		t.Errorf("a failing go list: err=%v, want the gate to fail:\n%s", err, out)
	}

	write("README.md", "more docs\n")
	sh("git", "add", "-A")
	sh("git", "commit", "-qm", "docs")
	// No package changed: a clean exit before golangci-lint is looked up
	// (PATH holds git, not golangci-lint).
	git, _ := exec.LookPath("git")
	out, err = run([]string{"PATH=" + filepath.Dir(git) + ":/usr/bin:/bin"}, "bash", "ci-golangci-changed.sh", "HEAD^1")
	if err != nil || !strings.Contains(out, "nothing to lint") {
		t.Errorf("a docs-only diff: err=%v, want a clean no-op:\n%s", err, out)
	}
}

// TestGolangciChangedJoinsTaggedPasses runs the script over a throwaway module
// whose package t has files behind two tag sets. It is linted once under both
// when that finds the same as a pass per set, and once per set when it would
// not: a set that does not type-check alone (an e2e file using what only an
// integration file declares), two that do not together, a file the joined
// build lacks, or a dependency the joined build compiles from other files (an
// ignored error of the e2e build is no error in the joined one, or a private
// constant changes an exported constant's value), unless they differ in an
// unexported true/false variable alone. --quick keeps the separate passes.
func TestGolangciChangedJoinsTaggedPasses(t *testing.T) {
	if testing.Short() {
		t.Skip("runs scripts/ci-golangci-changed.sh with real git, go list and go vet over throwaway modules; runs in task test")
	}
	requireBash4(t)
	const joined, e2e, integration = "--build-tags=e2e,integration ./t", "--build-tags=e2e ./t", "--build-tags=integration ./t"
	const callsDep = "//go:build e2e\n\npackage t\n\nimport \"example.com/m/dep\"\n\nfunc init() { dep.Do() }\n"
	for name, tc := range map[string]struct {
		files map[string]string
		quick bool
		want  []string
		dep   map[string]string // package dep, unchanged since the base
	}{
		"each set stands alone": {map[string]string{
			"e_test.go": "//go:build e2e\n\npackage t\n\nvar _ = F\n",
			"i_test.go": "//go:build integration\n\npackage t\n\nvar _ = F\n",
			"d_test.go": "//go:build !e2e && !integration\n\npackage t\n",
		}, false, []string{joined}, nil},
		"--quick": {map[string]string{
			"e_test.go": "//go:build e2e\n\npackage t\n",
			"i_test.go": "//go:build integration\n\npackage t\n",
		}, true, []string{e2e, integration}, nil},
		"a set needs the other": {map[string]string{
			"e_test.go": "//go:build e2e\n\npackage t\n\nvar _ = helper\n",
			"i_test.go": "//go:build integration\n\npackage t\n\nfunc helper() {}\n",
		}, false, []string{e2e, integration}, nil},
		"both declare a name": {map[string]string{
			"e_test.go": "//go:build e2e\n\npackage t\n\nfunc helper() {}\n",
			"i_test.go": "//go:build integration\n\npackage t\n\nfunc helper() {}\n",
		}, false, []string{e2e, integration}, nil},
		"a file the other set drops": {map[string]string{
			"e_test.go": "//go:build e2e\n\npackage t\n",
			"i_test.go": "//go:build integration\n\npackage t\n",
			"d_test.go": "//go:build !integration\n\npackage t\n",
		}, false, []string{e2e, integration}, nil},
		"a file only one set alone builds": {map[string]string{
			"e_test.go": "//go:build e2e\n\npackage t\n",
			"i_test.go": "//go:build integration && !e2e\n\npackage t\n",
		}, false, []string{e2e, integration}, nil},
		"a dependency returns an error in one build only": {map[string]string{
			"e_test.go": callsDep,
			"i_test.go": "//go:build integration\n\npackage t\n",
		}, false, []string{e2e, integration}, map[string]string{
			"default.go":     "//go:build !integration\n\npackage dep\n\nfunc Do() error { return nil }\n",
			"integration.go": "//go:build integration\n\npackage dep\n\nfunc Do() {}\n",
		}},
		"a dependency gains a file": {map[string]string{
			"e_test.go": callsDep,
			"i_test.go": "//go:build integration\n\npackage t\n",
		}, false, []string{e2e, integration}, map[string]string{
			"dep.go":         "package dep\n\nfunc Do() {}\n",
			"integration.go": "//go:build integration\n\npackage dep\n\nfunc More() {}\n",
		}},
		"a dependency differs in an exported constant": {map[string]string{
			"e_test.go": callsDep,
			"i_test.go": "//go:build integration\n\npackage t\n",
		}, false, []string{e2e, integration}, map[string]string{
			"dep.go":         "package dep\n\nfunc Do() {}\n",
			"default.go":     "//go:build !integration\n\npackage dep\n\nconst Lane = false\n",
			"integration.go": "//go:build integration\n\npackage dep\n\nconst Lane = true\n",
		}},
		"a dependency differs in an unexported flag": {map[string]string{
			"e_test.go": callsDep,
			"i_test.go": "//go:build integration\n\npackage t\n",
		}, false, []string{e2e, integration}, map[string]string{
			"dep.go":         "package dep\n\nfunc Do() { _ = lane }\n",
			"default.go":     "//go:build !integration\n\npackage dep\n\n// lane says which.\nconst lane = false\n",
			"integration.go": "//go:build integration\n\npackage dep\n\nconst lane = true\n",
		}},
		"a dependency differs in an unexported variable": {map[string]string{
			"e_test.go": callsDep,
			"i_test.go": "//go:build integration\n\npackage t\n",
		}, false, []string{joined}, map[string]string{
			"dep.go":         "package dep\n\nfunc Do() { _ = lane }\n",
			"default.go":     "//go:build !integration\n\npackage dep\n\n// lane says which.\nvar lane = false\n",
			"integration.go": "//go:build integration\n\npackage dep\n\nvar lane = true\n",
		}},
		"a dependency re-exports a private flag": {map[string]string{
			"e_test.go": "//go:build e2e\n\npackage t\n\nimport \"example.com/m/dep\"\n\nfunc f() int { return 1 }\nfunc init() { v := f(); if !dep.Enabled { v = f() }; println(v) }\n",
			"i_test.go": "//go:build integration\n\npackage t\n",
		}, false, []string{e2e, integration}, map[string]string{
			"dep.go":         "package dep\n\nconst Enabled = lane\n",
			"default.go":     "//go:build !integration\n\npackage dep\n\nconst lane = false\n",
			"integration.go": "//go:build integration\n\npackage dep\n\nconst lane = true\n",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			dir, bin := t.TempDir(), t.TempDir()
			calls := filepath.Join(bin, "calls")
			write := func(p, body string, mode os.FileMode) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(body), mode); err != nil {
					t.Fatal(err)
				}
			}
			run := func(args ...string) string {
				t.Helper()
				cmd := exec.Command(args[0], args[1:]...)
				cmd.Dir = dir
				cmd.Env = goexec.WithTrimpath(append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t",
					"GIT_COMMITTER_EMAIL=t@t", "GOFLAGS=-mod=mod", "GOWORK=off", "PATH="+bin+":"+os.Getenv("PATH")))
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%v: %v\n%s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			write(filepath.Join(dir, "go.mod"), "module example.com/m\n\ngo 1.22\n", 0o644)
			write(filepath.Join(dir, "ci-golangci-changed.sh"), readText(t, golangciChangedScript), 0o755)
			write(filepath.Join(dir, "scripts", "golangci-tag-passes.sh"), readText(t, golangciTagPasses), 0o755)
			write(filepath.Join(dir, ".github", "actions", "install-release-tool", "action.yml"), readText(t, filepath.Join(installReleaseToolDir, "action.yml")), 0o644)
			write(filepath.Join(bin, "golangci-lint"), "#!/bin/sh\n"+
				"[ \"$1\" = version ] && { echo 'golangci-lint has version "+strings.TrimPrefix(templates.GolangciLintVersion, "v")+" built with go1.27.0'; exit 0; }\n"+
				"[ \"$1\" = linters ] && { printf '%s\\n' 'Enabled by your configuration linters:' 'revive: x' ''; exit 0; }\n"+
				"echo \"$*\" >>"+calls+"\n", 0o755)
			for rel, body := range tc.dep {
				write(filepath.Join(dir, "dep", rel), body, 0o644)
			}
			run("git", "init", "-q", "-b", "main")
			run("git", "add", "-A")
			run("git", "commit", "-qm", "base")
			base := run("git", "rev-parse", "HEAD")
			write(filepath.Join(dir, "t", "t.go"), "package t\n\nfunc F() {}\n", 0o644)
			for rel, body := range tc.files {
				write(filepath.Join(dir, "t", rel), body, 0o644)
			}
			run("git", "add", "-A")
			run("git", "commit", "-qm", "change")
			args := []string{"bash", "ci-golangci-changed.sh"}
			if tc.quick {
				args = append(args, "--quick")
			}
			out := run(append(args, base)...)
			var got []string
			for _, l := range strings.Split(readText(t, calls), "\n") {
				if _, pass, ok := strings.Cut(l, "--build-tags="); ok {
					got = append(got, "--build-tags="+pass)
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("tagged passes %q, want %q\n%s", got, tc.want, out)
			}
		})
	}
}

// TestGolangciChangedAsksToJoinBesideTheUntaggedPass: whether the tagged passes
// can be joined is worked out while the untagged pass runs, not before it. The
// go on PATH here refuses go vet, which that question asks last, until the
// untagged pass has started: asked first, it is refused and nothing is joined.
func TestGolangciChangedAsksToJoinBesideTheUntaggedPass(t *testing.T) {
	if testing.Short() {
		t.Skip("runs scripts/ci-golangci-changed.sh with real git, go list and go vet over a throwaway module; runs in task test")
	}
	requireBash4(t)
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	dir, bin := t.TempDir(), t.TempDir()
	calls, started := filepath.Join(bin, "calls"), filepath.Join(bin, "started")
	write := func(p, body string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = goexec.WithTrimpath(append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t",
			"GIT_COMMITTER_EMAIL=t@t", "GOFLAGS=-mod=mod", "GOWORK=off", "PATH="+bin+":"+os.Getenv("PATH")))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	write(filepath.Join(dir, "go.mod"), "module example.com/m\n\ngo 1.22\n", 0o644)
	write(filepath.Join(dir, "ci-golangci-changed.sh"), readText(t, golangciChangedScript), 0o755)
	write(filepath.Join(dir, "scripts", "golangci-tag-passes.sh"), readText(t, golangciTagPasses), 0o755)
	write(filepath.Join(dir, ".github", "actions", "install-release-tool", "action.yml"), readText(t, filepath.Join(installReleaseToolDir, "action.yml")), 0o644)
	write(filepath.Join(bin, "golangci-lint"), "#!/bin/sh\n"+
		"[ \"$1\" = version ] && { echo 'golangci-lint has version "+strings.TrimPrefix(templates.GolangciLintVersion, "v")+" built with go1.27.0'; exit 0; }\n"+
		"echo \"$*\" >>"+calls+"\n: >"+started+"\n", 0o755)
	write(filepath.Join(bin, "go"), "#!/bin/sh\nif [ \"$1\" = vet ]; then\n"+
		"  i=0; while [ ! -e "+started+" ]; do i=$((i + 1)); [ $i -lt 300 ] || exit 1; sleep 0.1; done\n"+
		"fi\nexec "+realGo+" \"$@\"\n", 0o755)
	run("git", "init", "-q", "-b", "main")
	run("git", "add", "-A")
	run("git", "commit", "-qm", "base")
	base := run("git", "rev-parse", "HEAD")
	write(filepath.Join(dir, "t", "t.go"), "package t\n\nfunc F() {}\n", 0o644)
	write(filepath.Join(dir, "t", "e_test.go"), "//go:build e2e\n\npackage t\n\nvar _ = F\n", 0o644)
	write(filepath.Join(dir, "t", "i_test.go"), "//go:build integration\n\npackage t\n\nvar _ = F\n", 0o644)
	run("git", "add", "-A")
	run("git", "commit", "-qm", "change")
	out := run("bash", "ci-golangci-changed.sh", base)
	want := "run --new-from-rev=" + base + " --whole-files ./t\n" +
		"run --new-from-rev=" + base + " --whole-files --build-tags=e2e,integration ./t\n"
	if got := readText(t, calls); got != want {
		t.Errorf("golangci-lint ran\n%s\nwant\n%s\n%s", got, want, out)
	}
}

// TestGolangciTagPasses runs scripts/golangci-tag-passes.sh over a throwaway
// repo: a project tag gets a pass, under every tag it shares a //go:build line
// with (a && b, b && c: one pass under a,b,c); a toolchain tag, a negated tag
// or group, and a //go:build line below the package clause (a raw string) get
// none; testdata, ignored directories and nested modules are skipped; and a
// package under pkg/ is linted from pkg/.
func TestGolangciTagPasses(t *testing.T) {
	for _, tool := range []string{"bash", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("%s not on PATH", tool)
		}
	}
	script, err := os.ReadFile(golangciTagPasses)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for rel, body := range map[string]string{
		"go.mod":                 "module m\n",
		"golangci-tag-passes.sh": string(script),
		"root.go":                "//go:build e2e && linux && go1.22\n\npackage root\n",
		"a/a_test.go":            "// Copyright.\n\n//go:build a && b\n\npackage a\n",
		"b/b.go":                 "//go:build b && c\npackage b\n",
		"neg/n.go":               "//go:build !(e2e || linux) && !integration\n\npackage neg\n",
		"neg/raw.go":             "package neg\n\nconst s = `\n//go:build zzz\n`\n",
		"pkg/lib/l.go":           "//go:build integration\n\npackage lib\n",
		"pkg/lib/x/x.go":         "//go:build e2e\n\npackage x\n",
		"plat/p.go":              "//go:build linux || darwin\n\npackage plat\n",
		"x/testdata/f/f.go":      "//go:build zzz\n\npackage f\n",
		"_ignored/i.go":          "//go:build zzz\n\npackage i\n",
		"nested/go.mod":          "module n\n",
		"nested/n.go":            "//go:build zzz\n\npackage n\n",
	} {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	cmd := exec.Command("bash", "golangci-tag-passes.sh")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("golangci-tag-passes.sh: %v\n%s", err, out)
	}
	want := ". a,b,c ./a ./b\n" +
		". e2e .\n" +
		"pkg e2e ./lib/x\n" +
		"pkg integration ./lib\n"
	if string(out) != want {
		t.Errorf("passes:\n%s\nwant:\n%s", out, want)
	}
}

// TestLintJobLintsTaggedCodeOrFails runs the Lint job's build-tagged step from
// ci.yml with a fake helper and linter: each listed pass is linted, a finding
// fails the step, and a helper that fails before it lists anything fails it
// too, instead of linting nothing and passing.
func TestLintJobLintsTaggedCodeOrFails(t *testing.T) {
	step := packageListStep(t, "lint", "golangci-lint (build-tagged code)")
	for name, tc := range map[string]struct {
		helper, lintRC, calls string
		ok                    bool
	}{
		"clean":        {"echo '. e2e ./a'; echo; echo 'pkg integration ./b'", "0", "run --build-tags=e2e ./a\nrun --build-tags=integration ./b\n", true},
		"finding":      {"echo '. e2e ./a'; echo 'pkg integration ./b'", "1", "run --build-tags=e2e ./a\nrun --build-tags=integration ./b\n", false},
		"no passes":    {"true", "0", "", true},
		"helper fails": {"exit 3", "0", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			calls := filepath.Join(dir, "calls")
			for rel, body := range map[string]string{
				"scripts/golangci-tag-passes.sh": tc.helper,
				"bin/golangci-lint":              `echo "$*" >>"$CALLS"; exit "$LINT_RC"`,
				"pkg/.keep":                      "",
			} {
				p := filepath.Join(dir, rel)
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte("#!/usr/bin/env bash\n"+body+"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("bash", "-e", "-c", step)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"), "CALLS="+calls, "LINT_RC="+tc.lintRC)
			out, err := cmd.CombinedOutput()
			if (err == nil) != tc.ok {
				t.Errorf("step passed = %v, want %v:\n%s", err == nil, tc.ok, out)
			}
			got, _ := os.ReadFile(calls)
			if string(got) != tc.calls {
				t.Errorf("golangci-lint calls:\n%s\nwant:\n%s", got, tc.calls)
			}
		})
	}
}
