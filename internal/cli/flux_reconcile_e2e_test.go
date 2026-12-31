//go:build e2e && ml_serving_e2e

package cli

// The direct-apply Flux e2e tests that lived here were deleted as flaky:
// TestE2EDirectApplyEnvInstallsNoFlux and
// TestE2EClusterUpInstallsADeclaredFluxChart (control-plane#4807), then
// TestE2EDirectApplySecretsLandAndStayOutOfTheBundle (control-plane#4812).
// Each failed on main at a tree whose render, shape and deploy preview were
// byte-identical to the last green one. Parts of what they checked are covered
// without a cluster: TestFieldOwnership_UnchangedStringDataSecretIsNotRewritten
// (internal/cluster) and TestBuildRefusesAnUnredactedSecret /
// TestBuildRedactsEverySecretValue (internal/bundle). A deterministic rewrite
// of the in-cluster half is still owed.
//
// commitFluxE2EFixture stays: the k3d ML serving e2e builds on it. It shares
// that test's tags, so the ordinary e2e build (e2e alone) does not compile it
// as dead code, which golangci-lint's unused reports.

import (
	"strings"
	"testing"
)

// commitFluxE2EFixture makes the fixture a git repo with a commit. A real
// project is one, and the deploy needs it: the image tag resolves from git
// (`git describe`), and a release cut with no commit carries none to pin. On a
// CI runner `forge project new` leaves no commit, and the deploy fails with
// "git tag resolution: exit status 128" — a fixture defect, not forge's.
//
// Idempotent, so a test that edits the fixture can call it again: init is a
// no-op on an existing repo, and the commit is skipped when nothing is staged.
func commitFluxE2EFixture(t *testing.T, projectDir string) {
	t.Helper()
	gitE2E(t, projectDir, "init", "-q")
	gitE2E(t, projectDir, "add", "-A")
	if strings.TrimSpace(gitE2E(t, projectDir, "status", "--porcelain")) == "" {
		return
	}
	// --no-verify: `forge project new` installs the scaffold's git hooks
	// whenever pre-commit is on PATH, and they are not this fixture's
	// subject. They fetch hook environments over the network and lint the
	// message (commitlint rejects "fixture"), so the commit passed or failed
	// with the machine's pre-commit setup rather than with forge.
	gitE2E(t, projectDir, "commit", "-q", "--no-verify", "-m", "fixture")
}
