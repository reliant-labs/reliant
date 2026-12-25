package main

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestQuarantineScript runs scripts/test-quarantine.sh, the hermetic self-test
// of the gates' flake-quarantine skip: every Test*.yaml under ci/quarantine/go
// (an overdue one included) and the CI_QUARANTINE_EXTRA overlay make the -skip
// regex, goflags replaces any -skip= rather than stacking one, and a pinned
// forge that is missing, fails or hangs falls back to the local reader.
func TestQuarantineScript(t *testing.T) {
	testkit.Slow(t, "runs scripts/test-quarantine.sh (bash subprocesses, a 1s forge timeout)",
		testkit.Inputs("scripts/quarantine.sh", "scripts/test-quarantine.sh"))
	cmd := exec.Command("bash", filepath.Join(repoRoot, "scripts", "test-quarantine.sh"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("scripts/test-quarantine.sh: %v\n%s", err, out)
	}
}
