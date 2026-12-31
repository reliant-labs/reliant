package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/pkg/gocache"
)

// Go-toolchain cache layer: the shared build cache and the golangci-lint cache.
// The module cache is Go's alone: it is shared by every worktree (keyed by
// module version, not path), so it grows slowly, and a half-removed module
// breaks builds in flight.
//
// Why age-based trim and not `go clean -cache`: without -trimpath Go keys every
// main-module package by its absolute directory, so each worktree gets its own
// full copy of the cache. Go's built-in trim (entries unused for 5 days) cannot
// keep up. Wiping the cache under running builds produces
// `link: cannot open file …/go-build/…-d`. Trimming by mtime is safe while
// builds run because Go bumps an entry's mtime on use whenever it is more than
// an hour stale: an entry older than X has been unused for at least X-1h, so
// with a floor of 2h a live build never loses an entry it is using.
//
// The floor binds BOTH rules. The age rule (go_cache_unused) stops at
// goCacheFloor; the size rule (go_cache_gib: least recently used first, down
// to goCacheLowWater of the budget) stops there too unless the entries older
// than it cannot meet the budget, and then at goCacheMinFloor, whatever the
// budget pressure. That is cmd/go's own
// contract (cmd/go/internal/cache): markUsed restamps an entry only when its
// mtime is more than mtimeInterval (1h) stale, and Go's trim deletes only past
// trimLimit (5 days). So an mtime younger than 1h says nothing about use, and
// only an entry older than 1h+D is certainly idle for D.
//
// A size rule that reached inside the floor (#1191, 2026-10-22: down to a 20m
// go_cache_min_age) broke running builds all day: an entry a build has already
// resolved but not yet consumed — export data a vet or lint run will open, an
// archive waiting for the link — vanished under it, and the build failed with
// `could not import … could not load export data: open …/go-build/…-d: no such
// file or directory`, three merge gates on 2026-10-23 alone. Never again: a
// cache over budget with nothing older than the floor left keeps its young
// entries and says so (BudgetUnreachableError, recorded in GCResult.OverBudget).
// The remedy is a slower fill — usually builds that lost -trimpath — or a
// larger go_cache_gib, never a trim under a live build.
//
// The floor is that guarantee for a build younger than about an hour. A gate
// that runs longer (`go test -race` across a repo: 40-70 minutes; a lint after
// a queue wait) can hold an entry that is by then past the floor, so the
// cutoff is additionally held back to the start of the oldest running Go
// toolchain process minus cmd/go's hour (gocache_livebuild.go): a lease taken
// from the processes themselves, covering a build (up to goCacheLongestBuild)
// for as long as it runs and nothing after.
//
// trim.txt and README are top-level files, which the trim never touches;
// cmd/go's own trim is independent of this one.

// goCacheFloor is the youngest entry the AGE rule ever deletes, and the
// youngest the size rule deletes while older entries can still bring the
// cache under its budget: cmd/go's mtimeInterval (1h) plus an hour of margin.
// It is not a knob: it is gocache.Floor, the one copy the Reliant daemon's
// floor audit reads too.
const goCacheFloor = gocache.Floor

// goCacheMinFloor is the youngest entry the trim may ever delete, under any
// rule and any budget pressure: cmd/go's mtimeInterval (1h) plus the live
// build margin's 5 minutes. The size rule reaches past goCacheFloor toward it
// only when everything older is not enough to meet the budget, so the window
// the trim cannot touch follows the fill rate: at a few GiB an hour it stays
// at 2h, at 50 GiB/h (2026-10-30: a 40 GiB budget, 100-120 GiB inside a flat
// 2h floor, a 629 GiB disk at 96%) it shrinks to 65 minutes.
//
// Why that is safe (gocache_livebuild.go has the argument): an entry a process
// looked up at or after its start S has an mtime of at least S-1h, so for a
// build the process table shows, the live-build bound holds the cutoff back
// to before its start. A process that starts after the shard is read
// restamps any entry more than an hour stale on lookup, and every entry is
// re-statted just before it is unlinked (streamTrimGoCache). A trim that runs
// in a PID namespace of its own (a sandboxed command) cannot see the builds
// outside it, so it assumes one goCacheLongLived old (pidNamespaceIsPartial)
// rather than none. What it does not cover is a build hidden from a trim in
// the initial namespace (none can be), or a tool that is not in
// goToolchainProcs or forgeLoaders.
const goCacheMinFloor = gocache.MinFloor

// goCacheWorkers bounds how many shards are read and trimmed at once. The
// unlinks themselves are paced by the pass's deletion governor (deletes.go),
// so more workers only means more directory reads in flight — each a burst of
// lookups that a network or virtiofs filesystem has to serve.
const goCacheWorkers = 4

var goCacheEntryName = regexp.MustCompile(`^[0-9a-f]{64}-[ad]$`)

type goCacheEntry struct {
	sub   string
	name  string
	size  int64
	mtime time.Time
	// dir marks an executable entry: cmd/go caches the output of `go run` and
	// `go tool` as a directory holding the one binary. Those are the largest
	// entries in the cache (270 MB for a CLI) and the size accounting and the
	// trim must see them like any other.
	dir bool
}

func (e goCacheEntry) path(root string) string { return filepath.Join(root, e.sub, e.name) }

// errUsedSinceChosen keeps an entry a build used after the trim chose it.
var errUsedSinceChosen = errors.New("go cache entry used since the trim chose it")

// remove deletes the entry through the pass governor, unless its mtime, read
// once the unlink is granted, is no longer older than cutoff
// (errUsedSinceChosen): cmd/go restamps an entry it looks up, and the pacing
// wait between choosing an entry and unlinking it is long enough for a build
// to look it up and then fail on the missing file (deleter.unlinkIf).
func (e goCacheEntry) remove(ctx context.Context, del deleter, root string, cutoff time.Time) error {
	if e.dir {
		return del.removeTree(ctx, e.path(root))
	}
	path := e.path(root)
	return del.unlinkIf(ctx, path, func() error {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		if !info.ModTime().Before(cutoff) {
			return errUsedSinceChosen
		}
		return nil
	})
}

