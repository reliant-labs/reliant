// Package dirpath walks and compares directories a project can be reached by
// under more than one name: through a symlink or a junction, or by a
// Windows short name (RUNNER~1).
package dirpath

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// WalkDir is filepath.WalkDir, which does not follow a root that is a link: it
// visits the link alone and finds nothing, with no error. This one walks the
// directory the link leads to, and reports every path under root as it was
// given. Use it wherever root can be the project's directory.
func WalkDir(root string, fn fs.WalkDirFunc) error {
	start := followed(root)
	return filepath.WalkDir(start, func(path string, d fs.DirEntry, err error) error {
		if path == start {
			path = root
		}
		return fn(path, d, err)
	})
}

// Walk is filepath.Walk as WalkDir is filepath.WalkDir.
func Walk(root string, fn filepath.WalkFunc) error {
	start := followed(root)
	return filepath.Walk(start, func(path string, info fs.FileInfo, err error) error {
		if path == start {
			path = root
		}
		return fn(path, info, err)
	})
}

// followed is root, with a trailing separator when it is a link to a directory:
// Lstat then answers for the directory, and the paths joined to it lose the
// separator again.
func followed(root string) string {
	if info, err := os.Lstat(root); err != nil || info.IsDir() {
		return root
	}
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return root
	}
	return root + string(filepath.Separator)
}

// Real is dir, or the directory it leads to when dir itself is a symlink: one
// name to key by. Not a directory to work in, because what lies beside the link
// (../lib) does not lie beside its target.
//
// Any other path is left as it is: on Windows filepath.EvalSymlinks also
// respells a path that has no link at all (RUNNER~1 becomes runneradmin) and
// fails on one below a junction.
func Real(dir string) string {
	info, err := os.Lstat(dir)
	if err != nil || info.Mode()&fs.ModeSymlink == 0 {
		return dir
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return real
	}
	return dir
}

// Rel is path relative to root, and whether path is root or inside it. Where
// the names say it is outside, the directories are compared, so a path that
// spells root another way is still inside. path itself need not exist.
func Rel(root, path string) (string, bool) {
	rel, err := filepath.Rel(root, path)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return rel, true
	}
	want, err := os.Stat(root)
	if err != nil {
		return "", false
	}
	rest := "."
	for dir := filepath.Clean(path); ; dir = filepath.Dir(dir) {
		if got, err := os.Stat(dir); err == nil && os.SameFile(got, want) {
			return rest, true
		}
		if filepath.Dir(dir) == dir {
			return "", false
		}
		rest = filepath.Join(filepath.Base(dir), rest)
	}
}
