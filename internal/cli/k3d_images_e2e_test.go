//go:build e2e

package cli

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/testhost"
)

// requireK3dImages makes every image `k3d cluster create` pulls present in
// docker's store before the test creates a cluster: k3s, the k3d-tools and
// k3d-proxy helpers, and the registry, at the installed k3d's versions.
//
// k3d itself pulls them once per cluster, with no retry, so one EOF from
// ghcr.io failed TestE2EDirectApplyEnvInstallsNoFlux on main (Actions run
// 46923913273, control-plane#4636). Here they are pulled once per test binary
// with bounded retries (testhost.RequireImages); a registry that stays
// unreachable through them skips the test naming the registry and image, the
// rule for a failure the host causes. Anything else (a missing daemon, an
// image the registry says does not exist) fails as before.
func requireK3dImages(t *testing.T) {
	t.Helper()
	requireDockerDaemon(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "k3d", "version").CombinedOutput()
	if err != nil {
		t.Fatalf("k3d version: %v\n%s", err, out)
	}
	refs, err := testhost.K3dImages(string(out), os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	testhost.RequireImages(t, refs...)
}
