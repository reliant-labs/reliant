// Copyright (c) 2026 Reliant Labs

package diskwatch

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/proctree"
)

// Per-tree Go build cache overlays: the GOCACHE the daemon gives each command
// it runs in an agent worktree or a chat's scratch tree
// (<the shared GOCACHE's parent>/go-build-trees/gotree-*; internal/proctree,
// gotreecache.go). They are the daemon's own, so it removes each one whole,
// whatever the storage reaper's mode, as an own cache (owncaches.go), once
//
//  1. no live process uses it: none has it in its environment (GOCACHE), as
//     its working directory, open or mapped, or on its command line, proven by
//     the same complete /proc scan the go_work_dirs pass trusts (gowork.go;
//     an overlay's name, gotree-*, is a work-directory name to it); and
//  2. its tree is gone (and it was not used for goTreeCacheGoneGrace), or no
//     command was prepared in it for goTreeCacheIdle: the mtime of its TREE
//     file, which proctree touches on every command.
//
// A scan that cannot prove what every one of this user's processes holds
// keeps every overlay, as it keeps every work directory. The stamp is read,
// and the overlay moved aside, while proctree prepares no overlay
// (proctree.WithGoTreeCachesLocked): a command prepared in the tree meanwhile
// either refreshed the stamp first, and the overlay stays, or makes it anew.
// Until it goes, forge's Go-cache trim holds an overlay to its LRU budget like
// any cache a build was seen using (gocaches.go); once it has gone, the record
// forgets it, as it forgets any directory that is no longer a Go build cache.

const (
	// GoTreeCachesName names the overlays' own cache in the log.
	GoTreeCachesName = "go-tree-caches"
	// goTreeCacheIdle is how long an overlay may go without a command in its
	// tree before it is removed.
	goTreeCacheIdle = 24 * time.Hour
	// goTreeCacheGoneGrace is how recently an overlay whose tree is gone may
	// have been used and still be removed: a margin for clocks, as for work
	// directories.
	goTreeCacheGoneGrace = workDirProofMinAge
	// goTreeCacheTombPrefix names an overlay moved aside for removal; one
	// left by a pass that stopped is removed by the next.
	goTreeCacheTombPrefix = ".removing-"
)

// GoTreeCaches is the per-tree Go build cache overlays under dir
// (proctree.DaemonGoTreeCachesDir) as an own cache.
func (w *Watcher) GoTreeCaches(dir string) OwnCache {
	return OwnCache{
		Name: GoTreeCachesName,
		// The overlays share the shared cache's volume; dir itself may not
		// exist yet.
		Path: filepath.Dir(dir),
		Prune: func(ctx context.Context, _ bool) {
			w.pruneGoTreeCaches(ctx, dir)
		},
	}
}

// goTreeCachePass is what one prune of the overlays did.
type goTreeCachePass struct {
	Scanned, Removed, KeptReferenced, KeptRecent int
	Freed                                        uint64
	Error                                        string
}

// pruneGoTreeCaches removes the overlays under dir that are proven unused and
// whose trees are gone or idle (the top of this file).
func (w *Watcher) pruneGoTreeCaches(ctx context.Context, dir string) goTreeCachePass {
	var pass goTreeCachePass
	entries, err := os.ReadDir(dir)
	if err != nil {
		return pass
	}
	uid := w.currentUID()
	if uid < 0 {
		return pass
	}
	p := w.newPacer(w.cacheTrimConfig().RatePerSec)
	var overlays []string
	for _, e := range entries {
		name := e.Name()
		switch {
		case !e.IsDir():
		case strings.HasPrefix(name, goTreeCacheTombPrefix+proctree.GoTreeCachePrefix):
			// Moved aside by a pass that stopped before removing it.
			_, _ = p.removeTree(ctx, filepath.Join(dir, name), uid)
		case strings.HasPrefix(name, proctree.GoTreeCachePrefix):
			overlays = append(overlays, name)
		}
	}
	if len(overlays) == 0 {
		return pass
	}
	snap, err := w.scanProcs()
	if err != nil {
		pass.Error = err.Error()
		logging.WarnContext(ctx, "[diskwatch] Go tree cache pass could not prove any overlay unused: the /proc scan failed; keeping them all",
			"dir", dir, "overlays", len(overlays), "error", err)
		return pass
	}
	for _, name := range overlays {
		if ctx.Err() != nil || p.stopped != nil {
			break
		}
		pass.Scanned++
		if snap.names[name] {
			pass.KeptReferenced++
			continue
		}
		path := filepath.Join(dir, name)
		if fi, err := os.Lstat(path); err != nil || !fi.IsDir() || ownerUID(fi) != uid {
			continue
		}
		var tomb, tree, why string
		var idle time.Duration
		proctree.WithGoTreeCachesLocked(func() {
			var last time.Time
			last, tree = readGoTreeStamp(path)
			idle = w.now().Sub(last)
			switch {
			case idle > goTreeCacheIdle:
				why = "idle"
			case idle > goTreeCacheGoneGrace && treeGone(tree):
				why = "tree_gone"
			default:
				return
			}
			tomb = filepath.Join(dir, goTreeCacheTombPrefix+name)
			if err := os.Rename(path, tomb); err != nil {
				tomb = ""
			}
		})
		if why == "" {
			pass.KeptRecent++
			continue
		}
		if tomb == "" {
			continue
		}
		freed, err := p.removeTree(ctx, tomb, uid)
		pass.Freed += freed
		fields := []any{"overlay", path, "tree", tree, "reason", why, "idle", idle.Round(time.Minute).String(), "freed", FormatBytes(freed)}
		if err != nil {
			logging.WarnContext(ctx, "[diskwatch] Could not finish removing a Go tree cache overlay; the next pass resumes", append(fields, "error", err)...)
			continue
		}
		pass.Removed++
		logging.InfoContext(ctx, "[diskwatch] Removed a Go tree cache overlay", fields...)
	}
	fields := []any{"dir", dir, "scanned", pass.Scanned, "removed", pass.Removed, "freed", FormatBytes(pass.Freed),
		"kept_referenced", pass.KeptReferenced, "kept_recent", pass.KeptRecent}
	if stopped := stopReason(ctx, p); stopped != "" {
		logging.WarnContext(ctx, "[diskwatch] Go tree cache pass stopped early; the next pass resumes", append(fields, "stopped", stopped)...)
	} else {
		logging.DebugContext(ctx, "[diskwatch] Go tree cache pass", fields...)
	}
	return pass
}

// readGoTreeStamp is when an overlay was last used and the tree it is for:
// its TREE file's mtime and content, or the overlay's own mtime and no tree
// when it has none.
func readGoTreeStamp(overlay string) (last time.Time, tree string) {
	stamp := filepath.Join(overlay, proctree.GoTreeCacheStamp)
	if fi, err := os.Lstat(stamp); err == nil && fi.Mode().IsRegular() {
		if b, err := os.ReadFile(stamp); err == nil {
			tree = strings.TrimSpace(string(b))
		}
		return fi.ModTime(), tree
	}
	if fi, err := os.Lstat(overlay); err == nil {
		return fi.ModTime(), ""
	}
	return time.Time{}, ""
}

// treeGone reports whether tree, an absolute path, positively no longer
// exists. An unknown tree, or one that cannot be checked, is not gone.
func treeGone(tree string) bool {
	if !filepath.IsAbs(tree) {
		return false
	}
	_, err := os.Lstat(tree)
	return errors.Is(err, fs.ErrNotExist)
}
