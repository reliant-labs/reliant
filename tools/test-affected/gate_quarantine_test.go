package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// Execute the gates themselves with hermetic tool boundaries. The child test
// deliberately fails unless TestBroken is skipped; deleting its entry must red
// the gate, not merely change a string in the parent's environment.
func TestGateQuarantinePropagation(t *testing.T) {
	testkit.Slow(t, "runs both bash gates with fake tools", testkit.Inputs("scripts/merge-gate.sh", "scripts/release-gate.sh", "scripts/quarantine.sh"))
	for _, gate := range []string{"merge", "release"} {
		for _, mode := range []string{"local", "forge-fails", "removed", "reader-fails"} {
			t.Run(gate+"/"+mode, func(t *testing.T) {
				dir := t.TempDir()
				write := func(name, body string) {
					t.Helper()
					p := filepath.Join(dir, name)
					if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(p, []byte(body), 0755); err != nil {
						t.Fatal(err)
					}
				}
				for _, name := range []string{"merge-gate.sh", "quarantine.sh"} {
					write("scripts/"+name, string(readRepo(t, "scripts/"+name)))
				}
				write("scripts/check-sdk-replace.sh", "#!/bin/sh\nexit 0\n")
				write("scripts/forge.sh", "#!/bin/sh\n[ \"$1\" = lint ] && exit 0\nexit 1\n")
				for _, name := range []string{"test-build.sh", "lint-scope.sh", "check-compat.sh"} {
					write("scripts/"+name, "#!/bin/sh\nexit 0\n")
				}
				write("bin/git", `#!/bin/sh
case "$*" in
 'rev-parse --show-toplevel') pwd ;;
 'rev-parse --git-common-dir') echo .git ;;
 'rev-parse --short '*|'rev-parse --short=12 '*) echo abc ;;
 'rev-parse '*) echo abc ;;
 'log '*) echo 'abc fixture' ;;
esac
exit 0
`)
				write("bin/go", `#!/bin/bash
case "$*" in
 'run ./tools/test-affected plan '*)
 echo '{"go":{"full":false,"packages":["./fixture"],"deferred":[],"build":[],"reach":"direct"},"web":{"full":false,"tests":[]},"electron":{"full":false},"forge_generate":{"full":false},"docs_generate":{"full":false}}' ;;
 'run ./tools/test-affected run '*) exec go test ./fixture ;;
 'test '*)
 echo "$GOFLAGS" >>"$CHILD_FLAGS"
 [[ " $GOFLAGS " == *' -trimpath '* ]] || exit 2
 [[ " $GOFLAGS " == *' -skip=^(TestBroken)$ '* ]] ;;
esac
`)
				write("bin/task", "#!/bin/sh\n[ \"$1\" = proto:lint ] && exit 0\nexec go test ./fixture\n")
				write("forge.yaml", "forge_version: v0.0.0-test\n")
				write(".git/placeholder", "")
				write("snap/.git", "fixture")
				write("snap/forge.yaml", "forge_version: v0.0.0-test\n")
				judged := "ci/quarantine/go/fixture/TestBroken.yaml"
				if gate == "release" {
					// The invoking tree must never supply the release snapshot's list.
					write("ci/quarantine/go/fixture/TestInvoking.yaml", "")
					judged = "snap/" + judged
				}
				if mode != "removed" {
					write(judged, "")
				}
				if mode == "reader-fails" {
					write("scripts/quarantine.sh", "exit 1\n")
				}
				forge := ""
				if mode == "forge-fails" {
					forge = filepath.Join(dir, "scripts/forge.sh")
				}
				script := "bash scripts/merge-gate.sh --base abc --skip-lint --skip-golangci"
				if gate == "release" {
					// Retain cmd_run and the real step dispatcher, replacing only git's
					// checkout I/O (above) and selection, to run the Go-bearing task steps
					// without unrelated installs, builds or coverage services.
					src := string(readRepo(t, "scripts/release-gate.sh"))
					src, _, ok := strings.Cut(src, "sub=${1:-};")
					if !ok {
						t.Fatal("release dispatch not found")
					}
					write("scripts/release-fixture.sh", src+`
selected_steps() { printf '%s\n' integration e2e; }
cmd_run --force abc
`)
					script = "bash scripts/release-fixture.sh"
				}
				cmd := exec.CommandContext(t.Context(), "bash", "-c", script)
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "PATH="+filepath.Join(dir, "bin")+":"+os.Getenv("PATH"), "GOFLAGS=", "QUARANTINE_FORGE="+forge,
					"CI_QUARANTINE_EXTRA=", "QUARANTINE_ROOT=", "FORGE_TESTS=off", "MG_IN_SLOT=1", "RG_IN_SLOT=1", "RG_ONLY=", "MG_CPUS=2", "MG_LOGDIR="+filepath.Join(dir, "logs"),
					"RELEASE_GATE_DIR="+dir, "RELEASE_GATE_PUBLISH=0", "CHILD_FLAGS="+filepath.Join(dir, "children"))
				out, err := cmd.CombinedOutput()
				wantPass := mode == "local" || mode == "forge-fails"
				if (err == nil) != wantPass {
					t.Fatalf("gate: %v, want pass=%v\n%s", err, wantPass, out)
				}
				flags, err := os.ReadFile(filepath.Join(dir, "children"))
				if err != nil {
					t.Fatalf("no child test ran: %v\n%s", err, out)
				}
				lines := strings.Split(strings.TrimSpace(string(flags)), "\n")
				wantChildren := 1
				if gate == "release" {
					wantChildren = 2
				}
				if len(lines) != wantChildren {
					t.Fatalf("got %d child tests, want %d: %s", len(lines), wantChildren, flags)
				}
				for _, line := range lines {
					if strings.Contains(line, "TestInvoking") || strings.Contains(line, "TestBroken") != wantPass {
						t.Errorf("wrong child flags: %q", line)
					}
				}
				summary := string(out)
				if gate == "merge" {
					summary = string(mustReadGateFile(t, filepath.Join(dir, "logs", "summary.md")))
				}
				if strings.Contains(summary, "quarantined (go test -skip): ^(TestBroken)$") != wantPass {
					t.Errorf("wrong summary:\n%s", summary)
				}
				if gate == "release" {
					md := string(mustReadGateFile(t, filepath.Join(dir, ".git", "release-gate", "abc.md")))
					if strings.Contains(md, "quarantined (go test -skip): ^(TestBroken)$") != wantPass {
						t.Errorf("wrong saved summary: %s", md)
					}
					rec := string(mustReadGateFile(t, filepath.Join(dir, ".git", "release-gate", "abc.json")))
					if strings.Contains(rec, `"quarantined":"^(TestBroken)$"`) != wantPass {
						t.Errorf("wrong record: %s", rec)
					}
				}
			})
		}
	}
}

func mustReadGateFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
