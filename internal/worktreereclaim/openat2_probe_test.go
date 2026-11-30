package worktreereclaim

import (
	"errors"
	"syscall"
	"testing"

	"github.com/reliant-labs/reliant/internal/worktreereclaim/openat2test"
)

// requireOpenat2 skips a test that needs openat2 or renameat2 on a host whose
// kernel or sandbox does not implement them (some CI runners' seccomp profiles
// answer ENOSYS; HostLacksSafeRemoval). The host is missing a resource, so the
// test skips rather than fails.
func requireOpenat2(t testing.TB) {
	t.Helper()
	openat2test.Require(t)
	if err := HostLacksSafeRemoval(); err != nil {
		if !errors.Is(err, syscall.ENOSYS) {
			t.Fatalf("safe-removal probe failed: %v", err)
		}
		t.Skipf("host lacks openat2 (ENOSYS): %v; the reaper holds every worktree on this host, and this test needs the syscall", err)
	}
}
