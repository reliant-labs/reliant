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

// pressureDisk makes the pressure lines read avail bytes free on a 1 PiB
// volume.
func pressureDisk(t *testing.T, avail uint64) {
	t.Helper()
	pressureVolume(t, 1<<50, avail)
}

// pressureVolume makes the pressure lines read avail bytes free of capacity.
func pressureVolume(t *testing.T, capacity, avail uint64) {
	t.Helper()
	prev := goCachePressureDisk
	goCachePressureDisk = func(path string) (Disk, error) {
		return Disk{Path: path, Capacity: capacity, Available: avail}, nil
	}
	t.Cleanup(func() { goCachePressureDisk = prev })
}

// pressureNow is the fixed clock of the cutoff tests.
var pressureNow = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// pressureSample is a one-shard sample of 200 MiB entries last used at ages,
// oldest first, plus one inside the pressure floor (not in entries).
func pressureSample(now time.Time, ages ...time.Duration) goCacheSample {
	const mib = 1 << 20
	sample := goCacheSample{shards: 1, minFloor: now.Add(-goCacheMinFloor)}
	for _, age := range ages {
		sample.bytes += 200 * mib
		sample.entries = append(sample.entries, goCacheEntry{size: 200 * mib, mtime: now.Add(-age)})
	}
	sample.bytes += 200 * mib
	return sample
}