// GoCaches trims every Go-toolchain cache. Dry-run unless apply is set.
// Layers run independently; one failure does not stop the rest.
//
// The shared build cache is the layer that matters most and it grows ~40 GB/h
// under agent load, so it runs FIRST and each step gets a guaranteed slice of
// what remains: a slow step cannot starve the next. A step cut off by its
// slice has still reclaimed what it covered (see trimGoBuildCache); that is a
// partial success, never a failure. Only real errors are returned.
//
// The delete budget is shared the same way: each step may spend a share of
// what the steps before it left (deletes.go), so the shared cache cannot spend
// the whole pass on itself. A step that reaches its share stops and is
// reported as cut off; a back-off ends every step after it.
//
// Every other Go build cache — the policy's go_caches and the pass's
// ExtraGoCacheRoots — is a step of its own after the shared one, trimmed by
// the same rules to its own go_cache_gib budget. Each build cache is weighted
// alike, so N caches split the build caches' share of the time and the
// deletes evenly; with none, the shared cache keeps the 60% of the time and
// 75% of the deletes it always had.
func (r Runner) GoCaches(apply bool) error {
	parent := r.hostCtx()
	budget := r.deletes()
	var failures []error
	type step struct {
		name string
		// timeWeight and deleteWeight are this step's share of the time and
		// the delete budget the steps before it left, against the steps
		// still to run.
		timeWeight, deleteWeight float64
		run                      func(Runner, bool) error
	}
	const buildTime, buildDeletes, lintTime, lintDeletes = 1.5, 3, 1, 1
	steps := []step{{"shared build cache", buildTime, buildDeletes, Runner.SharedGoCache}}
	for _, root := range r.extraGoCacheRoots() {
		label := "go build cache " + root
		steps = append(steps, step{label, buildTime, buildDeletes, func(r Runner, apply bool) error {
			return r.trimGoBuildCache(label, root, r.Policy.GoCacheGiB, apply)
		}})
	}
	steps = append(steps, step{"golangci-lint cache", lintTime, lintDeletes, Runner.GolangciLintCache})
	for i, step := range steps {
		var timeLeft, deletesLeft float64
		for _, s := range steps[i:] {
			timeLeft += s.timeWeight
			deletesLeft += s.deleteWeight
		}
		// A step the slice left no time for is recorded as cut off, never
		// dropped: a record that omits it reads as a step that finished.
		if err := parent.Err(); err != nil {
			failures = append(failures, layerErr("go caches: "+step.name, &CutOffError{Err: err}))
			continue
		}
		if err := budget.backedOff(); err != nil {
			failures = append(failures, layerErr("go caches: "+step.name, err))
			continue
		}
		ctx, cancel := sliceContext(parent, step.timeWeight/timeLeft)
		sub := r
		sub.Ctx = ctx
		sub.governor = budget.share(step.deleteWeight / deletesLeft)
		err := step.run(sub, apply)
		cancel()
		// A step that ended on its deadline did what it reached and resumes
		// next pass: a cut-off, which the record keeps apart from a failure.
		// It used to be dropped here, so a trim stopped by its time slice
		// under load recorded a clean pass while past-floor entries piled up.
		if err != nil && onlyContextErrors(err) {
			err = &CutOffError{Err: err}
		}
		if err != nil {
			failures = append(failures, layerErr("go caches: "+step.name, err))
		}
	}
	return errors.Join(failures...)
}

// extraGoCacheRoots is every Go build cache the pass trims beyond the shared
// one: the policy's go_caches, then the pass's ExtraGoCacheRoots, each once,
// and never the shared cache or the golangci-lint cache a second time.
// Relative paths are dropped: a cache named relative to whatever directory
// the pass runs in is not a machine's cache.
func (r Runner) extraGoCacheRoots() []string {
	seen := map[string]bool{}
	for _, own := range []string{r.GoCacheRoot, r.GolangciCacheRoot} {
		if own != "" {
			seen[canonicalCacheRoot(own)] = true
		}
	}
	if r.GoCacheRoot == "" && !testing.Testing() {
		if shared, err := r.goEnv(r.hostCtx()); err == nil {
			seen[canonicalCacheRoot(shared)] = true
		}
	}
	var out []string
	for _, root := range append(append([]string(nil), r.Policy.GoCaches...), r.ExtraGoCacheRoots...) {
		if root == "" || !filepath.IsAbs(root) {
			continue
		}
		c := canonicalCacheRoot(root)
		if seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, filepath.Clean(root))
	}
	return out
}

// canonicalCacheRoot is root with symlinks resolved, so one cache reached by
// two names is trimmed once. A root that cannot be resolved is compared as
// written.
func canonicalCacheRoot(root string) string {
	if c, err := filepath.EvalSymlinks(root); err == nil {
		return c
	}
	return filepath.Clean(root)
}

// sliceContext bounds a step to frac of the time its parent has left. A parent
// without a deadline is passed through.
func sliceContext(parent context.Context, frac float64) (context.Context, context.CancelFunc) {
	deadline, ok := parent.Deadline()
	if !ok || frac >= 1 {
		return context.WithCancel(parent)
	}
	return context.WithTimeout(parent, time.Duration(float64(time.Until(deadline))*frac))
}

func refuseUnderTest(field string) error {
	return fmt.Errorf("storage.Runner.%s is unset under test: set it to a t.TempDir() "+
		"(an unset root would trim the developer's real Go cache)", field)
}

// goEnv resolves the shared GOCACHE.
func (r Runner) goEnv(ctx context.Context) (string, error) {
	if r.GoCacheRoot != "" {
		return r.GoCacheRoot, nil
	}
	if testing.Testing() {
		return "", refuseUnderTest("GoCacheRoot")
	}
	out, err := r.command(ctx, "go", "env", "GOCACHE")
	if err != nil {
		return "", fmt.Errorf("go env: %w", err)
	}
	gocache := strings.TrimSpace(string(out))
	if gocache == "" || strings.Contains(gocache, "\n") {
		return "", fmt.Errorf("unexpected `go env` output %q", out)
	}
	return gocache, nil
}

// SharedGoCache trims the shared `go env GOCACHE`.
func (r Runner) SharedGoCache(apply bool) error {
	root := r.GoCacheRoot
	if root == "" {
		var err error
		if root, err = r.goEnv(r.hostCtx()); err != nil {
			r.print("skip shared go build cache (%v)\n", err)
			// No Go toolchain at all: there is no shared cache to trim. Any
			// other failure to locate it is a failure, never a clean pass —
			// it is the one cache that fills the disk.
			if testing.Testing() || errors.Is(err, exec.ErrNotFound) {
				return nil
			}
			return fmt.Errorf("locate the shared Go build cache: %w", err)
		}
	}
	return r.trimGoBuildCache("shared go build cache", root, r.Policy.GoCacheGiB, apply)
}

