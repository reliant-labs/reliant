//go:build linux

package worktreereclaim

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// mountEntry is what the use check needs of one proc(5) mountinfo line.
type mountEntry struct{ dev, root, point string }

// mountEscapes undoes the octal escapes mountinfo writes in a path.
var mountEscapes = strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)

func parseMountEntry(line string) (mountEntry, bool) {
	f := strings.Fields(line)
	if len(f) < 5 {
		return mountEntry{}, false
	}
	return mountEntry{dev: f[2], root: mountEscapes.Replace(f[3]), point: mountEscapes.Replace(f[4])}, true
}

// checkMountUse holds when any process sees a mount whose source is one of
// roots or lies below it: a container that bind-mounts a worktree, or one file
// of it, has no cwd, open file or mapping there while it idles, and loses the
// source on its next start. A mount of a directory above a root (a sandbox that
// binds the whole worktrees directory) is not use of that root.
//
// It looks at every user's processes, unlike the rest of the check, because a
// container usually runs as another one; mountinfo is readable for all of them.
// Where /proc is mounted to hide other users' processes, theirs stay unseen.
func checkMountUse(ctx context.Context, proc string, roots []string) error {
	sources, err := mountSources(filepath.Join(proc, "self", "mountinfo"), roots)
	if err != nil {
		return fmt.Errorf("mount table unavailable: %w", err)
	}
	entries, err := os.ReadDir(proc)
	if err != nil {
		return fmt.Errorf("process enumeration unavailable: %w", err)
	}
	// Processes in one mount namespace read the same table. A mount belongs to
	// one namespace, so the table's first line (its mount's ID, and where the
	// process's root shows it) stands for the whole of it.
	seen := map[string]bool{}
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		err := eachMount(filepath.Join(proc, entry.Name(), "mountinfo"), func(n int, line string) (bool, error) {
			if n == 0 {
				if seen[line] {
					return false, nil
				}
				seen[line] = true
			}
			m, ok := parseMountEntry(line)
			if !ok {
				return true, nil
			}
			for _, s := range sources {
				if m.dev == s.dev && overlapActivityPath(s.root, filepath.Clean(m.root)) {
					return false, fmt.Errorf("workspace mounted by process %s (at %s)", entry.Name(), m.point)
				}
			}
			return true, nil
		})
		switch {
		case err == nil:
		// Gone, or past the point in its exit where it still has a namespace
		// (a zombie reads EINVAL).
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ESRCH), errors.Is(err, syscall.EINVAL):
		case errors.Is(err, fs.ErrPermission) && !ownedByUs(filepath.Join(proc, entry.Name())):
		default:
			return err
		}
	}
	return ctx.Err()
}

func ownedByUs(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return !os.IsNotExist(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return !ok || int(stat.Uid) == os.Geteuid()
}

// mountSources names each root the way every mount table names a mount's
// source: the filesystem's device, and the path inside that filesystem.
func mountSources(self string, roots []string) ([]mountEntry, error) {
	var mounts []mountEntry
	if err := eachMount(self, func(_ int, line string) (bool, error) {
		if m, ok := parseMountEntry(line); ok {
			mounts = append(mounts, m)
		}
		return true, nil
	}); err != nil {
		return nil, err
	}
	out := make([]mountEntry, 0, len(roots))
	for _, root := range roots {
		best := -1
		for i, m := range mounts {
			// The deepest mount point holds the path; of two on one point, the later.
			if overlapActivityPath(m.point, root) && (best < 0 || len(m.point) >= len(mounts[best].point)) {
				best = i
			}
		}
		if best < 0 {
			return nil, fmt.Errorf("no mount holds %s", root)
		}
		rel, err := filepath.Rel(mounts[best].point, root)
		if err != nil {
			return nil, err
		}
		out = append(out, mountEntry{dev: mounts[best].dev, root: filepath.Join(mounts[best].root, rel), point: root})
	}
	return out, nil
}

// eachMount calls fn with each line of a mountinfo file until it returns false
// or an error.
func eachMount(path string, fn func(n int, line string) (bool, error)) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	for n := 0; ; n++ {
		if n > 100000 {
			return errors.New("mount table budget exceeded")
		}
		line, err := r.ReadString('\n')
		if line != "" {
			more, ferr := fn(n, strings.TrimSuffix(line, "\n"))
			if ferr != nil || !more {
				return ferr
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
