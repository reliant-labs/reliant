//go:build linux || darwin

package airbuild

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func prepareBuild(cmd *exec.Cmd) {
	// Never signal air's group, which also contains this forge process.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func signalBuild(cmd *exec.Cmd, sig os.Signal) error {
	if s, ok := sig.(syscall.Signal); ok {
		err := syscall.Kill(-cmd.Process.Pid, s)
		if errors.Is(err, syscall.ESRCH) {
			return nil // no group members remain; the unreaped leader pins its ID
		}
		return err
	}
	return cmd.Process.Signal(sig)
}

// finishBuild runs before reapBuild. Until that final Wait, an exited leader
// reserves the group ID, so no signal can reach a reused process group. Killing
// is asynchronous: inspect the group until every member has exited (zombies
// are no longer build work; only their own parent can reap them). It does not
// return while a member may still run: a failed inspection, or a member still
// there after SIGKILL (uninterruptible sleep), is retried, with SIGKILL sent
// again, and said on warn every finishWarnEvery, until the group is gone.
func finishBuild(cmd *exec.Cmd, warn io.Writer) error {
	group := cmd.Process.Pid
	start, lastWarn := time.Now(), time.Now()
	for {
		err := syscall.Kill(-group, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return nil // no member left; the unreaped leader pins the ID
		}
		if err != nil {
			// EPERM: a member is not ours to kill, so waiting cannot end it.
			return fmt.Errorf("kill build group: %w", err)
		}
		alive, ierr := buildGroupAlive(group)
		if ierr == nil && !alive {
			return nil
		}
		if time.Since(lastWarn) >= finishWarnEvery {
			lastWarn = time.Now()
			why := "still running after SIGKILL"
			if ierr != nil {
				why = "could not be inspected: " + ierr.Error()
			}
			_, _ = fmt.Fprintf(warn, "forge dev air-build: build process group %d %s; waiting for it to exit (%s)\n", group, why, time.Since(start).Round(time.Second))
		}
		time.Sleep(finishPoll)
	}
}

// finishPoll paces finishBuild's checks; finishWarnEvery its warnings.
var (
	finishPoll      = 10 * time.Millisecond
	finishWarnEvery = 5 * time.Second
)
