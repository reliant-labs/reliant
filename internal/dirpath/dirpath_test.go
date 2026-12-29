package dirpath

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// linkedDir makes dir reachable three ways: itself, below a link further up,
// and as a link.
func linkedDir(t *testing.T) (dir, below, link string) {
	t.Helper()
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(tmp, "parent", "dir")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	above := filepath.Join(tmp, "above")
	link = filepath.Join(tmp, "link")
	for name, target := range map[string]string{above: filepath.Dir(dir), link: dir} {
		if err := os.Symlink(target, name); err != nil {
			t.Skipf("no symlinks here: %v", err)
		}
	}
	return dir, filepath.Join(above, "dir"), link
}

// Every spelling finds the same files, named as the root was. A link below the
// root is still not followed.
func TestWalksFollowALinkedRoot(t *testing.T) {
	dir, below, link := linkedDir(t)
	if err := os.MkdirAll(filepath.Join(dir, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a", "f"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "inner")); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing")
	for _, root := range []string{dir, below, link} {
		want := []string{root, filepath.Join(root, "a"), filepath.Join(root, "a", "f"), filepath.Join(root, "inner")}
		var walkDir, walk []string
		if err := WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if path == root && !d.IsDir() {
				t.Errorf("WalkDir(%s): the root is not a directory", root)
			}
			walkDir = append(walkDir, path)
			return err
		}); err != nil || !slices.Equal(walkDir, want) {
			t.Errorf("WalkDir(%s) = %v, %v; want %v", root, walkDir, err, want)
		}
		if err := Walk(root, func(path string, info fs.FileInfo, err error) error {
			if path == root && !info.IsDir() {
				t.Errorf("Walk(%s): the root is not a directory", root)
			}
			walk = append(walk, path)
			return err
		}); err != nil || !slices.Equal(walk, want) {
			t.Errorf("Walk(%s) = %v, %v; want %v", root, walk, err, want)
		}
	}
	var got error
	_ = WalkDir(missing, func(path string, _ fs.DirEntry, err error) error {
		got = err
		return nil
	})
	if !os.IsNotExist(got) {
		t.Errorf("a missing root reports %v, want not exist", got)
	}
}

func TestRealResolvesOnlyALinkItself(t *testing.T) {
	dir, below, link := linkedDir(t)
	missing := filepath.Join(dir, "missing")
	for in, want := range map[string]string{dir: dir, below: below, link: dir, missing: missing} {
		if got := Real(in); got != want {
			t.Errorf("Real(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestRelComparesDirectories(t *testing.T) {
	dir, below, link := linkedDir(t)
	sub := filepath.Join("a", "missing.go")
	for _, root := range []string{dir, below, link} {
		for _, typed := range []string{dir, below, link} {
			if got, ok := Rel(root, filepath.Join(typed, sub)); !ok || got != sub {
				t.Errorf("Rel(%s, %s) = %q, %v; want %q", root, filepath.Join(typed, sub), got, ok, sub)
			}
			if got, ok := Rel(root, typed); !ok || got != "." {
				t.Errorf("Rel(%s, %s) = %q, %v; want .", root, typed, got, ok)
			}
		}
		for _, outside := range []string{filepath.Dir(dir), dir + "-sibling", t.TempDir()} {
			if got, ok := Rel(root, outside); ok {
				t.Errorf("Rel(%s, %s) = %q, want outside", root, outside, got)
			}
		}
		if got, ok := Rel(root, filepath.Join(root, "..name")); !ok || got != "..name" {
			t.Errorf("a name that starts with two dots is inside, got %q, %v", got, ok)
		}
	}
}
