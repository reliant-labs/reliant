// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"google.golang.org/protobuf/encoding/protojson"
	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	wfobserve "github.com/reliant-labs/reliant/internal/workflow/observe"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// observeItemBlock is the construct that failed every run of a workflow at its
// start: the attributes of an `each:` event read `item`, which exists only once
// the node has finished.
const observeItemBlock = `{attributes: {verdict: "{{ ('\\nCHECK=none\\n' + output.stdout).split('\\nCHECK=').last().value().split('\\n')[0] }}"}, events: [{name: check_step, each: "{{ json.decode(('\\n' + output.stdout).split('\\nCHECK_STEPS=').last().value().split('\\n')[0]).?steps.orValue([]) }}", attributes: {step: "{{ item.?step.orValue(null) }}", why: "{{ item.?why.orValue(null) }}"}}]}`

// observeNodeBlock reads `node`, which exists no earlier, and an input alone,
// which is left with the rest of the block: a node that never runs must not be
// able to fail the run.
const observeNodeBlock = `{attributes: {at: "{{ node.path }}", tier: "{{ inputs.opts.tier }}"}, metrics: [{name: check.duration, kind: histogram, value: "{{ node.duration_ms }}"}]}`

const checkStepsStdout = "CHECK_STEPS={\"steps\":[{\"step\":\"lint\",\"why\":\"slot\"},{\"step\":\"test\"}]}\nCHECK=pass"

// The block at every depth a node can hold one.
const observeDeferredYAML = `
name: observe-deferred
inputs:
  who: {type: string, default: ada}
  opts: {type: object, default: {}}
entry: [top]
nodes:
  - id: top
    type: run
    command: "echo {{ inputs.who }}"
    observe: %[1]s
  - id: looped
    type: loop
    while: iter.iteration < 1
    inline:
      entry: [body]
      nodes:
        - id: body
          type: run
          command: echo ok
          observe: %[1]s
  - id: nested
    type: workflow
    inline:
      entry: [inner]
      nodes:
        - id: inner
          type: run
          command: echo ok
          observe: %[1]s
  - id: child
    type: workflow
    ref: observe-child
edges:
  - {from: top, default: looped}
  - {from: looped, default: nested}
  - {from: nested, default: child}
`

// The sub-workflow holds a block as its nodes' defaults too.
const observeChildYAML = `
name: observe-child
inputs:
  opts: {type: object, default: {tier: high}}
observe: %[2]s
entry: [leaf]
nodes:
  - id: leaf
    type: run
    command: echo ok
    observe: %[1]s
`

// The pass at the run's start leaves every observe block exactly as written.
func TestResolveWorkflowTemplates_LeavesObserveForTheNodesEnd(t *testing.T) {
	t.Parallel()
	for name, text := range map[string]string{"item": observeItemBlock, "node": observeNodeBlock} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var block map[string]interface{}
			require.NoError(t, yaml.Unmarshal([]byte(text), &block))
			resolve := func(definition string) map[string]interface{} {
				var raw map[string]interface{}
				require.NoError(t, yaml.Unmarshal([]byte(definition), &raw))
				got, err := ResolveWorkflowTemplates(raw, map[string]interface{}{"who": "ada", "opts": map[string]interface{}{}}, nil)
				require.NoError(t, err)
				return got
			}
			node := func(graph interface{}, i int) map[string]interface{} {
				return graph.(map[string]interface{})["nodes"].([]interface{})[i].(map[string]interface{})
			}

			got := resolve(fmt.Sprintf(observeDeferredYAML, text))
			assert.Equal(t, block, node(got, 0)["observe"], "a top-level node")
			assert.Equal(t, block, node(node(got, 1)["inline"], 0)["observe"], "a loop's body")
			assert.Equal(t, block, node(node(got, 2)["inline"], 0)["observe"], "an inline workflow")
			assert.Equal(t, block, resolve(fmt.Sprintf(observeChildYAML, "{}", text))["observe"], "the workflow's defaults")
		})
	}
}

