//go:build linux || darwin

package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestPinnedAirLeavesOneServerAfterOverlappingSaves drives the air forge
// provisions through saves that land while a build is running and while the
// old server is still draining. air v1.67.4 then started two servers and lost
// track of one, which kept the port: every later build failed to bind.
func TestPinnedAirLeavesOneServerAfterOverlappingSaves(t *testing.T) {
	if testing.Short() {
		t.Skip("installs and runs the pinned air; runs in task test")
	}
	toolDir, err := installPinnedAir(t.Context())
	if err != nil {
		t.Skipf("cannot provision the pinned air (no module proxy?): %v", err)
	}

	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	write := func(name, text string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path(name), []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	// Each build announces its number and waits to be released, so the test
	// decides how builds overlap. A server drains on SIGINT until released.
	write("build.sh", `#!/bin/sh
n=$(($(cat count 2>/dev/null || echo 0) + 1)); echo $n > count; touch started-$n
while [ ! -f release-$n ]; do sleep 0.02; done
cp server.sh tmp/app.tmp && mv tmp/app.tmp tmp/app; touch done-$n
`, 0o755)
	write("server.sh", `#!/bin/sh
trap 'touch interrupted; while [ ! -f drained ]; do sleep 0.02; done; exit 0' INT TERM
echo $$ >> servers
while :; do sleep 0.02; done
`, 0o755)
	write(".air.toml", `root = "."
tmp_dir = "tmp"
[build]
cmd = "./build.sh"
entrypoint = ["./tmp/app"]
include_ext = ["go"]
exclude_dir = ["tmp"]
delay = 50
send_interrupt = true
kill_delay = "20s"
stop_on_error = false
[log]
time = false
[misc]
clean_on_exit = true
`, 0o600)
	write("input.go", "0", 0o600)

	log, err := os.Create(path("air.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(toolDir, "air"), "-c", ".air.toml")
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, log, log

	servers := func() []int {
		b, _ := os.ReadFile(path("servers"))
		var pids []int
		for _, f := range strings.Fields(string(b)) {
			if pid, err := strconv.Atoi(f); err == nil {
				pids = append(pids, pid)
			}
		}
		return pids
	}
	live := func() (n int) {
		for _, pid := range servers() {
			if syscall.Kill(pid, 0) == nil {
				n++
			}
		}
		return n
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		write("drained", "", 0o600)
		_ = cmd.Process.Signal(os.Interrupt)
		_ = cmd.Wait()
		for _, pid := range servers() {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})

	exists := func(name string) bool { _, err := os.Stat(path(name)); return err == nil }
	poll := func(d time.Duration, ok func() bool) bool {
		deadline := time.After(d)
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for !ok() {
			select {
			case <-deadline:
				return false
			case <-tick.C:
			}
		}
		return true
	}
	await := func(what string, ok func() bool) {
		t.Helper()
		if !poll(30*time.Second, ok) {
			data, _ := os.ReadFile(path("air.log"))
			t.Fatalf("waiting for %s\n%s", what, data)
		}
	}
	release := func(n int) { write(fmt.Sprintf("release-%d", n), "", 0o600) }
	save := func(n int) {
		t.Helper()
		write("input.go", strconv.Itoa(n), 0o600)
		await(fmt.Sprintf("build %d", n), func() bool { return exists(fmt.Sprintf("started-%d", n)) })
	}

	release(1)
	await("the first server", func() bool { return len(servers()) == 1 })
	save(2)
	save(3) // supersedes build 2
	release(2)
	// An air that leaves build 2 running takes build 3's stop token when it
	// returns; one that cancelled it never sees it finish.
	poll(time.Second, func() bool { return exists("done-2") })
	save(4) // supersedes build 3
	release(3)
	release(4)
	await("the first server to be interrupted", func() bool { return exists("interrupted") })
	// Let every released build reach its restart while the server drains.
	poll(time.Second, func() bool { return len(servers()) > 1 })
	write("drained", "", 0o600)
	await("a new server", func() bool { return len(servers()) > 1 })
	before := len(servers())
	poll(time.Second, func() bool { return len(servers()) > before })

	// One more ordinary save: it must replace every server, not just one.
	started := len(servers())
	save(5)
	release(5)
	await("the server of the last build", func() bool { return len(servers()) > started })
	if !poll(5*time.Second, func() bool { return live() == 1 }) {
		data, _ := os.ReadFile(path("air.log"))
		t.Fatalf("%d servers are running, want only the last build's\n%s", live(), data)
	}
}
