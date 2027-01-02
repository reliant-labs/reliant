// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/kcleval"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

// TestTaskLoadsCLIConfigThroughKCL exercises the shared deployment selector,
// not the Go config loader: removing task from CLIConfig's subtrees must fail.
func TestTaskLoadsCLIConfigThroughKCL(t *testing.T) {
	testkit.Slow(t, "evaluates deploy/kcl through `forge kcl eval`",
		testkit.Inputs("deploy/kcl/**"))
	project := kcleval.Options{ProjectDir: "../../..", Binary: pinnedForge(t)}
	const fixture = "deploy/kcl/testdata/cli_config_task.k"

	var env map[string]any
	require.NoError(t, kclSelect(fixture, "task_list", &env, project))
	require.Equal(t, "https://api.example.test", env["RELIANT_SERVER_URL"], "task's env carries CLIConfig: %v", env)
	require.Equal(t, "https://gateway.example.test", env["RELIANT_GATEWAY_URL"])

	// Omitting cli_config must project the same connection defaults as an
	// explicit CLIConfig {}, rather than omit the CLI connection entirely.
	var unset, defaults map[string]any
	require.NoError(t, kclSelect(fixture, "missing_cli_config", &unset, project))
	require.NoError(t, kclSelect(fixture, "default_cli_config", &defaults, project))
	require.Equal(t, defaults, unset, "a task workload with no cli_config gets CLIConfig's defaults")
	require.NotEmpty(t, unset["RELIANT_SERVER_URL"], "the default projection carries the CLI connection: %v", unset)
}
