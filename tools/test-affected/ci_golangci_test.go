package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// golangci-lint before merge (owner, 2026-11-08): ci.yml's `golangci` job lints
// the changed packages beside the merge gate, and `CI result` fails unless that
// job passed. These tests pin the wiring, not only the job.

// mqStep is a workflow step with its env.
type mqStep struct {
	ciStep `yaml:",inline"`
	Env    map[string]string `yaml:"env"`
}

// TestCIRunGolangciGates: on a ci:run pull request ci.yml runs the same job
// beside the merge gate, and `CI result` there requires it.
func TestCIRunGolangciGates(t *testing.T) {
	requireShellTools(t)
	wf := loadCIWorkflow(t)
	if got, want := wf.job(t, "golangci").If, wf.job(t, "merge-gate").If; got != want {
		t.Errorf("golangci runs if %q, want the merge gate's %q", got, want)
	}
	needs := wf.job(t, "ci-result").needs()
	if !strings.Contains(strings.Join(needs, ","), "golangci") {
		t.Fatal("ci-result does not need golangci: a finding would not fail the check")
	}
	_, gate := wf.job(t, "ci-result").step(t, "ci-result", "Every job that ran passed")
	pr := func(t *testing.T, golangci string) bool {
		t.Helper()
		r := map[string]string{}
		for _, n := range needs {
			r[n] = "skipped"
		}
		r["lanes"], r["merge-gate"], r["golangci"] = "success", "success", golangci
		ok, _ := ciShell(t, gate.Run, map[string]string{"RESULTS": needsJSON(r), "EVENT_NAME": "pull_request", "CI_RUN": "true"})
		return ok
	}
	if !pr(t, "success") {
		t.Fatal("harness: CI result fails a ci:run PR with golangci green")
	}
	for _, bad := range []string{"failure", "cancelled", "skipped"} {
		// Independent bash runs: in parallel, not one after another.
		t.Run(bad, func(t *testing.T) {
			t.Parallel()
			if pr(t, bad) {
				t.Errorf("CI result passes a ci:run PR whose golangci result is %q", bad)
			}
		})
	}
}

