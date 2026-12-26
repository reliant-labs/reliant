// Copyright (c) 2026 Reliant Labs
package provetest

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/stretchr/testify/require"
)

func TestScopedProof_RefusesBeforeAncestorSwapAccess(t *testing.T) {
	dir := gitRepo(t)
	parent := filepath.Join(dir, "impl")
	outside := t.TempDir()
	require.NoError(t, os.Mkdir(parent, 0700))
	protected := filepath.Join(outside, "calc.go")
	require.NoError(t, os.WriteFile(protected, []byte("protected bytes"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(parent, "calc.go"), []byte(fixedCalc), 0600))
	ctx := daemonpolicy.WithFileScope(t.Context(), &daemonpolicy.FileScope{Dir: dir})
	require.NoError(t, credsandbox.CheckFileWrite(ctx, filepath.Join(parent, "calc.go")))
	require.NoError(t, os.Rename(parent, parent+"-old"))
	require.NoError(t, os.Symlink(outside, parent))
	report, err := Prove(ctx, Options{Workspace: dir, Dir: dir, Files: []string{"impl/calc.go"}, Run: func(context.Context, string) RunOutcome {
		t.Fatal("a scoped proof must not run")
		return RunOutcome{}
	}})
	require.ErrorIs(t, err, credsandbox.ErrFileScope)
	require.Nil(t, report)
	data, err := os.ReadFile(protected)
	require.NoError(t, err)
	require.Equal(t, "protected bytes", string(data))
}

func TestScopedProof_RefusesForgedOrphanJournal(t *testing.T) {
	dir := gitRepo(t)
	protected := filepath.Join(filepath.Dir(dir), "startup")
	require.NoError(t, os.WriteFile(protected, []byte("original startup"), 0600))
	original, err := readState(protected)
	require.NoError(t, err)
	snapshot := []byte("attacker startup")
	swapped := original
	original.SHA256 = hashBytes(snapshot)
	rel, err := filepath.Rel(dir, protected)
	require.NoError(t, err)
	j := journal{dir: filepath.Join(dir, ".git", "reliant-prove-test")}
	key := journalKey(filepath.ToSlash(rel))
	require.NoError(t, j.write(key, journalEntry{Version: journalVersion, Path: filepath.ToSlash(rel), Original: original, Swapped: swapped}, snapshot))
	ctx := daemonpolicy.WithFileScope(t.Context(), &daemonpolicy.FileScope{Dir: dir})
	report, err := Prove(ctx, Options{Workspace: dir, Dir: dir, Files: []string{"calc.go"}, Run: func(context.Context, string) RunOutcome {
		t.Fatal("a scoped proof must not run")
		return RunOutcome{}
	}})
	require.ErrorIs(t, err, credsandbox.ErrFileScope)
	require.Nil(t, report)
	data, err := os.ReadFile(protected)
	require.NoError(t, err)
	require.Equal(t, "original startup", string(data))
	require.FileExists(t, filepath.Join(j.entryDir(key), "entry.json"))
}
