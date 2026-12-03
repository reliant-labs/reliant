package airbuild

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
)

// An exited leader must remain unreaped until the last group signal. This
// orders the formerly racy exit-before-signal path without timing assumptions.
func TestExitedBuildLeaderPinsGroupUntilCleanup(t *testing.T) {
	cmd := exec.Command("sh", "-c", "exit 0")
	prepareBuild(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer reapBuild(cmd)
	if err := waitBuild(cmd); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fmt.Sprintf("/proc/%d", cmd.Process.Pid)); err != nil {
		t.Fatalf("leader reaped before cleanup: %v", err)
	}
	if err := signalBuild(cmd, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err := finishBuild(cmd, io.Discard); err != nil {
		t.Fatal(err)
	}
	alive, err := buildGroupAlive(cmd.Process.Pid)
	if err != nil || alive {
		t.Fatalf("group still running: alive=%t err=%v", alive, err)
	}
}

// The child ignores cancellation and retains stdout after the shell exits.
// A separate readiness pipe orders cancellation after the trap is installed.
func TestExecuteCancelsBuildGroup(t *testing.T) {
	if testing.Short() {
		t.Skip("starts shell descendants and exercises cancellation grace period; runs in task test")
	}
	for _, cancelContext := range []bool{false, true} {
		t.Run(fmt.Sprintf("context=%t", cancelContext), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			sigs := make(chan os.Signal, 1)
			reader, writer := io.Pipe()
			defer reader.Close()
			defer writer.Close()
			done := make(chan struct{})
			var code int
			var err error
			var canceled bool
			go func() {
				code, canceled, err = execute(ctx, []string{"sh", "-c", `trap 'exit 0' INT TERM HUP
sh -c 'trap "" INT TERM HUP; echo $$; while :; do sleep 30; done' &
wait`}, nil, writer, io.Discard, sigs)
				close(done)
			}()
			var pid int
			ready := make(chan error, 1)
			go func() {
				_, scanErr := fmt.Fscanln(reader, &pid)
				ready <- scanErr
			}()
			select {
			case scanErr := <-ready:
				if scanErr != nil {
					t.Fatal(scanErr)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("child never became ready")
			}
			t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
			if cancelContext {
				cancel()
			} else {
				sigs <- syscall.SIGTERM
			}
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("execute did not return after cancellation")
			}
			if err != nil || code == 0 || !canceled {
				t.Fatalf("execute = %d, %v, canceled=%t", code, err, canceled)
			}
			stat, statErr := os.ReadFile(filepath.Join("/proc", fmt.Sprint(pid), "stat"))
			if statErr == nil {
				_, state, ok := strings.Cut(string(stat), ") ")
				if !ok || !strings.HasPrefix(state, "Z ") {
					t.Fatalf("execute returned before descendant exited: %s", stat)
				}
			} else if !os.IsNotExist(statErr) && !errors.Is(statErr, syscall.ESRCH) {
				t.Fatal(statErr)
			}
			// An orphan may remain a zombie until init reaps it; it must not
			// still be running after execute returns.
			testkit.Eventually(t, "killed descendant exits", func() bool {
				stat, statErr := os.ReadFile(filepath.Join("/proc", fmt.Sprint(pid), "stat"))
				if os.IsNotExist(statErr) || errors.Is(statErr, syscall.ESRCH) {
					return true
				}
				if statErr != nil {
					t.Fatal(statErr)
				}
				_, state, ok := strings.Cut(string(stat), ") ")
				return ok && strings.HasPrefix(state, "Z ")
			})
		})
	}
}

// A /proc entry this user may not read (hidepid, another user's process) is
// not a build member: the group check skips it rather than failing, so cleanup
// of a group that has exited returns at once instead of retrying forever.
func TestGroupCheckSkipsUnreadableUnrelatedProcesses(t *testing.T) {
	cmd := exec.Command("sh", "-c", "exit 0")
	prepareBuild(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer reapBuild(cmd)
	if err := waitBuild(cmd); err != nil {
		t.Fatal(err)
	}
	own := fmt.Sprintf("/proc/%d/stat", cmd.Process.Pid)
	real := readProcStat
	t.Cleanup(func() { readProcStat = real })
	denied := 0
	readProcStat = func(name string) ([]byte, error) {
		if name != own {
			denied++
			return nil, &os.PathError{Op: "open", Path: name, Err: syscall.EACCES}
		}
		return real(name)
	}
	alive, err := buildGroupAlive(cmd.Process.Pid)
	if err != nil || alive {
		t.Fatalf("exited group with unreadable neighbours: alive=%v err=%v", alive, err)
	}
	if denied == 0 {
		t.Fatal("no other /proc entry was consulted; the test proves nothing")
	}
	if err := finishBuild(cmd, io.Discard); err != nil {
		t.Fatal(err)
	}
}
