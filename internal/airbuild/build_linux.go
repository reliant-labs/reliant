package airbuild

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// readProcStat reads one /proc/<pid>/stat; a test replaces it.
var readProcStat = os.ReadFile

// WNOWAIT observes exit without releasing the PID that anchors the group.
func waitBuild(cmd *exec.Cmd) error {
	for {
		var info unix.Siginfo
		err := unix.Waitid(unix.P_PID, cmd.Process.Pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

func reapBuild(cmd *exec.Cmd) { _ = cmd.Wait() }

func buildGroupAlive(group int) (bool, error) {
	procRoot := "/proc"
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		data, err := readProcStat(filepath.Join(procRoot, entry.Name(), "stat"))
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ESRCH) {
			continue
		}
		// A process this user cannot read (procfs hidepid, another user's) is
		// not build work: the build's members are this process's descendants,
		// and their stat stays readable to it. Failing on one would make every
		// check, and so every rebuild, wait on an unrelated process forever.
		if errors.Is(err, os.ErrPermission) {
			continue
		}
		if err != nil {
			return false, err
		}
		end := strings.LastIndex(string(data), ") ")
		if end < 0 {
			return false, fmt.Errorf("invalid process stat for %s", entry.Name())
		}
		fields := strings.Fields(string(data[end+2:]))
		if len(fields) < 3 {
			return false, fmt.Errorf("short process stat for %s", entry.Name())
		}
		pgid, err := strconv.Atoi(fields[2])
		if err != nil {
			return false, err
		}
		if pgid == group && fields[0] != "Z" && fields[0] != "X" {
			return true, nil
		}
	}
	return false, nil
}
