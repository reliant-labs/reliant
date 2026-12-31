// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/kcleval"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

// Pin the mixed-version safety boundary at the deployment projection, not
// just the proto default: all server roots must receive the default-off
// switch, and explicit enablement must reach the worker that writes links.
func TestChatPRLinksSwitchRenderedEnvironment(t *testing.T) {
	testkit.Slow(t, "evaluates deploy/kcl through `forge env kcl eval`",
		testkit.Inputs("deploy/kcl/**"))

	const fixture = "deploy/kcl/testdata/chat_pr_links_switch.k"
	const name = "RELIANT_CHAT_PR_LINKS_ENABLE_SHELL_PR_LINKS"
	kcl := kcleval.Options{ProjectDir: "../../..", Binary: pinnedForge(t)}
	for _, tc := range []struct {
		selector string
		want     string
	}{
		{"gate_default", "false"},
		{"dev", "false"},
		{"gate_on", "true"},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			var roots map[string]map[string]any
			require.NoError(t, kclSelect(fixture, tc.selector, &roots, kcl))
			for _, root := range []string{"api", "worker", "gateway"} {
				t.Run(root, func(t *testing.T) {
					env, ok := roots[root]
					require.True(t, ok, "missing server root %s", root)
					got, ok := env[name]
					require.True(t, ok, "%s projected env has no %s", root, name)
					require.Equal(t, tc.want, got)
				})
			}
		})
	}
}
