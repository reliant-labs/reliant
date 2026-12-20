// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

func declaredNames(wts []*reliantv1.WorkflowTrigger) []string {
	out := make([]string, 0, len(wts))
	for _, wt := range wts {
		out = append(out, wt.GetName())
	}
	return out
}

// Enabling a workflow with no `triggers` turns on its current triggers. A
// deprecated one is turned on only where the person's setup still runs on it,
// in its replacement's place: a new setup of on-call listens to platform
// events, and editing an old one changes what it asked for, not what it hears.
func TestDefaultDeclaredTriggers_SkipsDeprecatedUnlessTheSetupRunsOnIt(t *testing.T) {
	data, err := builtin.BuiltinWorkflowsFS.ReadFile("autopilot-oncall.yaml")
	require.NoError(t, err)
	wf, err := wfyaml.ParseWorkflow(data)
	require.NoError(t, err)
	act := func(names ...string) map[string]*core.Trigger {
		out := map[string]*core.Trigger{}
		for _, n := range names {
			out[n] = &core.Trigger{ID: "t-" + n}
		}
		return out
	}

	assert.Equal(t, []string{"platform-events"}, declaredNames(defaultDeclaredTriggers(wf, act())), "a new setup")
	assert.Equal(t, []string{"alertmanager"}, declaredNames(defaultDeclaredTriggers(wf, act("alertmanager"))),
		"a setup still on the Alertmanager trigger keeps it")
	assert.Equal(t, []string{"platform-events"}, declaredNames(defaultDeclaredTriggers(wf, act("platform-events"))), "a moved setup")
	assert.Equal(t, []string{"platform-events"}, declaredNames(defaultDeclaredTriggers(wf, act("alertmanager", "platform-events"))),
		"a setup that has both is brought to the current one")
}
