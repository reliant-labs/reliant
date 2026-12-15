// Copyright (c) 2026 Reliant Labs
//go:build linux

package proctree

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeMemCgroup makes dir with the files applyMemoryBounds reads and writes.
func fakeMemCgroup(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dir, 0o755))
	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return strings.TrimSpace(string(data))
}

func TestApplyMemoryBoundsWritesBoth(t *testing.T) {
	root := t.TempDir()
	fakeMemCgroup(t, root, map[string]string{"memory.min": strconv.FormatInt(4*gib, 10)})
	commands, self := filepath.Join(root, "commands"), filepath.Join(root, "self")
	fakeMemCgroup(t, commands, map[string]string{"memory.high": "max"})
	fakeMemCgroup(t, self, map[string]string{"memory.min": "0"})

	m := applyMemoryBounds(root, commands, self, 126*gib, MemoryBounds{})
	assert.Empty(t, m.why)
	assert.Equal(t, strconv.FormatInt(126*gib-126*gib*15/100, 10), readFile(t, filepath.Join(commands, "memory.high")))
	assert.Equal(t, strconv.FormatInt(2*gib, 10), readFile(t, filepath.Join(self, "memory.min")))
	assert.Contains(t, m.String(), "the daemon keeps 2G from reclaim")
}

// A daemon not in the delegated root (no DelegateSubgroup=self) cannot be
// protected, and says so; the commands are still bounded.
func TestApplyMemoryBoundsDaemonOutsideRoot(t *testing.T) {
	root := t.TempDir()
	commands := filepath.Join(root, "commands")
	fakeMemCgroup(t, commands, map[string]string{"memory.high": "max"})

	m := applyMemoryBounds(root, commands, "/sys/fs/cgroup/user.slice/x", 64*gib, MemoryBounds{})
	assert.Contains(t, m.why, "is not in")
	assert.Positive(t, m.commandsHigh)
}

// Off writes nothing.
func TestApplyMemoryBoundsOff(t *testing.T) {
	root := t.TempDir()
	commands, self := filepath.Join(root, "commands"), filepath.Join(root, "self")
	fakeMemCgroup(t, commands, map[string]string{"memory.high": "max"})
	fakeMemCgroup(t, self, map[string]string{"memory.min": "0"})

	m := applyMemoryBounds(root, commands, self, 64*gib, MemoryBounds{CommandsHigh: -1, DaemonMin: -1})
	assert.Empty(t, m.String())
	assert.Equal(t, "max", readFile(t, filepath.Join(commands, "memory.high")))
	assert.Equal(t, "0", readFile(t, filepath.Join(self, "memory.min")))
}
