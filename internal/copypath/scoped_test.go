// Copyright (c) 2026 Reliant Labs
package copypath

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/stretchr/testify/require"
)

func TestCopyWithRead_SourceSwap(t *testing.T) {
	for _, recursive := range []bool{false, true} {
		for _, afterOpen := range []bool{false, true} {
			t.Run(fmtName(recursive, afterOpen), func(t *testing.T) {
				base := t.TempDir()
				home, src, dst := filepath.Join(base, "home"), filepath.Join(base, "src"), filepath.Join(base, "dst")
				hidden := filepath.Join(home, ".ssh")
				require.NoError(t, os.MkdirAll(hidden, 0700))
				require.NoError(t, os.MkdirAll(filepath.Join(src, "tree"), 0700))
				require.NoError(t, os.MkdirAll(dst, 0700))
				t.Setenv("HOME", home)
				secret := filepath.Join(hidden, "key")
				require.NoError(t, os.WriteFile(secret, []byte("hidden bytes"), 0600))
				entry := "file"
				if recursive {
					entry = "tree/file"
				}
				source := filepath.Join(src, entry)
				require.NoError(t, os.WriteFile(source, []byte("allowed bytes"), 0600))
				scope := &daemonpolicy.FileScope{Dir: src}
				rules := credsandbox.FileRulesFor(t.Context(), scope)
				require.NoError(t, rules.CheckReadTree(src))
				swapped := false
				swap := func() {
					require.NoError(t, os.Remove(source))
					require.NoError(t, os.Symlink(secret, source))
					swapped = true
				}
				open := func(path string) (*os.File, error) {
					if path == source && !afterOpen {
						swap()
					}
					f, err := rules.OpenRead(path)
					if path == source && afterOpen && err == nil {
						swap()
					}
					return f, err
				}
				top := entry
				if recursive {
					top = "tree"
				}
				result := CopyWithRead(src, dst, []string{top}, open)
				require.True(t, swapped)
				if afterOpen {
					require.Empty(t, result.Failed)
					data, err := os.ReadFile(filepath.Join(dst, entry))
					require.NoError(t, err)
					require.Equal(t, "allowed bytes", string(data))
				} else {
					require.Len(t, result.Failed, 1)
					require.ErrorIs(t, result.Failed[0].Err, credsandbox.ErrFileScope)
					require.NoFileExists(t, filepath.Join(dst, entry))
				}
			})
		}
	}
}

// A tracked symlink in a checkout must not turn a nested copy_files entry
// into a write (or removal) outside the new workspace.
func TestCopyWithRead_DestinationAncestorEscape(t *testing.T) {
	for _, entry := range []string{"parent/file", "parent/new/file", "parent/tree", "parent/node_modules"} {
		t.Run(entry, func(t *testing.T) {
			base := t.TempDir()
			src, dst, outside := filepath.Join(base, "src"), filepath.Join(base, "dst"), filepath.Join(base, "outside")
			require.NoError(t, os.MkdirAll(filepath.Join(src, "parent/new"), 0700))
			require.NoError(t, os.MkdirAll(dst, 0700))
			require.NoError(t, os.MkdirAll(filepath.Join(outside, "new"), 0700))
			for _, root := range []string{filepath.Join(src, "parent"), outside} {
				for _, name := range []string{"file", "new/file", "tree/child", "node_modules/.tmp/build", "node_modules/pkg/index.js"} {
					p := filepath.Join(root, name)
					require.NoError(t, os.MkdirAll(filepath.Dir(p), 0700))
					require.NoError(t, os.WriteFile(p, []byte(root), 0600))
				}
			}
			require.NoError(t, os.Symlink(outside, filepath.Join(dst, "parent")))
			result := CopyWithRead(src, dst, []string{entry}, os.Open)
			require.Len(t, result.Failed, 1)
			require.Empty(t, result.Copied)
			for _, name := range []string{"file", "new/file", "tree/child", "node_modules/.tmp/build", "node_modules/pkg/index.js"} {
				data, err := os.ReadFile(filepath.Join(outside, name))
				require.NoError(t, err)
				require.Equal(t, outside, string(data))
			}
		})
	}
}

