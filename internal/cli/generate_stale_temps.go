package cli

import (
	"fmt"
	"io"
	"io/fs"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/dirpath"
)

// Every file forge generates is written through a sibling temp file and
// renamed over its target (internal/atomicfile). A run killed between the two
// — an agent's tool timeout ending `forge generate` mid-ORM step — leaves the
// temp file behind (`internal/store/.forge-tmp-iobui6kq4n9n`, holding a whole
// generated store file). Nothing ever renames it, nothing removed it, and it
// sat in `git status` where a `git add -A` would commit it.
//
// A generate run sweeps them: before it fingerprints the tree (so the cache
// and the rollback verdict see the tree without them) and once more when it
// ends (a run that started right after the interrupted one finds its temp
// files too young at the start). A temp file is taken only when it is older
// than atomicfile.StaleTempAge: the run holds the project's generate lock, so
// no other generate or scaffold is writing here, and a live write by any other
// forge command holds its temp file for a moment, never a minute. Only the
// files git would show are looked at (untracked, not ignored) — the ones that
// clutter a status and could be committed; outside a git work tree, every
// file outside the directories no project owns.

// sweepStaleAtomicTemps removes the stale atomicfile temp files under root and
// names them on w. It never fails the run: a temp file it cannot remove is
// named, and the run goes on.
func sweepStaleAtomicTemps(w io.Writer, root string) {
	sweepStaleAtomicTempsAt(w, root, staleTempClock())
}

// staleTempClock is the "now" a generate run's sweep ages temp files against;
// tests pin it.
var staleTempClock = time.Now

func sweepStaleAtomicTempsAt(w io.Writer, root string, now time.Time) {
	var removed, failed []string
	for _, rel := range listAtomicTemps(root) {
		ok, err := atomicfile.RemoveStaleTemp(filepath.Join(root, filepath.FromSlash(rel)), atomicfile.StaleTempAge, now)
		switch {
		case err != nil:
			failed = append(failed, fmt.Sprintf("%s (%v)", rel, err))
		case ok:
			removed = append(removed, rel)
		}
	}
	if len(removed) > 0 {
		fmt.Fprintf(w, "🧹 Removed %d temp file(s) an interrupted forge run left behind:\n", len(removed))
		for _, rel := range removed {
			fmt.Fprintf(w, "   %s\n", rel)
		}
	}
	if len(failed) > 0 {
		fmt.Fprintf(w, "⚠️  Could not remove %d temp file(s) an interrupted forge run left behind; delete them by hand:\n", len(failed))
		for _, f := range failed {
			fmt.Fprintf(w, "   %s\n", f)
		}
	}
}

// listAtomicTemps lists root's atomicfile temp files, slash-separated and
// relative to root, sorted.
func listAtomicTemps(root string) []string {
	out, ok := gitListAtomicTemps(root)
	if !ok {
		out = walkAtomicTemps(root)
	}
	sort.Strings(out)
	return out
}

// walkAtomicTemps is listAtomicTemps outside a git work tree: every temp file
// under root, skipping the directories no project owns.
func walkAtomicTemps(root string) []string {
	var out []string
	_ = dirpath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // an unreadable corner holds nothing we can remove
		}
		if d.IsDir() {
			if path != root && verifyRootExcluded[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !atomicfile.IsTempName(d.Name()) {
			return nil
		}
		if rel, relErr := filepath.Rel(root, path); relErr == nil {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out
}

// gitListAtomicTemps is listAtomicTemps from git: the untracked, not ignored
// temp files. ok=false outside a git work tree.
func gitListAtomicTemps(root string) ([]string, bool) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, false
	}
	cmd := exec.Command("git", "ls-files", "-z", "--others", "--exclude-standard", "--", ":(glob)**/"+atomicfile.TempGlob)
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	var paths []string
	for _, rel := range strings.Split(string(out), "\x00") {
		if rel != "" && atomicfile.IsTempName(filepath.Base(rel)) {
			paths = append(paths, rel)
		}
	}
	return paths, true
}
