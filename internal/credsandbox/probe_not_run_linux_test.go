// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// noneRefusal is what a credentials-none command started now is refused with.
func noneRefusal(home string) string {
	cmd := exec.Command("true")
	cmd.Dir, cmd.Env = home, []string{"PATH=/usr/bin:/bin", "HOME=" + home}
	refusal := Wrap(cmd, "none", Writable{})
	Release(cmd)
	return refusal
}

// A probe that could not run says nothing about the machine: commands without
// credentials are refused, those with them keep the signal, and after a pause
// the next command asks again. The log names each cause once.
func TestProbe_OneThatCouldNotRunIsMadeAgainAfterAPause(t *testing.T) {
	home := wrapHome(t)
	log := captureProbeLog(t)
	var runs int // probes run one at a time
	fails := []error{unix.EAGAIN, unix.EAGAIN, unix.ENOMEM, nil}
	withProbe(t, time.Hour, time.Hour, func(context.Context, string, string, *hostProbe) (error, error) {
		err := fails[min(runs, len(fails)-1)]
		if runs++; err != nil {
			return nil, notRun(probeStarts, err)
		}
		return nil, nil
	})
	synctest.Test(t, func(t *testing.T) {
		defer func() {
			<-lastProbe.removed
			lastProbe = nil // its channels are the bubble's
		}()
		for n := 1; n < len(fails); n++ {
			for _, wait := range []time.Duration{0, probePause - time.Nanosecond} {
				time.Sleep(wait)
				refusal := noneRefusal(home)
				assert.Contains(t, refusal, "could not run, at starting the helper: "+fails[n-1].Error())
				assert.Contains(t, refusal, "Run it again in a few seconds")
				signal, waited := signalOf(t, home)
				assert.Equal(t, "2", signal)
				assert.Zero(t, waited)
				assert.Equal(t, n, runs)
			}
			time.Sleep(time.Nanosecond)
		}
		require.NoError(t, Available(selfPath(t)))
		time.Sleep(time.Hour)
		require.NoError(t, Available(selfPath(t)))
		assert.Equal(t, len(fails), runs, "an answer is kept")
	})
	log.mu.Lock()
	defer log.mu.Unlock()
	for _, cause := range []error{unix.EAGAIN, unix.ENOMEM} {
		assert.Equal(t, 1, strings.Count(log.b.String(), cause.Error()), "%v\n%s", cause, log.b.String())
	}
}

// Which failures of the helper's start pass, and which are the machine's
// answer.
func TestProbe_WhichFailedStartsWillPass(t *testing.T) {
	saved := userLimits
	t.Cleanup(func() { userLimits = saved })
	limits := func(user, mnt, pid string) string {
		dir := t.TempDir()
		for kind, v := range map[string]string{"user": user, "mnt": mnt, "pid": pid} {
			require.NoError(t, os.WriteFile(filepath.Join(dir, "max_"+kind+"_namespaces"), []byte(v+"\n"), 0o600))
		}
		return dir
	}
	some := limits("10", "10", "10")
	for name, tc := range map[string]struct {
		err    error
		limits string
		want   bool
	}{
		"no process":                {unix.EAGAIN, some, true},
		"no memory":                 {unix.ENOMEM, some, true},
		"no descriptor":             {unix.EMFILE, some, true},
		"no descriptor, machine":    {unix.ENFILE, some, true},
		"the binary is replaced":    {unix.ENOENT, some, true},
		"the binary is written":     {unix.ETXTBSY, some, true},
		"namespaces used up":        {unix.ENOSPC, some, true},
		"limits unreadable":         {unix.ENOSPC, filepath.Join(t.TempDir(), "none"), true},
		"no user namespace allowed": {unix.ENOSPC, limits("0", "10", "10"), false},
		"no mount namespace either": {unix.ENOSPC, limits("10", "0", "10"), false},
		"no pid namespace either":   {unix.ENOSPC, limits("10", "10", "0"), false},
		"forbidden":                 {unix.EPERM, some, false},
		"forbidden by a profile":    {unix.EACCES, some, false},
		"no such namespace":         {unix.EINVAL, some, false},
	} {
		t.Run(name, func(t *testing.T) {
			userLimits = tc.limits
			assert.Equal(t, tc.want, startWillPass(&os.PathError{Op: "fork/exec", Path: "x", Err: tc.err}))
		})
	}
}