func TestCopyWithRead_DestinationSwapDuringRecursiveCopy(t *testing.T) {
	base := t.TempDir()
	src, dst, outside := filepath.Join(base, "src"), filepath.Join(base, "dst"), filepath.Join(base, "outside")
	for _, dir := range []string{filepath.Join(src, "tree"), dst, outside} {
		require.NoError(t, os.MkdirAll(dir, 0700))
	}
	require.NoError(t, os.WriteFile(filepath.Join(src, "tree/file"), []byte("source"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(outside, "file"), []byte("unchanged"), 0600))
	open := func(path string) (*os.File, error) {
		if path == filepath.Join(src, "tree/file") {
			require.NoError(t, os.Rename(filepath.Join(dst, "tree"), filepath.Join(dst, "saved")))
			require.NoError(t, os.Symlink(outside, filepath.Join(dst, "tree")))
		}
		return os.Open(path)
	}
	result := CopyWithRead(src, dst, []string{"tree"}, open)
	require.Len(t, result.Failed, 1)
	data, err := os.ReadFile(filepath.Join(outside, "file"))
	require.NoError(t, err)
	require.Equal(t, "unchanged", string(data))
}

func TestCopyWithRead_NodeModulesBuildState(t *testing.T) {
	base := t.TempDir()
	src, dst, outside := filepath.Join(base, "src"), filepath.Join(base, "dst"), filepath.Join(base, "outside")
	for _, dir := range []string{filepath.Join(src, "node_modules/.tmp"), filepath.Join(src, "node_modules/pkg"), dst, outside} {
		require.NoError(t, os.MkdirAll(dir, 0700))
	}
	for _, name := range []string{".tmp/build", "cache.tsbuildinfo", "pkg/index.js"} {
		require.NoError(t, os.WriteFile(filepath.Join(src, "node_modules", name), []byte("source"), 0600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(outside, "keep"), []byte("unchanged"), 0600))
	require.NoError(t, os.Symlink(outside, filepath.Join(src, "node_modules/.cache")))
	require.NoError(t, os.Symlink("pkg/index.js", filepath.Join(src, "node_modules/link")))
	result := CopyWithRead(src, dst, []string{"node_modules"}, os.Open)
	require.Empty(t, result.Failed)
	require.Equal(t, []string{"node_modules"}, result.Copied)
	require.Len(t, result.Stale, 1)
	for _, name := range []string{".tmp", ".cache", "cache.tsbuildinfo"} {
		_, err := os.Lstat(filepath.Join(dst, "node_modules", name))
		require.True(t, os.IsNotExist(err))
	}
	data, err := os.ReadFile(filepath.Join(dst, "node_modules/link"))
	require.NoError(t, err)
	require.Equal(t, "source", string(data))
	data, err = os.ReadFile(filepath.Join(outside, "keep"))
	require.NoError(t, err)
	require.Equal(t, "unchanged", string(data))
}

func TestDropBuildStateInRoot_DestinationEscape(t *testing.T) {
	base := t.TempDir()
	dst, outside := filepath.Join(base, "dst"), filepath.Join(base, "outside")
	require.NoError(t, os.MkdirAll(dst, 0700))
	require.NoError(t, os.MkdirAll(filepath.Join(outside, ".tmp"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(outside, ".tmp/build"), []byte("unchanged"), 0600))
	require.NoError(t, os.Symlink(outside, filepath.Join(dst, "node_modules")))
	root, err := os.OpenRoot(dst)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, root.Close()) })
	require.Error(t, dropBuildStateInRoot(root, "node_modules"))
	data, err := os.ReadFile(filepath.Join(outside, ".tmp/build"))
	require.NoError(t, err)
	require.Equal(t, "unchanged", string(data))
}

func fmtName(recursive, afterOpen bool) string {
	name := "file"
	if recursive {
		name = "recursive-child"
	}
	if afterOpen {
		return name + "-after-open"
	}
	return name + "-before-open"
}
