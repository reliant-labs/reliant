// Copyright (c) 2026 Reliant Labs
//go:build linux

package proctree

import (
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/reliant-labs/reliant/internal/credsandbox"
)

// goTreeCacheSupported: commands get overlays here.
const goTreeCacheSupported = true

// goTreeNow is the clock an overlay's stamp is touched with (tests).
var goTreeNow = time.Now

// prepareGoTreeCache points cmd's GOCACHE at its tree's own overlay when it
// runs inside a transient tree (gotreecache.go). It never stops the command
// from starting: without the overlay it builds into the shared cache.
func (l *Limiter) prepareGoTreeCache(cmd *exec.Cmd) {
	if l == nil || l.goTrees == nil || credsandbox.IsInit(cmd) {
		return
	}
	if cmd.Env == nil {
		cmd.Env = os.Environ() //nolint:forbidigo // a command with no environment of its own inherits this process's; written down to add GOCACHE
	}
	daemonCache := os.Getenv("GOCACHE") //nolint:forbidigo // the daemon's own Go build cache, the one its commands inherit; not this daemon's config
	dir, tree, ok := l.goTrees.overlayDir(cmd.Env, cmd.Dir, daemonCache)
	if !ok || !makeGoTreeOverlay(dir, tree, goTreeNow()) {
		return
	}
	cmd.Env = append(cmd.Env, "GOCACHE="+dir)
}

// makeGoTreeOverlay makes the overlay dir of tree, if it is not there, and
// stamps its use at now. ok only when dir and its parent are this user's own
// real directories with no group/world write permission: the overlay is a build
// cache, and a directory someone else controls can feed builds poisoned objects.
func makeGoTreeOverlay(dir, tree string, now time.Time) bool {
	goTreeMu.Lock()
	defer goTreeMu.Unlock()
	for _, d := range []string{filepath.Dir(dir), dir} {
		if err := os.Mkdir(d, 0o700); err != nil && !os.IsExist(err) {
			return false
		}
		if fi, err := os.Lstat(d); err != nil || !fi.IsDir() || !ownedByUs(fi) || fi.Mode().Perm()&0o022 != 0 {
			return false
		}
	}
	// Never follow an existing TREE link, including when refreshing its time.
	stamp := filepath.Join(dir, GoTreeCacheStamp)
	f, err := os.OpenFile(stamp, os.O_WRONLY|os.O_CREATE|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0o600)
	if err != nil {
		return false
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() || !ownedByUs(fi) {
		return false
	}
	if err := f.Truncate(0); err != nil {
		return false
	}
	if _, err := f.WriteString(tree + "\n"); err != nil {
		return false
	}
	tv := unix.NsecToTimeval(now.UnixNano())
	_ = unix.Futimes(int(f.Fd()), []unix.Timeval{tv, tv})
	return true
}