// TestSetupReadsForgesGolangciPin runs the setup action's pin step against a
// fake go whose forge module holds a toolversions.go: the version is forge's
// templates.GolangciLintVersion, and a forge without one fails the step.
func TestSetupReadsForgesGolangciPin(t *testing.T) {
	requireShellTools(t)
	var action struct {
		Runs struct {
			Steps []ciStep `yaml:"steps"`
		} `yaml:"runs"`
	}
	if err := yaml.Unmarshal(readRepo(t, filepath.Join(setupDir, "action.yml")), &action); err != nil {
		t.Fatal(err)
	}
	var script string
	for _, s := range action.Runs.Steps {
		if s.Name == "Read the golangci-lint pin" {
			script = s.Run
		}
	}
	if script == "" {
		t.Fatal(`setup action has no "Read the golangci-lint pin" step`)
	}
	run := func(src string) (bool, string) {
		dir := t.TempDir()
		mod := filepath.Join(dir, "mod")
		if err := os.MkdirAll(filepath.Join(mod, "internal", "templates"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(mod, "internal", "templates", "toolversions.go"), []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
		writeExec(t, filepath.Join(dir, "go"), `#!/usr/bin/env bash
[ "$*" = "mod download -json github.com/reliant-labs/forge" ] || { echo "unexpected go $*" >&2; exit 9; }
echo '{"Path":"github.com/reliant-labs/forge","Dir":"`+mod+`"}'
`)
		out := filepath.Join(dir, "out")
		ok, log := ciShell(t, script, map[string]string{"PATH": dir + ":" + os.Getenv("PATH"), "GITHUB_OUTPUT": out})
		b, _ := os.ReadFile(out)
		return ok, log + "\nGITHUB_OUTPUT:\n" + string(b)
	}
	ok, out := run("package templates\n\n// GolangciLintVersion is ...\nconst GolangciLintVersion = \"v2.14.0\"\n\nconst PrettierVersion = \"3.6.2\"\n")
	if !ok || !strings.Contains(out, "version=2.14.0\n") {
		t.Errorf("pin step: ok=%v, want version=2.14.0 in GITHUB_OUTPUT:\n%s", ok, out)
	}
	if ok, out := run("package templates\n\nconst PrettierVersion = \"3.6.2\"\n"); ok {
		t.Errorf("pin step passes on a forge with no GolangciLintVersion:\n%s", out)
	}
}

// TestGolangciChangedPlan runs scripts/golangci-changed.sh --plan over a
// throwaway module: a changed package is linted; a deleted directory, the
// nested module, testdata, a directory the go tool ignores and a directory
// whose files are all behind a build tag are not, by the untagged run; a
// changed directory holding build-tagged files is linted again under its tags
// (scripts/golangci-tag-passes.sh), and an unchanged one is not; and a diff
// with no Go package is a quick no-op.
func TestGolangciChangedPlan(t *testing.T) {
	testkit.Slow(t, "runs scripts/golangci-changed.sh (git and go list subprocesses over a throwaway module)",
		testkit.Inputs("scripts/golangci-changed.sh", "scripts/golangci-tag-passes.sh", "scripts/lint-scope.sh", "scripts/install-tools.sh"))
	for _, tool := range []string{"bash", "git", "go"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not on PATH", tool)
		}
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
	sh := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t", "GOFLAGS=-mod=mod")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	write("go.mod", "module example.com/m\n\ngo 1.22\n")
	write("scripts/golangci-changed.sh", string(readRepo(t, "scripts/golangci-changed.sh")))
	write("scripts/lint-scope.sh", string(readRepo(t, "scripts/lint-scope.sh")))
	write("scripts/golangci-tag-passes.sh", string(readRepo(t, "scripts/golangci-tag-passes.sh")))
	// The script reads the pin from scripts/install-tools.sh --pin, and installs
	// through it when PATH holds no golangci-lint at the pin. The fixture has no
	// scripts/tool-versions.env, so an install fails at the sha256 check, before
	// any download.
	write("scripts/install-tools.sh", string(readRepo(t, "scripts/install-tools.sh")))
	write("gone/gone.go", "package gone\n")
	write("kept/kept.go", "package kept\n")
	write("sdk/go/go.mod", "module example.com/m/sdk\n\ngo 1.22\n")
	write("sdk/go/sdk.go", "package sdk\n")
	write("old/o_test.go", "//go:build e2e\n\npackage old\n")
	sh("chmod", "+x", "scripts/golangci-changed.sh", "scripts/golangci-tag-passes.sh", "scripts/lint-scope.sh", "scripts/install-tools.sh")
	sh("git", "init", "-q", "-b", "main")
	sh("git", "add", "-A")
	sh("git", "commit", "-qm", "base")
	base := strings.TrimSpace(sh("git", "rev-parse", "HEAD"))

	sh("git", "rm", "-rq", "gone")
	write("kept/kept.go", "package kept\n\nfunc F() {}\n")
	write("added/a/a_test.go", "package a\n")
	write("sdk/go/sdk.go", "package sdk\n\nfunc F() {}\n")
	write("kept/testdata/fix.go", "package fix\n")
	write("_ignored/x.go", "package x\n")
	write("tagged/t.go", "//go:build integration\n\npackage tagged\n")
	write("kept/kept_e2e_test.go", "//go:build e2e && linux\n\npackage kept\n")
	write("sdk/go/sdk_e2e_test.go", "//go:build e2e\n\npackage sdk\n")
	write("README.md", "docs\n")
	sh("git", "add", "-A")
	sh("git", "commit", "-qm", "change")

	out := sh("bash", "scripts/golangci-changed.sh", "--base", base, "--plan")
	var got []string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "  ./") {
			got = append(got, strings.TrimSpace(l))
		}
	}
	if want := "./added/a ./kept ./kept (--build-tags=e2e) ./tagged (--build-tags=integration)"; strings.Join(got, " ") != want {
		t.Errorf("planned %q, want %q:\n%s", got, want, out)
	}

	// The same diff with a go that cannot list packages: discovery failed, so
	// the script fails rather than reading the failure as an empty scope.
	fake := t.TempDir()
	writeExec(t, filepath.Join(fake, "go"), "#!/usr/bin/env bash\necho 'go: toolchain download failed' >&2\nexit 1\n")
	cmd := exec.Command("bash", "scripts/golangci-changed.sh", "--base", base, "--plan")
	cmd.Dir, cmd.Env = dir, append(os.Environ(), "PATH="+fake+":"+os.Getenv("PATH"))
	if b, err := cmd.CombinedOutput(); err == nil || strings.Contains(string(b), "nothing to lint") {
		t.Errorf("a failing go list: err=%v, want a non-zero exit, not an empty scope:\n%s", err, b)
	}

	// Without --plan, over the same diff: golangci-lint is invoked on exactly
	// the planned packages, then once per build-tagged pass over its changed
	// directories, findings limited to the diff's whole files from base,
	// under -trimpath, waiting for golangci-lint's machine lock (or,
	// --in-slot, dropping it); and a finding (golangci-lint's exit 1) fails
	// the script with that status, after every pass ran.
	lint := t.TempDir()
	argsFile := filepath.Join(lint, "args")
	writeExec(t, filepath.Join(lint, "golangci-lint"), "#!/usr/bin/env bash\n"+
		"[ \"$1\" = version ] && { echo 'golangci-lint has version 2.14.0 built with go1.27.0 from fake'; exit 0; }\n"+
		"{ printf '%s\\n' \"$*\"; printf 'GOFLAGS=%s\\n' \"$GOFLAGS\"; } >> \""+argsFile+"\"\n"+
		"case \"$*\" in *--build-tags=integration*) [ \"$FAKE_TAG_ERROR\" = 1 ] && exit 3 ;; esac\n"+
		"[ \"$FAKE_FINDING\" = 1 ] && { echo 'kept/kept.go:3:1: finding (fake)'; exit 1; }\n"+
		"exit 0\n")
	// A slot a parent holds (FORGE_SLOT_HELD) drops the lock as --in-slot
	// does; the deadline is run.timeout scaled by the host's load (1x..6x).
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "FORGE_SLOT_HELD=") {
			env = append(env, kv)
		}
	}
	timeoutRe := regexp.MustCompile(` --timeout=([0-9]+)m `)
	for _, tc := range []struct {
		finding, inSlot, held bool
		lock                  string
	}{{false, false, false, "--allow-serial-runners"}, {true, false, false, "--allow-serial-runners"}, {false, true, false, "--allow-parallel-runners"}, {false, false, true, "--allow-parallel-runners"}} {
		finding := tc.finding
		_ = os.Remove(argsFile)
		args := []string{"scripts/golangci-changed.sh", "--base", base}
		if tc.inSlot {
			args = append(args, "--in-slot")
		}
		cmd = exec.Command("bash", args...)
		cmd.Dir = dir
		cmd.Env = append(append([]string{}, env...), "PATH="+lint+":"+os.Getenv("PATH"), "GOFLAGS=-mod=mod", "GOLANGCI_LINT_VERSION=v2.14.0")
		if tc.held {
			cmd.Env = append(cmd.Env, "FORGE_SLOT_HELD=heavy:0:test")
		}
		if finding {
			cmd.Env = append(cmd.Env, "FAKE_FINDING=1")
		}
		b, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		switch {
		case !finding && err != nil:
			t.Errorf("a clean lint: err=%v, want exit 0:\n%s", err, b)
		case finding && (!errors.As(err, &exit) || exit.ExitCode() != 1):
			t.Errorf("a lint finding: err=%v, want golangci-lint's exit 1 passed through:\n%s", err, b)
		}
		got, rerr := os.ReadFile(argsFile)
		if rerr != nil {
			t.Fatalf("finding=%v: golangci-lint run was never invoked: %v\n%s", finding, rerr, b)
		}
		m := timeoutRe.FindStringSubmatch(string(got))
		if m == nil {
			t.Fatalf("finding=%v: golangci-lint invoked without a --timeout:\n%s", finding, got)
		}
		// The temporary repository has no .golangci.yml: 20m, times 1..6.
		if n, _ := strconv.Atoi(m[1]); n < 20 || n > 120 || n%20 != 0 {
			t.Errorf("finding=%v: --timeout=%sm, want 20m scaled 1x..6x", finding, m[1])
		}
		run := "run " + tc.lock + " --timeout=" + m[1] + "m "
		want := run + "--new-from-rev=" + base + " --whole-files ./added/a ./kept\nGOFLAGS=-mod=mod -trimpath\n" +
			run + "--build-tags=e2e --new-from-rev=" + base + " --whole-files ./kept\nGOFLAGS=-mod=mod -trimpath\n" +
			run + "--build-tags=integration --new-from-rev=" + base + " --whole-files ./tagged\nGOFLAGS=-mod=mod -trimpath\n"
		if string(got) != want {
			t.Errorf("finding=%v: golangci-lint invoked as\n%s\nwant\n%s", finding, got, want)
		}
	}
	// A tagged pass that could not run (golangci-lint's exit 3) outranks a
	// finding elsewhere: the script exits 3, not 1, after every pass ran.
	_ = os.Remove(argsFile)
	cmd = exec.Command("bash", "scripts/golangci-changed.sh", "--base", base)
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, env...), "PATH="+lint+":"+os.Getenv("PATH"), "GOFLAGS=-mod=mod", "GOLANGCI_LINT_VERSION=v2.14.0", "FAKE_FINDING=1", "FAKE_TAG_ERROR=1")
	if b, err := cmd.CombinedOutput(); !errors.As(err, new(*exec.ExitError)) || cmd.ProcessState.ExitCode() != 3 {
		t.Errorf("a tagged pass that could not run: err=%v, want exit 3:\n%s", err, b)
	}
	if got, _ := os.ReadFile(argsFile); strings.Count(string(got), "run ") != 3 {
		t.Errorf("a failing pass stopped the passes after it:\n%s", got)
	}

	// A golangci-lint that is not the pinned release is never run: the script
	// installs the pinned one (scripts/install-tools.sh), and when that install
	// fails it exits 2 naming the pin, before linting anything: another
	// release reports other findings, so its pass would not predict the merge
	// queue's.
	_ = os.Remove(argsFile)
	cmd = exec.Command("bash", "scripts/golangci-changed.sh", "--base", base)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+lint+":"+os.Getenv("PATH"), "GOFLAGS=-mod=mod", "GOLANGCI_LINT_VERSION=2.15.0")
	b, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 || !strings.Contains(string(b), "could not install the pinned golangci-lint v2.15.0") {
		t.Errorf("an unpinned golangci-lint: err=%v, want exit 2 naming the pinned install:\n%s", err, b)
	}
	if _, err := os.Stat(argsFile); err == nil {
		t.Error("an unpinned golangci-lint was run")
	}

	// No golangci-lint on PATH at all (a runner whose setup did not install
	// it): the script installs the pin; that install failing exits 2 naming
	// the pin, before any lint.
	goBin, _ := exec.LookPath("go")
	bare := filepath.Dir(goBin) + ":/usr/bin:/bin"
	hidden := goBin != ""
	for _, d := range filepath.SplitList(bare) {
		if _, serr := os.Stat(filepath.Join(d, "golangci-lint")); serr == nil {
			hidden = false // beside go or in a system dir: cannot be hidden here
		}
	}
	if hidden {
		cmd = exec.Command("bash", "scripts/golangci-changed.sh", "--base", base)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "PATH="+bare, "GOFLAGS=-mod=mod", "GOLANGCI_LINT_VERSION=2.14.0")
		b, err := cmd.CombinedOutput()
		if !errors.As(err, &exit) || exit.ExitCode() != 2 ||
			!strings.Contains(string(b), "could not install the pinned golangci-lint v2.14.0") {
			t.Errorf("no golangci-lint on PATH: err=%v, want exit 2 naming the pinned install:\n%s", err, b)
		}
	}

	// An untracked .go file is in the diff (golangci-lint's --new-from-rev
	// reads the working tree); on a clean checkout, as in CI, nothing changes.
	write("loose/l.go", "package loose\n")
	if out := sh("bash", "scripts/golangci-changed.sh", "--base", base, "--plan"); !strings.Contains(out, "  ./loose\n") {
		t.Errorf("an untracked package is not planned:\n%s", out)
	}
	sh("rm", "-r", "loose")

	// Neither file is staged: cover a new tagged-only package and a new
	// tag beside an existing package. Ignored files must not add passes.
	write(".gitignore", "ignored/\n")
	write("loose/l.go", "//go:build e2e\n\npackage loose\n")
	write("kept/loose.go", "//go:build localcheck\n\npackage kept\n")
	write("ignored/i.go", "//go:build ignoredtag\n\npackage ignored\n")
	out = sh("bash", "scripts/golangci-changed.sh", "--base", base, "--plan")
	for _, want := range []string{"  ./loose (--build-tags=e2e)", "  ./kept (--build-tags=localcheck)"} {
		if !strings.Contains(out, want) {
			t.Errorf("untracked tagged file missing %q from plan:\n%s", want, out)
		}
	}
	if strings.Contains(out, "ignoredtag") {
		t.Errorf("ignored tagged file was planned:\n%s", out)
	}
	sh("rm", "-r", "loose", "kept/loose.go", "ignored", ".gitignore")

	write("README.md", "more docs\n")
	sh("git", "add", "-A")
	sh("git", "commit", "-qm", "docs")
	head := strings.TrimSpace(sh("git", "rev-parse", "HEAD^"))
	// Without --plan: no package changed, so golangci-lint is never looked up.
	cmd = exec.Command("bash", "scripts/golangci-changed.sh", "--base", head)
	cmd.Dir, cmd.Env = dir, append(os.Environ(), "PATH=/usr/bin:/bin")
	if b, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(b), "nothing to lint") {
		t.Errorf("a docs-only diff: err=%v, want a clean no-op:\n%s", err, b)
	}
}

