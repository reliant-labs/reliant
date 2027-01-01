//go:build linux

package pgtest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// shmPerms is the mode /proc/sysvipc/shm shows for segment id (a leading 1:
// marked for removal), or "" when there is no such segment.
func shmPerms(t *testing.T, id int) string {
	t.Helper()
	b, err := os.ReadFile("/proc/sysvipc/shm")
	if err != nil {
		t.Skipf("cannot list SysV segments: %v", err)
	}
	for line := range strings.Lines(string(b)) {
		if f := strings.Fields(line); len(f) > 2 && f[1] == strconv.Itoa(id) {
			return f[2]
		}
	}
	return ""
}

// markedSegment is the segment of the server on port, which must be in use and
// marked for removal.
func markedSegment(t *testing.T, port uint32) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(runtimeDir(port), "data", "postmaster.pid"))
	if err != nil {
		t.Fatal(err)
	}
	id, ok := shmIDFromPidfile(string(b))
	if !ok {
		t.Fatalf("postmaster.pid names no segment:\n%s", b)
	}
	if got := shmPerms(t, id); got != "1600" {
		t.Errorf("the running server's segment %d has mode %q, want 1600 (marked for removal)", id, got)
	}
	return id
}

// A server that is SIGKILLed leaves no segment behind, though nothing cleans up
// after it: its runtime dir, and the pid file that names the segment, may be
// gone with it.
func TestEmbedded_AKilledServerLeavesNoSegment(t *testing.T) {
	if testing.Short() {
		t.Skip("boots embedded postgres; runs in task test")
	}
	privatePool(t)
	port, _, pid := sharedPostmaster(t)
	id := markedSegment(t, port)

	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	// The postmaster's children end by themselves once it is gone.
	for i := 0; i < 300 && shmPerms(t, id) != ""; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if got := shmPerms(t, id); got != "" {
		t.Errorf("segment %d (mode %s) is still there 30s after its server was killed", id, got)
	}
}

// The mark changes nothing for the server's users: another process of the pool
// still attaches and creates databases, and a clean stop still succeeds.
func TestEmbedded_AMarkedServerIsSharedAndStopsCleanly(t *testing.T) {
	if testing.Short() {
		t.Skip("boots embedded postgres; runs in task test")
	}
	privatePool(t)
	port, url, _ := sharedPostmaster(t)
	id := markedSegment(t, port)

	other := exec.Command(os.Args[0], "-test.run=^TestPoolUserHelper$", "-test.count=1")
	other.Env = append(os.Environ(), poolUserHelperEnv+"=cycle")
	out, err := other.CombinedOutput()
	if err != nil {
		t.Fatalf("a second process on the marked server: %v\n%s", err, out)
	}
	if got := readPoolURL(t, strings.NewReader(string(out))); got != url {
		t.Errorf("the second process used another server than this one's")
	}
	if err := createOn(url, "after_the_mark"); err != nil {
		t.Errorf("create a database on the marked server: %v", err)
	}

	dir := runtimeDir(port)
	if out, err := exec.Command(filepath.Join(dir, "bin", pgCtlBinary), "stop", "-w", "-D", filepath.Join(dir, "data"), "-m", "fast").CombinedOutput(); err != nil {
		t.Errorf("pg_ctl stop: %v\n%s", err, out)
	}
	if got := shmPerms(t, id); got != "" {
		t.Errorf("segment %d (mode %s) is still there after a clean stop", id, got)
	}
}
