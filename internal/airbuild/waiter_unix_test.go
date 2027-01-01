//go:build linux || darwin

package airbuild

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

// A reused PID with a different native start time must release the hold,
// including a difference below ps's whole-second display precision.
func TestWaiterRejectsReusedPID(t *testing.T) {
	pid := os.Getpid()
	p, ok := lookupProc(pid)
	if !ok {
		t.Fatal("cannot read this process's identity")
	}
	runner := strconv.Itoa(pid) + "@" + p.start
	if !runnerAlive(runner) {
		t.Fatal("current process identity rejected")
	}
	// Change only the least significant digit (one tick on Linux, one
	// microsecond on Darwin), retaining the same PID and coarse timestamp.
	last := p.start[len(p.start)-1]
	replacement := p.start[:len(p.start)-1] + string('0'+(last-'0'+1)%10)
	stale := strconv.Itoa(pid) + "@" + replacement
	if runnerAlive(stale) {
		t.Fatal("different start time accepted for the same PID")
	}
	probe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	w := exec.CommandContext(ctx, "/bin/sh", "-c", waiterScript, "held", t.TempDir(), strconv.Itoa(pid), stale, "7", probe)
	err = w.Run()
	var ee *exec.ExitError
	if ctx.Err() != nil || !errors.As(err, &ee) || ee.ExitCode() != 7 {
		t.Fatalf("stale identity: waiter exit = %v, want build status 7", err)
	}
}

// A stop queued by the post-build runner check must not disappear on exec.
func TestWaiterQueuedStop(t *testing.T) {
	if os.Getenv("AIRBUILD_QUEUED_STOP") == "1" {
		f := newFixture(t)
		p, ok := lookupProc(os.Getpid())
		if !ok {
			t.Fatal("cannot read process identity")
		}
		f.runner = strconv.Itoa(os.Getpid()) + "@" + p.start
		f.running()
		o := f.opts("fail:7")
		o.ExecWaiter = true
		o.Signals = nil
		o.Runner = func() (string, func() bool, bool) {
			observed := make(chan os.Signal, 1)
			signal.Notify(observed, syscall.SIGTERM)
			defer signal.Stop(observed)
			if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}
			<-observed
			return f.runner, f.alive, true
		}
		r := Run(context.Background(), o)
		if r.ExitCode != 7 || !r.Held {
			t.Fatalf("queued stop: %+v", r)
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWaiterQueuedStop$")
	cmd.Env = append(os.Environ(), "AIRBUILD_QUEUED_STOP=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("queued stop lost: %v\n%s", err, out)
	}
}

func TestWaiterStopSignals(t *testing.T) {
	if testing.Short() {
		t.Skip("shell may defer its trap until sleep exits; runs in task test")
	}
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			// The probe announces readiness after the waiter's traps are
			// installed, then succeeds so the shell stays in its loop.
			probe := filepath.Join(t.TempDir(), "probe")
			if err := os.WriteFile(probe, []byte("#!/bin/sh\necho ready\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			pid := strconv.Itoa(os.Getpid())
			cmd := exec.CommandContext(ctx, "/bin/sh", "-c", waiterScript, "held", t.TempDir(), pid, pid+"@unused", "7", probe)
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cmd.Process.Kill() })
			if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || line != "ready\n" {
				t.Fatalf("waiter readiness = %q, %v", line, err)
			}
			if err := cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			err = cmd.Wait()
			var ee *exec.ExitError
			if ctx.Err() != nil || !errors.As(err, &ee) || ee.ExitCode() != 7 {
				t.Fatalf("stop: waiter exit = %v, want build status 7", err)
			}
		})
	}
}

// The held shell watches air's identity directly. Here a sleep plays air.
func TestWaiterScriptWaitsWhileAirRuns(t *testing.T) {
	if testing.Short() {
		t.Skip("polls once a second for real; runs in task test")
	}
	for _, sh := range []string{"/bin/sh", "ps", "sleep"} {
		if _, err := exec.LookPath(sh); err != nil {
			t.Skipf("no %s", sh)
		}
	}
	for _, end := range []string{"tmp_dir removed", "leader gone"} {
		t.Run(end, func(t *testing.T) {
			leader := exec.Command("sleep", "60")
			if err := leader.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = leader.Process.Kill(); _ = leader.Wait() })
			dir := filepath.Join(t.TempDir(), "tmp")
			if err := os.Mkdir(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			p, ok := lookupProc(leader.Process.Pid)
			if !ok {
				t.Fatal("cannot read fake air's identity")
			}
			probe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			pid := strconv.Itoa(leader.Process.Pid)
			w := exec.Command("/bin/sh", "-c", waiterScript, "held", dir, pid, pid+"@"+p.start, "7", probe)
			if err := w.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- w.Wait() }()
			select {
			case err := <-done:
				t.Fatalf("the waiter exited (%v) while air runs", err)
			case <-time.After(1500 * time.Millisecond):
			}
			if end == "tmp_dir removed" {
				_ = os.RemoveAll(dir)
			} else {
				_ = leader.Process.Kill()
				_ = leader.Wait()
			}
			select {
			case err := <-done:
				var ee *exec.ExitError
				if !errors.As(err, &ee) || ee.ExitCode() != 7 {
					t.Fatalf("waiter exit = %v, want the build's status 7", err)
				}
			case <-time.After(10 * time.Second):
				_ = w.Process.Kill()
				t.Fatal("the waiter outlived air")
			}
		})
	}
}
