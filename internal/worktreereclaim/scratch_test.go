// Copyright (c) 2026 Reliant Labs
package worktreereclaim

import (
	"os"
	"path/filepath"
	"testing"
)

// The .keep files that count are the ones at the top of the chat's directory
// and of a sub-agent's directory in it.
func TestKeptScratchDir(t *testing.T) {
	t.Parallel()
	const agent = "0b1f2c3d-4e5f-5a6b-8c7d-9e0f1a2b3c4d"
	for name, tc := range map[string]struct{ keep, path, want string }{
		"chat":                      {"c1", "c1/a/b/wt", "c1"},
		"chat directory itself":     {"c1", "c1", "c1"},
		"agent":                     {"c1/" + agent, "c1/" + agent + "/wt", "c1/" + agent},
		"another agent":             {"c1/" + agent, "c1/wt", ""},
		"another chat":              {"c2", "c1/wt", ""},
		"a directory of the chat":   {"c1/notes", "c1/notes/wt", ""},
		"the worktree's own .keep":  {"c1/wt", "c1/wt", ""},
		"the scratch root":          {".", "c1/wt", ""},
		"a path outside of scratch": {"c1", "../elsewhere/wt", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := filepath.Join(resolvePath(t.TempDir()), "scratch")
			path := filepath.Join(root, filepath.FromSlash(tc.path))
			if err := os.MkdirAll(path, 0o755); err != nil {
				t.Fatal(err)
			}
			write(t, filepath.Join(root, filepath.FromSlash(tc.keep), KeepFile), "")
			want := ""
			if tc.want != "" {
				want = filepath.Join(root, filepath.FromSlash(tc.want))
			}
			if got := KeptScratchDir(root, path); got != want {
				t.Fatalf("KeptScratchDir = %q, want %q", got, want)
			}
		})
	}
}

// A .keep that cannot be read counts as there.
func TestKeptScratchDir_UnreadableCounts(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root reads every directory")
	}
	root := resolvePath(t.TempDir())
	chat := filepath.Join(root, "c1")
	if err := os.MkdirAll(filepath.Join(chat, "wt"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(chat, 0o600); err != nil { // listed, not searched
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(chat, 0o755) })
	if got := KeptScratchDir(root, filepath.Join(chat, "wt")); got != chat {
		t.Fatalf("KeptScratchDir = %q, want %q", got, chat)
	}
}