// (c) Under the hard line (go_cache_pressure_free_gib, or twice
// host_reserve_gib) the trim reaches past any live-build lease down to the
// pressure floor: the behaviour before the soft line existed.
func TestGoCachePressureCutoff(t *testing.T) {
	const mib = 1 << 20
	now := pressureNow
	sample := pressureSample(now, 5*time.Hour, 4*time.Hour, 3*time.Hour, 2*time.Hour, time.Hour, 30*time.Minute, 20*time.Minute)
	total := sample.bytes
	r := Runner{Policy: Policy{GoCachePressureFreeGiB: 1}}
	line := GiB
	lease := now.Add(-6 * time.Hour) // a running build the hard line passes

	// Just under the line: the deficit to a quarter above it is 256 MiB+1,
	// so the two oldest entries (400 MiB) go and nothing younger.
	pressureDisk(t, line-1)
	cut, why, hard, ok := r.goCachePressureCutoff("/c", sample, 1, now, 0, total, lease)
	if !ok || !hard || !strings.Contains(why, "DISK PRESSURE (hard line)") {
		t.Fatalf("no hard pressure under the line: ok=%v hard=%v %q", ok, hard, why)
	}
	if got := now.Sub(cut); got > 4*time.Hour || got <= 3*time.Hour {
		t.Fatalf("cutoff %s ago, want just under 4h (the two oldest entries only)", got)
	}

	// Far under a line beyond the whole cache: everything past the pressure
	// floor, never inside it, whatever build runs.
	pressureDisk(t, 1)
	cut, _, hard, ok = Runner{Policy: Policy{GoCachePressureFreeGiB: 4}}.goCachePressureCutoff("/c", sample, 1, now, 0, total, lease)
	if !ok || !hard || !cut.Equal(now.Add(-gocache.PressureFloor)) {
		t.Fatalf("cutoff %s ago (hard=%v), want the pressure floor %s", now.Sub(cut), hard, gocache.PressureFloor)
	}

	// The cache's own low-water mark bounds the need: a cache 300 MiB over
	// it loses its two oldest entries however short the disk is.
	low := uint64(float64(total-300*mib) / goCacheLowWater)
	cut, _, _, _ = r.goCachePressureCutoff("/c", sample, 1, now, low, total, time.Time{})
	if got := now.Sub(cut); got > 4*time.Hour || got <= 3*time.Hour {
		t.Fatalf("cutoff %s ago, want just under 4h: the budget bounds the need", got)
	}

	// No pressure: a cache at its budget, an unreadable disk.
	pressureDisk(t, 1)
	if _, _, _, ok := r.goCachePressureCutoff("/c", sample, 1, now, total*2, total, time.Time{}); ok {
		t.Fatal("pressure on a cache under its budget: something else fills the disk")
	}
	goCachePressureDisk = func(string) (Disk, error) { return Disk{}, os.ErrPermission }
	if _, _, _, ok := r.goCachePressureCutoff("/c", sample, 1, now, 0, total, time.Time{}); ok {
		t.Fatal("pressure on an unreadable disk")
	}
	// A line too large for uint64 bytes saturates instead of wrapping: the
	// deficit stays bounded by the cache's low-water mark, never underflows.
	pressureDisk(t, line-1)
	for _, gib := range []uint64{math.MaxUint64, math.MaxUint64 / GiB, math.MaxUint64/GiB - 1} {
		cut, _, _, ok := Runner{Policy: Policy{GoCachePressureFreeGiB: gib}}.goCachePressureCutoff("/c", sample, 1, now, low, total, time.Time{})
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
}

// (a) Under the soft line only, a running build's lease bounds the cutoff:
// the disk is filling, not full, and no build may lose an entry it resolved
// (on 2026-12-01 a 350 GiB hard line on an 878 GiB box failed live builds
// with "could not import ... no such file or directory").
func TestGoCacheSoftPressureNeverPassesTheLease(t *testing.T) {
	now := pressureNow
	sample := pressureSample(now, 5*time.Hour, 4*time.Hour, 3*time.Hour, 2*time.Hour, 90*time.Minute, 70*time.Minute, 30*time.Minute)
	r := Runner{Policy: Policy{HostReserveGiB: 20}} // hard 40 GiB, soft 350 GiB
	pressureVolume(t, 1000*GiB, 300*GiB)            // under soft only
	lease := now.Add(-3*time.Hour - 30*time.Minute)
	cut, why, hard, ok := r.goCachePressureCutoff("/c", sample, 1, now, 0, sample.bytes, lease)
	if !ok || hard || !strings.Contains(why, "DISK PRESSURE (soft line)") || !strings.Contains(why, "held back by a running Go build") {
		t.Fatalf("want soft pressure held back by the build: ok=%v hard=%v %q", ok, hard, why)
	}
	if cut.After(lease) {
		t.Fatalf("cutoff %s ago passes the live build's lease %s ago", now.Sub(cut), now.Sub(lease))
	}
}

// (b) Under the soft line with no build running, the trim reaches inside the
// 2h floor only down to the minimum floor, never the pressure floor.
func TestGoCacheSoftPressureStopsAtTheMinimumFloor(t *testing.T) {
	now := pressureNow
	sample := pressureSample(now, 5*time.Hour, 2*time.Hour, 90*time.Minute, 70*time.Minute, 30*time.Minute, 20*time.Minute)
	r := Runner{Policy: Policy{HostReserveGiB: 20}}
	pressureVolume(t, 1000*GiB, 41*GiB) // just above the 40 GiB hard line
	cut, why, hard, ok := r.goCachePressureCutoff("/c", sample, 1, now, 0, sample.bytes, time.Time{})
	if !ok || hard || !strings.Contains(why, "soft line") {
		t.Fatalf("want soft pressure: ok=%v hard=%v %q", ok, hard, why)
	}
	if !cut.Equal(now.Add(-gocache.MinFloor)) {
		t.Fatalf("cutoff %s ago, want the minimum floor %s (never the pressure floor %s)", now.Sub(cut), gocache.MinFloor, gocache.PressureFloor)
	}
	// One byte under the hard line: the pressure floor.
	pressureVolume(t, 1000*GiB, 40*GiB-1)
	if cut, _, hard, _ := r.goCachePressureCutoff("/c", sample, 1, now, 0, sample.bytes, time.Time{}); !hard || !cut.Equal(now.Add(-gocache.PressureFloor)) {
		t.Fatalf("under the hard line: cutoff %s ago (hard=%v), want the pressure floor", now.Sub(cut), hard)
	}
	// Above the soft line: no pressure.
	pressureVolume(t, 1000*GiB, 400*GiB)
	if _, why, _, ok := r.goCachePressureCutoff("/c", sample, 1, now, 0, sample.bytes, time.Time{}); ok {
		t.Fatalf("400 GiB free of 1000 is above the 35%% soft line: %q", why)
	}
}

// (d) The lines: hard is go_cache_pressure_free_gib, or twice
// host_reserve_gib; soft is go_cache_soft_pressure_free_percent of the
// volume (35% by default), never under hard.
func TestGoCachePressureLines(t *testing.T) {
	const vol = 1000 * GiB
	for _, tc := range []struct {
		name       string
		p          Policy
		capacity   uint64
		soft, hard uint64
	}{
		{"defaults on a 1000 GiB volume", Policy{HostReserveGiB: 20}, vol, 350 * GiB, 40 * GiB},
		{"explicit soft share", Policy{HostReserveGiB: 20, GoCacheSoftPressureFreePercent: 50}, vol, 500 * GiB, 40 * GiB},
		{"explicit GiB is the hard line", Policy{HostReserveGiB: 20, GoCachePressureFreeGiB: 100}, vol, 350 * GiB, 100 * GiB},
		{"an explicit hard line above the share raises soft", Policy{HostReserveGiB: 20, GoCachePressureFreeGiB: 400}, vol, 400 * GiB, 400 * GiB},
		{"host reserve on a small volume", Policy{HostReserveGiB: 60}, 100 * GiB, 120 * GiB, 120 * GiB},
		{"unknown capacity", Policy{HostReserveGiB: 60}, 0, 120 * GiB, 120 * GiB},
	} {
		soft, hard := (Runner{Policy: tc.p}).goCachePressureLines(tc.capacity)
		if soft != tc.soft || hard != tc.hard {
			t.Errorf("%s: soft %.1f / hard %.1f GiB, want %.1f / %.1f", tc.name, float64(soft)/float64(GiB), float64(hard)/float64(GiB), float64(tc.soft)/float64(GiB), float64(tc.hard)/float64(GiB))
		}
	}
	if defaultGoCacheSoftPressureFreePercent != gocache.DefaultSoftPressureFreePercent || gocache.DefaultSoftPressureFreePercent != 35 {
		t.Fatalf("default soft share %d%%, want pkg/gocache's 35", defaultGoCacheSoftPressureFreePercent)
	}
}

func TestValidateGoCacheSoftPressureFreePercent(t *testing.T) {
	for _, pct := range []int{0, 1, 35, 99} {
		p := DefaultPolicy()
		p.GoCacheSoftPressureFreePercent = pct
		if err := p.Validate(); err != nil {
			t.Errorf("go_cache_soft_pressure_free_percent %d refused: %v", pct, err)
		}
	}
	for _, pct := range []int{-1, 100, 150} {
		p := DefaultPolicy()
		p.GoCacheSoftPressureFreePercent = pct
		if err := p.Validate(); err == nil || !strings.Contains(err.Error(), "go_cache_soft_pressure_free_percent") {
			t.Errorf("go_cache_soft_pressure_free_percent %d: want a refusal naming the key, got %v", pct, err)
		}
	}
}

// Under the soft line a whole trim pass keeps what a running build's lease
// protects; the same cache under the hard line loses it (below).
func TestGoCacheTrimUnderSoftPressureKeepsTheLease(t *testing.T) {
	r, root, out := overFloorCache(t, ageOf(150*time.Minute))
	for sh := 0; sh < 16; sh++ {
		for i := 0; i < 10; i++ {
			putEntry(t, root, fmt.Sprintf("%02x", sh), fmt.Sprintf("f%062x%d-a", sh*1000+i, i%10), 100, 5*time.Minute)
		}
	}
	pressureVolume(t, 1000*GiB, 300*GiB)
	_ = r.SharedGoCache(true)
	// overFloorCache's 3h entries are inside the 150m build's lease; its 5h
	// ones are not.
	if got := countEntries(root); got != 16*20+16*10 {
		t.Fatalf("%d entries left, want the %d inside the lease\n%s", got, 16*20+16*10, out)
	}
	if strings.Contains(out.String(), "hard line") {
		t.Fatalf("soft pressure reported as hard:\n%s", out)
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
