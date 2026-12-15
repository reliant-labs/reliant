// Copyright (c) 2026 Reliant Labs
package diskwatch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/proctree"
)

// goTreeOverlay writes an overlay named name under dir for tree, holding a
// cache entry, last used age ago.
func goTreeOverlay(t *testing.T, dir, name, tree string, age time.Duration, now time.Time) string {
	t.Helper()
	p := filepath.Join(dir, proctree.GoTreeCachePrefix+name)
	writeFile(t, filepath.Join(p, "ab", "ab01-d"), 8192, now.Add(-age))
	stamp := filepath.Join(p, proctree.GoTreeCacheStamp)
	if err := os.WriteFile(stamp, []byte(tree+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(stamp, now.Add(-age), now.Add(-age)); err != nil {
		t.Fatal(err)
	}
	return p
}

// The reclaim removes an overlay no live process uses once its tree is gone
// or it has been idle for a day; it keeps one used recently and one a live
// process names.
func TestPruneGoTreeCaches_RemovesUnusedOverlaysOfGoneOrIdleTrees(t *testing.T) {
	m := newTrimMachine(t, 100*GiB, CacheTrimConfig{})
	root := t.TempDir()
	dir := filepath.Join(root, proctree.GoTreeCachesDirName)
	live := filepath.Join(root, "trees", "live")
	if err := os.MkdirAll(live, 0o755); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(root, "trees", "gone")

	idle := goTreeOverlay(t, dir, "1-idle", live, 25*time.Hour, m.now)
	treeGone := goTreeOverlay(t, dir, "2-gone", gone, time.Hour, m.now)
	goneJustNow := goTreeOverlay(t, dir, "3-gone-now", gone, time.Minute, m.now)
	recent := goTreeOverlay(t, dir, "4-recent", live, 23*time.Hour, m.now)
	named := goTreeOverlay(t, dir, "5-named", gone, 48*time.Hour, m.now)
	cwd := goTreeOverlay(t, dir, "6-cwd", gone, 48*time.Hour, m.now)
	m.w.trim.procs = func() (procSnapshot, error) {
		var s procSnapshot
		s.addRefs("GOCACHE=" + named)
		s.addRefs(cwd + "/ab")
		return s, nil
	}

	pass := m.w.pruneGoTreeCaches(context.Background(), dir)

	for p, want := range map[string]bool{
		idle: false, treeGone: false, goneJustNow: true, recent: true, named: true, cwd: true,
	} {
		if exists(p) != want {
			t.Errorf("%s exists=%v, want %v", filepath.Base(p), exists(p), want)
		}
	}
	if pass.Scanned != 6 || pass.Removed != 2 || pass.KeptReferenced != 2 || pass.KeptRecent != 2 || pass.Freed == 0 {
		t.Errorf("pass = %+v", pass)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Errorf("%d entries left under %s, want the 4 kept overlays (no tombstone)", len(entries), dir)
	}
}

// Without a complete /proc scan nothing proves an overlay unused: every one
// is kept, however idle.
func TestPruneGoTreeCaches_KeepsEverythingWhenTheScanIsIncomplete(t *testing.T) {
	m := newTrimMachine(t, 100*GiB, CacheTrimConfig{})
	dir := filepath.Join(t.TempDir(), proctree.GoTreeCachesDirName)
	idle := goTreeOverlay(t, dir, "1-idle", "/nowhere/tree", 72*time.Hour, m.now)
	m.w.trim.procs = func() (procSnapshot, error) {
		return procSnapshot{}, errors.New("pid 7: reading fd: permission denied")
	}

	pass := m.w.pruneGoTreeCaches(context.Background(), dir)

	if !exists(idle) || pass.Removed != 0 || pass.Error == "" {
		t.Fatalf("an unproven pass removed or misreported: exists=%v pass=%+v", exists(idle), pass)
	}
}

// An overlay a pass moved aside and did not finish removing goes on the next
// pass; anything that is not an overlay is never touched.
func TestPruneGoTreeCaches_FinishesTombstonesAndLeavesStrangers(t *testing.T) {
	m := newTrimMachine(t, 100*GiB, CacheTrimConfig{})
	dir := filepath.Join(t.TempDir(), proctree.GoTreeCachesDirName)
	tomb := filepath.Join(dir, goTreeCacheTombPrefix+proctree.GoTreeCachePrefix+"9-half")
	writeFile(t, filepath.Join(tomb, "ab", "x"), 4096, m.now)
	stranger := filepath.Join(dir, "not-an-overlay")
	writeFile(t, filepath.Join(stranger, "x"), 4096, m.now.Add(-72*time.Hour))
	m.w.trim.procs = func() (procSnapshot, error) { return procSnapshot{}, nil }

	m.w.pruneGoTreeCaches(context.Background(), dir)

	if exists(tomb) || !exists(stranger) {
		t.Fatalf("tombstone exists=%v (want false), stranger exists=%v (want true)", exists(tomb), exists(stranger))
	}
}

// The overlays are an own cache: pruned whatever the storage reaper's mode.
func TestGoTreeCaches_IsAnOwnCache(t *testing.T) {
	m := newTrimMachine(t, 100*GiB, CacheTrimConfig{})
	dir := filepath.Join(t.TempDir(), proctree.GoTreeCachesDirName)
	c := m.w.GoTreeCaches(dir)
	if c.Name != GoTreeCachesName || c.Path != filepath.Dir(dir) || c.Prune == nil {
		t.Fatalf("own cache = %+v", c)
	}
	idle := goTreeOverlay(t, dir, "1-idle", "/nowhere/tree", 72*time.Hour, m.now)
	m.w.trim.procs = func() (procSnapshot, error) { return procSnapshot{}, nil }
	c.Prune(context.Background(), false)
	if exists(idle) {
		t.Fatal("the own cache's prune kept an idle, unused overlay of a gone tree")
	}
}
