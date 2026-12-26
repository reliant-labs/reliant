// Copyright (c) 2026 Reliant Labs
package cmd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

// Only a stop somebody asked for ends the daemon with 0. One that ends by
// itself with an error exits non-zero, or a service with Restart=on-failure
// and the desktop app would leave the machine without a daemon. `daemon start`
// as main runs it, refused before the runtime and failed by it.
func TestADaemonThatFailsByItselfExitsNonZero(t *testing.T) {
	t.Run("the data directory is another daemon's", func(t *testing.T) {
		dataDir := t.TempDir()
		lock, err := daemonstate.Acquire(dataDir)
		require.NoError(t, err)
		t.Cleanup(func() { _ = lock.Release() })

		code, out := runDaemonStart(t, dataDir)
		require.Equal(t, 1, code, "output:\n%s", out)
		require.Contains(t, out, "refusing to start")
	})
	t.Run("the runtime stops with an error", func(t *testing.T) {
		taken, err := net.Listen("tcp", ":0")
		require.NoError(t, err)
		t.Cleanup(func() { _ = taken.Close() })
		port := taken.Addr().(*net.TCPAddr).Port

		code, out := runDaemonStart(t, t.TempDir(), "--server-mode", "--listen-port", fmt.Sprint(port))
		require.Equal(t, 1, code, "output:\n%s", out)
		require.Contains(t, out, "tools-daemon exited with error")
	})
}

// A daemon that waits to be signed in is told to stop: it ends with 0, as any
// other that was asked to, or a service with Restart=on-failure starts it again.
func TestADaemonStoppedWhileItWaitsForSignInExitsZero(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dataDir := t.TempDir()
	run := daemonStartCommand(ctx, t, dataDir)
	var out lockedBuffer
	run.Stdout, run.Stderr = &out, &out
	require.NoError(t, run.Start())
	ended := make(chan struct{})
	go func() { _ = run.Wait(); close(ended) }()

	testkit.Eventually(t, "the daemon waits to be signed in", func() bool {
		state, err := daemonstate.Read(dataDir)
		return err == nil && state.Stream == daemonstate.StreamAwaitingCredentials
	})
	require.NoError(t, run.Process.Signal(syscall.SIGTERM))
	<-ended
	require.Equal(t, 0, run.ProcessState.ExitCode(), "output:\n%s", out.String())
}

// daemonStartCommand is `reliant daemon start` on dataDir in a process of its
// own, with a home of its own and a server that is not there.
func daemonStartCommand(ctx context.Context, t *testing.T, dataDir string, args ...string) *exec.Cmd {
	t.Helper()
	run := exec.CommandContext(ctx, os.Args[0], append([]string{
		"-test.short", "-test.run=^TestExecuteAsHelperProcess$", "--", executeHelperMarker,
		"daemon", "start", "--non-interactive", "--data-dir", dataDir, "--server", "http://127.0.0.1:1",
	}, args...)...)
	run.Env = environWith(map[string]string{"HOME": t.TempDir()})
	return run
}

// runDaemonStart runs it to its end and returns the exit code and the output.
func runDaemonStart(t *testing.T, dataDir string, args ...string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := daemonStartCommand(ctx, t, dataDir, args...).CombinedOutput()
	require.NoError(t, ctx.Err(), "`daemon start` did not end by itself; output:\n%s", out)
	var exit *exec.ExitError
	if err != nil {
		require.True(t, errors.As(err, &exit), "err=%v, output:\n%s", err, out)
		return exit.ExitCode(), string(out)
	}
	return 0, string(out)
}
