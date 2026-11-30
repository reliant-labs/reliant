package storage

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/gocache"
)

// pressureDisk makes the pressure line read avail bytes free.
func pressureDisk(t *testing.T, avail uint64) {
	t.Helper()
	prev := goCachePressureDisk
	goCachePressureDisk = func(path string) (Disk, error) {
		return Disk{Path: path, Capacity: 1 << 50, Available: avail}, nil
	}
	t.Cleanup(func() { goCachePressureDisk = prev })
}

func TestGoCachePressureCutoff(t *testing.T) {
	const mib = 1 << 20
	now := time.Now()
	sample := goCacheSample{shards: 1, minFloor: now.Add(-goCacheMinFloor)}
	for _, age := range []time.Duration{5 * time.Hour, 4 * time.Hour, 3 * time.Hour, 2 * time.Hour, time.Hour, 30 * time.Minute, 20 * time.Minute} {
		sample.bytes += 200 * mib
		sample.entries = append(sample.entries, goCacheEntry{size: 200 * mib, mtime: now.Add(-age)})
	}
	sample.bytes += 200 * mib // one entry inside the pressure floor, not in entries
	total := sample.bytes
	r := Runner{Policy: Policy{GoCachePressureFreeGiB: 1}}
	line := GiB

	// Just under the line: the deficit to a quarter above it is 256 MiB+1,
	// so the two oldest entries (400 MiB) go and nothing younger.
	pressureDisk(t, line-1)
	cut, why, ok := r.goCachePressureCutoff("/c", sample, 1, now, 0, total)
	if !ok || !strings.Contains(why, "DISK PRESSURE") {
		t.Fatalf("no pressure under the line: ok=%v %q", ok, why)
	}
	if got := now.Sub(cut); got > 4*time.Hour || got <= 3*time.Hour {
		t.Fatalf("cutoff %s ago, want just under 4h (the two oldest entries only)", got)
	}

	// Far under a line beyond the whole cache: everything past the pressure
	// floor, never inside it.
	pressureDisk(t, 1)
	cut, _, ok = Runner{Policy: Policy{GoCachePressureFreeGiB: 4}}.goCachePressureCutoff("/c", sample, 1, now, 0, total)
	if !ok || !cut.Equal(now.Add(-gocache.PressureFloor)) {
		t.Fatalf("cutoff %s ago, want the pressure floor %s", now.Sub(cut), gocache.PressureFloor)
	}

	// The cache's own low-water mark bounds the need: a cache 300 MiB over
	// it loses its two oldest entries however short the disk is.
	low := uint64(float64(total-300*mib) / goCacheLowWater)
	cut, _, _ = r.goCachePressureCutoff("/c", sample, 1, now, low, total)
	if got := now.Sub(cut); got > 4*time.Hour || got <= 3*time.Hour {
		t.Fatalf("cutoff %s ago, want just under 4h: the budget bounds the need", got)
	}

	// No pressure: above the line, a cache at its budget, an unreadable disk.
	pressureDisk(t, line)
	if _, _, ok := r.goCachePressureCutoff("/c", sample, 1, now, 0, total); ok {
		t.Fatal("pressure at the line")
	}
	pressureDisk(t, 1)
	if _, _, ok := r.goCachePressureCutoff("/c", sample, 1, now, total*2, total); ok {
		t.Fatal("pressure on a cache under its budget: something else fills the disk")
	}
	goCachePressureDisk = func(string) (Disk, error) { return Disk{}, os.ErrPermission }
	if _, _, ok := r.goCachePressureCutoff("/c", sample, 1, now, 0, total); ok {
		t.Fatal("pressure on an unreadable disk")
	}
	// A line too large for uint64 bytes saturates instead of wrapping: the
	// deficit stays bounded by the cache's low-water mark, never underflows.
	pressureDisk(t, line-1)
	for _, gib := range []uint64{math.MaxUint64, math.MaxUint64 / GiB, math.MaxUint64/GiB - 1} {
		cut, _, ok := Runner{Policy: Policy{GoCachePressureFreeGiB: gib}}.goCachePressureCutoff("/c", sample, 1, now, low, total)
		if !ok {
			t.Fatalf("line %d GiB: no pressure %d bytes under it", gib, line-1)
		}
		if got := now.Sub(cut); got > 4*time.Hour || got <= 3*time.Hour {
			t.Fatalf("line %d GiB: cutoff %s ago, want just under 4h (the budget bounds the need)", gib, got)
		}
	}
	if got := saturatingAdd(math.MaxUint64-1, 2); got != math.MaxUint64 {
		t.Fatalf("saturatingAdd wrapped to %d", got)
	}
	if got := saturatingMul(math.MaxUint64/2, 3); got != math.MaxUint64 {
		t.Fatalf("saturatingMul wrapped to %d", got)
	}
	// The line defaults to twice the host reserve.
	if got := (Runner{Policy: Policy{HostReserveGiB: 60}}).goCachePressureFreeGiB(); got != 120 {
		t.Fatalf("default line %d GiB, want 120", got)
	}
}

// Under disk pressure the trim reaches past the live-build lease and the
// floor, down to the pressure floor, and says so; without pressure the same
// cache keeps what the lease protects.
func TestGoCacheTrimUnderDiskPressureReachesInsideTheLease(t *testing.T) {
	r, root, out := overFloorCache(t, ageOf(150*time.Minute))
	// Ten entries a shard used 5 minutes ago (inside the pressure floor),
	// on top of overFloorCache's 3h and 5h ones.
	for sh := 0; sh < 16; sh++ {
		for i := 0; i < 10; i++ {
			putEntry(t, root, fmt.Sprintf("%02x", sh), fmt.Sprintf("f%062x%d-a", sh*1000+i, i%10), 100, 5*time.Minute)
		}
	}
	pressureDisk(t, 1)
	_ = r.SharedGoCache(true)
	if got := countEntries(root); got != 16*10 {
		t.Fatalf("%d entries left, want only the %d used inside the pressure floor\n%s", got, 16*10, out)
	}
	if !strings.Contains(out.String(), "DISK PRESSURE") {
		t.Fatalf("the pass does not say disk pressure took it inside the floor:\n%s", out)
	}
}

// The trim never removes an executable entry a running process executes: a
// `go run` program may re-exec itself from that path.
func TestGoCacheTrimKeepsARunningExecutable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("running executables are read from /proc")
	}
	src, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep binary")
	}
	root := t.TempDir()
	makeBuildCache(t, root)
	running := filepath.Join(root, "ab", strings.Repeat("a", 63)+"1-d")
	idle := filepath.Join(root, "ab", strings.Repeat("a", 63)+"2-d")
	for _, dir := range []string{running, idle} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		copyExecutable(t, src, filepath.Join(dir, "sleep"))
	}
	cmd := exec.Command(filepath.Join(running, "sleep"), "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	at := time.Now().Add(-72 * time.Hour)
	for _, dir := range []string{running, idle} {
		if err := os.Chtimes(dir, at, at); err != nil {
			t.Fatal(err)
		}
	}
	var out strings.Builder
	r := goRunner(t, &out)
	r.GoCacheRoot = root
	r.LiveToolchainAges = ageOf()
	r.Ctx = context.Background()
	if err := r.SharedGoCache(true); err != nil {
		t.Fatal(err)
	}
	if !exists(running) {
		t.Fatalf("the trim removed the executable a running process executes\n%s", out.String())
	}
	if exists(idle) {
		t.Fatalf("the idle executable entry was kept\n%s", out.String())
	}
}

func copyExecutable(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	o, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(o, in); err != nil {
		t.Fatal(err)
	}
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
}
