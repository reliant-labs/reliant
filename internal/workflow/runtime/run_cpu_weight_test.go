// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// runCPUWeights runs sharedBenchIDYAML with placement (if any) and returns
// the cpu_weight each run node's ExecuteRunStep was given, by command.
func runCPUWeights(t *testing.T, placement string) map[string]interface{} {
	t.Helper()
	return runStepInputs(t, placement, "cpu_weight", nil)
}

// runStepInputs runs sharedBenchIDYAML with placement (if any), started with
// spawnE2EWorkflowInput changed by start (if any), and returns the value of
// key each run node's ExecuteRunStep was given, by command.
func runStepInputs(t *testing.T, placement, key string, start func(*WorkflowInput)) map[string]interface{} {
	t.Helper()
	env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.SetTestTimeout(30 * time.Second)
	input := spawnE2EWorkflowInput("chat-run-cpu-weight")
	if start != nil {
		start(&input)
	}
	e := newSubAgentFailureEnv(t, env, input.ExecContext.Thread)
	yamlStr := sharedBenchIDYAML
	if placement != "" {
		yamlStr = strings.Replace(yamlStr, "entry: [bench]\ndaemon:", "entry: [bench]\nplacement: "+placement+"\ndaemon:", 1)
	}
	parsed, err := wfyaml.ParseWorkflow([]byte(yamlStr))
	require.NoError(t, err)
	raw, err := protojson.Marshal(parsed)
	require.NoError(t, err)
	e.workflowJSONs = map[string]string{input.WorkflowName: string(raw)}
	env.RegisterActivityWithOptions(func(_ context.Context, _ map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"daemon_available": true}, nil
	}, activity.RegisterOptions{Name: "PreflightDaemonCheck"})
	env.RegisterActivityWithOptions(func(_ context.Context, _ map[string]interface{}) (map[string]interface{}, error) {
		return map[string]interface{}{"ready": true}, nil
	}, activity.RegisterOptions{Name: "MachineResumeWake"})

	var mu sync.Mutex
	weights := map[string]interface{}{}
	env.RegisterActivityWithOptions(func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
		mu.Lock()
		defer mu.Unlock()
		weights[in["command"].(string)] = in[key]
		return map[string]interface{}{"stdout": "ok", "output": "ok", "exit_code": 0}, nil
	}, activity.RegisterOptions{Name: "ExecuteRunStep"})

	env.ExecuteWorkflow(DynamicWorkflow, input)
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	mu.Lock()
	defer mu.Unlock()
	return weights
}

// The root workflow's placement.cpu_weight reaches every run node of the run,
// in the graph and in an inline body, for the cgroup of its command; a
// workflow that declares none sends none (the daemon keeps the default).
func TestRunCPUWeightReachesEveryRunNode(t *testing.T) {
	t.Parallel()
	got := runCPUWeights(t, "{cpu_weight: 600}")
	require.Contains(t, got, "echo root")
	require.Contains(t, got, "echo inner")
	assert.EqualValues(t, 600, got["echo root"])
	assert.EqualValues(t, 600, got["echo inner"], "an inline body's command is the run's work")

	none := runCPUWeights(t, "")
	require.Contains(t, none, "echo root")
	assert.Nil(t, none["echo root"])
	assert.Nil(t, none["echo inner"])
}

// The run's CPU tier reaches every run node of the run: the root workflow's
// placement.tier; else chat for an interactive chat (builtin://agent that no
// trigger launched); else automation.
func TestRunCPUTierReachesEveryRunNode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		placement string
		start     func(*WorkflowInput)
		want      string
	}{
		{"declared", "{tier: gate}", nil, "gate"},
		{"declared beats a chat", "{tier: release, cpu_weight: 10000}", nil, "release"},
		{"interactive chat", "", nil, "chat"},
		{"interactive chat by its builtin name", "", func(in *WorkflowInput) { in.WorkflowName = "builtin://agent" }, "chat"},
		{"triggered agent", "", func(in *WorkflowInput) { in.Trigger = &TriggerInfo{Kind: "github"} }, "automation"},
		{"another workflow", "", func(in *WorkflowInput) { in.WorkflowName = ".reliant/workflows/pr.yaml" }, "automation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := runStepInputs(t, tc.placement, "cpu_tier", tc.start)
			require.Contains(t, got, "echo root")
			assert.Equal(t, tc.want, got["echo root"])
			assert.Equal(t, tc.want, got["echo inner"], "an inline body's command is the run's work")
		})
	}
}
