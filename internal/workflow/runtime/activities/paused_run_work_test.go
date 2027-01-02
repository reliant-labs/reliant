// Copyright (c) 2027 Reliant Labs
package activities

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// pausedRuns reads every run as paused.
type pausedRuns struct{ v2.WorkflowRows }

func (pausedRuns) LoadWorkflow(_ context.Context, id string) (*core.Workflow, error) {
	return &core.Workflow{ID: id, Status: core.Paused()}, nil
}

// runsWhilePaused is every activity a paused run still executes, and why. A new
// one that gets past the pause fails the test below until it is listed here.
var runsWhilePaused = map[string]string{
	"ActivityLoadWorkflow":  "startup step: reads the definition",
	"LoadPresetParams":      "startup step: reads the presets the definition names",
	"PreflightDaemonCheck":  "startup check: leaves the machine asleep while the run is paused",
	"PreflightRequirements": "startup check: looks only at a machine that is up",
	"Cleanup":               "ends the run's own open calls",
	"EmitStreamFinalized":   "reports that a stream ended",
	"EmitToolCallStatus":    "reports a tool call",
	"ReleaseThreadWaits":    "the run's own waits",
	"ReportNodeExecution":   "reports a node that ran",
	"ThreadStatus":          "the run's own status",
	"TriggerCapacitySlot":   "the run's own slot",
	"UsageLimitWait":        "the run's own wait",
	"WorkflowCheckpoint":    "the run's own position",
	"WorkflowError":         "why the run stopped",
	"WorkflowStatus":        "the run's own status",
}

func TestOnlyListedActivitiesRunWhilePaused(t *testing.T) {
	t.Parallel()
	registry := v2.NewActivityRegistry(v2.ActivityRegistryDeps{Workflows: pausedRuns{}})
	RegisterAll(registry, &Activities{})

	var passed []string
	for _, name := range registry.List() {
		fn, err := registry.Get(name)
		require.NoError(t, err)
		env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
		env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
		// Nothing behind the boundary is wired, so what passes it fails in
		// some other way, a nil store's panic included.
		_, err = env.ExecuteActivity(name, reflect.Zero(reflect.TypeOf(fn).In(1)).Interface())
		if err == nil || !strings.Contains(err.Error(), "workflow is stopped (") {
			passed = append(passed, name)
		}
	}
	want := make([]string, 0, len(runsWhilePaused))
	for name := range runsWhilePaused {
		want = append(want, name)
	}
	assert.ElementsMatch(t, want, passed)
}
