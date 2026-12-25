// Copyright (c) 2026 Reliant Labs
package cliupdate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// A build without the selfupdate_e2e tag, as this one, has nothing that can
// redirect the release channel or replace its verifier: the hook is nil after
// every init has run, and the file that sets it, the only one that reads the
// test's variables, is not compiled.
func TestNormalBuildHasNoSelfUpdateTestHook(t *testing.T) {
	require.Nil(t, daemonTestHook)
}

// Only the test's own build asks for the tag: no recipe that makes a binary
// anybody else runs names it.
func TestNoBuildRecipeSetsTheSelfUpdateE2ETag(t *testing.T) {
	const root = "../../"
	for _, recipes := range []string{
		"Taskfile.yml", ".goreleaser.yml", "forge.yaml", "Dockerfile*",
		".github/workflows/*.yml", ".github/actions/*/*.yml", "scripts/*.sh", "deploy/kcl/*/*.k", "electron/package.json",
	} {
		files, err := filepath.Glob(root + recipes)
		require.NoError(t, err)
		require.NotEmpty(t, files, "%s names no build recipe any more", recipes)
		for _, name := range files {
			body, err := os.ReadFile(name)
			require.NoError(t, err)
			require.NotContains(t, string(body), "selfupdate_e2e", "%s builds reliant with the self-update test hook", name)
		}
	}
}
