// Copyright (c) 2026 Reliant Labs
package tools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/stretchr/testify/require"
)

func TestScopedDirectFiles_SwapAfterAuthorization(t *testing.T) {
	for _, parent := range []bool{false, true} {
		t.Run(map[bool]string{false: "file", true: "parent"}[parent], func(t *testing.T) {
			base, err := filepath.EvalSymlinks(t.TempDir())
			require.NoError(t, err)
			home := filepath.Join(base, "home")
			cache := filepath.Join(base, "cache")
			wt := filepath.Join(cache, "run", "wt")
			hidden := filepath.Join(home, ".ssh")
			require.NoError(t, os.MkdirAll(hidden, 0700))
			require.NoError(t, os.MkdirAll(filepath.Join(wt, ".reliant"), 0700))
			t.Setenv("HOME", home)
			t.Setenv("XDG_CACHE_HOME", cache)
			ctx := daemonpolicy.WithFileScope(t.Context(), &daemonpolicy.FileScope{Dir: wt, WritableCheckouts: []string{wt}})
			path := filepath.Join(wt, ".reliant", "project-meta.yaml")
			protected := filepath.Join(hidden, "project-meta.yaml")
			require.NoError(t, os.WriteFile(protected, []byte("secret"), 0600))
			require.NoError(t, os.WriteFile(path, []byte("version: '1.0'"), 0600))
			require.NoError(t, credsandbox.CheckFileRead(ctx, path))
			target, err := credsandbox.FileRulesFor(ctx, daemonpolicy.FileScopeFromContext(ctx)).Target(path)
			require.NoError(t, err)
			defer target.Close()
			if parent {
				require.NoError(t, os.Rename(filepath.Dir(path), filepath.Join(wt, "old")))
				require.NoError(t, os.Symlink(hidden, filepath.Dir(path)))
			} else {
				require.NoError(t, os.Remove(path))
				require.NoError(t, os.Symlink(protected, path))
			}
			_, err = loadScopedMetadata(ctx, path)
			require.ErrorIs(t, err, credsandbox.ErrFileScope)
			_, ok := readScopedSourcePreview(ctx, codeLocation{Path: path, Line: 1}, 30)
			require.False(t, ok)
			require.Error(t, writeMetadataTarget(target, []byte("poison")))
			data, err := os.ReadFile(protected)
			require.NoError(t, err)
			require.Equal(t, "secret", string(data))
		})
	}
}
