package cmd

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/kcleval"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/stretchr/testify/require"
)

// Pin the shared/prod default and explicit settings through the workload's
// rendered env and the API root's config loader, not just the proto defaults.
func TestServiceAccountRunLimitsReachAPI(t *testing.T) {
	testkit.Slow(t, "renders KCL through the pinned forge", testkit.Inputs("deploy/kcl/**"))
	names := []string{
		"RELIANT_SERVICE_ACCOUNT_KEY_STARTS_PER_MINUTE",
		"RELIANT_SERVICE_ACCOUNT_KEY_MAX_ACTIVE_RUNS",
		"RELIANT_SERVICE_ACCOUNT_ORG_STARTS_PER_MINUTE",
		"RELIANT_SERVICE_ACCOUNT_ORG_MAX_ACTIVE_RUNS",
	}
	for _, tc := range []struct {
		selector string
		env      []string
		want     []int32
	}{
		{"shared_prod_api", []string{"20", "10", "60", "25"}, []int32{20, 10, 60, 25}},
		{"dev_api", []string{"20", "10", "60", "25"}, []int32{20, 10, 60, 25}},
		{"overridden_api", []string{"7", "8", "9", "11"}, []int32{7, 8, 9, 11}},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			var env map[string]any
			require.NoError(t, kclSelect("deploy/kcl/testdata/service_account_run_limits.k", tc.selector, &env,
				kcleval.Options{ProjectDir: "../../..", Binary: pinnedForge(t)}))
			for i, name := range names {
				require.Equal(t, tc.env[i], env[name], name)
				t.Setenv(name, tc.env[i])
			}
			api, err := config.LoadApiServerConfig(findServerCmd(t, "api"))
			require.NoError(t, err)
			require.Equal(t, tc.want, []int32{
				api.GetServiceAccountKeyStartsPerMinute(), api.GetServiceAccountKeyMaxActiveRuns(),
				api.GetServiceAccountOrgStartsPerMinute(), api.GetServiceAccountOrgMaxActiveRuns(),
			})
		})
	}
}
