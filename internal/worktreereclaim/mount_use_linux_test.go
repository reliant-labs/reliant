//go:build linux

package worktreereclaim

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// A container that mounts a worktree, or one file of it, keeps no cwd, open
// file or mapping there, so only its mount table shows the use.
func TestProcessUse_Mounts(t *testing.T) {
	const own = "1 0 9:3 / / rw - ext4 /dev/md3 rw\n"
	for name, tc := range map[string]struct {
		self  string // the daemon's own table; own when empty
		line  string
		root  string
		holds bool
	}{
		"a file of the worktree":         {line: "70 60 9:3 /wt/a/deploy/config.yaml /app/config.yaml ro - ext4 /dev/md3 rw", root: "/wt/a", holds: true},
		"the worktree itself":            {line: "70 60 9:3 /wt/a /src rw - ext4 /dev/md3 rw", root: "/wt/a", holds: true},
		"a path with a space":            {line: `70 60 9:3 /wt/a\040b/x /src rw - ext4 /dev/md3 rw`, root: "/wt/a b", holds: true},
		"a source since replaced":        {line: "70 60 9:3 /wt/a/config.yaml//deleted /app/config.yaml rw - ext4 /dev/md3 rw", root: "/wt/a", holds: true},
		"the directory above it":         {line: "70 60 9:3 /wt /wt rw - ext4 /dev/md3 rw", root: "/wt/a"},
		"a sibling sharing its prefix":   {line: "70 60 9:3 /wt/ab /src rw - ext4 /dev/md3 rw", root: "/wt/a"},
		"the same path, another device":  {line: "70 60 9:4 /wt/a /src rw - ext4 /dev/md4 rw", root: "/wt/a"},
		"worktrees on their own volume":  {self: own + "2 1 9:4 / /wt rw - ext4 /dev/md4 rw\n", line: "70 60 9:4 /a/config.yaml /app/config.yaml ro - ext4 /dev/md4 rw", root: "/wt/a", holds: true},
		"that volume's root, not nested": {self: own + "2 1 9:4 / /wt rw - ext4 /dev/md4 rw\n", line: "70 60 9:4 / /data rw - ext4 /dev/md4 rw", root: "/wt/a"},
	} {
		t.Run(name, func(t *testing.T) {
			proc, base := procUseFixture(t)
			if tc.self != "" {
				require.NoError(t, os.WriteFile(filepath.Join(proc, "self", "mountinfo"), []byte(tc.self), 0o600))
			}
			require.NoError(t, os.WriteFile(filepath.Join(base, "mountinfo"), []byte("60 50 0:99 / / rw - overlay overlay rw\n"+tc.line+"\n"), 0o600))
			// Another user's process: the rest of the check never looks at it.
			err := checkProcessUseAt(context.Background(), proc, os.Geteuid()+1, []string{tc.root})
			if tc.holds {
				require.ErrorContains(t, err, "workspace mounted by process 123")
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestProcessUse_UnreadableMountTable(t *testing.T) {
	t.Run("the daemon's own holds", func(t *testing.T) {
		proc, _ := procUseFixture(t)
		require.NoError(t, os.Remove(filepath.Join(proc, "self", "mountinfo")))
		require.ErrorContains(t, checkProcessUseAt(context.Background(), proc, os.Geteuid(), []string{t.TempDir()}), "mount table unavailable")
	})
	t.Run("a process that has gone does not", func(t *testing.T) {
		proc, base := procUseFixture(t)
		require.NoError(t, os.Remove(filepath.Join(base, "mountinfo")))
		require.NoError(t, checkProcessUseAt(context.Background(), proc, os.Geteuid(), []string{t.TempDir()}))
	})
	t.Run("our own process holds", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads a mode-0000 file")
		}
		proc, base := procUseFixture(t)
		require.NoError(t, os.Chmod(filepath.Join(base, "mountinfo"), 0))
		require.ErrorIs(t, checkProcessUseAt(context.Background(), proc, os.Geteuid(), []string{t.TempDir()}), os.ErrPermission)
	})
}
