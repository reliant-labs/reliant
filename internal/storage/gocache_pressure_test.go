package storage

import (
	"fmt"
	"math"
	"os"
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

// (c) Under the hard line (go_cache_pressure_free_gib, or host_reserve_gib)
// the trim reaches down to the pressure floor for what clears that line, and
// never past a live-build lease.
func TestGoCachePressureCutoff(t *testing.T) {
	const mib = 1 << 20
	now := pressureNow
	sample := pressureSample(now, 5*time.Hour, 4*time.Hour, 3*time.Hour, 2*time.Hour, time.Hour, 30*time.Minute, 20*time.Minute)
	total := sample.bytes
	r := Runner{Policy: Policy{GoCachePressureFreeGiB: 1}}
	line := GiB
	lease := now.Add(-10*time.Minute - liveBuildMargin) // a build 10 minutes in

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
	// floor with no build running, never inside it.
	pressureDisk(t, 1)
	far := Runner{Policy: Policy{GoCachePressureFreeGiB: 4}}
	cut, _, hard, ok = far.goCachePressureCutoff("/c", sample, 1, now, 0, total, time.Time{})
	if !ok || !hard || !cut.Equal(now.Add(-gocache.PressureFloor)) {
		t.Fatalf("cutoff %s ago (hard=%v), want the pressure floor %s", now.Sub(cut), hard, gocache.PressureFloor)
	}
	// With one running, its lease, however short the disk is: ovh-build-1 on
	// 2026-12-22 cut 65 minutes back under a build 39 minutes old.
	cut, why, hard, ok = far.goCachePressureCutoff("/c", sample, 1, now, 0, total, lease)
	if !ok || !hard || !cut.Equal(lease) || !strings.Contains(why, "held back by a running Go build") {
		t.Fatalf("cutoff %s ago (hard=%v) %q, want the running build's lease %s ago", now.Sub(cut), hard, why, now.Sub(lease))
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
	pressureVolume(t, 1000*GiB, 21*GiB) // just above the 20 GiB hard line
	cut, why, hard, ok := r.goCachePressureCutoff("/c", sample, 1, now, 0, sample.bytes, time.Time{})
	if !ok || hard || !strings.Contains(why, "soft line") {
		t.Fatalf("want soft pressure: ok=%v hard=%v %q", ok, hard, why)
	}
	if !cut.Equal(now.Add(-gocache.MinFloor)) {
		t.Fatalf("cutoff %s ago, want the minimum floor %s (never the pressure floor %s)", now.Sub(cut), gocache.MinFloor, gocache.PressureFloor)
	}
	// One byte under the hard line: the pressure floor.
	pressureVolume(t, 1000*GiB, 20*GiB-1)
	if cut, _, hard, _ := r.goCachePressureCutoff("/c", sample, 1, now, 0, sample.bytes, time.Time{}); !hard || !cut.Equal(now.Add(-gocache.PressureFloor)) {
		t.Fatalf("under the hard line: cutoff %s ago (hard=%v), want the pressure floor", now.Sub(cut), hard)
	}
	// Above the soft line: no pressure.
	pressureVolume(t, 1000*GiB, 400*GiB)
	if _, why, _, ok := r.goCachePressureCutoff("/c", sample, 1, now, 0, sample.bytes, time.Time{}); ok {
		t.Fatalf("400 GiB free of 1000 is above the 35%% soft line: %q", why)
	}
}

// (d) The lines: hard is go_cache_pressure_free_gib, or host_reserve_gib;
// soft is go_cache_soft_pressure_free_percent of the volume (35% by default),
// never under hard.
func TestGoCachePressureLines(t *testing.T) {
	const vol = 1000 * GiB
	for _, tc := range []struct {
		name       string
		p          Policy
		capacity   uint64
		soft, hard uint64
	}{
		{"defaults on a 1000 GiB volume", Policy{HostReserveGiB: 20}, vol, 350 * GiB, 20 * GiB},
		{"explicit soft share", Policy{HostReserveGiB: 20, GoCacheSoftPressureFreePercent: 50}, vol, 500 * GiB, 20 * GiB},
		{"explicit GiB is the hard line", Policy{HostReserveGiB: 20, GoCachePressureFreeGiB: 100}, vol, 350 * GiB, 100 * GiB},
		{"an explicit hard line above the share raises soft", Policy{HostReserveGiB: 20, GoCachePressureFreeGiB: 400}, vol, 400 * GiB, 400 * GiB},
		{"host reserve on a small volume", Policy{HostReserveGiB: 60}, 100 * GiB, 60 * GiB, 60 * GiB},
		{"unknown capacity", Policy{HostReserveGiB: 60}, 0, 60 * GiB, 60 * GiB},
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
// protects, as it does under the hard line (below).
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

// With the disk nearly full a whole trim pass still keeps what a running
// build's lease protects, and says how much; with no build running it reaches
// inside the floor, down to the pressure floor.
func TestGoCacheTrimUnderDiskPressureKeepsTheLease(t *testing.T) {
	r, root, out := overFloorCache(t, ageOf(150*time.Minute))
	// Ten entries a shard used 5 minutes ago (inside the pressure floor),
	// on top of overFloorCache's 3h and 5h ones.
	for sh := 0; sh < 16; sh++ {
		for i := 0; i < 10; i++ {
			putEntry(t, root, fmt.Sprintf("%02x", sh), fmt.Sprintf("f%062x%d-a", sh*1000+i, i%10), 100, 5*time.Minute)
		}
	}
	// And ten used 30 minutes ago: inside cmd/go's restamp hour.
	for sh := 0; sh < 16; sh++ {
		for i := 0; i < 10; i++ {
			putEntry(t, root, fmt.Sprintf("%02x", sh), fmt.Sprintf("e%062x%d-a", sh*1000+i, i%10), 100, 30*time.Minute)
		}
	}
	pressureDisk(t, 1)
	_ = r.SharedGoCache(true)
	// overFloorCache's 3h entries are inside the 150m build's lease.
	if got := countEntries(root); got != 16*20+16*20 {
		t.Fatalf("%d entries left, want the %d inside the lease\n%s", got, 16*20+16*20, out)
	}
	if !strings.Contains(out.String(), "GiB that running Go builds may hold") {
		t.Fatalf("the pass does not say what it left for the running build:\n%s", out)
	}
	r.LiveToolchainAges = ageOf()
	_ = r.SharedGoCache(true)
	if got := countEntries(root); got != 16*20 {
		t.Fatalf("%d entries left, want only the %d used inside the pressure floor\n%s", got, 16*20, out)
	}
}

// The pressure floor is never inside cmd/go's restamp hour: an entry younger
// than that may be read this minute by every running build (the standard
// library's export data and vet facts), so no trim may take it, the hard line
// included.
func TestGoCachePressureFloorIsNeverInsideTheRestampHour(t *testing.T) {
	if gocache.PressureFloor < gocache.MinFloor {
		t.Fatalf("pressure floor %s is inside the minimum floor %s (cmd/go's 1h restamp interval plus margin)", gocache.PressureFloor, gocache.MinFloor)
	}
	now := pressureNow
	sample := pressureSample(now, 5*time.Hour, 3*time.Hour, 70*time.Minute, 50*time.Minute, 30*time.Minute, 20*time.Minute)
	pressureDisk(t, 1)
	cut, _, hard, ok := Runner{Policy: Policy{GoCachePressureFreeGiB: 4}}.goCachePressureCutoff("/c", sample, 1, now, 0, sample.bytes, time.Time{})
	if !ok || !hard {
		t.Fatalf("no hard pressure 1 byte free: ok=%v hard=%v", ok, hard)
	}
	if got := now.Sub(cut); got < time.Hour {
		t.Fatalf("hard-pressure cutoff %s ago: it takes entries cmd/go has not restamped yet, which running builds may be reading", got)
	}
}

// The default hard line is the host reserve, not twice it: the box of
// 2026-12-17/18 (878 GiB, host_reserve_gib 60) sat at 115 GiB free for 12
// hours under the old 120 GiB line, and every pass took the entries of the
// builds running then. At that free space it is under the soft line only, so
// a running build's lease holds.
func TestGoCacheDefaultHardLineIsTheHostReserve(t *testing.T) {
	now := pressureNow
	sample := pressureSample(now, 5*time.Hour, 4*time.Hour, 3*time.Hour, 2*time.Hour, 90*time.Minute, 70*time.Minute)
	r := Runner{Policy: Policy{HostReserveGiB: 60, GoCacheSoftPressureFreePercent: 40}}
	lease := now.Add(-45*time.Minute - liveBuildMargin) // a `go test ./...` 45 minutes in
	pressureVolume(t, 878*GiB, 115*GiB)
	cut, why, hard, ok := r.goCachePressureCutoff("/c", sample, 1, now, 0, sample.bytes, lease)
	if !ok || hard || !strings.Contains(why, "soft line") {
		t.Fatalf("115 GiB free with a 60 GiB reserve: want soft pressure only, got ok=%v hard=%v %q", ok, hard, why)
	}
	if cut.After(lease) {
		t.Fatalf("cutoff %s ago passes the running build's lease %s ago", now.Sub(cut), now.Sub(lease))
	}
	// Under the reserve itself the disk is nearly full: the hard line.
	pressureVolume(t, 878*GiB, 60*GiB-1)
	if _, _, hard, ok := r.goCachePressureCutoff("/c", sample, 1, now, 0, sample.bytes, lease); !ok || !hard {
		t.Fatalf("under the 60 GiB reserve: want hard pressure, got ok=%v hard=%v", ok, hard)
	}
}
