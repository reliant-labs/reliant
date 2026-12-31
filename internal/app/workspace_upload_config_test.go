package app

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/forgetest"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

// loadAPITransferConfig loads the api root's ApiServerConfig the way the
// deployed process does: only the fields the root reaches, from flags and env.
func loadAPITransferConfig(t *testing.T) *config.ApiServerConfig {
	t.Helper()
	root, ok := config.RootNamed("api")
	require.True(t, ok)
	var reach []string
	for _, c := range root.Configs {
		if _, ok := c.Message.(*config.ApiServerConfig); ok {
			reach = c.Reach
		}
	}
	require.Contains(t, reach, "max_workspace_upload_size")
	require.Contains(t, reach, "max_folder_archive_size")
	cmd := &cobra.Command{Use: "api"}
	config.RegisterApiServerConfigFlags(cmd)
	cfg, err := config.LoadApiServerConfigReach(cmd, reach)
	require.NoError(t, err)
	return cfg
}

func loadWorkspaceUploadLimit(t *testing.T) int64 {
	t.Helper()
	return loadAPITransferConfig(t).GetMaxWorkspaceUploadSize()
}

func loadFolderArchiveLimit(t *testing.T) int64 {
	t.Helper()
	return loadAPITransferConfig(t).GetMaxFolderArchiveSize()
}

func TestWorkspaceUploadConfigFromEnv(t *testing.T) {
	require.Contains(t, parseKCLRoots(t)["api"].env, "MAX_WORKSPACE_UPLOAD_SIZE")
	t.Setenv("MAX_WORKSPACE_UPLOAD_SIZE", "")
	require.Equal(t, daemon.DefaultUploadMaxSize, loadWorkspaceUploadLimit(t))
	t.Setenv("MAX_WORKSPACE_UPLOAD_SIZE", "3145728")
	require.EqualValues(t, 3145728, loadWorkspaceUploadLimit(t))
}

func TestFolderArchiveConfigFromEnv(t *testing.T) {
	require.Contains(t, parseKCLRoots(t)["api"].env, "MAX_FOLDER_ARCHIVE_SIZE")
	t.Setenv("MAX_FOLDER_ARCHIVE_SIZE", "")
	require.Equal(t, daemon.DefaultArchiveMaxBytes, loadFolderArchiveLimit(t))
	t.Setenv("MAX_FOLDER_ARCHIVE_SIZE", "4194304")
	require.EqualValues(t, 4194304, loadFolderArchiveLimit(t))
}

// The deployed API workload's env carries both transfer caps, as the decimal
// strings the process parses: the defaults when nothing is set, and an env's
// own values when its main.k sets them.
func TestWorkspaceUploadConfigFromKCL(t *testing.T) {
	forge := forgetest.Pinned(t) // KCL is slow and skipped under -short.
	root, err := filepath.Abs("../..")
	require.NoError(t, err)
	cmd := forge.Command(t.Context(), "kcl", "eval", "deploy/kcl/testdata/workspace_upload.k", "-S", "cases")
	cmd.Dir = root
	out, err := cmd.Output()
	require.NoError(t, err, "evaluate API deployment env: %s", out)
	var cases map[string]map[string]any
	require.NoError(t, json.Unmarshal(out, &cases))
	for name, want := range map[string]struct{ upload, archive int64 }{
		"default":    {daemon.DefaultUploadMaxSize, daemon.DefaultArchiveMaxBytes},
		"configured": {3145728, 4194304},
	} {
		t.Run(name, func(t *testing.T) {
			upload, ok := cases[name]["MAX_WORKSPACE_UPLOAD_SIZE"].(string)
			require.True(t, ok)
			archive, ok := cases[name]["MAX_FOLDER_ARCHIVE_SIZE"].(string)
			require.True(t, ok)
			t.Setenv("MAX_WORKSPACE_UPLOAD_SIZE", upload)
			t.Setenv("MAX_FOLDER_ARCHIVE_SIZE", archive)
			require.Equal(t, want.upload, loadWorkspaceUploadLimit(t))
			require.Equal(t, want.archive, loadFolderArchiveLimit(t))
		})
	}
}
