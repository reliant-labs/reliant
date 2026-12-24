//go:build linux

package daemonruntime

import (
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// sessionCwds finds the working directory of a session's leader and of the
// processes it started.
func TestSessionCwdsListsTheSessionsProcesses(t *testing.T) {
	leaderDir, childDir := t.TempDir(), t.TempDir()
	cmd := exec.Command("sh", "-c", "cd "+childDir+" && sleep 30 & exec sleep 30")
	cmd.Dir = leaderDir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	})

	leader, child := canonical(t, leaderDir), canonical(t, childDir)
	// The background child cds after the leader execs.
	testkit.Eventually(t, "sessionCwds lists the leader's and its child's directories", func() bool {
		dirs, ok := sessionCwds(cmd.Process.Pid)
		if !ok {
			return false
		}
		var got []string
		for _, d := range dirs {
			got = append(got, canonical(t, d))
		}
		return slices.Contains(got, leader) && slices.Contains(got, child)
	})
}

func TestSessionCwdsOfNoSessionIsNotOK(t *testing.T) {
	if dirs, ok := sessionCwds(1 << 30); ok {
		t.Fatalf("sessionCwds of a session nobody leads = %v, ok; want not ok", dirs)
	}
}

func TestStatSessionReadsPastTheCommand(t *testing.T) {
	sid, ok := statSession([]byte("123 (a) b (c)) S 1 120 4567 34816 120 4194560"))
	if !ok || sid != 4567 {
		t.Fatalf("statSession = %d, %v; want 4567, true", sid, ok)
	}
	if _, ok := statSession([]byte("123 (sh) S 1")); ok {
		t.Fatal("a truncated stat line parsed")
	}
}

func canonical(t *testing.T, p string) string {
	t.Helper()
	c, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
