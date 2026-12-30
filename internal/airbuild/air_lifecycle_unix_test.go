//go:build linux || darwin

package airbuild

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Runs inside Air's build group, using the real hold/exec path.
func TestAirLifecycleBuildHelper(t *testing.T) {
	if os.Getenv("FORGE_AIR_LIFECYCLE") != "1" {
		return
	}
	result := Run(context.Background(), Options{
		Out: "tmp/app", ExecWaiter: true,
		Argv:   []string{"sh", "-c", `if grep -q fail input.go; then exit 7; fi; cp server.sh tmp/app.tmp`},
		Stderr: lifecycleHoldWriter{},
	})
	os.Exit(result.ExitCode)
}

type lifecycleHoldWriter struct{}

func (lifecycleHoldWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "keeps serving") {
		// The outer shell exits only after Run has identified Air and chosen a hold.
		_ = os.WriteFile("held", []byte(fmt.Sprintf("%d %d", os.Getpid(), getpgrp())), 0o600)
	}
	return os.Stderr.Write(p)
}

func TestWaiterWithAirSupersedingBuilds(t *testing.T) {
	if testing.Short() {
		t.Skip("runs Air and superseding builds; runs in task test")
	}
	air, err := exec.LookPath("air")
	if err != nil {
		t.Skip("requires air (go install github.com/air-verse/air@v1.67.7)")
	}
	// From v1.67.6 air kills a superseded build; an older one leaves it
	// running, and then the hold must not return.
	version, _ := exec.Command(air, "-v").CombinedOutput()
	olderAir := regexp.MustCompile(`v1\.(6[0-6]\.|67\.[0-5]\b)`).Match(version)
	dir := t.TempDir()
	write := func(name, text string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("input.go", "good", 0o600)
	write("server.sh", "#!/bin/sh\necho started >> starts\nexec sleep 120\n", 0o755)
	// Keep a separate shell leader, as in the scaffold's compound command.
	// Exercise Air's real buildRun and cancellation channels, not a simulation.
	build := fmt.Sprintf(`rm -f held; %q -test.run=^TestAirLifecycleBuildHelper$; true`, os.Args[0])
	write(".air.toml", fmt.Sprintf(`root = "."
tmp_dir = "tmp"
[build]
cmd = %q
bin = "tmp/app"
include_ext = ["go"]
exclude_dir = ["tmp"]
delay = 50
stop_on_error = false
send_interrupt = false
kill_delay = "0s"
[log]
time = false
[misc]
clean_on_exit = true
`, build), 0o600)
	log, err := os.Create(filepath.Join(dir, "air.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	cmd := exec.Command(air, "-c", ".air.toml")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "FORGE_AIR_LIFECYCLE=1")
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Signal(os.Interrupt); _ = cmd.Wait() }()
	await := func(what string, f func() bool) {
		t.Helper()
		deadline := time.NewTimer(20 * time.Second)
		defer deadline.Stop()
		tick := time.NewTicker(20 * time.Millisecond)
		defer tick.Stop()
		for !f() {
			select {
			case <-deadline.C:
				data, _ := os.ReadFile(filepath.Join(dir, "air.log"))
				t.Fatalf("waiting for %s\n%s", what, data)
			case <-tick.C:
			}
		}
	}
	starts := func() int {
		b, _ := os.ReadFile(filepath.Join(dir, "starts"))
		return strings.Count(string(b), "started")
	}
	await("first server", func() bool { return starts() == 1 })
	write("input.go", "fail", 0o600)
	var held, leader int
	await("held build", func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, "held"))
		_, err := fmt.Sscanf(string(b), "%d %d", &held, &leader)
		return err == nil
	})
	defer func() { _ = syscall.Kill(held, syscall.SIGKILL) }()
	// Cross multiple waiter polls before exercising real supersession.
	timer := time.NewTimer(2200 * time.Millisecond)
	<-timer.C
	if err := syscall.Kill(held, 0); err != nil {
		t.Fatalf("held build exited while Air and leader %s live: %v", strconv.Itoa(leader), err)
	}
	if starts() != 1 {
		data, _ := os.ReadFile(filepath.Join(dir, "air.log"))
		t.Fatalf("failed build restarted server: %d starts\n%s", starts(), data)
	}
	write("input.go", "good again", 0o600)
	await("successful superseding build", func() bool { return starts() == 2 })
	if err := syscall.Kill(held, 0); olderAir && err != nil {
		t.Fatalf("superseded hold exited while Air lives: %v", err)
	}
	write("input.go", "good third", 0o600)
	await("next successful build", func() bool { return starts() == 3 })
}