// TestGolangciTagPasses runs scripts/golangci-tag-passes.sh over a throwaway
// repo: a project tag gets a pass, under every tag it shares a //go:build
// line with (a && b, b && c: one pass under a,b,c); a toolchain tag, a
// negated tag or group, and a //go:build line below the package clause (a raw
// string) get none; testdata, ignored directories and the nested module are
// skipped; and a repo with no tagged file prints nothing.
func TestGolangciTagPasses(t *testing.T) {
	testkit.Slow(t, "runs scripts/golangci-tag-passes.sh over a throwaway git repo",
		testkit.Inputs("scripts/golangci-tag-passes.sh"))
	for _, tool := range []string{"bash", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not on PATH", tool)
		}
	}
	run := func(files map[string]string) string {
		t.Helper()
		dir := t.TempDir()
		files["golangci-tag-passes.sh"] = string(readRepo(t, "scripts/golangci-tag-passes.sh"))
		for rel, body := range files {
			putFixture(t, dir, rel, body, 0o644)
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
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("golangci-tag-passes.sh: %v\n%s", err, out)
		}
		return string(out)
	}
	out := run(map[string]string{
		"go.mod":                       "module m\n",
		"root.go":                      "//go:build e2e && linux && go1.22\n\npackage root\n",
		"a/a_test.go":                  "// Copyright.\n\n//go:build a && b\n\npackage a\n",
		"b/b.go":                       "//go:build b && c\npackage b\n",
		"neg/n.go":                     "//go:build !(e2e || linux) && !integration\n\npackage neg\n",
		"neg/raw.go":                   "package neg\n\nconst s = `\n//go:build zzz\n`\n",
		"internal/x/x_integration.go":  "//go:build linux && integration\n\npackage x\n",
		"internal/y/y_integration.go":  "//go:build integration\n\npackage y\n",
		"plat/p.go":                    "//go:build linux || darwin\n\npackage plat\n",
		"tools.go":                     "//go:build tools\n\npackage root\n",
		"x/testdata/f/f.go":            "//go:build zzz\n\npackage f\n",
		"_ignored/i.go":                "//go:build zzz\n\npackage i\n",
		"sdk/go/go.mod":                "module n\n",
		"sdk/go/n.go":                  "//go:build zzz\n\npackage n\n",
		"internal/x/testdata/t/t.go":   "//go:build zzz\n\npackage t\n",
		"internal/x/.hidden/h/h.go":    "//go:build zzz\n\npackage h\n",
		"internal/x/untagged_other.go": "package x\n",
	})
	want := "a,b,c ./a ./b\n" +
		"e2e .\n" +
		"integration ./internal/x ./internal/y\n"
	if out != want {
		t.Errorf("passes:\n%s\nwant:\n%s", out, want)
	}
	if out := run(map[string]string{"go.mod": "module m\n", "x.go": "package x\n"}); out != "" {
		t.Errorf("a repo with no tagged file: %q, want no output", out)
	}
}

