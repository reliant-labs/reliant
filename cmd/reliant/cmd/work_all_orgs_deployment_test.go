// Copyright (c) 2026 Reliant Labs

package cmd

import (
	"testing"

	"github.com/reliant-labs/forge/pkg/kcleval"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"
)

// A deployment that says nothing renders Tasks on for every org, and one that
// turns it off renders that for both roles that read it.
func TestWorkAllOrgsDeploymentDefaultAndOverride(t *testing.T) {
	testkit.Slow(t, "renders KCL through the pinned forge", testkit.Inputs("deploy/kcl/**"))
	for _, tc := range []struct {
		selector string
		want     string
	}{
		{"default_api", "true"},
		{"default_worker", "true"},
		{"disabled_api", "false"},
		{"disabled_worker", "false"},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			var env map[string]any
			require.NoError(t, kclSelect("deploy/kcl/testdata/work_all_orgs.k", tc.selector, &env,
				kcleval.Options{ProjectDir: "../../..", Binary: pinnedForge(t)}))
			require.Equal(t, tc.want, env["RELIANT_WORK_ALL_ORGS"])
		})
	}
}
