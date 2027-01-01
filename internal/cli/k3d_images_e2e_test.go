//go:build e2e

package cli

import (
	"testing"

	"github.com/reliant-labs/forge/internal/testhost"
)

// requireK3dImages makes every image `k3d cluster create` pulls present in
// docker's store before the test creates a cluster (testhost.RequireK3dImages):
// pulled once per test binary with bounded retries, a registry that stays
// unreachable through them skips the test naming the registry and image, the
// rule for a failure the host causes. Anything else (a missing daemon, an
// image the registry says does not exist) fails as before.
func requireK3dImages(t *testing.T) {
	t.Helper()
	requireDockerDaemon(t)
	testhost.RequireK3dImages(t)
}
