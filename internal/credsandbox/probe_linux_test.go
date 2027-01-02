// Copyright (c) 2025 Reliant Labs
//go:build linux

package credsandbox

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// helperFunc stands in for runHelperProbe.
type helperFunc = func(ctx context.Context, self, dir string, p *hostProbe) (overlay, err error)

// withProbe makes helper the one this process's probes run, with nothing
// found out yet, and puts what the process knew back when the test ends. A
// helper that blocks must be let go before that.
func withProbe(t *testing.T, slow, limit time.Duration, helper helperFunc) {
	t.Helper()
	_ = Available(selfPath(t))
	// settle returns with probeMu held and the last probe over, its answer
	// stored and its directory gone.
	settle := func() {
		var over *hostProbe
		for probeMu.Lock(); lastProbe != over; probeMu.Lock() {
			over = lastProbe
			probeMu.Unlock()
			testkit.Receive(t, "the probe's answer", over.answered)
			testkit.Receive(t, "the end of the probe", over.removed)
		}
	}
	settle()
	known, overlay := lastProbe, overlayResult
	savedSlow, savedLimit, savedHelper, savedRemove := probeSlow, probeLimit, helperProbe, removeProbeDir
	savedAfterFunc, savedPause := probeAfterFunc, probePause
	probeCauses.Clear()
	// A probe that ran out of time is replaced while it may still remove its
	// directory. Each waits for the one before, so settling the last settles
	// all of them.
	var before *hostProbe // probes run their helpers one at a time
	inTurn := func(ctx context.Context, self, dir string, p *hostProbe) (overlay, err error) {
		if before != nil {
			<-before.removed
		}
		before = p
		return helper(ctx, self, dir, p)
	}
	probeSlow, probeLimit, helperProbe, lastProbe = slow, limit, inTurn, nil
	probeMu.Unlock()
	t.Cleanup(func() {
		settle()
		defer probeMu.Unlock()
		probeSlow, probeLimit, helperProbe, removeProbeDir = savedSlow, savedLimit, savedHelper, savedRemove
		probeAfterFunc, probePause = savedAfterFunc, savedPause
		probeCauses.Clear()
		lastProbe, overlayResult = known, overlay
	})
}

// gate blocks until it is opened, by the test or at its end.
func gate(t *testing.T) (wait <-chan struct{}, open func()) {
	c := make(chan struct{})
	open = sync.OnceFunc(func() { close(c) })
	t.Cleanup(open)
	return c, open
}

// probeLog collects what the process logs.
type probeLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *probeLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *probeLog) has(want ...string) func() bool {
	return func() bool {
		l.mu.Lock()
		defer l.mu.Unlock()
		for _, w := range want {
			if !bytes.Contains(l.b.Bytes(), []byte(w)) {
				return false
			}
		}
		return true
	}
}

