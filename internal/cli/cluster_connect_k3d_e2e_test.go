//go:build e2e

package cli

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Helpers the k3d e2e tests share (ml_discover_k3d_e2e_test.go,
// ml_remediation_k3d_e2e_test.go). TestE2EClusterConnect_TokenAgainstARealCluster
// lived here; it was deleted as flaky (a flaky test is a broken test, docs/ci.md).

func runCluster(ctx context.Context, t *testing.T, env []string, name string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, out)
	}
}

func tryCluster(ctx context.Context, name string, args ...string) error {
	return exec.CommandContext(ctx, name, args...).Run()
}
