// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A sandboxed command's init is undumpable, so worktree reclaim learns what
// it may use from the daemon's ledger, not /proc. Holds is what Wrap made the
// command's own beside its working directory (a hand-off its run node named
// here), readable between Wrap and Release; nothing for an unwrapped command.
func TestHolds_NamesTheDeclaredWritableDirectoriesUntilRelease(t *testing.T) {
	requireSandbox(t)
	home := wrapHome(t)
	xdg := filepath.Join(filepath.Dir(home), "xdg")
	out := filepath.Join(xdg, "pipeline", "out")
	require.NoError(t, os.MkdirAll(out, 0o755))

	assert.Nil(t, Holds(exec.Command("true")), "an unwrapped command holds nothing through the sandbox")

	cmd := exec.Command("bash", "-c", "true")
	cmd.Dir = home
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "XDG_CACHE_HOME=" + xdg}
	require.Empty(t, Wrap(cmd, "none", Writable{Paths: []string{out}}))
	require.True(t, IsInit(cmd))
	holds := Holds(cmd)
	assert.Contains(t, holds, out, "the declared hand-off is the command's to use")
	for _, h := range holds {
		assert.True(t, filepath.IsAbs(h), "%q is not absolute", h)
	}

	Release(cmd)
	assert.Nil(t, Holds(cmd), "Release forgets what the command holds")
}
