// Copyright (c) 2025 Reliant Labs

package filetree

import (
	"io/fs"
	"path"
	"path/filepath"
	"time"

	"github.com/reliant-labs/reliant/internal/localfs"
)

// MaxFileListEntries is the entry budget of one WalkFiles: files and
// directories visited, after the skip set and .gitignore. It is ten times the
// tree's MaxTreeNodes because a flat walk is that much cheaper per entry: no
// stat of each file, no node per entry held for a response, no probe of a
// boundary directory's children.
const MaxFileListEntries = 500_000

// FileListOptions configures WalkFiles.
type FileListOptions struct {
	// Root is the absolute directory whose files are listed.
	Root string

	// MaxEntries overrides the entry budget. Zero or less means
	// MaxFileListEntries.
	MaxEntries int

	// Deadline, when set, is when the walk stops reading directories; the
	// result is then marked truncated. An in-progress ReadDir cannot be
	// interrupted, so it is best effort, as Options.Deadline is.
	Deadline time.Time

	// FS is the filesystem to read through. Nil means the local OS.
	FS localfs.FS
}

// WalkFiles calls fn with the root-relative, slash-separated path of every file
// a person looking for a file by name should find under opts.Root, and
// reports whether the budget or the deadline stopped it before the end.
//
// It is the flat-list sibling of Walk, for the quick file open, which needs
// every file's path and nothing else. Walk serves a tree a person expands,
// so it is depth- and node-bounded around a 50k-node response, probes each
// boundary directory for a chevron, and stats every entry for its size. A
// picker fed from it had to treat each unexpanded directory as missing files
// and said "some are not listed" for projects well under its own cap.
//
// What is listed:
//   - The canonical skip set (IsSkippedDir) is never entered.
//   - The repository's .gitignore rules apply everywhere, hidden directories
//     included: a hidden file the project tracks (.github/workflows/ci.yml)
//     is found, a tool's ignored state directory (.forge/, .env) is not.
//     Walk's show_hidden mode reveals ignored hidden directories in full; a
//     picker searching tens of thousands of log and cache files to find one
//     name would only bury the files people look for.
//   - A symbolic link to a file is listed; a link to a directory is not
//     followed, for the reasons Link gives.
//
// Paths are visited in name order, depth first. It fails only when the root
// itself cannot be read.
func WalkFiles(opts FileListOptions, fn func(relPath string)) (truncated bool, err error) {
	filesystem := opts.FS
	if filesystem == nil {
		filesystem = localfs.New()
	}
	budget := opts.MaxEntries
	if budget <= 0 {
		budget = MaxFileListEntries
	}

	ignore := newGitIgnore(filesystem, opts.Root)
	rules := ignore.enabled()

	type dirToWalk struct {
		abs      string
		rel      string
		segs     []string
		patterns []pattern
	}
	stack := []dirToWalk{{abs: opts.Root, segs: ignore.rootSegments(), patterns: ignore.rootPatterns()}}
	count := 0
	first := true

	for len(stack) > 0 {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		if !first && !opts.Deadline.IsZero() && !now().Before(opts.Deadline) {
			return true, nil
		}
		entries, readErr := filesystem.ReadDir(dir.abs)
		if readErr != nil {
			if first {
				return false, readErr
			}
			continue // An unreadable subdirectory is skipped, as Walk does.
		}
		first = false

		var patterns []pattern
		var m matcher
		if rules {
			patterns, m = ignore.forDir(filesystem, dir.abs, dir.segs, dir.patterns)
		}

		probe := make([]string, len(dir.segs)+1)
		copy(probe, dir.segs)
		// Subdirectories are pushed in reverse so they pop in name order.
		var subdirs []dirToWalk
		for _, entry := range entries {
			name := entry.Name()
			isDir, isLink := entry.IsDir(), entry.Type()&fs.ModeSymlink != 0
			if isLink {
				info, statErr := filesystem.Stat(filepath.Join(dir.abs, name))
				if statErr != nil || info.IsDir() {
					continue // Dangling, or a directory the walk does not follow.
				}
				isDir = false
			}
			if isDir && IsSkippedDir(name) {
				continue
			}
			probe[len(dir.segs)] = name
			if m.match(probe, isDir) {
				continue
			}

			if count >= budget {
				return true, nil
			}
			count++

			rel := name
			if dir.rel != "" {
				rel = path.Join(dir.rel, name)
			}
			if !isDir {
				fn(rel)
				continue
			}
			subdirs = append(subdirs, dirToWalk{
				abs:      filepath.Join(dir.abs, name),
				rel:      rel,
				segs:     append([]string(nil), probe...),
				patterns: patterns,
			})
		}
		for i := len(subdirs) - 1; i >= 0; i-- {
			stack = append(stack, subdirs[i])
		}
	}
	return false, nil
}
