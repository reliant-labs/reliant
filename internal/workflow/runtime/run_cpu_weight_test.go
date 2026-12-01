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
	env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.SetTestTimeout(30 * time.Second)
	input := spawnE2EWorkflowInput("chat-run-cpu-weight")
	e := newSubAgentFailureEnv(t, env, input.ExecContext.Thread)
	yamlStr := sharedBenchIDYAML
	if placement != "" {
		yamlStr = strings.Replace(yamlStr, "entry: [bench]\ndaemon:", "entry: [bench]\nplacement: "+placement+"\ndaemon:", 1)
	}
	parsed, err := wfyaml.ParseWorkflow([]byte(yamlStr))
	require.NoError(t, err)
	raw, err := protojson.Marshal(parsed)
	require.NoError(t, err)
	e.workflowJSONs = map[string]string{"agent": string(raw)}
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
		weights[in["command"].(string)] = in["cpu_weight"]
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