// GolangciLintCache trims golangci-lint's fork of the Go cache format.
func (r Runner) GolangciLintCache(apply bool) error {
	root := r.GolangciCacheRoot
	if root == "" {
		if testing.Testing() {
			r.print("skip golangci-lint cache (%v)\n", refuseUnderTest("GolangciCacheRoot"))
			return nil
		}
		if env := os.Getenv("GOLANGCI_LINT_CACHE"); env != "" {
			root = env
		} else if dir, err := os.UserCacheDir(); err == nil {
			root = filepath.Join(dir, "golangci-lint")
		} else {
			return nil
		}
	}
	// Its own budget, not go_cache_gib: shared with the build cache, a lint
	// cache can never reach the build cache's tens of GiB, so it was trimmed
	// by age alone, and a machine that lints all day keeps every entry young.
	return r.trimGoBuildCache("golangci-lint cache", root, r.Policy.GolangciCacheGiB, apply)
}

// hasCacheSentinel reports whether root's README is a Go-style cache marker.
func hasCacheSentinel(root string) bool { return gocache.IsCache(root) }

const (
	goCacheShards     = 256
	goCacheSampleSize = 16
)

// goCachePass is what one trim pass did. It is reported, never an error: a pass
// cut off by its deadline that freed space is a partial success.
type goCachePass struct {
	shardsTotal, shardsCovered int
	removed                    int
	freed                      uint64
	finished                   bool
	samples                    []string
	// stop is why the pass ended early, when it was not its deadline: the
	// delete cap (a CutOffError) or a back-off (a BackedOffError).
	stop error
	// unremovable counts the entries the trim selected and could not remove
	// for a reason other than their being gone already, and unremovableErr
	// is the first such error: a cache this user may read but not write.
	unremovable    int
	unremovableErr error
}

type goCacheSample struct {
	bytes   uint64
	shards  int
	entries []goCacheEntry // sampled entries older than the pressure floor, oldest first
	// minFloor is now minus goCacheMinFloor: the entries before it are the
	// ones a trim may take without disk pressure.
	minFloor time.Time
	err      error // filesystem distress that stopped the sample
}

// goCacheShardList returns the cache's shard directories, sorted.
func goCacheShardList(root string) ([]string, error) {
	subs, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var shards []string
	for _, sub := range subs {
		if sub.IsDir() && len(sub.Name()) == 2 { // README, trim.txt and the rest are never touched
			shards = append(shards, sub.Name())
		}
	}
	sort.Strings(shards)
	return shards, nil
}

// readGoCacheShard lists one shard's entries. Only stats; never opens a file.
// An unreadable shard or entry is skipped, except that filesystem distress is
// returned: the caller must stop, not carry on to the next shard.
func readGoCacheShard(root, shard string) ([]goCacheEntry, error) {
	dir := filepath.Join(root, shard)
	files, err := os.ReadDir(dir)
	if err != nil {
		if fsDistress(err) {
			return nil, err
		}
		return nil, nil
	}
	out := make([]goCacheEntry, 0, len(files))
	for _, f := range files {
		if !goCacheEntryName.MatchString(f.Name()) {
			continue
		}
		info, err := f.Info()
		if err != nil {
			if fsDistress(err) {
				return out, err
			}
			continue
		}
		switch {
		case info.Mode().IsRegular():
			out = append(out, goCacheEntry{sub: shard, name: f.Name(), size: entryDiskBytes(info), mtime: info.ModTime()})
		case info.IsDir() && strings.HasSuffix(f.Name(), "-d"):
			size, err := goCacheDirSize(filepath.Join(dir, f.Name()))
			if err != nil {
				if fsDistress(err) {
					return out, err
				}
				continue // removed since the listing
			}
			out = append(out, goCacheEntry{sub: shard, name: f.Name(), size: size, mtime: info.ModTime(), dir: true})
		}
	}
	return out, nil
}

// goCacheDirSize is the bytes of the regular files directly inside an
// executable entry.
func goCacheDirSize(path string) (int64, error) {
	files, err := os.ReadDir(path)
	if err != nil {
		return 0, err
	}
	var n int64
	for _, f := range files {
		if info, err := f.Info(); err == nil && info.Mode().IsRegular() {
			n += entryDiskBytes(info)
		}
	}
	return n, nil
}

// entryDiskBytes is what a cache entry costs the disk, which is what a budget
// bounds: its allocated blocks, not its length. The two part ways on exactly
// the caches this layer trims: a golangci-lint cache entry is a few hundred
// bytes in a 4 KiB block, so one measured 0.9 GB by length held 10.8 GiB of
// disk, and its 40 GiB budget never applied (2026-10-26). A var only so the
// package's arithmetic tests can size entries by length (TestMain).
var entryDiskBytes = allocatedBytes

// sampleGoCache reads a bounded, evenly spaced subset of shards (starting at
// offset so successive passes sample different ones). Entry hashes are uniform,
// so a shard is a fair 1/256 slice of both size and age distribution.
func sampleGoCache(ctx context.Context, root string, shards []string, offset int, now time.Time) goCacheSample {
	n := goCacheSampleSize
	if n > len(shards) {
		n = len(shards)
	}
	out := goCacheSample{minFloor: now.Add(-goCacheMinFloor)}
	// Every entry past the pressure floor: the disk-pressure cutoff
	// (goCachePressureCutoff) reaches that far; every other rule stops at
	// minFloor.
	floor := now.Add(-gocache.PressureFloor)
	for i := 0; i < n && ctx.Err() == nil; i++ {
		shard := shards[(offset+i*len(shards)/n)%len(shards)]
		entries, err := readGoCacheShard(root, shard)
		if err != nil {
			out.err = err
			break
		}
		out.shards++
		for _, e := range entries {
			out.bytes += uint64(e.size)
			if e.mtime.Before(floor) {
				out.entries = append(out.entries, e)
			}
		}
	}
	sort.Slice(out.entries, func(i, j int) bool { return out.entries[i].mtime.Before(out.entries[j].mtime) })
	return out
}

// goCacheLowWater is the share of the budget an over-budget pass trims to. The
// slack is what keeps the next pass from trimming a handful of entries every
// time, and absorbs the sample's error in the size estimate.
const goCacheLowWater = gocache.LowWater

