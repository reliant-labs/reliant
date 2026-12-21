package testkit_test

import (
	"context"
	"errors"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// A pull whose context has ended returns at once, wrapping the context's
// error, without a retry or a backoff wait (and without needing docker).
func TestPullDockerImageStopsWhenItsContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := testkit.PullDockerImage(ctx, "docker.io/library/registry:2")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("PullDockerImage on an ended context = %v, want it to wrap context.Canceled", err)
	}
}
