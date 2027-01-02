// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/kcleval"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/handlers/sharing"
)

// TestChatCollaborationGateReachesTheSharingHandler pins the rollout gate for
// granting people access to a chat (control-plane
// docs/design/chat-collaboration.md §12) on the path production takes. dev,
// as this repo renders it, ships it off. An env's KCL
// (config_gen.workloadEnvMap for the api root) projects
// RELIANT_CHAT_COLLABORATION_ENABLED, `server api` loads its ApiServerConfig
// from it, and newSharing hands its chat_collaboration block to the sharing
// handler. At the schema default it is "false" and SetChatMember is refused:
// no grant exists before every replica and worker reads them. The handler
// tests inject the block directly, so without this a flipped default or a
// dropped env-map entry would go unseen. The same path also pins chat_follow:
// it ships false at the schema default and in dev, and an explicit opt-in must
// reach ChatFollowConfig through the api root's allowed environment list.
func TestChatCollaborationGateReachesTheSharingHandler(t *testing.T) {
	testkit.Slow(t, "evaluates deploy/kcl through `forge env kcl eval`",
		testkit.Inputs("deploy/kcl/**"))

	const fixture = "deploy/kcl/testdata/chat_collaboration_gate.k"
	const name = "RELIANT_CHAT_COLLABORATION_ENABLED"
	kcl := kcleval.Options{ProjectDir: "../../..", Binary: pinnedForge(t)}
	for _, tc := range []struct {
		selector string
		wantEnv  string
		wantOn   bool
	}{
		{"gate_default", "false", false},
		{"dev_api", "false", false},
		{"gate_on", "true", true},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			var env map[string]any
			require.NoError(t, kclSelect(fixture, tc.selector, &env, kcl))
			isolateServerAPIConfigEnv(t)
			for _, gate := range []string{name, "RELIANT_CHAT_FOLLOW_ENABLED"} {
				got, ok := env[gate]
				require.True(t, ok, "the api server's projected env has no %s: %v", gate, env)
				require.Equal(t, tc.wantEnv, got, gate)
				t.Setenv(gate, got.(string))
			}
			cmd, _, err := NewRootCmd().Find([]string{"server", "api"})
			require.NoError(t, err)
			api, err := config.LoadApiServerConfig(cmd)
			require.NoError(t, err)
			assert.Equal(t, tc.wantOn, sharing.GrantsAllowed(api.GetChatCollaboration()), "grants allowed")
			assert.Equal(t, tc.wantOn, api.GetChatFollow().GetEnabled(), "project following enabled")
		})
	}
}

// A chat may follow its project only with chat_follow.enabled, which no env
// sets: once it has been on, no older release may run again.
func TestChatFollowGateIsOffByDefault(t *testing.T) {
	isolateServerAPIConfigEnv(t)
	cmd, _, err := NewRootCmd().Find([]string{"server", "api"})
	require.NoError(t, err)
	api, err := config.LoadApiServerConfig(cmd)
	require.NoError(t, err)
	assert.False(t, api.GetChatFollow().GetEnabled())

	t.Setenv("RELIANT_CHAT_FOLLOW_ENABLED", "true")
	api, err = config.LoadApiServerConfig(cmd)
	require.NoError(t, err)
	assert.True(t, api.GetChatFollow().GetEnabled())
}

// Unset, as every env ships today, the API server's sharing handler gets the
// gate off. The fast half of the test above: no KCL, just the load.
func TestChatCollaborationGateIsOffByDefault(t *testing.T) {
	isolateServerAPIConfigEnv(t)
	cmd, _, err := NewRootCmd().Find([]string{"server", "api"})
	require.NoError(t, err)
	api, err := config.LoadApiServerConfig(cmd)
	require.NoError(t, err)
	assert.False(t, sharing.GrantsAllowed(api.GetChatCollaboration()))

	t.Setenv("RELIANT_CHAT_COLLABORATION_ENABLED", "true")
	api, err = config.LoadApiServerConfig(cmd)
	require.NoError(t, err)
	assert.True(t, sharing.GrantsAllowed(api.GetChatCollaboration()))
}
