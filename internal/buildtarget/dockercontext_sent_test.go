package buildtarget

import (
	"context"
	"fmt"
	gofs "io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tonistiigi/fsutil"
)

func TestReadSentContextRefusesProtectedRoots(t *testing.T) {
	for _, protected := range []string{".git", ".forge", ".env.local"} {
		for _, nested := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/nested=%t", protected, nested), func(t *testing.T) {
				repo := t.TempDir()
				if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
					t.Fatal(err)
				}
				root := filepath.Join(repo, protected)
				if nested {
					root = filepath.Join(root, "subdirectory")
				}
				if err := os.MkdirAll(root, 0o755); err != nil {
					t.Fatal(err)
				}
				// Even an empty sent context cannot make a protected root safe.
				if err := os.WriteFile(filepath.Join(root, ".dockerignore"), []byte("*\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				check := func(t *testing.T, dir string) {
					t.Helper()
					_, err := ReadSentContext(context.Background(), dir, filepath.Join(repo, "Dockerfile"))
					if err == nil || !strings.Contains(err.Error(), "rooted in protected secrets or local state") || !strings.Contains(err.Error(), protected) {
						t.Fatalf("ReadSentContext(%q): %v, want protected root refusal", dir, err)
					}
				}
				check(t, root)
				t.Run("symlink", func(t *testing.T) {
					alias := filepath.Join(repo, "alias")
					if err := os.Symlink(filepath.Join(repo, protected), alias); err != nil {
						t.Skipf("symlinks unavailable: %v", err)
					}
					if nested {
						alias = filepath.Join(alias, "subdirectory")
					}
					check(t, alias)
				})
			})
		}
	}
}

// visitedFS records every path the walk reaches, sent or not.
type visitedFS struct {
	fsutil.FS
	visited []string
}

func (v *visitedFS) Walk(ctx context.Context, target string, fn gofs.WalkDirFunc) error {
	return v.FS.Walk(ctx, target, func(path string, entry gofs.DirEntry, err error) error {
		v.visited = append(v.visited, filepath.ToSlash(path))
		return fn(path, entry, err)
	})
}

// An excluded directory is entered only when a `!` pattern might bring back
// something beneath it: skipping one it should not would hide a secret.
func TestSentFilesEntersAnExcludedDirectoryOnlyWhenItCouldHoldAnException(t *testing.T) {
	tree := []string{"a/b/c", "a/b/d", "a/other/x", "build/deep/keep.txt", "build/deep/x.o", "core/main.c"}
	root := t.TempDir()
	for _, path := range tree {
		full := filepath.Join(root, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		patterns       []string
		sent           []string
		never, visited []string
	}{
		"a plain exception": {patterns: []string{"*", "!core"}, sent: []string{"core/main.c"},
			never: []string{"build/deep", "build/deep/x.o", "a/b"}},
		"a trailing ** is no wildcard": {patterns: []string{"*", "!core/**"}, sent: []string{"core/main.c"},
			never: []string{"build/deep"}},
		"a nested exception": {patterns: []string{"*", "!a/b/c"}, sent: []string{"a/b/c"},
			visited: []string{"a/b/d"}, never: []string{"a/other/x", "build/deep"}},
		"a ** exception can match anywhere": {patterns: []string{"*", "!**/keep.txt"}, sent: []string{"build/deep/keep.txt"},
			visited: []string{"build/deep/x.o", "a/other/x", "core/main.c"}},
		"a * exception can match anywhere": {patterns: []string{"*", "!b*/deep/keep.txt"}, sent: []string{"build/deep/keep.txt"},
			visited: []string{"a/other/x"}},
	} {
		t.Run(name, func(t *testing.T) {
			local, err := fsutil.NewFS(root)
			if err != nil {
				t.Fatal(err)
			}
			source := &visitedFS{FS: local}
			sent, err := sentFiles(context.Background(), source, tc.patterns)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(sent, tc.sent) {
				t.Errorf("sent %v, want %v", sent, tc.sent)
			}
			for _, path := range tc.visited {
				if !slices.Contains(source.visited, path) {
					t.Errorf("%s was not visited: %v", path, source.visited)
				}
			}
			for _, path := range tc.never {
				if slices.Contains(source.visited, path) {
					t.Errorf("%s was visited, though nothing could bring it back", path)
				}
			}
		})
	}
}
