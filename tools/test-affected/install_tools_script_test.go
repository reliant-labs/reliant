package main

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestInstallToolsScript runs scripts/test-install-tools.sh, the hermetic
// self-test of scripts/install-tools.sh (`task tools`), which the merge gate
// and scripts/golangci-changed.sh run to put the pinned golangci-lint in
// .tools/bin: a cached entry links with no download, an entry whose binary is
// not the pinned one is never used, a checksum mismatch installs nothing, and
// a shared cache it cannot write falls back to the checkout's own.
func TestInstallToolsScript(t *testing.T) {
	testkit.Slow(t, "runs scripts/test-install-tools.sh (bash, tar and flock subprocesses against a fake release)",
		testkit.Inputs("scripts/install-tools.sh", "scripts/test-install-tools.sh", "scripts/golangci-changed.sh", "scripts/golangci-tag-passes.sh", "scripts/lint-scope.sh"))
	cmd := exec.Command("bash", filepath.Join(repoRoot, "scripts", "test-install-tools.sh"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("scripts/test-install-tools.sh: %v\n%s", err, out)
	}
}
