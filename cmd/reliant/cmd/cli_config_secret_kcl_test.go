// Copyright (c) 2026 Reliant Labs
package cmd

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/kcleval"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

// TestSecretLoadsCLIConfigThroughKCL pins the deployment selector independently
// of the Go loader: removing secret from CLIConfig's subtrees must fail here.
func TestSecretLoadsCLIConfigThroughKCL(t *testing.T) {
	testkit.Slow(t, "evaluates deploy/kcl through forge kcl eval",
		testkit.Inputs("deploy/kcl/**"))
	project := kcleval.Options{ProjectDir: "../../..", Binary: pinnedForge(t)}
	var cases map[string]map[string]any
	require.NoError(t, kclSelect("deploy/kcl/testdata/cli_config_secret.k", "cases", &cases, project))

	for _, name := range []string{"explicit", "with_token"} {
		require.Equal(t, "https://api.example.test", cases[name]["RELIANT_SERVER_URL"], name)
		require.Equal(t, "https://gateway.example.test", cases[name]["RELIANT_GATEWAY_URL"], name)
	}
	require.Equal(t, cases["default_cli_config"], cases["missing_cli_config"],
		"a secret workload with no cli_config gets CLIConfig's defaults")
	require.NotEmpty(t, cases["missing_cli_config"]["RELIANT_SERVER_URL"])
	require.NotEmpty(t, cases["missing_cli_config"]["RELIANT_GATEWAY_URL"])
	require.NotContains(t, cases["outside_subtrees"], "RELIANT_SERVER_URL")

	// Even an explicitly configured token is projected only when the workload
	// declares it in config_secrets, and then only as a reference, not a value.
	for _, name := range []string{"explicit", "missing_cli_config", "default_cli_config", "outside_subtrees"} {
		require.NotContains(t, cases[name], "RELIANT_TOKEN", name)
	}
	require.Equal(t, map[string]any{
		"name":      "cli-credentials",
		"key":       "access-token",
		"store_key": "RELIANT_TOKEN",
		"optional":  true,
	}, cases["with_token"]["RELIANT_TOKEN"])
	delete(cases["with_token"], "RELIANT_TOKEN")
	require.Equal(t, cases["explicit"], cases["with_token"], "opting into a token changes no other environment")
}