// goCacheCutoff picks the mtime below which entries are deleted: the older of
// "unused longer than the age rule" and "what must go to reach the low-water
// mark", whichever deletes more. The age rule never reaches inside
// goCacheFloor; the size rule reaches inside it only as far as the budget
// needs, and NEVER inside goCacheMinFloor. No global sort and no complete scan: the budget cutoff is read
// off the sample's mtime distribution scaled to the whole cache, so it takes
// the oldest entries first.
func goCacheCutoff(sample goCacheSample, nShards int, now time.Time, unused time.Duration, budget uint64) (cutoff time.Time, estTotal uint64) {
	floorCut := now.Add(-goCacheFloor)
	cutoff = now.Add(-unused)
	if cutoff.After(floorCut) {
		cutoff = floorCut
	}
	if sample.shards == 0 {
		return cutoff, 0
	}
	scale := float64(nShards) / float64(sample.shards)
	estTotal = uint64(float64(sample.bytes) * scale)
	if estTotal <= budget {
		return cutoff, estTotal
	}
	need := float64(estTotal-uint64(float64(budget)*goCacheLowWater)) / scale // bytes to drop from the sample
	var acc float64
	minCut := now.Add(-goCacheMinFloor)
	budgetCut := minCut // the sample cannot cover the excess: take everything past the minimum floor
	for _, e := range sample.entries {
		acc += float64(e.size)
		if acc >= need {
			budgetCut = e.mtime.Add(time.Second) // include this entry itself
			break
		}
	}
	if budgetCut.After(minCut) {
		budgetCut = minCut
	}
	if budgetCut.After(cutoff) {
		cutoff = budgetCut
	}
	return cutoff, estTotal
}

// goCacheNeed estimates how many entries are last used before cutoff across
// the whole cache: the sample's count scaled to every shard. The sample's
// entries are those past the pressure floor, which every cutoff is.
func goCacheNeed(sample goCacheSample, nShards int, cutoff time.Time) int {
	if sample.shards == 0 {
		return 0
	}
	n := 0
	for _, e := range sample.entries {
		if e.mtime.Before(cutoff) {
			n++
		}
	}
	return int(float64(n) * float64(nShards) / float64(sample.shards))
}

// defaultGoCacheVolumePercent is GoCacheVolumePercent's default.
const defaultGoCacheVolumePercent = gocache.DefaultVolumePercent

// goCacheDiskSpace is DiskSpace; tests replace it.
var goCacheDiskSpace = DiskSpace

// goCacheBudget is the size the shared build cache at root is trimmed to:
// go_cache_gib, capped at go_cache_volume_percent of the volume it lives on. A
// volume that cannot be read leaves go_cache_gib alone.
func (r Runner) goCacheBudget(root string) uint64 { return r.budgetFor(r.Policy.GoCacheGiB, root) }

// budgetFor is gibs GiB, capped at go_cache_volume_percent of root's volume.
// The rule is gocache.Policy.Budget's.
func (r Runner) budgetFor(gibs uint64, root string) uint64 {
	if gibs == 0 {
		return 0
	}
	p := gocache.Policy{BudgetGiB: gibs, VolumePercent: r.Policy.GoCacheVolumePercent}
	var capacity uint64
	if p.VolumePercent < 100 {
		if disk, err := goCacheDiskSpace(root); err == nil {
			capacity = disk.Capacity
		}
	}
	return p.Budget(capacity)
}

// cursorFile persists, per cache, the shard the next pass starts at.
func (r Runner) goCacheCursorPath() string {
	if r.PolicyPath == "" || guardMachinePolicy(r.PolicyPath) != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(r.PolicyPath), "go-cache-cursor.json")
}

func (r Runner) loadGoCacheCursor(label string) int {
	path := r.goCacheCursorPath()
	if path == "" {
		return int(time.Now().Unix()/3600) * 37 // no persistence: rotate by the hour
	}
	var m map[string]int
	if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &m) == nil {
		return m[label]
	}
	return 0
}

func (r Runner) saveGoCacheCursor(label string, next int) {
	path := r.goCacheCursorPath()
	if path == "" {
		return
	}
	m := map[string]int{}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	m[label] = next
	b, _ := json.Marshal(m)
	tmp := path + ".tmp"
	if atomicfile.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}

