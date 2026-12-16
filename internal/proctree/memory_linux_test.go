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

func readMemoryBoundFile(t *testing.T, path string) string {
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
	assert.Equal(t, strconv.FormatInt(126*gib-126*gib*15/100, 10), readMemoryBoundFile(t, filepath.Join(commands, "memory.high")))
	assert.Equal(t, strconv.FormatInt(2*gib, 10), readMemoryBoundFile(t, filepath.Join(self, "memory.min")))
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

func TestApplyMemoryBoundsExplicit(t *testing.T) {
	root := t.TempDir()
	commands, self := filepath.Join(root, "commands"), filepath.Join(root, "self")
	fakeMemCgroup(t, root, map[string]string{"memory.min": strconv.FormatInt(gib, 10)})
	fakeMemCgroup(t, commands, map[string]string{"memory.high": "max"})
	fakeMemCgroup(t, self, map[string]string{"memory.min": "0", "memory.low": "0"})
	m := applyMemoryBounds(root, commands, self, 64*gib, MemoryBounds{CommandsHigh: 24 * gib, DaemonMin: gib / 2})
	assert.Empty(t, m.why)
	assert.Equal(t, strconv.FormatInt(24*gib, 10), readMemoryBoundFile(t, filepath.Join(commands, "memory.high")))
	assert.Equal(t, strconv.FormatInt(gib/2, 10), readMemoryBoundFile(t, filepath.Join(self, "memory.min")))

	// Main's soft protection must use the configured floor, not rederive it.
	p, err := claimDaemonMemory(root, "self", uint64(m.daemonMin))
	require.NoError(t, err)
	assert.Equal(t, uint64(gib/2), p.bytes)
	assert.Equal(t, strconv.FormatInt(gib/2, 10), readMemoryBoundFile(t, filepath.Join(self, "memory.low")))

	require.NoError(t, os.WriteFile(filepath.Join(self, "memory.min"), []byte(strconv.FormatInt(4*gib, 10)), 0o644))
	m = applyMemoryBounds(root, commands, self, 64*gib, MemoryBounds{CommandsHigh: 24 * gib, DaemonMin: gib / 2})
	assert.Equal(t, int64(4*gib), m.daemonMin, "keep a larger operator reservation from main's protection policy")
	assert.Equal(t, strconv.FormatInt(4*gib, 10), readMemoryBoundFile(t, filepath.Join(self, "memory.min")))
}

func TestNewMemoryBoundsUnsupportedPlacement(t *testing.T) {
	root := t.TempDir()
	fakeMemCgroup(t, root, map[string]string{"cgroup.subtree_control": "pids cpu memory"})
	fakeMemCgroup(t, filepath.Join(root, "commands"), map[string]string{"cgroup.subtree_control": "pids cpu memory", "memory.high": "max"})
	l := New(Config{CgroupRoot: root, Memory: MemoryBounds{CommandsHigh: 24 * gib, DaemonMin: gib / 2}})
	require.NotNil(t, l.memory)
	assert.Equal(t, strconv.FormatInt(24*gib, 10), readMemoryBoundFile(t, filepath.Join(root, "commands", "memory.high")))
	assert.Equal(t, int64(24*gib), l.memory.commandsHigh)
	assert.Zero(t, l.memory.daemonMin)
	assert.Contains(t, l.memory.why, "is not in")
	assert.NoFileExists(t, filepath.Join(root, "memory.min"), "never reserve memory on the delegated parent instead of the daemon")
}

// Off writes nothing.
func TestApplyMemoryBoundsOff(t *testing.T) {
	root := t.TempDir()
	commands, self := filepath.Join(root, "commands"), filepath.Join(root, "self")
	fakeMemCgroup(t, commands, map[string]string{"memory.high": "max"})
	fakeMemCgroup(t, self, map[string]string{"memory.min": "0"})

	m := applyMemoryBounds(root, commands, self, 64*gib, MemoryBounds{CommandsHigh: -1, DaemonMin: -1})
	assert.Empty(t, m.String())
	assert.Equal(t, "max", readMemoryBoundFile(t, filepath.Join(commands, "memory.high")))
	assert.Equal(t, "0", readMemoryBoundFile(t, filepath.Join(self, "memory.min")))
}
