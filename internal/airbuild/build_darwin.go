package airbuild

import (
	"os/exec"
	"time"

	"golang.org/x/sys/unix"
)

// Observe the zombie without reaping it: its PID still anchors the group.
func waitBuild(cmd *exec.Cmd) error {
	for {
		kp, err := unix.SysctlKinfoProc("kern.proc.pid", cmd.Process.Pid)
		if err != nil {
			return err
		}
		if kp.Proc.P_stat == 5 {
			return nil
		} // SZOMB
		time.Sleep(time.Millisecond)
	}
}

func reapBuild(cmd *exec.Cmd) { _ = cmd.Wait() }

func buildGroupAlive(group int) (bool, error) {
	procs, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return false, err
	}
	for _, kp := range procs {
		if int(kp.Eproc.Pgid) == group && kp.Proc.P_stat != 5 {
			return true, nil
		}
	}
	return false, nil
}