// trimGoBuildCache trims one Go-format cache at root to budgetGiB (capped at
// go_cache_volume_percent of its volume) and the go_cache_unused age rule.
func (r Runner) trimGoBuildCache(label, root string, budgetGiB uint64, apply bool) error {
	if _, err := os.Stat(root); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil // absent: nothing to trim
		}
		// One this pass cannot reach (another user's cache under a 0700
		// parent) is never reported as trimmed: a declared cache that
		// silently stays untrimmed is how one grows to hundreds of GiB.
		r.print("%s %s: cannot read it (%v); not trimmed\n", label, root, err)
		return fmt.Errorf("%s %s: %w", label, root, err)
	}
	if !hasCacheSentinel(root) {
		r.print("skip %s %s: no cache README, not recognised as a Go cache\n", label, root)
		return nil
	}
	unused, err := time.ParseDuration(r.Policy.GoCacheUnused)
	if err != nil {
		return fmt.Errorf("go_cache_unused: %w", err)
	}
	shards, err := goCacheShardList(root)
	if err != nil {
		return err
	}
	if len(shards) == 0 {
		return nil
	}
	ctx := r.hostCtx()
	del := r.deletes()
	now := time.Now()
	start := r.loadGoCacheCursor(label) % len(shards)
	sample := sampleGoCache(ctx, root, shards, start, now)
	if sample.err != nil {
		err := del.observe(root, sample.err)
		r.print("%s %s: %v\n", label, root, err)
		return err
	}
	budget := r.budgetFor(budgetGiB, root)
	cutoff, estTotal := goCacheCutoff(sample, len(shards), now, unused, budget)
	heldBack := ""
	var liveBuild time.Duration
	var lease time.Time
	if bound, oldest, ok := r.liveBuildBound(ctx, now); ok {
		lease = bound
		if bound.Before(cutoff) {
			cutoff, liveBuild = bound, oldest
			heldBack = fmt.Sprintf("; held back by a running Go build %s old (anything it resolved has a last-use time after its start minus %s)", oldest.Round(time.Second), liveBuildMargin)
		}
	}
	pressure, hardPressure := "", false
	if pc, why, hard, ok := r.goCachePressureCutoff(root, sample, len(shards), now, budget, estTotal, lease); ok && pc.After(cutoff) {
		cutoff, pressure, hardPressure = pc, why, hard
	}
	// What the lease alone keeps, so a disk that stays full is explained.
	leased := ""
	if !lease.IsZero() && cutoff.Equal(lease) {
		if kept := goCacheProtectedByBuild(sample, len(shards), cutoff); kept > 0 {
			leased = fmt.Sprintf("; leaving ~%.1f GiB that running Go builds may hold", float64(kept)/float64(GiB))
		}
	}
	overBudget := ""
	if estTotal > budget {
		// Over its size budget: the per-pass cap must not stop the trim short
		// of the budget, or a cache that grows faster than one capped pass
		// can trim never converges. Allow what the sample says it takes, with
		// a margin; pacing, back-off and the time slice still apply.
		need := goCacheNeed(sample, len(shards), cutoff)
		del = del.allowOver(need + need/10 + deleteBatch)
		overBudget = fmt.Sprintf("; over budget, per-pass cap lifted for ~%d entries", need)
	}

	pass := streamTrimGoCacheKeeping(ctx, root, shards, start, cutoff, apply, del, runningCacheExecutables(root))
	if apply {
		r.saveGoCacheCursor(label, (start+pass.shardsCovered)%len(shards))
	}

	r.print("%s %s: ~%.1f GiB estimated (budget %.1f GiB, trimmed to %.1f GiB when over); deleting entries last used before %s (age rule %s, floor %s, down to %s only to meet the budget, and the start of any running Go build)%s\n",
		label, root, float64(estTotal)/float64(GiB), float64(budget)/float64(GiB), float64(budget)*goCacheLowWater/float64(GiB), cutoff.Format(time.RFC3339), unused, goCacheFloor, goCacheMinFloor, heldBack+pressure+leased+overBudget)
	for _, p := range pass.samples {
		r.print("  %s %s\n", verb(apply), p)
	}
	status := "finished"
	if !pass.finished {
		why := "cut off"
		var backoff *BackedOffError
		switch {
		case errors.As(pass.stop, &backoff):
			why = "BACKED OFF on filesystem distress"
		case errors.Is(pass.stop, errDeleteCap):
			why = "stopped at this pass's delete cap"
		}
		status = fmt.Sprintf("%s after %d/%d shards; next pass resumes at shard %02x", why, pass.shardsCovered, pass.shardsTotal, shards[(start+pass.shardsCovered)%len(shards)])
	}
	r.print("%s: %s %d entries, %.1f GiB (%s)\n", label, map[bool]string{true: "removed", false: "would remove"}[apply], pass.removed, float64(pass.freed)/float64(GiB), status)
	young, protectedFor := goCacheUntouched(sample, len(shards), now, cutoff, pressure != "", liveBuild > 0)
	if r.OnGoCacheTrim != nil {
		r.OnGoCacheTrim(GoCacheTrim{
			Cache: label, Root: root, Applied: apply,
			EstimatedBytes: estTotal, BudgetBytes: budget, YoungBytes: young,
			Cutoff: cutoff, Removed: pass.removed, FreedBytes: pass.freed,
			ShardsCovered: pass.shardsCovered, ShardsTotal: pass.shardsTotal, Finished: pass.finished,
			OldestLiveBuild: liveBuild, Pressure: pressure != "", HardPressure: hardPressure,
		})
	}
	// A walk the deadline stopped is a cut-off. streamTrimGoCache records
	// only the stops it causes itself (cap, back-off), so without this a trim
	// that ran out of time returned nil and its pass recorded a clean finish.
	if !pass.finished && pass.stop == nil {
		if err := ctx.Err(); err != nil {
			pass.stop = &CutOffError{Err: fmt.Errorf("stopped after %d/%d shards: %w", pass.shardsCovered, pass.shardsTotal, err)}
		}
	}
	if pass.unremovable > 0 {
		err := fmt.Errorf("%s %s: %d selected entries could not be removed (first: %w)", label, root, pass.unremovable, pass.unremovableErr)
		r.print("WARNING %v\n", err)
		pass.stop = errors.Join(pass.stop, err)
	}
	if young > budget {
		unreachable := &BudgetUnreachableError{Cache: label, Estimated: estTotal, Budget: budget, Young: young, Floor: protectedFor}
		unreachable.Trimpath, unreachable.TrimpathKnown = goFlagsTrimpath(ctx)
		r.print("WARNING %v\n", unreachable)
		return errors.Join(pass.stop, unreachable)
	}
	return pass.stop
}

// goCacheUntouched is the estimated bytes the pass could not touch and the
// window they were used in: the minimum floor's share; with a live build,
// also what lies between the floor and its bound; under disk pressure, what
// was used after the cutoff, which then lies inside the floor.
func goCacheUntouched(sample goCacheSample, nShards int, now, cutoff time.Time, pressure, liveBuild bool) (uint64, time.Duration) {
	switch {
	case pressure:
		return goCacheBytesSince(sample, nShards, cutoff), now.Sub(cutoff)
	case liveBuild:
		return goCacheYoungBytes(sample, nShards) + goCacheProtectedByBuild(sample, nShards, cutoff), max(goCacheMinFloor, now.Sub(cutoff))
	}
	return goCacheYoungBytes(sample, nShards), goCacheMinFloor
}

// goCacheYoungBytes estimates the bytes of the whole cache last used inside the
// minimum floor — the part no pass may delete without disk pressure.
func goCacheYoungBytes(sample goCacheSample, nShards int) uint64 {
	return goCacheBytesSince(sample, nShards, sample.minFloor)
}

// goCacheBytesSince estimates the bytes of the whole cache last used at or
// after since, which is no later than the pressure floor: the sample's
// entries are every entry past it, so the rest of its bytes are the younger
// ones.
func goCacheBytesSince(sample goCacheSample, nShards int, since time.Time) uint64 {
	if sample.shards == 0 {
		return 0
	}
	var old uint64
	for _, e := range sample.entries {
		if e.mtime.Before(since) {
			old += uint64(e.size)
		}
	}
	if old >= sample.bytes {
		return 0
	}
	return uint64(float64(sample.bytes-old) * float64(nShards) / float64(sample.shards))
}

