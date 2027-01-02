// Copyright (c) 2026 Reliant Labs
package builtin_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime"
)

func workToolNames(t *testing.T) []string {
	t.Helper()
	var names []string
	for name, feature := range tools.FeatureGatedTools() {
		if feature == featuregate.Work {
			names = append(names, name)
		}
	}
	require.Len(t, names, 10)
	slices.Sort(names)
	return names
}

// Every built-in preset's agent can load the shared task tools, and is handed
// none of them up front: they cost prompt tokens on every turn. Plan mode can
// load only the reads. A run with no machine can load what one with a machine
// can, and a run without the feature none.
func TestBuiltinPresetsCanLoadTheWorkTools(t *testing.T) {
	t.Parallel()
	entries, err := builtin.BuiltinPresetsFS.ReadDir("presets")
	require.NoError(t, err)
	wf := loadBuiltin(t, "agent.yaml")
	node := &reliantv1.Node{Id: "call_llm", Type: model.NodeTypeCallLLM,
		Args: &reliantv1.Node_CallLlm{CallLlm: &reliantv1.CallLLMArgs{ToolsConfig: findCallLLMToolsConfig(t, wf)}}}
	work := workToolNames(t)
	planReads := []string{tools.ToolListWork, tools.ToolGetWorkTask, tools.ToolListWorkGoals}

	presets := 0
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".yaml") {
			continue
		}
		presets++
		data, err := builtin.BuiltinPresetsFS.ReadFile("presets/" + entry.Name())
		require.NoError(t, err)
		var preset struct {
			Params map[string]any `yaml:"params"`
		}
		require.NoError(t, yaml.Unmarshal(data, &preset))

		for _, mode := range []string{"auto", "plan"} {
			t.Run(strings.TrimSuffix(entry.Name(), ".yaml")+"/"+mode, func(t *testing.T) {
				t.Parallel()
				inputs := map[string]any{"mode": mode}
				if declared, ok := preset.Params["tools"]; ok {
					inputs["tools"] = declared
				}
				resolved, err := runtime.EvaluateNodeConfig(node, nil, "wf", "agent", runtime.ApplyDefaultsForRuntime(inputs, wf.GetInputs()), nil, nil, nil)
				require.NoError(t, err)
				tc := resolved.GetCallLlm().GetToolsConfig()
				access := tools.ResolveToolAccess(model.CelStringListValue(tc.GetPreloadedTools()), model.CelStringListValue(tc.GetLoadableTools()), nil)
				capabilities := func(entitled, noMachine bool) *tools.Capabilities {
					return tools.ResolveCapabilities(tools.CapabilityInputs{
						Access: access, Permission: model.CelStringValue(tc.GetPermission()), NoMachine: noMachine,
						EntitledFeatures: map[string]bool{string(featuregate.Work): entitled},
					})
				}
				for _, noMachine := range []bool{false, true} {
					entitled, other := capabilities(true, noMachine), capabilities(false, noMachine)
					for _, name := range work {
						want := mode != "plan" || slices.Contains(planReads, name)
						assert.Equal(t, want, entitled.CanLoad(name), "%s, no machine %t: %s", name, noMachine, entitled.LoadRefusal(name))
						assert.False(t, entitled.Offers(name), "%s is preloaded", name)
						assert.False(t, other.CanLoad(name), "%s without the feature", name)
					}
				}
			})
		}
	}
	require.GreaterOrEqual(t, presets, 15)
}
