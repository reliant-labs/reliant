// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A command has a /dev/shm of its own, in memory: it sees nothing of this
// machine's, and what it writes there does not outlive it.
func TestSandbox_DevShmIsPrivate(t *testing.T) {
	requireSandbox(t)
	shm, err := os.MkdirTemp("/dev/shm", "credsandbox-private-")
	if err != nil {
		t.Skipf("needs a writable /dev/shm: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shm) })
	require.NoError(t, os.WriteFile(filepath.Join(shm, "theirs"), []byte("x"), 0o600))
	mine := filepath.Join("/dev/shm", filepath.Base(shm)+"-mine")
	t.Cleanup(func() { _ = os.Remove(mine) })

	out, code := run(t, Plan{}, `test -e `+shm+` && echo SHARED; echo x > `+mine+` && cat `+mine+`; grep ' /dev/shm ' /proc/mounts | tail -1`)

	assert.Equal(t, 0, code, out)
	assert.NotContains(t, out, "SHARED")
	assert.Contains(t, out, "x\n")
	assert.Contains(t, out, "tmpfs /dev/shm tmpfs")
	assert.NoFileExists(t, mine)
}
