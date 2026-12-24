// Copyright (c) 2025 Reliant Labs

package filetree

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func listFiles(t *testing.T, opts FileListOptions) ([]string, bool) {
	t.Helper()
	var got []string
	truncated, err := WalkFiles(opts, func(rel string) { got = append(got, rel) })
	require.NoError(t, err)
	return got, truncated
}

func writeFiles(t *testing.T, root string, files ...string) {
	t.Helper()
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o644))
	}
}

// Every file a person names is listed, however deep: the tree walk this
// replaces for the quick file open stopped at a depth and node boundary and
// left folders unexpanded.
func TestWalkFiles_ListsEveryFileAtAnyDepth(t *testing.T) {
	root := t.TempDir()
	deep := "a/b/c/d/e/f/g/h/i/j/k/deep.go"
	writeFiles(t, root, "README.md", deep, "src/app.ts", "src/lib/util.ts")

	got, truncated := listFiles(t, FileListOptions{Root: root})
	assert.False(t, truncated)
	assert.ElementsMatch(t, []string{"README.md", deep, "src/app.ts", "src/lib/util.ts"}, got)
}

// .gitignore applies everywhere, hidden directories included: a tracked
// hidden file is found, an ignored hidden directory and file are not, and the
// skip set is never entered.
func TestWalkFiles_HonoursGitignoreAndTheSkipSet(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, ".git"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".forge/\n.env\n*.log\n"), 0o644))
	writeFiles(t, root,
		".github/workflows/ci.yml",
		".forge/logs/dev/api.log",
		".env",
		"debug.log",
		"node_modules/pkg/index.js",
		"src/main.go",
	)

	got, _ := listFiles(t, FileListOptions{Root: root})
	assert.ElementsMatch(t, []string{".gitignore", ".github/workflows/ci.yml", "src/main.go"}, got)
}

// A symlink to a file is listed; a symlinked directory is not followed.
func TestWalkFiles_FollowsNoDirectoryLinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeFiles(t, root, "real/a.ts")
	writeFiles(t, outside, "secret.txt")
	require.NoError(t, os.Symlink(filepath.Join(root, "real", "a.ts"), filepath.Join(root, "alias.ts")))
	require.NoError(t, os.Symlink(outside, filepath.Join(root, "linked")))
	require.NoError(t, os.Symlink(filepath.Join(root, "missing"), filepath.Join(root, "dangling")))

	got, truncated := listFiles(t, FileListOptions{Root: root})
	assert.False(t, truncated)
	assert.ElementsMatch(t, []string{"alias.ts", "real/a.ts"}, got)
}

// The entry budget and the deadline stop the walk and say so.
func TestWalkFiles_ReportsTruncation(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, "a.txt", "b.txt", "c/d.txt", "c/e.txt")

	got, truncated := listFiles(t, FileListOptions{Root: root, MaxEntries: 2})
	assert.True(t, truncated)
	assert.Len(t, got, 2)

	got, truncated = listFiles(t, FileListOptions{Root: root, Deadline: time.Now().Add(-time.Second)})
	assert.True(t, truncated, "past the deadline no directory below the root is read")
	assert.ElementsMatch(t, []string{"a.txt", "b.txt"}, got, "the root itself is always listed")
}

func TestWalkFiles_FailsOnlyForAnUnreadableRoot(t *testing.T) {
	_, err := WalkFiles(FileListOptions{Root: filepath.Join(t.TempDir(), "missing")}, func(string) {})
	assert.Error(t, err)
}
