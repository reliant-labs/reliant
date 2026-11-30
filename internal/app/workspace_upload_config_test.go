package app

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/forgetest"
	"github.com/reliant-labs/reliant/pkg/config"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

func loadWorkspaceUploadLimit(t *testing.T) int64 {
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
	cmd := &cobra.Command{Use: "api"}
	config.RegisterApiServerConfigFlags(cmd)
	cfg, err := config.LoadApiServerConfigReach(cmd, reach)
	require.NoError(t, err)
	return cfg.GetMaxWorkspaceUploadSize()
}

func TestWorkspaceUploadConfigFromEnv(t *testing.T) {
	require.Contains(t, parseKCLRoots(t)["api"].env, "MAX_WORKSPACE_UPLOAD_SIZE")
	t.Setenv("MAX_WORKSPACE_UPLOAD_SIZE", "")
	require.Equal(t, daemon.DefaultUploadMaxSize, loadWorkspaceUploadLimit(t))
	t.Setenv("MAX_WORKSPACE_UPLOAD_SIZE", "3145728")
	require.EqualValues(t, 3145728, loadWorkspaceUploadLimit(t))
}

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
	for name, want := range map[string]int64{"default": daemon.DefaultUploadMaxSize, "configured": 3145728} {
		t.Run(name, func(t *testing.T) {
			value, ok := cases[name]["MAX_WORKSPACE_UPLOAD_SIZE"].(string)
			require.True(t, ok)
			t.Setenv("MAX_WORKSPACE_UPLOAD_SIZE", value)
			require.Equal(t, want, loadWorkspaceUploadLimit(t))
		})
	}
}