func captureProbeLog(t *testing.T) *probeLog {
	l, previous := &probeLog{}, slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(l, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return l
}

// manualProbeTimer fires only when the test calls the captured callback.
// Reset and Stop need no work: there is no scheduled callback to change.
type manualProbeTimer struct{}

func (manualProbeTimer) Stop() bool               { return true }
func (manualProbeTimer) Reset(time.Duration) bool { return true }

func controlProbeTimer() <-chan func() {
	callbacks := make(chan func(), 1)
	probeAfterFunc = func(_ time.Duration, f func()) probeTimer {
		callbacks <- f
		return manualProbeTimer{}
	}
	return callbacks
}

// A slow probe says where it is while it is still there, so the next daemon
// whose first command hangs shows why.
func TestProbe_ASlowOneNamesItsStep(t *testing.T) {
	log := captureProbeLog(t)
	var release <-chan struct{}
	waiting := make(chan struct{})
	withProbe(t, 0, time.Minute, func(_ context.Context, _, _ string, p *hostProbe) (error, error) {
		p.enter(probeStarts, 0)
		p.enter(probeWaits, os.Getpid()) // this process stands in for the helper
		close(waiting)
		<-release
		return nil, nil
	})
	callbacks := controlProbeTimer()
	release, open := gate(t)
	StartProbe()
	testkit.Receive(t, "the helper entering its waiting step", waiting)
	fire := testkit.Receive(t, "the slow timer callback", callbacks)
	fire()
	require.True(t, log.has(`step="waiting for the helper (pid `, "state ", "commands_wait_for_it=true")())
	open()
	require.NoError(t, Available(selfPath(t)))
	testkit.Eventually(t, "the line with the durations", log.has("the slow sandbox probe is over", "starting the helper ", "waiting for the helper "))
}

// Running out of time says nothing about the machine: it refuses the commands
// that waited, and the next one asks again.
func TestProbe_RunningOutOfTimeIsNotRemembered(t *testing.T) {
	var runs atomic.Int32
	withProbe(t, time.Minute, 20*time.Millisecond, func(ctx context.Context, _, _ string, _ *hostProbe) (error, error) {
		if runs.Add(1) == 1 {
			<-ctx.Done()
			return nil, errors.New("signal: killed")
		}
		return nil, nil
	})
	err := Available(selfPath(t))
	require.ErrorIs(t, err, errProbeUnfinished)
	assert.Contains(t, Refusal(err), "Run it again")
	probeLimit = time.Minute // the next one gets the time it needs
	testkit.Eventually(t, "the next command's own probe to succeed", func() bool { return Available(selfPath(t)) == nil })
	asked := runs.Load()
	require.NoError(t, Available(selfPath(t)))
	assert.Equal(t, asked, runs.Load(), "an answer is kept")
}

func TestProbe_AMachinesRefusalIsRemembered(t *testing.T) {
	var runs atomic.Int32
	withProbe(t, time.Minute, time.Minute, func(context.Context, string, string, *hostProbe) (error, error) {
		runs.Add(1)
		return nil, errors.New("operation not permitted")
	})
	for range 3 {
		require.ErrorContains(t, Available(selfPath(t)), "operation not permitted")
	}
	assert.EqualValues(t, 1, runs.Load())
}

// A helper stuck in the kernel outlives its kill. Another one beside it would
// get stuck too, one per command.
func TestProbe_NoSecondHelperWhileTheFirstCannotBeEnded(t *testing.T) {
	var runs atomic.Int32
	var release <-chan struct{}
	started := make(chan struct{})
	withProbe(t, time.Minute, 20*time.Millisecond, func(context.Context, string, string, *hostProbe) (error, error) {
		if runs.Add(1) == 1 {
			close(started)
			<-release
		}
		return nil, nil
	})
	release, open := gate(t)
	for range 3 {
		require.ErrorIs(t, Available(selfPath(t)), errProbeUnfinished)
	}
	testkit.Receive(t, "the first helper's start", started)
	assert.EqualValues(t, 1, runs.Load())
	probeLimit = time.Minute // the next one gets the time it needs
	open()
	testkit.Eventually(t, "a new probe once the first helper is gone", func() bool { return Available(selfPath(t)) == nil })
}

func TestProbe_ManyCommandsShareOne(t *testing.T) {
	var runs atomic.Int32
	var release <-chan struct{}
	withProbe(t, time.Minute, time.Minute, func(context.Context, string, string, *hostProbe) (error, error) {
		runs.Add(1)
		<-release
		return nil, nil
	})
	release, open := gate(t)
	self := selfPath(t)
	answers := make(chan error, 20)
	for range cap(answers) {
		go func() { answers <- Available(self) }()
	}
	open()
	for range cap(answers) {
		require.NoError(t, testkit.Receive(t, "a command's answer", answers))
	}
	assert.EqualValues(t, 1, runs.Load())
}

func TestProbe_ASlowRemovalHoldsUpNoCommand(t *testing.T) {
	log := captureProbeLog(t)
	withProbe(t, 0, time.Minute, func(context.Context, string, string, *hostProbe) (error, error) { return nil, nil })
	callbacks := controlProbeTimer()
	release, open := gate(t)
	removing := make(chan struct{})
	removeProbeDir = func(dir string) error {
		close(removing)
		<-release
		return removeTree(dir)
	}
	require.NoError(t, Available(selfPath(t)), "answered while the directory is still there")
	testkit.Receive(t, "the directory removal starting", removing)
	fire := testkit.Receive(t, "the slow timer callback", callbacks)
	fire()
	require.True(t, log.has(`step="removing the probe directory"`, "commands_wait_for_it=false")())
	open()
}

// A command with a writable directory the rules refuse asks more than one
// question of the probe. It waits for one, not for one each.
func TestProbe_ACommandWaitsForOneOnly(t *testing.T) {
	home := wrapHome(t)
	var runs atomic.Int32
	withProbe(t, time.Minute, 20*time.Millisecond, func(ctx context.Context, _, _ string, _ *hostProbe) (error, error) {
		runs.Add(1)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	cmd := exec.Command("true")
	cmd.Dir, cmd.Env = home, []string{"PATH=/usr/bin:/bin", "HOME=" + home}
	assert.Contains(t, Wrap(cmd, "none", Writable{Paths: []string{"/etc"}}), "has not finished")
	testkit.Receive(t, "the end of the helper", lastProbe.ended) // it may start after the limit
	assert.EqualValues(t, 1, runs.Load())
}

// The real helper's start and kill, with a program that never ends as the
// helper.
func TestProbe_KillsAHelperThatNeverEnds(t *testing.T) {
	requireSandbox(t)
	hangs := filepath.Join(t.TempDir(), "hangs")
	require.NoError(t, os.WriteFile(hangs, []byte("#!/bin/sh\nexec sleep 300\n"), 0o755))
	withProbe(t, time.Minute, 300*time.Millisecond, runHelperProbe)
	require.ErrorIs(t, Available(hangs), errProbeUnfinished)
	probeMu.Lock()
	p := lastProbe
	probeMu.Unlock()
	testkit.Receive(t, "the end of the killed helper", p.ended)
}
