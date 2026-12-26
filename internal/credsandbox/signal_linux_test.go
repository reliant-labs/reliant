// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// probeBubble runs test on a fake clock, which stands still while anything
// works, with a probe that answers err after answers, or never does before test
// returns when answers is 0.
func probeBubble(t *testing.T, answers time.Duration, err error, test func(t *testing.T)) {
	t.Helper()
	var over chan struct{}
	withProbe(t, time.Hour, 2*time.Minute, func(context.Context, string, string, *hostProbe) (error, error) {
		if answers > 0 {
			time.Sleep(answers)
		} else {
			<-over
		}
		return nil, err
	})
	synctest.Test(t, func(t *testing.T) {
		over = make(chan struct{})
		defer func() {
			close(over)
			probeMu.Lock()
			defer probeMu.Unlock()
			if lastProbe != nil {
				<-lastProbe.removed
				lastProbe = nil // its channels are the bubble's
			}
		}()
		test(t)
	})
}

// signalOf is what a credentialed command started now finds in SignalEnv, and
// how long its start waited.
func signalOf(t *testing.T, home string) (signal string, waited time.Duration) {
	t.Helper()
	began := time.Now()
	cmd := wrapped(t, "inherit", home, home, "true", SignalEnv+"=7")
	signal = envValue(cmd.Env, SignalEnv)
	assert.Equal(t, signal == "2", envValue(cmd.Env, "pnpm_config_store_dir") != "",
		"pnpm's store is in the scratch, so it is chosen with version 2 only")
	return signal, time.Since(began)
}

// blockScratch leaves home with no place for the credentialed scratch.
func blockScratch(t *testing.T, home string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(home, CredScratchRel), nil, 0o600))
}

// A credentialed command always knows whether the sandbox is in force: while
// the probe has not answered it starts with the signal, after a short wait, and
// no credentials-none command starts at all.
func TestSignal_IsSetWhileTheProbeHasNotAnswered(t *testing.T) {
	home := wrapHome(t)
	probeBubble(t, 0, nil, func(t *testing.T) {
		signal, waited := signalOf(t, home)
		assert.Equal(t, "2", signal)
		assert.Equal(t, 5*time.Second, waited)

		cmd := exec.Command("true")
		cmd.Dir, cmd.Env = home, []string{"PATH=/usr/bin:/bin", "HOME=" + home}
		assert.Contains(t, Wrap(cmd, "none", Writable{}), "has not finished")

		// The probe is past its limit now, and its helper is still there.
		signal, waited = signalOf(t, home)
		assert.Equal(t, "2", signal)
		assert.Zero(t, waited)
	})
}

func TestSignal_IsLowerWithoutTheScratchWhileTheProbeHasNotAnswered(t *testing.T) {
	home := wrapHome(t)
	blockScratch(t, home)
	probeBubble(t, 0, nil, func(t *testing.T) {
		signal, _ := signalOf(t, home)
		assert.Equal(t, "1", signal)
	})
}

// An answer that comes while the command waits decides.
func TestSignal_FollowsAnAnswerThatComesInTime(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"allowed": {nil, "2"},
		"refused": {errors.New("no user namespaces"), ""},
	} {
		t.Run(name, func(t *testing.T) {
			home := wrapHome(t)
			probeBubble(t, 3*time.Second, tc.err, func(t *testing.T) {
				signal, waited := signalOf(t, home)
				assert.Equal(t, tc.want, signal)
				assert.Equal(t, 3*time.Second, waited)
			})
		})
	}
}

// Without the helper binary no credentials-none command starts either.
func TestSignal_IsSetWithoutTheHelperBinary(t *testing.T) {
	home := wrapHome(t)
	executable = func() (string, error) { return "", errors.New("no /proc") }
	t.Cleanup(func() { executable = os.Executable })

	signal, _ := signalOf(t, home)
	assert.Equal(t, "2", signal)
	cmd := exec.Command("true")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home}
	assert.Contains(t, Wrap(cmd, "none", Writable{}), "locating the sandbox helper binary")

	other := wrapHome(t)
	blockScratch(t, other)
	signal, _ = signalOf(t, other)
	assert.Equal(t, "1", signal)
}