// The helper itself tells a shortage from a refusal, in the probe only: a
// command's exit status is not touched.
func TestProbe_TheHelperTellsAShortageFromARefusal(t *testing.T) {
	for _, err := range []error{unix.ENOMEM, unix.EAGAIN, unix.EMFILE, unix.ENFILE, unix.ENOSPC} {
		wrapped := []any{"/proc", fmt.Errorf("mounting: %w", err)}
		assert.Equal(t, probeCutShortExitCode, helperExitCode(true, wrapped), "%v", err)
		assert.Equal(t, RefusedExitCode, helperExitCode(false, wrapped), "%v", err)
	}
	assert.Equal(t, RefusedExitCode, helperExitCode(true, []any{unix.EPERM}))
	assert.Equal(t, RefusedExitCode, helperExitCode(true, nil))
}

// The real start and end of helpers that fail, each its own way.
func TestProbe_AHelperThatFailed(t *testing.T) {
	requireSandbox(t)
	script := func(body string) string {
		path := filepath.Join(t.TempDir(), "helper")
		require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\necho a reason >&2\n"+body+"\n"), 0o755))
		return path
	}
	for name, tc := range map[string]struct {
		self   string
		answer bool // the machine's, kept
	}{
		"its binary is gone":       {self: filepath.Join(t.TempDir(), "gone")},
		"killed":                   {self: script("exec sleep 600")},
		"its runtime gave up":      {self: script("exit 2")},
		"it says it will pass":     {self: script("exit 75")},
		"it was refused something": {self: script("exit 126"), answer: true},
	} {
		t.Run(name, func(t *testing.T) {
			withProbe(t, time.Minute, time.Minute, runHelperProbe)
			answer := make(chan error, 1)
			go func() { answer <- Available(tc.self) }()
			if name == "killed" { // from outside: a PID namespace's init is deaf to its own
				testkit.Eventually(t, "the helper's kill", func() bool {
					probeMu.Lock()
					p := lastProbe
					probeMu.Unlock()
					if p == nil {
						return false
					}
					p.mu.Lock()
					defer p.mu.Unlock()
					return p.pid > 0 && unix.Kill(p.pid, unix.SIGKILL) == nil
				})
			}
			err := testkit.Receive(t, "the probe's answer", answer)
			require.Error(t, err)
			assert.Equal(t, !tc.answer, errors.Is(err, errProbeNotRun), "%v", err)
			if name != "its binary is gone" && name != "killed" {
				assert.ErrorContains(t, err, "a reason")
			}
			probePause = 0
			lastProbe.retryAt = time.Time{}
			testkit.Receive(t, "the end of the helper", lastProbe.ended)
			if tc.answer {
				assert.Equal(t, err, Available(selfPath(t)), "a refusal is remembered")
			} else {
				assert.NoError(t, Available(selfPath(t)))
			}
		})
	}
}

func TestProbe_ABinaryStillBeingWrittenIsNoAnswer(t *testing.T) {
	requireSandbox(t)
	path := filepath.Join(t.TempDir(), "helper")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o755)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	_, err = f.WriteString("#!/bin/sh\n")
	require.NoError(t, err)
	withProbe(t, time.Minute, time.Minute, runHelperProbe)
	err = Available(path)
	require.ErrorIs(t, err, errProbeNotRun)
	require.ErrorIs(t, err, unix.ETXTBSY)
}

// A daemon out of descriptors cannot even make the helper's pipe.
func TestProbe_WithoutADescriptorIsNoAnswer(t *testing.T) {
	requireSandbox(t)
	withProbe(t, time.Minute, time.Minute, runHelperProbe)
	self := selfPath(t)
	var limit unix.Rlimit
	require.NoError(t, unix.Getrlimit(unix.RLIMIT_NOFILE, &limit))
	require.NoError(t, unix.Setrlimit(unix.RLIMIT_NOFILE, &unix.Rlimit{Cur: 0, Max: limit.Max}))
	err := Available(self)
	require.NoError(t, unix.Setrlimit(unix.RLIMIT_NOFILE, &limit))
	require.ErrorIs(t, err, errProbeNotRun)
	require.ErrorIs(t, err, unix.EMFILE)
}

