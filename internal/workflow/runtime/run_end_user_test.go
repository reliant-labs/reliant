// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/lifecycle"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// Every wrapped activity is told whom its run was started for, and one whose
// input says nothing of it is told nothing.
func TestWrappedActivitiesAreToldWhomTheRunIsFor(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		attribution *types.RunAttribution
		want        string
		known       bool
	}{
		"an end user's run": {attribution: &types.RunAttribution{OrgID: "org", EndUserID: "eu-1"}, want: "eu-1", known: true},
		"a run for none":    {attribution: &types.RunAttribution{OrgID: "org"}, known: true},
		"no attribution":    {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var got string
			var known bool
			env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
			env.RegisterActivityWithOptions(wrapActivity(NewActivityRegistry(ActivityRegistryDeps{Store: &wrapperTestRepo{}, Workflows: &wrapperTestRepo{}}), "Probe",
				func(ctx context.Context, _ types.ActivityInput) (map[string]interface{}, error) {
					got, known = authz.RunEndUser(ctx)
					return map[string]interface{}{}, nil
				}, lifecycle.ObservabilityWork, false), activity.RegisterOptions{Name: "Probe"})

			_, err := env.ExecuteActivity("Probe", types.ActivityInput{Runtime: types.RuntimeContext{Attribution: tc.attribution}})

			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			require.Equal(t, tc.known, known)
		})
	}
}