// A run whose nodes observe over `item` and `node` starts, and each node's
// block reaches its activity able to say what it was written to say: at top
// level, in a loop, in an inline workflow and in a sub-workflow. The
// sub-workflow is run as a root too: that is when its defaults are resolved.
func TestObserve_ARunStartsAndEachNodeKeepsItsBlock(t *testing.T) {
	t.Parallel()
	for root, paths := range map[string][]string{
		"observe-deferred": {"top", "looped.body", "nested.inner", "child.leaf"},
		"observe-child":    {"leaf"},
	} {
		t.Run(root, func(t *testing.T) {
			t.Parallel()
			observed := runObserved(t, root)
			for _, path := range paths {
				res, ok := observed[path]
				if !assert.True(t, ok, "%s was dispatched with its block (got %v)", path, observed) {
					continue
				}
				assert.Empty(t, res.Errors, path)
				want := map[string]interface{}{"verdict": "pass"}
				if strings.HasSuffix(path, "leaf") {
					want["at"], want["tier"] = path, "high"
				}
				assert.Equal(t, want, res.Attributes, path)
				var steps []interface{}
				for _, ev := range res.Events {
					steps = append(steps, ev.Attributes["step"])
				}
				assert.Equal(t, []interface{}{"lint", "test"}, steps, path)
			}
		})
	}
}

// runObserved runs the workflow root the way production loads one that has
// templates, and evaluates each node's observe request over the node's result
// as the ActivityWrapper does. It returns what each node path recorded.
func runObserved(t *testing.T, root string) map[string]wfobserve.Result {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()

	definitions := map[string]string{
		"observe-deferred": fmt.Sprintf(observeDeferredYAML, observeItemBlock),
		"observe-child":    fmt.Sprintf(observeChildYAML, observeItemBlock, observeNodeBlock),
	}
	env.RegisterActivityWithOptions(func(_ context.Context, in types.LoadWorkflowInput) (LoadedWorkflow, error) {
		text := definitions[in.WorkflowName]
		wf, err := wfyaml.ParseWorkflow([]byte(text))
		if err != nil {
			return LoadedWorkflow{}, err
		}
		wfJSON, err := protojson.Marshal(wf)
		return LoadedWorkflow{YAML: []byte(text), WorkflowJSON: wfJSON, HasTemplates: true}, err
	}, activity.RegisterOptions{Name: "ActivityLoadWorkflow"})
	env.RegisterActivityWithOptions(func(_ context.Context, _ types.WorkflowCheckpointInput) (map[string]interface{}, error) {
		return map[string]interface{}{"success": true}, nil
	}, activity.RegisterOptions{Name: "WorkflowCheckpoint"})
	for _, name := range []string{"WorkflowStatus", "Cleanup", "WorkflowError", "PreflightDaemonCheck"} {
		env.RegisterActivityWithOptions(func(_ context.Context, _ map[string]interface{}) (map[string]interface{}, error) {
			return map[string]interface{}{"success": true}, nil
		}, activity.RegisterOptions{Name: name})
	}

	// A still clock: the block's 50ms evaluation budget is not what is tested.
	evaluator := wfobserve.Evaluator{Now: func() time.Time { return observeClockAt }}
	var mu sync.Mutex
	observed := map[string]wfobserve.Result{}
	env.RegisterActivityWithOptions(func(_ context.Context, in map[string]interface{}) (map[string]interface{}, error) {
		out := map[string]interface{}{"stdout": checkStepsStdout, "stderr": "", "exit_code": 0}
		req, err := observeRequestFrom(in)
		if err != nil || req == nil {
			return out, err
		}
		mu.Lock()
		defer mu.Unlock()
		observed[req.NodePath] = evaluator.Evaluate(req.Block, wfobserve.Scope{
			Output: out, Inputs: req.Inputs, Workflow: &req.Workflow, Iter: req.Iter,
			Node: model.ObservedNode{ID: req.NodeID, Type: req.NodeType, Path: req.NodePath},
		})
		return out, nil
	}, activity.RegisterOptions{Name: "ExecuteRunStep"})

	in := resumeWorkflowInput("chat-"+root, nil)
	in.WorkflowName, in.ExecContext.WorkflowName = root, root
	env.ExecuteWorkflow(DynamicWorkflow, in)
	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	mu.Lock()
	defer mu.Unlock()
	return observed
}
