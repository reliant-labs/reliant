// Copyright (c) 2026 Reliant Labs
//go:build linux

package credsandbox

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

// leftDir is a directory of prefix's kind in tmp with content, as a process
// that died leaves it. owner "" leaves no record.
func leftDir(t *testing.T, tmp, prefix, name, owner string) string {
	t.Helper()
	dir := filepath.Join(tmp, prefix+name)
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "l"), 0o700))
	if owner != "" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, runDirOwnerFile), []byte(owner+"\n"), 0o600))
	}
	return dir
}

// deadOwner is a record of this PID namespace whose process is gone.
func deadOwner() string { return strconv.Itoa(os.Getpid()) + " not-its-start-time " + pidNamespace() }

// The probes' directories are swept as the commands' are: once the recorded
// owner is gone, and never without a record. Nor when the owner cannot be seen
// from here: a record of another PID namespace, or of none.
func TestSweepRunDirs_RemovesADeadProbesDirectory(t *testing.T) {
	tmp := t.TempDir()
	ownerless := leftDir(t, tmp, probeDirPrefix, "ownerless", "")
	live := leftDir(t, tmp, probeDirPrefix, "live", probeOwner())
	dead := leftDir(t, tmp, probeDirPrefix, "dead", deadOwner())
	foreign := leftDir(t, tmp, probeDirPrefix, "foreign", strconv.Itoa(os.Getpid())+" not-its-start-time pid:[1]")
	unnamed := leftDir(t, tmp, probeDirPrefix, "unnamed", strconv.Itoa(os.Getpid())+" not-its-start-time")
	other := leftDir(t, tmp, "someone-elses-", "dir", deadOwner())

	readable := pidNamespace
	t.Cleanup(func() { pidNamespace = readable })
	pidNamespace = func() string { return "" }
	sweepRunDirs(tmp)
	require.DirExists(t, dead, "swept by a process that cannot tell its own namespace")
	pidNamespace = readable

	sweepRunDirs(tmp)
	require.DirExists(t, ownerless)
	require.DirExists(t, live)
	require.DirExists(t, foreign)
	require.DirExists(t, unnamed)
	require.DirExists(t, other)
	require.NoDirExists(t, dead)
}

// A probe's directory names this process as its owner while the helper runs,
// and is gone after it.
func TestProbe_RecordsTheOwnerOfItsDirectory(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	var dir, record string
	withProbe(t, time.Minute, time.Minute, func(_ context.Context, _, d string, _ *hostProbe) (overlay, err error) {
		raw, _ := os.ReadFile(filepath.Join(d, runDirOwnerFile))
		dir, record = d, string(raw)
		return nil, nil
	})
	require.NoError(t, Available(selfPath(t)))
	testkit.Receive(t, "the directory's removal", lastProbe.removed)
	self := strconv.Itoa(os.Getpid())
	ns, err := os.Readlink("/proc/self/ns/pid")
	require.NoError(t, err)
	require.Equal(t, self+" "+processStart(self)+" "+ns+"\n", record)
	require.NoDirExists(t, dir)
}

// Without a namespace to name there is no record, and the probe answers all
// the same.
func TestProbe_AnswersWithoutARecord(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	readable := pidNamespace
	t.Cleanup(func() { pidNamespace = readable })
	recorded := true
	withProbe(t, time.Minute, time.Minute, func(_ context.Context, _, d string, _ *hostProbe) (overlay, err error) {
		_, statErr := os.Stat(filepath.Join(d, runDirOwnerFile))
		recorded = statErr == nil
		return nil, nil
	})
	pidNamespace = func() string { return "" }
	require.NoError(t, Available(selfPath(t)))
	testkit.Receive(t, "the end of the probe", lastProbe.removed)
	require.False(t, recorded)
}

// After a self-update this process has the pid and the start time of the image
// that left a directory, so no sweep takes it. The first probe removes it, once
// it has answered. A later one leaves what then is this image's own.
func TestProbe_TheFirstRemovesWhatTheImageBeforeLeft(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	before := leftDir(t, tmp, probeDirPrefix, "before", probeOwner())
	ownerless := leftDir(t, tmp, probeDirPrefix, "ownerless", "")
	command := leftDir(t, tmp, runDirPrefix, "command", strconv.Itoa(os.Getpid())+" "+processStart(strconv.Itoa(os.Getpid())))
	fail := true
	withProbe(t, time.Minute, time.Minute, func(context.Context, string, string, *hostProbe) (overlay, err error) {
		if fail {
			return nil, notRun(probeStarts, os.ErrPermission)
		}
		return nil, nil
	})
	probePause = 0
	wait, open := gate(t)
	removeProbeDir = func(dir string) error { <-wait; return removeOwnedDir(dir) }

	require.Error(t, Available(selfPath(t)))
	require.DirExists(t, before, "the answer waited for the removal")
	open()
	testkit.Receive(t, "the removal", lastProbe.removed)
	require.NoDirExists(t, before)
	require.DirExists(t, ownerless)
	require.DirExists(t, command, "a command that crossed the update still uses it")

	fail = false
	own := leftDir(t, tmp, probeDirPrefix, "own", probeOwner())
	require.NoError(t, Available(selfPath(t)))
	testkit.Receive(t, "the second probe's end", lastProbe.removed)
	require.DirExists(t, own)
}

// A removal that is cut off keeps the record, so a later sweep finishes it. What
// an overlay leaves, x, sorts after the record.
func TestRemoveOwnedDir_TheRecordGoesLast(t *testing.T) {
	tmp := t.TempDir()
	dir := leftDir(t, tmp, probeDirPrefix, "stuck", deadOwner())
	for _, name := range []string{"x", "y"} {
		require.NoError(t, os.Mkdir(filepath.Join(dir, name), 0o700))
	}
	t.Cleanup(func() { removeOwned = removeTree })
	removeOwned = func(path string) error {
		if filepath.Base(path) == "x" {
			return os.ErrPermission
		}
		return removeTree(path)
	}
	require.ErrorIs(t, removeOwnedDir(dir), os.ErrPermission)
	require.FileExists(t, filepath.Join(dir, runDirOwnerFile))
	require.NoDirExists(t, filepath.Join(dir, "y"), "what can go goes")
	removeOwned = removeTree
	sweepRunDirs(tmp)
	require.NoDirExists(t, dir)
}