// GoCacheTrim is what one trim of one Go-format build cache measured and did.
// It is recorded in the pass's GCResult (GoCaches), so whoever schedules the
// pass can see the cache's size, the part no trim may touch, and whether the
// walk covered every shard, without parsing human output.
type GoCacheTrim struct {
	// Cache names the cache ("shared go build cache"); Root is its directory.
	Cache string `json:"cache"`
	Root  string `json:"root"`
	// Applied is false for a dry run, which removes nothing.
	Applied bool `json:"applied"`
	// EstimatedBytes is the cache's estimated size before the trim,
	// BudgetBytes its size budget, and YoungBytes the estimated bytes last
	// used inside the safety floor, which no trim deletes.
	EstimatedBytes uint64 `json:"estimated_bytes"`
	BudgetBytes    uint64 `json:"budget_bytes"`
	YoungBytes     uint64 `json:"young_bytes"`
	// Cutoff is the last-use time below which entries were removed.
	Cutoff time.Time `json:"cutoff"`
	// Removed and FreedBytes are what the trim removed (or, dry, would have).
	Removed    int    `json:"removed"`
	FreedBytes uint64 `json:"freed_bytes"`
	// ShardsCovered of ShardsTotal were walked to the end; Finished is true
	// when that is all of them. A trim that did not finish resumes at the
	// first uncovered shard next pass.
	ShardsCovered int  `json:"shards_covered"`
	ShardsTotal   int  `json:"shards_total"`
	Finished      bool `json:"finished"`
	// OldestLiveBuild is the age of the oldest running Go build that held the
	// cutoff back past the floor (gocache_livebuild.go); zero when none did.
	OldestLiveBuild time.Duration `json:"oldest_live_build_ns,omitempty"`
	// Pressure is true when the volume's free space was under a pressure
	// line and the trim reached inside the safety floor
	// (goCachePressureCutoff), never past a live-build lease.
	Pressure bool `json:"pressure,omitempty"`
	// HardPressure is true when the free space was under the hard line
	// (go_cache_pressure_free_gib, or host_reserve_gib).
	HardPressure bool `json:"hard_pressure,omitempty"`
}

// goCachePressureDisk reads the free space the pressure lines are judged on;
// nil is DiskSpace (none under test). Tests set it.
var goCachePressureDisk func(string) (Disk, error)

// defaultGoCacheSoftPressureFreePercent is GoCacheSoftPressureFreePercent's
// default.
const defaultGoCacheSoftPressureFreePercent = gocache.DefaultSoftPressureFreePercent

// goCachePressureLines are the two pressure lines, in bytes, on a volume of
// capacity bytes. hard is go_cache_pressure_free_gib, or host_reserve_gib:
// the disk nearly full, the free space under which a heavy build is no
// longer admitted (CheckSpace). soft is go_cache_soft_pressure_free_percent
// of the volume (default 35%), never under hard. A capacity of zero
// (unknown) puts soft at hard.
//
// Why not twice host_reserve_gib (the default until 2026-12-18): a line above
// the admission reserve is one a busy box lives under, not one it passes on
// the way to full. An 878 GiB build box with a 60 GiB reserve sat 84-87% used,
// under its 120 GiB line, for 12 hours; each pass under it removed 12-35 GiB
// of entries the builds it was still admitting had resolved, failing them
// ("could not load export data … no such file or directory"), and the disk
// stayed where it was. Above the reserve the soft line trims, and never past a
// running build.
func (r Runner) goCachePressureLines(capacity uint64) (soft, hard uint64) {
	if r.Policy.GoCachePressureFreeGiB > 0 {
		hard = saturatingMul(r.Policy.GoCachePressureFreeGiB, GiB)
	} else {
		// A reserve of 0 turns admission off, not the pressure trim of a
		// disk nearly full: that keeps the default line.
		reserve := r.Policy.HostReserveGiB
		if reserve == 0 {
			reserve = DefaultPolicy().HostReserveGiB
		}
		hard = saturatingMul(reserve, GiB)
	}
	pct := r.Policy.GoCacheSoftPressureFreePercent
	if pct <= 0 || pct >= 100 {
		pct = defaultGoCacheSoftPressureFreePercent
	}
	return max(hard, capacity/100*uint64(pct)), hard
}

// goCachePressureCutoff is the cutoff a cache over its low-water mark is
// trimmed to when its volume is short of space, least recently used first,
// and only as much as brings the volume's free space back to a quarter above
// the line it is under, or the cache to its low-water mark, whichever is
// less. lease is the live-build bound (liveBuildBound), zero when no build
// runs.
//
//   - Under the soft line the trim reaches inside the 2h floor down to the
//     minimum floor (the size rule's own limit), and NEVER past lease: the
//     disk is filling but not full, so no running build may lose an entry.
//   - Under the hard line it does the same down to gocache.PressureFloor, for
//     enough to clear that line (hard is true), and NEVER past lease either.
//
// ok is false when there is no pressure: the volume cannot be read, is above
// both lines, or the cache is under its low-water mark (then something else
// fills the disk, and taking this cache's young entries would only fail
// builds).
//
// Why the hard line keeps to lease as well. Until 2026-12-22 it did not, so
// that a nearly full disk always got space back: an 878 GiB build box with
// 44.5 GiB free cut 65 minutes back while a 39-minute-old build ran, whose
// entries can be 104 minutes old. A build that loses one fails, and its rerun
// writes the entry again. A running build now holds the trim back for at most
// goCacheLongestBuild; meanwhile the machine's other reclaim classes free space,
// and the admission reserve refuses new heavy work.
func (r Runner) goCachePressureCutoff(root string, sample goCacheSample, nShards int, now time.Time, budget, estTotal uint64, lease time.Time) (cutoff time.Time, why string, hard, ok bool) {
	if sample.shards == 0 {
		return time.Time{}, "", false, false
	}
	read := goCachePressureDisk
	if read == nil {
		if testing.Testing() {
			// A test's temp volume says nothing about pressure: only a test
			// that sets goCachePressureDisk sees any.
			return time.Time{}, "", false, false
		}
		read = DiskSpace
	}
	disk, err := read(root)
	if err != nil || disk.Capacity == 0 {
		return time.Time{}, "", false, false
	}
	soft, hardLine := r.goCachePressureLines(disk.Capacity)
	line, floor := soft, goCacheMinFloor
	if disk.Available < hardLine {
		line, floor, hard = hardLine, gocache.PressureFloor, true
	}
	if line == 0 || disk.Available >= line {
		return time.Time{}, "", false, false
	}
	low := uint64(float64(budget) * goCacheLowWater)
	if estTotal <= low {
		return time.Time{}, "", false, false
	}
	// target >= line > disk.Available, so the deficit never underflows: the
	// addition saturates rather than wrapping for an absurdly large line.
	target := saturatingAdd(line, line/4)
	need := min(target-disk.Available, estTotal-low)
	scale := float64(nShards) / float64(sample.shards)
	floorCut := now.Add(-floor)
	cutoff = floorCut // the sample cannot cover the need: take everything past the floor
	var acc float64
	for _, e := range sample.entries {
		acc += float64(e.size) * scale
		if acc >= float64(need) {
			cutoff = e.mtime.Add(time.Second) // include this entry itself
			break
		}
	}
	if cutoff.After(floorCut) {
		cutoff = floorCut
	}
	held := ""
	if !lease.IsZero() && lease.Before(cutoff) {
		cutoff, held = lease, ", held back by a running Go build"
	}
	if hard {
		why = fmt.Sprintf("; DISK PRESSURE (hard line): %.1f GiB free under the %.1f GiB hard line (go_cache_pressure_free_gib, or host_reserve_gib), so entries used since %s are taken too, down to %s and never a running Go build's%s (~%.1f GiB)",
			float64(disk.Available)/float64(GiB), float64(line)/float64(GiB), cutoff.Format(time.RFC3339), floor, held, float64(need)/float64(GiB))
		return cutoff, why, true, true
	}
	why = fmt.Sprintf("; DISK PRESSURE (soft line): %.1f GiB free under the %.1f GiB soft line (go_cache_soft_pressure_free_percent of the volume), so entries used since %s are taken too, down to %s and never a running Go build's%s (~%.1f GiB)",
		float64(disk.Available)/float64(GiB), float64(line)/float64(GiB), cutoff.Format(time.RFC3339), floor, held, float64(need)/float64(GiB))
	return cutoff, why, false, true
}

