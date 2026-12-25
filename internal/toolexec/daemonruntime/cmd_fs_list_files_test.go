// Copyright (c) 2025 Reliant Labs
package daemonruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runListFiles(t *testing.T, req fsListFilesRequest) fsListFilesResponse {
	t.Helper()
	payload, err := json.Marshal(req)
	require.NoError(t, err)
	out, err := handleFSListFiles(context.Background(), payload)
	require.NoError(t, err)
	var resp fsListFilesResponse
	require.NoError(t, json.Unmarshal(out, &resp))
	return resp
}

func listFilesFixture(t *testing.T, files ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte("x"), 0o644))
	}
	return root
}

func TestFSListFiles_ListsEveryFile(t *testing.T) {
	root := listFilesFixture(t, "README.md", "src/app.tsx", "src/deep/a/b/c/d/e/f/g/QuickFileOpen.tsx")

	resp := runListFiles(t, fsListFilesRequest{Path: root, ViewerRoot: root})
	assert.False(t, resp.Truncated)
	assert.ElementsMatch(t, []string{"README.md", "src/app.tsx", "src/deep/a/b/c/d/e/f/g/QuickFileOpen.tsx"}, resp.Paths)
}

// With a query the daemon returns only the best matches, ranked as the web
// picker ranks its own list: the file name before the folders, a substring
// before scattered letters.
func TestFSListFiles_QueryReturnsTheBestMatchesFirst(t *testing.T) {
	root := listFilesFixture(t,
		"docs/quickfileopen-notes/readme.md",
		"src/components/Layout/QuickFileOpen.tsx",
		"src/q/u/i/c/k.ts",
		"src/unrelated.go",
	)

	resp := runListFiles(t, fsListFilesRequest{Path: root, Query: "QuickFileOpen"})
	assert.Equal(t, []string{"src/components/Layout/QuickFileOpen.tsx", "docs/quickfileopen-notes/readme.md"}, resp.Paths)
	assert.False(t, resp.Truncated)

	resp = runListFiles(t, fsListFilesRequest{Path: root, Query: "QuickFileOpen", Limit: 1})
	assert.Equal(t, []string{"src/components/Layout/QuickFileOpen.tsx"}, resp.Paths, "the limit keeps the best")
	assert.True(t, resp.Truncated, "more matched than were returned")
}

func TestFSListFiles_LimitTruncatesTheFullList(t *testing.T) {
	var files []string
	for i := 0; i < 5; i++ {
		files = append(files, fmt.Sprintf("f%d.txt", i))
	}
	root := listFilesFixture(t, files...)

	resp := runListFiles(t, fsListFilesRequest{Path: root, Limit: 3})
	assert.Len(t, resp.Paths, 3)
	assert.True(t, resp.Truncated)
}

func TestFSListFiles_RefusesACredentialStore(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	t.Setenv("HOME", home)
	ssh := filepath.Join(home, ".ssh")
	require.NoError(t, os.MkdirAll(ssh, 0o700))

	payload, err := json.Marshal(fsListFilesRequest{Path: ssh, ViewerRoot: t.TempDir()})
	require.NoError(t, err)
	_, err = handleFSListFiles(context.Background(), payload)
	assert.Error(t, err)
}

func TestMatchFilePath(t *testing.T) {
	name, ok := matchFilePath("src/Layout/QuickFileOpen.tsx", "quick")
	require.True(t, ok)
	dirOnly, ok := matchFilePath("quick/other.ts", "quick")
	require.True(t, ok)
	scattered, ok := matchFilePath("src/q-u-i-c-k.ts", "quick")
	require.True(t, ok)
	// As the web picker ranks: anything in the file name beats the folders,
	// and a substring beats the same letters scattered.
	assert.Greater(t, name, scattered)
	assert.Greater(t, scattered, dirOnly)

	_, ok = matchFilePath("src/app.ts", "zzz")
	assert.False(t, ok)
}
