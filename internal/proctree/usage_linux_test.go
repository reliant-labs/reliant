// Copyright (c) 2026 Reliant Labs
//go:build linux

package proctree

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestReadCgroupUsage(t *testing.T) {
	dir := t.TempDir()
	if u := readCgroupUsage(dir); u.cpuMs != nil || u.peakMemoryBytes != nil {
		t.Fatalf("a cgroup without the files gave %+v, want nothing known", u)
	}
	for name, content := range map[string]string{
		"cpu.stat":    "usage_usec 81796133\nuser_usec 47496282\nsystem_usec 34299851\n",
		"memory.peak": "30523392\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	u := readCgroupUsage(dir)
	if u.cpuMs == nil || *u.cpuMs != 81796 {
		t.Errorf("cpuMs = %v, want 81796", u.cpuMs)
	}
	if u.peakMemoryBytes == nil || *u.peakMemoryBytes != 30523392 {
		t.Errorf("peakMemoryBytes = %v, want 30523392", u.peakMemoryBytes)
	}
}

// What a child of the command wrote is the command's, a file it deleted again
// included.
func TestUsageCountsWhatTheCommandWrote(t *testing.T) {
	dir := t.TempDir()
	var fs unix.Statfs_t
	if err := unix.Statfs(dir, &fs); err != nil {
		t.Fatal(err)
	}
	if fs.Type == unix.TMPFS_MAGIC {
		t.Skip("the temporary directory is in memory: nothing written to it reaches a disk")
	}
	const wrote = 4 << 20
	cmd := exec.Command("sh", "-c", fmt.Sprintf("(dd if=/dev/zero of=f bs=%d count=1 2>/dev/null; rm f); true", wrote))
	cmd.Dir = dir
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	var none *Tree
	u := none.Usage(cmd.ProcessState)
	if u == nil || u.WrittenBytes == nil || *u.WrittenBytes < wrote || *u.WrittenBytes > 2*wrote {
		t.Fatalf("usage = %+v, want about %d bytes written", u, wrote)
	}
	if u.PeakMemoryBytes != nil {
		t.Errorf("a command without a cgroup reports a peak of %d bytes, want none", *u.PeakMemoryBytes)
	}
}

func TestUsageOfACommandThatNeverRan(t *testing.T) {
	if u := (&Tree{}).Usage(nil); u != nil {
		t.Fatalf("usage = %+v, want nil", u)
	}
}

// Release reads the cgroup before it removes it.
func TestReleaseKeepsTheCgroupsUsage(t *testing.T) {
	l := cgroupLimiter(t, 64, 128)
	_, tree := runForker(t, l, 1)
	tree.Release()
	if _, err := os.Stat(tree.dir); !os.IsNotExist(err) {
		t.Fatalf("the cgroup is still there: %v", err)
	}
	if tree.used.cpuMs == nil {
		t.Fatal("the cgroup's CPU time was not kept")
	}
}
