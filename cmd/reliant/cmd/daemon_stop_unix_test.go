// Copyright (c) 2026 Reliant Labs

//go:build linux || darwin

package cmd

import (
	"context"
	"os"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/hotswap"
	"github.com/reliant-labs/reliant/internal/llm/tools/shell"
	"github.com/reliant-labs/reliant/internal/toolexec/daemonstate"
)

// handingOver is an owner whose commands an update is taking along until
// release closes.
type handingOver struct{ began, release chan struct{} }

func (o handingOver) HandOff(bool) ([]hotswap.Process, func()) {
	close(o.began)
	<-o.release
	return nil, func() {}
}

// A stop that takes long ends the background commands itself, but never while
// an update is taking them along: until its exec has failed they may be about
// to go on in the next image.
func TestAStopEndsNoCommandAnUpdateIsTakingAlong(t *testing.T) {
	m := shell.GetBackgroundManager()
	process, err := m.StartProcess(context.Background(), shell.StartProcessOptions{Command: "sleep 300", WorkingDir: t.TempDir(), ChatID: "chat-1"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = m.KillProcess(process.ID) })

	o := handingOver{began: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(o.release) })
	hotswap.SetOwner(hotswap.KindCall, o)
	t.Cleanup(func() {
		release() // the update holds the lock SetOwner takes
		hotswap.SetOwner(hotswap.KindCall, nil)
	})
	swapped := make(chan error, 1)
	go func() { swapped <- hotswap.SwapExec("/nonexistent/reliant", []string{"reliant"}, nil) }()
	testkit.Receive(t, "the update's start", o.began)

	ended := make(chan struct{})
	go func() { defer close(ended); endBackgroundCommands() }()
	select {
	case <-ended:
		t.Error("the commands were ended while an update was taking them along")
	case <-time.After(200 * time.Millisecond):
	}
	require.Equal(t, "running", process.StatusSafe())
	require.Equal(t, 1, m.NotEnded())

	release()
	require.ErrorIs(t, testkit.Receive(t, "the failed exec", swapped), os.ErrNotExist)
	testkit.Receive(t, "the end of the commands", ended)
	require.Equal(t, "killed", process.StatusSafe())
	require.Zero(t, m.NotEnded())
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
