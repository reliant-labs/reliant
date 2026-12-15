package cmd

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/kcleval"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

// Both sending roles must receive the shared production default and the
// operator's kill switch through the actual workload environment projection.
func TestGtmSendAsAliasDeploymentDefaultAndOverride(t *testing.T) {
	testkit.Slow(t, "renders KCL through the pinned forge", testkit.Inputs("deploy/kcl/**"))
	for _, tc := range []struct {
		selector string
		want     string
	}{
		{"shared_prod_api", "true"},
		{"shared_prod_worker", "true"},
		{"disabled_api", "false"},
		{"disabled_worker", "false"},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			var env map[string]any
			require.NoError(t, kclSelect("deploy/kcl/testdata/gtm_send_as_alias.k", tc.selector, &env,
				kcleval.Options{ProjectDir: "../../..", Binary: pinnedForge(t)}))
			require.Equal(t, tc.want, env["GTM_SEND_AS_ALIAS_ENABLED"])
		})
	}
}
