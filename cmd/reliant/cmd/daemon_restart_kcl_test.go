// Copyright (c) 2026 Reliant Labs
package cmd

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/kcleval"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

func TestDaemonRestartProjectsThroughKCL(t *testing.T) {
	testkit.Slow(t, "evaluates deployed command selection through forge kcl eval", testkit.Inputs("deploy/kcl/**"))
	project := kcleval.Options{ProjectDir: "../../..", Binary: pinnedForge(t)}
	var cases map[string]map[string]any
	require.NoError(t, kclSelect("deploy/kcl/testdata/daemon_restart.k", "cases", &cases, project))
	for key, want := range map[string]string{
		"DAEMON_DATA_DIR":            "/restart-data",
		"RELIANT_INSTANCE_ACCOUNT":   "restart-account",
		"RELIANT_INSTANCE_WORKSPACE": "/restart-workspace",
	} {
		require.Equal(t, want, cases["restart"][key], key)
	}
	require.NotContains(t, cases["restart"], "RELIANT_TOKEN")
	// Env values for secrets are references, never strings; no credential
	// reference from the root or CLI config may leak into this command.
	for key, value := range cases["restart"] {
		require.IsType(t, "", value, key)
	}
	require.Equal(t, cases["daemon_before"], cases["daemon"])
	require.Equal(t, "/daemon-data", cases["daemon"]["DAEMON_DATA_DIR"])
	require.Equal(t, cases["server_before"], cases["server"])

	var rejected map[string]any
	err := kclSelect("deploy/kcl/testdata/daemon_restart_secret.k", "rejected", &rejected, project)
	require.ErrorContains(t, err, "UNDECLARED_RESTART_SECRET")
	require.ErrorContains(t, err, "config_secrets")
}