// Without a place for temporary files no command without credentials starts,
// whether the machine's answer is known or not; once there is one, they do.
func TestProbe_WithoutATempDirectory(t *testing.T) {
	requireSandbox(t)
	home, temp := wrapHome(t), os.TempDir()
	t.Setenv("TMPDIR", blocked(t))
	assert.Contains(t, noneRefusal(home), "making the command's run directory", "the answer is known")

	withProbe(t, time.Minute, time.Minute, runHelperProbe)
	probePause = 0
	assert.Contains(t, noneRefusal(home), "could not run, at making the probe directory")
	signal, _ := signalOf(t, home)
	assert.Equal(t, "2", signal)
	t.Setenv("TMPDIR", temp)
	testkit.Eventually(t, "the next command to start", func() bool { return noneRefusal(home) == "" })
}

// probeLimitsEnv marks the re-executed run of the test below.
const probeLimitsEnv = "CREDSANDBOX_TEST_PROBE_LIMITS"

// The kernel's own limit on namespaces and a file system that is really full.
// Both need a user and mount namespace of the test's own, so it re-executes
// itself under unshare and does the work there.
func TestProbe_AtTheKernelsLimits(t *testing.T) {
	testkit.Slow(t, "re-executes the test under unshare and builds real user, mount and PID namespaces")
	if os.Getenv(probeLimitsEnv) != "" {
		probeAtTheKernelsLimits(t)
		return
	}
	requireSandbox(t)
	cmd := exec.Command("unshare", "--user", "--map-root-user", "--mount", "--propagation", "private",
		selfPath(t), "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.Env = append(os.Environ(), probeLimitsEnv+"=1") //nolint:forbidigo // the re-executed test needs this one's environment
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	require.Contains(t, string(out), "--- PASS", "%s", out)
}

func probeAtTheKernelsLimits(t *testing.T) {
	requireSandbox(t)
	home := wrapHome(t)
	setLimit := func(kind, value string) {
		require.NoError(t, os.WriteFile(filepath.Join(userLimits, "max_"+kind+"_namespaces"), []byte(value), 0o600))
	}
	probe := func(t *testing.T) {
		withProbe(t, time.Minute, time.Minute, runHelperProbe)
		probePause = 0
	}

	t.Run("used up, then free again", func(t *testing.T) {
		probe(t)
		// One PID namespace is allowed, and this has it.
		hold := exec.Command("unshare", "--pid", "--fork", "--kill-child", "sh", "-c", "echo held; exec sleep 600")
		held, err := hold.StdoutPipe()
		require.NoError(t, err)
		require.NoError(t, hold.Start())
		release := sync.OnceFunc(func() { _ = hold.Process.Kill(); _ = hold.Wait() })
		t.Cleanup(release)
		_, err = held.Read(make([]byte, 8))
		require.NoError(t, err)
		setLimit("pid", "1")
		err = Available(selfPath(t))
		require.ErrorIs(t, err, errProbeNotRun)
		require.ErrorIs(t, err, unix.ENOSPC)
		release()
		testkit.Eventually(t, "a probe once the namespace is free", func() bool { return Available(selfPath(t)) == nil })
	})
	t.Run("none allowed", func(t *testing.T) {
		probe(t)
		setLimit("pid", "0")
		err := Available(selfPath(t))
		require.ErrorContains(t, err, unix.ENOSPC.Error())
		require.NotErrorIs(t, err, errProbeNotRun)
		setLimit("pid", "1000")
		require.Equal(t, err, Available(selfPath(t)), "the machine's answer is kept")
	})
	t.Run("a full temp directory", func(t *testing.T) {
		probe(t)
		full := t.TempDir()
		require.NoError(t, unix.Mount("tmpfs", full, "tmpfs", 0, "nr_inodes=1"))
		t.Cleanup(func() { _ = unix.Unmount(full, unix.MNT_DETACH) })
		t.Setenv("TMPDIR", full)
		require.ErrorIs(t, Available(selfPath(t)), unix.ENOSPC)
		assert.Contains(t, noneRefusal(home), "could not run, at making the probe directory")
	})
}
