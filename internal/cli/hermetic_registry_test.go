package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"testing"

	"github.com/reliant-labs/forge/internal/bundle"
)

// registryTripwire keeps unit tests off real bundle registries. A test that
// drives a build, deploy or promote and forgets to state the registry reached
// the one its fixture names, with whatever credential the fixture had; where
// that host was blocked, the code under test called it unreachable, printed a
// warning, and the test passed. So the refusal is recorded as well as
// returned, and the suite fails on the record. Each one is also written out at
// once, for a run that is cut off before its end.
//
// Fixing a hit means giving the test a registry: stubHostedBundleRegistry, or
// a bundlePushTarget of its own.
type registryTripwire struct {
	mu    sync.Mutex
	calls []string
	// out is the process's stderr as it was before any test replaced it.
	out io.Writer
}

// suiteRegistryTripwire is the one TestMain installs and checks.
var suiteRegistryTripwire registryTripwire

// refuse records and refuses a reference on any host but this machine's: a
// fake registry a test serves on loopback goes through the real client.
func (r *registryTripwire) refuse(reference string) error {
	host, _, _ := strings.Cut(reference, "/")
	if isLocalRegistryHost(host) {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	call := reference + testFrames(string(debug.Stack()))
	r.calls = append(r.calls, call)
	fmt.Fprintf(r.out, "\ncli: REAL REGISTRY refused: %s\n", call)
	return fmt.Errorf("forge unit test reached the real registry for %s; state one (see hermetic_registry_test.go)", reference)
}

// check is the suite's verdict: an error naming every reference refused.
func (r *registryTripwire) check() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.calls) == 0 {
		return nil
	}
	return errors.New("tests reached a real bundle registry (intercepted; none was contacted). " +
		"Give each one a registry (stubHostedBundleRegistry):\n" + strings.Join(r.calls, "\n"))
}

// install puts the tripwire in front of every way this package opens a bundle
// repository.
func (r *registryTripwire) install() {
	r.out = os.Stderr
	push, snapshot, fetch := bundlePushTarget, snapshotBundleRepository, fetchBundleRef
	bundlePushTarget = func(ctx context.Context, projectDir, env, reference string) (bundle.Pusher, error) {
		if err := r.refuse(reference); err != nil {
			return nil, err
		}
		return push(ctx, projectDir, env, reference)
	}
	snapshotBundleRepository = func(ctx context.Context, root, env, reference string) (bundle.Resolver, error) {
		if err := r.refuse(reference); err != nil {
			return nil, err
		}
		return snapshot(ctx, root, env, reference)
	}
	fetchBundleRef = func(ctx context.Context, projectDir, env, ref string) (bundle.Fetched, error) {
		if !strings.HasPrefix(ref, "oci-layout:") && strings.Contains(ref, "@") {
			if err := r.refuse(ref); err != nil {
				return bundle.Fetched{}, err
			}
		}
		return fetch(ctx, projectDir, env, ref)
	}
}

// testFrames is the _test.go lines of a stack, which name the test to fix. A
// goroutine the code under test started has none; its own lines stand in.
func testFrames(stack string) string {
	var tests, others strings.Builder
	for _, line := range strings.Split(stack, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case !strings.Contains(line, "/internal/cli/") || !strings.Contains(line, ".go:") || strings.Contains(line, "hermetic_registry_test.go:"):
		case strings.Contains(line, "_test.go:"):
			tests.WriteString("\n    " + line)
		default:
			others.WriteString("\n    " + line)
		}
	}
	if tests.Len() > 0 {
		return tests.String()
	}
	return others.String()
}

func TestRegistryTripwire(t *testing.T) {
	var out strings.Builder
	r := registryTripwire{out: &out}
	for _, local := range []string{"127.0.0.1:5000/org/proj", "localhost:5000/org/proj", "k3d-registry.localhost:5000/org/proj"} {
		if err := r.refuse(local); err != nil {
			t.Errorf("refuse(%s) = %v, want a registry on this machine let through", local, err)
		}
	}
	if err := r.check(); err != nil {
		t.Fatalf("nothing was refused, yet the suite would fail: %v", err)
	}
	stack := "\t/src/internal/cli/env_build_bundle.go:683 +0x1\n\t/src/internal/cli/some_test.go:12 +0x1\n\t/go/src/testing/testing.go:1 +0x1"
	if got := testFrames(stack); got != "\n    /src/internal/cli/some_test.go:12 +0x1" {
		t.Errorf("testFrames = %q, want the test's line alone", got)
	}
	if got := testFrames("\t/src/internal/cli/env_build_bundle.go:683 +0x1"); !strings.Contains(got, "env_build_bundle.go:683") {
		t.Errorf("testFrames without a test on the stack = %q, want the calling line", got)
	}
	const real = "registry.example.com/org/proj/bundle.v1/prod"
	if err := r.refuse(real); err == nil {
		t.Fatalf("refuse(%s) let the test through", real)
	}
	if err := r.check(); err == nil || !strings.Contains(err.Error(), real) {
		t.Fatalf("check() = %v, want the suite failed and %s named", err, real)
	}
	if !strings.Contains(out.String(), "REAL REGISTRY refused: "+real) {
		t.Errorf("written at once: %q, want %s named", out.String(), real)
	}
}
