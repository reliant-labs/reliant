//go:build !windows

// scripts/forge-lint.sh is bash over a Unix host's tools, so the file builds
// for every OS but Windows.

package ciguard

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var forgeLintScript = filepath.Join("..", "..", "scripts", "forge-lint.sh")

// forgeLintFixture is a checkout holding the real scripts/forge-lint.sh, a
// scripts/ci-tools.sh stub that logs its arguments, prints golangci-lint's pin
// for --pins and links a golangci-lint reporting $GOLANGCI_VERSION for --only,
// and fakes for git and go: go build writes a fake forge that logs its
// arguments and exits $FORGE_RC. PATH is the host dir plus the few coreutils
// the script runs.
func forgeLintFixture(t *testing.T) (root, path string) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}
	root = t.TempDir()
	fixtureFile2(t, root, "scripts/forge-lint.sh", readText(t, forgeLintScript))
	fixtureFile2(t, root, "scripts/ci-tools.sh", `#!/usr/bin/env bash
if [[ $1 == --pins ]]; then printf 'kcl v0.13.3\ngolangci-lint v2.16.0\nbuf v1.50.0\n'; exit 0; fi
echo "ci-tools $*" >>"$FIXTURE_ROOT/calls"
[[ ${CI_TOOLS_RC:-0} == 0 ]] || exit "$CI_TOOLS_RC"
printf '#!/bin/sh\necho "golangci-lint has version %s built with go1.26"\n' "${GOLANGCI_VERSION:-2.16.0}" >"$3/golangci-lint"
chmod +x "$3/golangci-lint"
`)
	fixtureFile2(t, root, "host/git", `#!/usr/bin/env bash
case $* in
  *--show-toplevel*) echo "$FIXTURE_ROOT" ;;
  *--absolute-git-dir*) echo "$FIXTURE_ROOT/.git" ;;
esac
`)
	fixtureFile2(t, root, "host/go", `#!/usr/bin/env bash
echo "go $*" >>"$FIXTURE_ROOT/calls"
[[ ${GO_BUILD_RC:-0} == 0 ]] || exit "$GO_BUILD_RC"
while (($#)); do [[ $1 == -o ]] && out=$2; shift; done
printf '#!/usr/bin/env bash\necho "forge $*" >>"$FIXTURE_ROOT/calls"\nexit ${FORGE_RC:-0}\n' >"$out"
chmod +x "$out"
`)
	sys := filepath.Join(root, "sys")
	if err := os.MkdirAll(sys, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"bash", "mkdir", "grep", "chmod"} {
		p, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("%s is not installed", name)
		}
		if err := os.Symlink(p, filepath.Join(sys, name)); err != nil {
			t.Fatal(err)
		}
	}
	return root, filepath.Join(root, "host") + ":" + sys
}

// TestForgeLintBuildsProvisionsAndPassesArgs pins forge-lint.sh's contract
// (`task lint:forge`, and gate.sh lint's forge_lint lane): it links the
// pinned golangci-lint first on PATH (exit 2, UNPROVEN, when it cannot),
// builds this checkout's forge as `task build` does, and runs `forge lint
// --quiet --no-fix ARGS`, exiting with forge lint's status.
func TestForgeLintBuildsProvisionsAndPassesArgs(t *testing.T) {
	const build = "go build -trimpath -buildvcs=true -ldflags -X github.com/reliant-labs/forge/internal/buildinfo.DevForgeRoot="
	for _, tc := range []struct {
		name      string
		args      []string
		env       []string
		code      int
		want      []string // in the calls log, or the output
		notCalled []string
	}{
		{name: "every-lane", want: []string{"ci-tools --only golangci-lint {root}/.forge/tools/bin", build + "{root} -o {root}/.git/forge-lint/forge ./cmd/forge", "forge lint --quiet --no-fix\n"}},
		{name: "args-pass-through", args: []string{"--contract"}, want: []string{"forge lint --quiet --no-fix --contract\n"}},
		{name: "lint-findings-exit", env: []string{"FORGE_RC=3"}, code: 3, want: []string{"forge lint --quiet --no-fix"}},
		{name: "provision-failed", env: []string{"CI_TOOLS_RC=1"}, code: 2, want: []string{"could not provision golangci-lint"}, notCalled: []string{"go build", "forge lint"}},
		{name: "golangci-at-another-release", env: []string{"GOLANGCI_VERSION=2.14.0"}, code: 2, want: []string{"golangci-lint v2.16.0 (the release CI pins) is not on PATH"}, notCalled: []string{"go build", "forge lint"}},
		{name: "forge-does-not-build", env: []string{"GO_BUILD_RC=1"}, code: 1, notCalled: []string{"forge lint"}},
		{name: "gate-provisioned-already", env: []string{"FORGE_LINT_PROVISION=0", "FORGE_LINT_OUT={root}/gate-forge"}, want: []string{build + "{root} -o {root}/gate-forge ./cmd/forge", "forge lint --quiet --no-fix"}, notCalled: []string{"ci-tools"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, path := forgeLintFixture(t)
			env := []string{"PATH=" + path, "FIXTURE_ROOT=" + root, "HOME=" + root, "TMPDIR=" + root}
			for _, e := range tc.env {
				env = append(env, strings.ReplaceAll(e, "{root}", root))
			}
			cmd := exec.Command(filepath.Join(root, "sys", "bash"), append([]string{filepath.Join(root, "scripts", "forge-lint.sh")}, tc.args...)...)
			cmd.Dir = root
			cmd.Env = env
			raw, err := cmd.CombinedOutput()
			code := 0
			if exit, ok := err.(*exec.ExitError); ok {
				code = exit.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			out := string(raw)
			if code != tc.code {
				t.Fatalf("exit %d, want %d:\n%s", code, tc.code, out)
			}
			calls := logOf(filepath.Join(root, "calls"))
			for _, w := range tc.want {
				w = strings.ReplaceAll(w, "{root}", root)
				if !strings.Contains(calls, w) && !strings.Contains(out, w) {
					t.Errorf("neither the calls nor the output hold %q:\ncalls:\n%s\noutput:\n%s", w, calls, out)
				}
			}
			for _, n := range tc.notCalled {
				if strings.Contains(calls, n) {
					t.Errorf("calls hold %q:\n%s", n, calls)
				}
			}
		})
	}
}

// TestForgeLintIsTheGatesLane: gate.sh lint's forge_lint lane and `task
// lint:forge` both run scripts/forge-lint.sh, so what a contributor runs
// before a PR is what main's gate runs, built the same way.
func TestForgeLintIsTheGatesLane(t *testing.T) {
	if gate := readText(t, gateScript); !strings.Contains(gate, `forge_lint() { FORGE_LINT_PROVISION=0 FORGE_LINT_OUT="$logs/forge" scripts/forge-lint.sh; }`) {
		t.Error("gate.sh lint's forge_lint lane must run scripts/forge-lint.sh")
	}
	tasks := readText(t, taskfile)
	i := strings.Index(tasks, "\n  lint:forge:\n")
	if i < 0 {
		t.Fatalf("%s has no lint:forge task", taskfile)
	}
	if !strings.Contains(tasks[i:], "- scripts/forge-lint.sh {{.CLI_ARGS}}\n") {
		t.Errorf("%s: lint:forge must run scripts/forge-lint.sh {{.CLI_ARGS}}", taskfile)
	}
}
