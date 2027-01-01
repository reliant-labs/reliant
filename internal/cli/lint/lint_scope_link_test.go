package lint

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// --scope takes an absolute path however it and the project are spelled.
func TestParseLintScopeThroughALink(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "internal", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(root, link); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	for _, tc := range []struct{ root, typed string }{{root, link}, {link, root}} {
		s, err := parseLintScope(tc.root, []string{filepath.Join(tc.typed, "internal", "x")})
		if err != nil || !slices.Equal(s.paths, []string{"internal/x"}) {
			t.Errorf("project %s, --scope below %s: %v, %v", tc.root, tc.typed, s, err)
		}
	}
	if _, err := parseLintScope(root, []string{t.TempDir()}); err == nil {
		t.Error("a directory outside the project must be refused")
	}
}
