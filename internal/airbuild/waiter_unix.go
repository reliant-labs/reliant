//go:build linux || darwin

package airbuild

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// waiterScript watches air itself ($2, identified by its precise runner ID $3),
// not the build-group leader: air can reap that shell while a descendant
// still holds its output pipe open. A superseded hold must survive that reap.
// Removal of tmp_dir ($1) or air's exit ends the wait with build status $4.
// $5 is this executable, used only briefly to query the native process table.
// Explicit traps also end the wait on a stop directed at the shell alone.
const waiterScript = `trap 'exit "$4"' INT TERM HUP; while [ -d "$1" ]; do "$5" --forge-air-build-alive "$3" || break; s=$(ps -o stat= -p "$2" 2>/dev/null) || break; case "$s" in *Z*) break;; esac; sleep 1; done; exit "$4"`

// Handle the private process-table probe before starting the CLI (or a test
// binary). Reusing lookupProc keeps its ticks/microseconds identical to
// CurrentRunner's, without leaving a Go runtime resident for each held build.
func init() {
	if len(os.Args) == 3 && os.Args[1] == "--forge-air-build-alive" {
		if runnerAlive(os.Args[2]) {
			os.Exit(0)
		}
		os.Exit(1)
	}
}

func runnerAlive(runner string) bool {
	pid, start, ok := strings.Cut(runner, "@")
	air, err := strconv.Atoi(pid)
	if !ok || err != nil || air <= 1 || start == "" {
		return false
	}
	now, ok := lookupProc(air)
	return ok && now.start == start
}

// execWaiter replaces this process with waiterScript under /bin/sh, so a held
// build costs a shell (about a megabyte) rather than a forge (tens of
// megabytes) for the rest of the air session: one is left per failed build.
// It returns only when it could not exec; the caller then holds in-process.
func execWaiter(out string, code int, runner string) error {
	sh, err := exec.LookPath("/bin/sh")
	if err != nil {
		return err
	}
	for _, tool := range []string{"ps", "sleep"} {
		if _, err := exec.LookPath(tool); err != nil {
			return err
		}
	}
	pid, _, ok := strings.Cut(runner, "@")
	air, err := strconv.Atoi(pid)
	if !ok || err != nil || air <= 1 {
		return errors.New("no air process to wait on")
	}
	// Pass the original runner identity unchanged: looking up a new start
	// time here could adopt a replacement process after PID reuse.
	probe, err := os.Executable()
	if err != nil {
		return err
	}
	dir, err := filepath.Abs(filepath.Dir(out))
	if err != nil {
		return err
	}
	argv := []string{"sh", "-c", waiterScript, "forge-air-build-held", dir, pid, runner, strconv.Itoa(code), probe}
	return syscall.Exec(sh, argv, os.Environ()) //nolint:gosec // a fixed script; arguments are a runner ID, numbers and paths
}
