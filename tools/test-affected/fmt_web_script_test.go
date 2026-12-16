package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestFmtWebScript runs scripts/test-fmt-web.sh, the hermetic self-test of
// `task fmt:web [-- FILE...]`: named files (relative to frontends/web, the
// caller's directory or the repo root, or absolute) are the only ones eslint
// fixes, a missing file, one outside the web app or a flag is refused before
// eslint runs, and no file still formats the whole app. It then checks the
// task hands its `--` arguments to the script: the task used to drop them.
func TestFmtWebScript(t *testing.T) {
	testkit.Slow(t, "runs scripts/test-fmt-web.sh (bash subprocesses and fake eslint and npm) and task --dry",
		testkit.Inputs("scripts/fmt-web.sh", "scripts/test-fmt-web.sh", "Taskfile.yml"))
	cmd := exec.Command("bash", filepath.Join(repoRoot, "scripts", "test-fmt-web.sh"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("scripts/test-fmt-web.sh: %v\n%s", err, out)
	}

	taskBin, err := exec.LookPath("task")
	if err != nil {
		t.Skip("task is not installed")
	}
	dry := exec.Command(taskBin, "--dry", "fmt:web", "--", "src/a.tsx", "frontends/web/src/b.ts")
	dry.Dir = repoRoot
	dry.Env = append(os.Environ(), "CLI_ARGS=")
	out, err := dry.CombinedOutput()
	if err != nil {
		t.Fatalf("task --dry fmt:web: %v\n%s", err, out)
	}
	if want := "./scripts/fmt-web.sh src/a.tsx frontends/web/src/b.ts"; !strings.Contains(string(out), want) {
		t.Fatalf("task fmt:web -- src/a.tsx frontends/web/src/b.ts runs:\n%s\nwant it to run %q", out, want)
	}
}
