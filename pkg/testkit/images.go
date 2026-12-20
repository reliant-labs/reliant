package testkit

// Container images a test needs, pulled with the retries forge's own tests
// use. A bare `docker pull` (or a `docker run`, `docker compose up` or
// `k3d cluster create` left to pull for itself) makes one attempt, and on a
// loaded host one attempt loses to a concurrent pull of the same layers: the
// daemon's containerd lease is collected, a half-extracted layer's files go
// missing, or a fetched blob leaves its content store. Each turned a main
// red (control-plane#5203, #5237, #5301). These retry those, and a registry
// that drops a request, with backoff, and fail with the daemon's own error
// once the attempts run out.

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/internal/testhost"
)

// PullDockerImage makes ref present in docker's image store now: nothing when
// it is already there, else `docker pull` with bounded retries (five attempts,
// about 30s of backoff). It remembers nothing, so it fits an image a prune may
// have removed since the last pull, and it returns the failure, so the caller
// keeps its own skip-or-fail rule. Call it before the `docker run` or
// `docker compose up` that would otherwise pull the image itself.
func PullDockerImage(ctx context.Context, ref string) error {
	return testhost.PullDockerImage(ctx, ref)
}

// RequireImages makes every ref present in docker's image store, each pulled
// at most once per test process with PullDockerImage's retries. A ref that
// only transport failures kept out (the registry never answered, answered 5xx
// or rate-limited) skips t naming the registry and image, a host network
// failure rather than a defect; any other failure fails t.
func RequireImages(t testing.TB, refs ...string) {
	t.Helper()
	testhost.RequireImages(t, refs...)
}

// RequireK3dImages makes every image `k3d cluster create` (and
// `k3d registry create`) pulls present before the test creates a cluster:
// k3s, the k3d-tools and k3d-proxy helpers and the registry, at the installed
// k3d's versions and k3d's own image overrides, with RequireImages' retries
// and skip rule. k3d itself pulls them once per cluster with no retry. The
// caller has already checked that k3d and a docker daemon are there.
func RequireK3dImages(t testing.TB) {
	t.Helper()
	testhost.RequireK3dImages(t)
}
