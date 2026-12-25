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