// TestGolangciChangedFailsOnAG101 runs scripts/golangci-changed.sh, the merge
// gate's golangci phase and the merge queue's golangci (changed) job, with the
// real pinned golangci-lint and this repository's .golangci.yml over a
// throwaway module whose diff adds a hard-coded credential: gosec's G101, the
// finding #2368 reached main with and the queue's job ejects a PR for. It
// fails with the finding named; the same module without it passes.
func TestGolangciChangedFailsOnAG101(t *testing.T) {
	testkit.Slow(t, "runs the real golangci-lint (go list and type-checking) over a throwaway module",
		testkit.Inputs("scripts/golangci-changed.sh", "scripts/golangci-tag-passes.sh", "scripts/lint-scope.sh", "scripts/install-tools.sh", ".golangci.yml"))
	for _, tool := range []string{"bash", "git", "go", "jq", "golangci-lint"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not on PATH", tool)
		}
	}
	pin := pinnedGolangci(t)

	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		putFixture(t, dir, rel, body, 0o644)
	}
	sh := func(env []string, args ...string) (string, error) {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = append(append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t", "GOFLAGS=-mod=mod"), env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	must := func(args ...string) string {
		t.Helper()
		out, err := sh(nil, args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return out
	}
	write("go.mod", "module example.com/m\n\ngo 1.22\n")
	write(".golangci.yml", string(readRepo(t, ".golangci.yml")))
	write("scripts/golangci-changed.sh", string(readRepo(t, "scripts/golangci-changed.sh")))
	write("scripts/lint-scope.sh", string(readRepo(t, "scripts/lint-scope.sh")))
	write("scripts/golangci-tag-passes.sh", string(readRepo(t, "scripts/golangci-tag-passes.sh")))
	write("scripts/install-tools.sh", string(readRepo(t, "scripts/install-tools.sh")))
	write("kept/kept.go", "// Package kept is a fixture.\npackage kept\n")
	must("chmod", "+x", "scripts/golangci-changed.sh", "scripts/golangci-tag-passes.sh", "scripts/lint-scope.sh", "scripts/install-tools.sh")
	must("git", "init", "-q", "-b", "main")
	must("git", "add", "-A")
	must("git", "commit", "-qm", "base")
	base := strings.TrimSpace(must("git", "rev-parse", "HEAD"))

	lint := func() (string, error) {
		return sh([]string{"GOLANGCI_LINT_VERSION=" + pin}, "bash", "scripts/golangci-changed.sh", "--base", base)
	}
	write("kept/kept.go", "// Package kept is a fixture.\npackage kept\n\n// Answer is not a secret.\nconst Answer = 42\n")
	if out, err := lint(); err != nil {
		t.Fatalf("a clean change fails the lint: %v\n%s", err, out)
	}
	// The planted value is derived at run time, so no credential-shaped
	// literal sits in this file for a secret scanner to flag: 40 mixed-case
	// base64url characters of a fixed hash, high-entropy enough for G101.
	sum := sha256.Sum256([]byte("reliant merge-gate G101 fixture"))
	planted := base64.RawURLEncoding.EncodeToString(sum[:])[:40]
	write("kept/kept.go", "// Package kept is a fixture.\npackage kept\n\n// Token is a hard-coded credential.\nconst Token = \""+planted+"\"\n")
	must("git", "add", "-A")
	must("git", "commit", "-qm", "credential")
	out, err := lint()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(out, "G101") {
		t.Errorf("a G101 finding: err=%v, want golangci-lint's exit 1 naming G101:\n%s", err, out)
	}

	// The same credential behind a build tag: the untagged run never loads
	// the file, so only the tagged pass (scripts/golangci-tag-passes.sh) sees it.
	write("kept/kept.go", "// Package kept is a fixture.\npackage kept\n")
	write("kept/kept_e2e.go", "//go:build e2e\n\npackage kept\n\n// Token is a hard-coded credential.\nconst Token = \""+planted+"\"\n")
	must("git", "add", "-A")
	must("git", "commit", "-qm", "tagged credential")
	out, err = lint()
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(out, "kept_e2e.go") || !strings.Contains(out, "G101") {
		t.Errorf("a G101 finding behind //go:build e2e: err=%v, want exit 1 naming kept_e2e.go's G101:\n%s", err, out)
	}
}

// pinnedGolangci is the golangci-lint release the pinned forge names, read as
// the script reads it in this repository; the test skips unless the
// golangci-lint on PATH is that release.
func pinnedGolangci(t *testing.T) string {
	t.Helper()
	mod, err := exec.Command("go", "mod", "download", "-json", "github.com/reliant-labs/forge").Output()
	if err != nil {
		t.Skipf("cannot download the pinned forge module: %v", err)
	}
	var fm struct{ Dir string }
	if err := json.Unmarshal(mod, &fm); err != nil {
		t.Fatal(err)
	}
	tv, err := os.ReadFile(filepath.Join(fm.Dir, "internal", "templates", "toolversions.go"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^const GolangciLintVersion = "v([0-9.]+)"$`).FindSubmatch(tv)
	if m == nil {
		t.Fatal("no GolangciLintVersion in the pinned forge")
	}
	pin := string(m[1])
	if v, _ := exec.Command("golangci-lint", "version").CombinedOutput(); !strings.Contains(string(v), "has version "+pin+" ") {
		t.Skipf("golangci-lint on PATH is not the pinned %s: %s", pin, v)
	}
	return pin
}

// TestGolangciChangedFailsOnANewDeprecationsUse is #3005's shape: the diff
// deprecates a function and leaves its one caller, in a package and a file
// the diff never touches, still calling it. The changed-files pass cannot see
// that SA1019; the deprecations pass runs staticcheck over the package that
// names it and fails, naming the line. Once the caller moves off it, it passes.
func TestGolangciChangedFailsOnANewDeprecationsUse(t *testing.T) {
	testkit.Slow(t, "runs the real golangci-lint (go list and type-checking) over a throwaway module",
		testkit.Inputs("scripts/golangci-changed.sh", "scripts/golangci-tag-passes.sh", "scripts/lint-scope.sh", "scripts/install-tools.sh", ".golangci.yml"))
	for _, tool := range []string{"bash", "git", "go", "jq", "golangci-lint"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not on PATH", tool)
		}
	}
	pin := pinnedGolangci(t)
	dir := t.TempDir()
	write := func(rel, body string) {
		t.Helper()
		putFixture(t, dir, rel, body, 0o644)
	}
	sh := func(args ...string) (string, error) {
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t", "GOFLAGS=-mod=mod", "GOLANGCI_LINT_VERSION="+pin)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	must := func(args ...string) string {
		t.Helper()
		out, err := sh(args...)
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return out
	}
	const dep = "// Package dep is a fixture.\npackage dep\n\n// Old answers.\n%sfunc Old() int { return 1 }\n\n// New answers.\nfunc New() int { return 2 }\n"
	write("go.mod", "module example.com/m\n\ngo 1.22\n")
	write(".golangci.yml", string(readRepo(t, ".golangci.yml")))
	write("scripts/golangci-changed.sh", string(readRepo(t, "scripts/golangci-changed.sh")))
	write("scripts/lint-scope.sh", string(readRepo(t, "scripts/lint-scope.sh")))
	write("scripts/golangci-tag-passes.sh", string(readRepo(t, "scripts/golangci-tag-passes.sh")))
	write("scripts/install-tools.sh", string(readRepo(t, "scripts/install-tools.sh")))
	write("dep/dep.go", fmt.Sprintf(dep, ""))
	write("user/user.go", "// Package user is a fixture.\npackage user\n\nimport \"example.com/m/dep\"\n\n// Answer answers.\nfunc Answer() int { return dep.Old() }\n")
	must("chmod", "+x", "scripts/golangci-changed.sh", "scripts/golangci-tag-passes.sh", "scripts/lint-scope.sh", "scripts/install-tools.sh")
	must("git", "init", "-q", "-b", "main")
	must("git", "add", "-A")
	must("git", "commit", "-qm", "base")
	base := strings.TrimSpace(must("git", "rev-parse", "HEAD"))

	write("dep/dep.go", fmt.Sprintf(dep, "//\n// Deprecated: use New.\n"))
	must("git", "commit", "-qam", "deprecate Old")
	out, err := sh("bash", "scripts/golangci-changed.sh", "--base", base)
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(out, "user/user.go:7") || !strings.Contains(out, "SA1019") {
		t.Errorf("a use of what the diff deprecates: err=%v, want exit 1 naming user/user.go:7's SA1019:\n%s", err, out)
	}
	if !strings.Contains(out, "the diff deprecates: dep.Old") {
		t.Errorf("the script does not name what the diff deprecates:\n%s", out)
	}

	write("user/user.go", "// Package user is a fixture.\npackage user\n\nimport \"example.com/m/dep\"\n\n// Answer answers.\nfunc Answer() int { return dep.New() }\n")
	must("git", "commit", "-qam", "move off Old")
	if out, err := sh("bash", "scripts/golangci-changed.sh", "--base", base); err != nil {
		t.Errorf("no use left: err=%v, want a pass:\n%s", err, out)
	}
}

// TestEveryMergeGateCallerProvisionsGolangci: every workflow step that runs the
// merge gate (task ci:merge) either installs the pinned golangci-lint in its
// job (the setup action's golangci input), or hands golangci to a golangci
// (changed) job beside it (--queue, --skip-golangci) that the workflow runs
// under the same condition. Otherwise a Go change fails the gate's golangci
// phase on a clean runner ("golangci-lint is not on PATH") instead of being
// linted.
func TestEveryMergeGateCallerProvisionsGolangci(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(repoRoot, ".github", "workflows", "*.yml"))
	if err != nil {
		t.Fatal(err)
	}
	callers := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var wf ciWorkflow
		if err := yaml.Unmarshal(b, &wf); err != nil {
			t.Fatalf("parse %s: %v", f, err)
		}
		name := filepath.Base(f)
		for id, job := range wf.Jobs {
			installs := false
			for _, s := range job.Steps {
				if strings.HasSuffix(s.Uses, "/actions/setup") && fmt.Sprint(s.With["golangci"]) == "true" {
					installs = true
				}
			}
			for _, s := range job.Steps {
				if !strings.Contains(s.Run, "task ci:merge") && !strings.Contains(s.Run, "merge-gate.sh") {
					continue
				}
				callers++
				delegates := strings.Contains(s.Run, "--queue") || strings.Contains(s.Run, "--skip-golangci")
				if !installs && !delegates {
					t.Errorf("%s job %s step %q runs the merge gate without golangci-lint installed: set the setup action's golangci: \"true\", or pass --skip-golangci beside a golangci (changed) job", name, id, s.Name)
					continue
				}
				if !delegates {
					continue
				}
				beside := false
				for gid, g := range wf.Jobs {
					for _, gs := range g.Steps {
						if gid != id && strings.Contains(gs.Run, "task ci:golangci") && g.If == job.If {
							beside = true
						}
					}
				}
				if !beside {
					t.Errorf("%s job %s hands golangci elsewhere, but no job of %s runs task ci:golangci under its condition %q", name, id, name, job.If)
				}
			}
		}
	}
	if callers < 1 {
		t.Fatalf("found %d merge-gate caller(s) in .github/workflows; want ci.yml's", callers)
	}
}