// saturatingMul is a*b, or math.MaxUint64 when the product would overflow.
func saturatingMul(a, b uint64) uint64 {
	if a != 0 && b > math.MaxUint64/a {
		return math.MaxUint64
	}
	return a * b
}

// saturatingAdd is a+b, or math.MaxUint64 when the sum would overflow.
func saturatingAdd(a, b uint64) uint64 {
	if a > math.MaxUint64-b {
		return math.MaxUint64
	}
	return a + b
}

// goCacheProtectedByBuild estimates the bytes of the whole cache with a
// last-use time between the minimum floor and cutoff: past it, but held by a
// running build (gocache_livebuild.go). The sample's entries are those past
// the minimum floor.
func goCacheProtectedByBuild(sample goCacheSample, nShards int, cutoff time.Time) uint64 {
	if sample.shards == 0 {
		return 0
	}
	var n uint64
	for _, e := range sample.entries {
		if !e.mtime.Before(cutoff) && e.mtime.Before(sample.minFloor) {
			n += uint64(e.size)
		}
	}
	return uint64(float64(n) * float64(nShards) / float64(sample.shards))
}

// BudgetUnreachableError marks a cache no trim can bring under its size budget,
// because more than the budget was used inside the safety floor (Floor,
// goCacheMinFloor). Entries that young may belong to a running build — cmd/go
// restamps a used entry only once it is an hour stale — so they are never
// deleted, whatever the pressure: the pass removed everything older and the
// cache still sits at roughly Young. Only a slower fill, or a larger budget,
// fixes it.
//
// It is not a failure — NewGCResult records it apart, in OverBudget — but it is
// never silent either. Before it existed a 20 GiB budget held a 152 GiB cache
// on a machine filling at ~70 GiB/h, and every pass reported itself finished.
type BudgetUnreachableError struct {
	// Cache names the cache ("shared go build cache").
	Cache string
	// Estimated is the cache's estimated size, Budget its size budget, and
	// Young the estimated bytes last used inside Floor (the safety floor, or the
	// age of the oldest running build plus its margin when that is longer), in bytes.
	Estimated, Budget, Young uint64
	Floor                    time.Duration
	// Trimpath is whether the go command builds with -trimpath now
	// (goFlagsTrimpath), when that is known. Then the usual cause of a fast
	// fill is ruled out for builds from here on — not for the entries already
	// in the window, which builds from before the setting may have written —
	// and the message says both.
	Trimpath, TrimpathKnown bool
}

func (e *BudgetUnreachableError) Error() string {
	gib := func(b uint64) float64 { return float64(b) / float64(GiB) }
	cause := "A common cause is builds without -trimpath, which compile every " +
		"worktree's packages again: run `go env GOFLAGS` in a worktree (a go.mod toolchain line that switches to a " +
		"downloaded toolchain drops a -trimpath set in $GOROOT/go.env)"
	if e.TrimpathKnown && e.Trimpath {
		// GOFLAGS is read NOW, so it says nothing about the builds that
		// filled the window: a cache filled before -trimpath was set (go env
		// -w, a Taskfile, a forge upgrade) is still path-keyed copies.
		cause = "Builds now use -trimpath (`go env GOFLAGS`), but that covers only builds started since it was set: " +
			"entries written before it are path-keyed copies, one per worktree, until they age out. A fill that " +
			"continues with -trimpath on is real work: many distinct commits built at once (one per worktree), " +
			"`go run pkg@version` executables and test variants"
	}
	return fmt.Sprintf("%s is over its budget and no trim can reach it: ~%.1f GiB against %.1f GiB, of which ~%.1f GiB "+
		"was used in the last %s (~%.0f GiB/h). Entries that young may belong to a running build, so they are never "+
		"trimmed; raise go_cache_gib, or slow the fill. %s",
		e.Cache, gib(e.Estimated), gib(e.Budget), gib(e.Young), e.Floor, gib(e.Young)/e.Floor.Hours(), cause)
}

// streamTrimGoCache walks the shards in rotated order from start, deleting
// entries older than cutoff as it meets them, so every shard finished has
// already reclaimed its space when a deadline cuts the pass off. Shards are
// worked in parallel; shardsCovered counts the contiguous prefix completed, the
// only part the next pass may skip.
//
// Every unlink goes through del, which paces them, caps the pass and backs it
// off at the first sign of filesystem distress. Any of those stops every
// worker: a capped or backed-off pass does not read on to the next shard.
func streamTrimGoCache(ctx context.Context, root string, shards []string, start int, cutoff time.Time, apply bool, del deleter) goCachePass {
	return streamTrimGoCacheKeeping(ctx, root, shards, start, cutoff, apply, del, nil)
}

