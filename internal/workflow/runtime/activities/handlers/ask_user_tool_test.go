// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/llm/tools"
)

func TestAskUserTool_Name(t *testing.T) {
	t.Parallel()

	factory := &tools.ToolsFactory{}
	tool := factory.AskUser()

	assert.Equal(t, tools.ToolAskUser, tool.Name())
	assert.Equal(t, "ask_user", tool.Name())
}

func TestAskUserTool_HasDescription(t *testing.T) {
	t.Parallel()

	factory := &tools.ToolsFactory{}
	tool := factory.AskUser()

	assert.NotEmpty(t, tool.Description())
	assert.Contains(t, tool.Description(), "Ask the user one or more questions")
}

// The description is compressed, but each rule an agent relies on stays:
// check pending questions first, questions that stand alone, who acts in an
// option, and the recommended option first.
func TestAskUserTool_DescriptionKeepsTheRules(t *testing.T) {
	t.Parallel()

	desc := (&tools.ToolsFactory{}).AskUser().Description()
	for _, rule := range []string{
		"list_pending_questions",
		"stands on its own",
		`"I" is you, the agent; "you" is the reader`,
		"the same party in its label and its description",
		`"(Recommended)"`,
		"allow_multiple: true",
	} {
		assert.Contains(t, desc, rule)
	}
}

func TestAskUserTool_SchemaProperties(t *testing.T) {
	t.Parallel()

	factory := &tools.ToolsFactory{}
	tool := factory.AskUser()

	schemaOnly, ok := tool.(*tools.SchemaOnlyTool)
	require.True(t, ok, "ask_user tool should be a SchemaOnlyTool")

	schemaMap := schemaOnly.ParamSchemaMap()
	require.NotNil(t, schemaMap)

	// Top-level type is object
	assert.Equal(t, "object", schemaMap["type"])

	// Has required fields
	required, ok := schemaMap["required"].([]string)
	require.True(t, ok)
	assert.Contains(t, required, "questions")

	// Has properties
	props, ok := schemaMap["properties"].(map[string]interface{})
	require.True(t, ok)

	// Check for "questions" array property at top level
	questionsRaw, hasQuestions := props["questions"]
	assert.True(t, hasQuestions, "Schema should have 'questions' property")
	questionsMap, ok := questionsRaw.(map[string]interface{})
	assert.True(t, ok)
	assert.Equal(t, "array", questionsMap["type"])

	// Async is the default (research/ASYNC_ASK_USER.md): blocking is the
	// opt-in, optional, default false, and the old async option is gone.
	blockingRaw, hasBlocking := props["blocking"]
	require.True(t, hasBlocking, "Schema should have the 'blocking' option")
	blockingMap, ok := blockingRaw.(map[string]interface{})
	require.True(t, ok)
	assert.Equal(t, "boolean", blockingMap["type"])
	assert.Equal(t, false, blockingMap["default"])
	assert.NotContains(t, required, "blocking")
	assert.NotContains(t, props, "async", "async is the default, not an option")
	assert.Contains(t, tool.Description(), "blocking: true")
	assert.Contains(t, tool.Description(), "withdraw_question")
}

// task: true makes each entry a to-do for the user (research/ASYNC_ASK_USER.md,
// "Tasks"): an optional boolean, default false, and a task item has no
// options, so options is not required of an item.
func TestAskUserTool_TaskOption(t *testing.T) {
	t.Parallel()

	factory := &tools.ToolsFactory{}
	tool := factory.AskUser()
	schemaOnly, ok := tool.(*tools.SchemaOnlyTool)
	require.True(t, ok)
	schemaMap := schemaOnly.ParamSchemaMap()
	props := schemaMap["properties"].(map[string]interface{})

	taskMap, ok := props["task"].(map[string]interface{})
	require.True(t, ok, "Schema should have the 'task' option")
	assert.Equal(t, "boolean", taskMap["type"])
	assert.Equal(t, false, taskMap["default"])
	assert.NotContains(t, schemaMap["required"], "task")

	items := props["questions"].(map[string]interface{})["items"].(map[string]interface{})
	assert.Equal(t, []string{"question"}, items["required"], "a task item carries no options")
	options := items["properties"].(map[string]interface{})["options"].(map[string]interface{})
	assert.Equal(t, 2, options["minItems"], "a question still offers at least two options")
	assert.Contains(t, tool.Description(), "task: true")
}
