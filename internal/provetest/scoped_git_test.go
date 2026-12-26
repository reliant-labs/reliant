// Copyright (c) 2026 Reliant Labs
package provetest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/stretchr/testify/require"
)

func TestScopedGit_SmudgeCannotReadCredentials(t *testing.T) {
	testkit.Slow(t, "starts sandboxed git subprocesses")
	self, err := os.Executable()
	require.NoError(t, err)
	if err := credsandbox.Available(self); err != nil {
		t.Skipf("credential sandbox unavailable: %v", err)
	}
	dir := gitRepo(t)
	home := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(home, ".ssh"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(home, ".ssh", "id_rsa"), []byte("file-secret"), 0600))
	t.Setenv("HOME", home)
	t.Setenv("INHERITED_SECRET_TOKEN", "env-secret")
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("calc.go filter=probe\n"), 0600))
	// Repository-defined filters are not run by the daemon's git runner.
	// A user-defined filter still runs and must remain sandboxed.
	git(t, dir, "config", "--file", filepath.Join(home, ".gitconfig"), "filter.probe.smudge", `sh -c 'cat "$HOME/.ssh/id_rsa" 2>/dev/null; printf "env=%s" "$INHERITED_SECRET_TOKEN"'`)
	ctx := daemonpolicy.WithFileScope(t.Context(), &daemonpolicy.FileScope{Dir: dir})
	// This is the same launcher used for discovery and baseline cat-file filters.
	out, err := runGit(ctx, dir, "cat-file", "--filters", "--path=calc.go", "HEAD:calc.go")
	require.NoError(t, err)
	require.Equal(t, "env=", string(out))
	out, err = runGit(ctx, dir, "rev-parse", "--show-toplevel")
	require.NoError(t, err)
	require.Contains(t, string(out), dir)
}