// streamTrimGoCacheKeeping is streamTrimGoCache that never removes an entry
// in keep (<xx>/<name>: runningCacheExecutables).
func streamTrimGoCacheKeeping(ctx context.Context, root string, shards []string, start int, cutoff time.Time, apply bool, del deleter, keep map[string]bool) goCachePass {
	n := len(shards)
	pass := goCachePass{shardsTotal: n}
	done := make([]bool, n)
	var mu sync.Mutex
	var next, removed, freed atomic.Int64
	var halted atomic.Bool
	halt := func(err error) {
		mu.Lock()
		if pass.stop == nil {
			pass.stop = err
		}
		mu.Unlock()
		halted.Store(true)
	}
	// remove deletes one entry: ok when it is gone, stop when the error ends
	// the pass (the deadline, the delete cap, a back-off). An entry that
	// could not be removed for another reason than its being gone already is
	// counted, so a cache this user cannot write is never a clean pass.
	remove := func(e goCacheEntry) (ok, stop bool) {
		err := e.remove(ctx, del, root, cutoff)
		switch {
		case err == nil:
			return true, false
		case errors.Is(err, errUsedSinceChosen):
			return false, false // a build used it meanwhile: kept, and not a failure
		case stopsPass(err):
			if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
				halt(err)
			}
			return false, true
		case !errors.Is(err, fs.ErrNotExist):
			mu.Lock()
			if pass.unremovable++; pass.unremovableErr == nil {
				pass.unremovableErr = err
			}
			mu.Unlock()
		}
		return false, false
	}
	var wg sync.WaitGroup
	for w := 0; w < goCacheWorkers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil && !halted.Load() {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				shard := shards[(start+i)%n]
				entries, err := readGoCacheShard(root, shard)
				if err != nil {
					halt(del.observe(filepath.Join(root, shard), err))
					return
				}
				complete := true
				// Least recently used first, so a pass the cap or the deadline
				// stops partway has taken the entries least likely to be wanted.
				sort.Slice(entries, func(a, b int) bool { return entries[a].mtime.Before(entries[b].mtime) })
				for _, e := range entries {
					if !e.mtime.Before(cutoff) || keep[e.sub+"/"+e.name] {
						continue
					}
					if ctx.Err() != nil || halted.Load() {
						complete = false
						break
					}
					// The listing is as old as the shard read, and a paced pass
					// reaches an entry minutes later: a build that used it since
					// has restamped it (cmd/go markUsed), so the floor never saw
					// that use. Judge the entry by its mtime now, and again once
					// its unlink is granted (remove): the grant can wait.
					if info, err := os.Stat(e.path(root)); err != nil || !info.ModTime().Before(cutoff) {
						continue
					}
					if apply {
						ok, stop := remove(e)
						if stop {
							complete = false
							break
						}
						if !ok {
							continue // this entry could not be removed; the rest can
						}
					}
					removed.Add(1)
					freed.Add(e.size)
					mu.Lock()
					if len(pass.samples) < 5 {
						pass.samples = append(pass.samples, fmt.Sprintf("%s (%d bytes)", e.path(root), e.size))
					}
					mu.Unlock()
				}
				if complete {
					mu.Lock()
					done[i] = true
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	for pass.shardsCovered < n && done[pass.shardsCovered] {
		pass.shardsCovered++
	}
	pass.finished = pass.shardsCovered == n
	pass.removed, pass.freed = int(removed.Load()), uint64(freed.Load())
	return pass
}

func verb(apply bool) string {
	if apply {
		return "remove"
	}
	return "would remove"
}

// goCacheStatus reports the shared cache's estimated size from a sample of
// shards (a full scan of a million-entry cache is minutes under load).
func (r Runner) goCacheStatus(ctx context.Context) {
	root, err := r.goEnv(ctx)
	if err != nil {
		return
	}
	shards, err := goCacheShardList(root)
	if err != nil || len(shards) == 0 {
		return
	}
	sample := sampleGoCache(ctx, root, shards, 0, time.Now())
	if sample.shards == 0 {
		return
	}
	est := float64(sample.bytes) * float64(len(shards)) / float64(sample.shards)
	budget := r.goCacheBudget(root)
	young := goCacheYoungBytes(sample, len(shards))
	r.print("go build cache %s: ~%.1f GiB estimated from %d/%d shards (budget %.1f GiB, unused %s; ~%.1f GiB used in the last %s, which no trim deletes)\n", root,
		est/float64(GiB), sample.shards, len(shards), float64(budget)/float64(GiB), r.Policy.GoCacheUnused, float64(young)/float64(GiB), goCacheMinFloor)
	if young > budget {
		ub := &BudgetUnreachableError{Cache: "go build cache", Estimated: uint64(est), Budget: budget, Young: young, Floor: goCacheMinFloor}
		ub.Trimpath, ub.TrimpathKnown = goFlagsTrimpath(ctx)
		r.print("WARNING %v\n", ub)
	}
}

// ProductionGoCacheRoots resolves the machine's Go-format cache locations for
// a Runner: the shared GOCACHE (from `go env`) and the golangci-lint cache.
// Anything that cannot be located is left empty, which the layers skip rather
// than guess.
func ProductionGoCacheRoots(ctx context.Context, command func(context.Context, string, ...string) ([]byte, error)) (gocache, golangci string) {
	if out, err := command(ctx, "go", "env", "GOCACHE"); err == nil {
		gocache = strings.TrimSpace(string(out))
	}
	if env := os.Getenv("GOLANGCI_LINT_CACHE"); env != "" {
		golangci = env
	} else if dir, err := os.UserCacheDir(); err == nil {
		golangci = filepath.Join(dir, "golangci-lint")
	}
	return
}

// goFlagsTrimpath reports whether `go env GOFLAGS` carries -trimpath, and
// whether that could be read at all. A var so tests can answer.
var goFlagsTrimpath = func(ctx context.Context) (set, known bool) {
	if testing.Testing() {
		return false, false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "go", "env", "GOFLAGS").Output()
	if err != nil {
		return false, false
	}
	for _, f := range strings.Fields(string(out)) {
		if f == "-trimpath" || f == "-trimpath=true" {
			return true, true
		}
	}
	return false, true
}
