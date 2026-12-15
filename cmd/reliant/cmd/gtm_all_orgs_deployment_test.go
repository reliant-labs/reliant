package cmd

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/kcleval"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

func TestGtmAllOrgsDeploymentDefaultAndOverrides(t *testing.T) {
	testkit.Slow(t, "renders KCL through the pinned forge", testkit.Inputs("deploy/kcl/**"))
	for _, tc := range []struct {
		selector string
		want     string
	}{
		{"default_api", "false"},
		{"default_worker", "false"},
		{"enabled_api", "true"},
		{"enabled_worker", "true"},
		{"disabled_api", "false"},
		{"disabled_worker", "false"},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			var env map[string]any
			require.NoError(t, kclSelect("deploy/kcl/testdata/gtm_all_orgs.k", tc.selector, &env,
				kcleval.Options{ProjectDir: "../../..", Binary: pinnedForge(t)}))
			require.Equal(t, tc.want, env["GTM_ALL_ORGS"])
		})
	}
}
