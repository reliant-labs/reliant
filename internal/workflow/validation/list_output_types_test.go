// Copyright (c) 2026 Reliant Labs
package validation

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/skills/catalog"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// listOutputErrors validates a workflow whose compute node evaluates expr,
// with F standing for the list of strings a node of each kind outputs.
func listOutputErrors(t *testing.T, node, field, expr string) []*Error {
	t.Helper()
	wf, err := wfyaml.ParseWorkflow([]byte(fmt.Sprintf(`
name: lists
entry: [n]
nodes:
  - %s
  - {id: read, type: compute, outputs: {o: "{{ %s }}"}}
edges: [{from: n, default: [read]}]
`, node, strings.ReplaceAll(expr, "F", "nodes.n."+field))))
	require.NoError(t, err)
	return StaticAnalysis(wf, nil).Errors()
}

// An output that is a list of strings can be read as one. It is not typed as
// a list: an expression that treats it as a string validated before, and a
// saved workflow that has one still starts.
func TestListOutputs_AreReadAsLists(t *testing.T) {
	t.Parallel()
	for field, node := range map[string]string{
		"selected":       `{id: n, type: ask_question, args: {async: true, key: k, metadata: '{}'}}`,
		"attachment_ids": `{id: n, type: invoke_tool, tool: list_runs, params: {state: failed}}`,
		"granted_tools":  `{id: n, type: execute_tools, args: {tool_calls: '{{[]}}'}}`,
	} {
		for _, expr := range []string{
			"'a' in F", "F[0] == 'a'", "F.exists(x, x == 'a')", "size(F) > 0", "'a' in dyn(F)",
			"F == ''", "F != ''",
		} {
			t.Run(field+" "+expr, func(t *testing.T) {
				t.Parallel()
				errs := listOutputErrors(t, node, field, expr)
				assert.Empty(t, errs, "%v", messages(errs))
			})
		}
		t.Run(field+" unknown field", func(t *testing.T) {
			t.Parallel()
			assert.NotEmpty(t, listOutputErrors(t, node, field+"_typo", "'a' in F"))
		})
	}
}

// Both ways an output field gets its type agree on a list, whatever its
// elements are, and leave a field that is not one alone.
func TestListOutputs_BothConversionsAreDynamic(t *testing.T) {
	t.Parallel()
	fields := (&reliantv1.AskQuestionOutput{}).ProtoReflect().Descriptor().Fields()
	for name, dynamic := range map[string]bool{"selected": true, "questions": true, "status": false} {
		fd := fields.ByName(protoreflect.Name(name))
		require.NotNil(t, fd, name)
		assert.Equal(t, dynamic, protoFieldDescriptorToFieldInfo(fd).IsDynamic, name)
		assert.Equal(t, dynamic, protoFieldDescriptorToFieldInfo(fd).IsSlice, name)
	}
	for _, elem := range []string{"string", "int", "bool", "double", "message"} {
		info := v2celFieldInfoToValidation(&wfcel.FieldInfo{Name: "f", Type: elem, IsRepeated: true})
		assert.True(t, info.IsDynamic && info.IsSlice, elem)
	}
	assert.Equal(t, reflect.String, v2celFieldInfoToValidation(&wfcel.FieldInfo{Name: "f", Type: "string"}).Kind)
}

// The workflow-builder skill's async ask_question example, as it is written
// there, is a workflow that validates.
func TestWorkflowBuilderSkill_AsyncQuestionExampleValidates(t *testing.T) {
	t.Parallel()
	skill, err := catalog.ReadBuiltinSkillDefinition("workflow-builder/SKILL.md")
	require.NoError(t, err)
	var nodes string
	for i, part := range strings.Split(string(skill), "```") {
		if i%2 == 1 && strings.HasPrefix(part, "yaml\n") && strings.Contains(part, "nodes.ask.selected") {
			require.Empty(t, nodes, "one example reads nodes.ask.selected")
			nodes = strings.TrimPrefix(part, "yaml\n")
		}
	}
	require.NotEmpty(t, nodes, "the example that reads nodes.ask.selected")

	wf, err := wfyaml.ParseWorkflow([]byte(`
name: skill-example
entry: [ask]
inputs: {repo: {type: string}, pr: {type: string}, head_sha: {type: string}}
edges: [{from: ask, default: [decide]}]
nodes:
` + nodes))
	require.NoError(t, err)
	errs := StaticAnalysis(wf, nil).Errors()
	assert.Empty(t, errs, "%v", messages(errs))
}
