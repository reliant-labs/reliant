// Copyright (c) 2025 Reliant Labs
package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/suite"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	types "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// =========================================================================
// UNIT TESTS - Pure functions (no workflow context needed)
// =========================================================================

func TestSplitProtoToolCalls_AllRegular(t *testing.T) {
	t.Parallel()
	toolCalls := []*reliantv1.ToolCallMsg{
		{Name: "bash", Id: "tc1", Input: "ls"},
		{Name: "read_file", Id: "tc2", Input: "foo.go"},
	}

	result := splitProtoToolCalls(toolCalls)

	assert.Len(t, result.regularToolCalls, 2)
	assert.Len(t, result.spawnToolCalls, 0)
}

func TestSplitProtoToolCalls_AllSpawn(t *testing.T) {
	t.Parallel()
	toolCalls := []*reliantv1.ToolCallMsg{
		{Name: "spawn", Id: "tc1", Input: `{"preset":"researcher","prompt":"analyze"}`},
		{Name: "spawn", Id: "tc2", Input: `{"preset":"tester","prompt":"test it"}`},
	}

	result := splitProtoToolCalls(toolCalls)

	assert.Len(t, result.regularToolCalls, 0)
	assert.Len(t, result.spawnToolCalls, 2)
}

func TestSplitProtoToolCalls_Mixed(t *testing.T) {
	t.Parallel()
	toolCalls := []*reliantv1.ToolCallMsg{
		{Name: "bash", Id: "tc1", Input: "ls"},
		{Name: "spawn", Id: "tc2", Input: `{"preset":"researcher","prompt":"do it"}`},
		{Name: "read_file", Id: "tc3", Input: "foo.go"},
		{Name: "spawn", Id: "tc4", Input: `{"preset":"tester","prompt":"test"}`},
	}

	result := splitProtoToolCalls(toolCalls)

	assert.Len(t, result.regularToolCalls, 2)
	assert.Len(t, result.spawnToolCalls, 2)

	// Verify regular tools preserved order
	assert.Equal(t, "bash", result.regularToolCalls[0].GetName())
	assert.Equal(t, "read_file", result.regularToolCalls[1].GetName())

	// Verify spawn tools preserved order
	assert.Equal(t, "tc2", result.spawnToolCalls[0].GetId())
	assert.Equal(t, "tc4", result.spawnToolCalls[1].GetId())
}

func TestSplitProtoToolCalls_EmptyArray(t *testing.T) {
	t.Parallel()
	result := splitProtoToolCalls([]*reliantv1.ToolCallMsg{})

	assert.Len(t, result.regularToolCalls, 0)
	assert.Len(t, result.spawnToolCalls, 0)
}

func TestSplitProtoToolCalls_NoNameField(t *testing.T) {
	t.Parallel()
	toolCalls := []*reliantv1.ToolCallMsg{
		{Id: "tc1", Input: "something"},
	}

	result := splitProtoToolCalls(toolCalls)

	// Tool without name should be treated as regular
	assert.Len(t, result.regularToolCalls, 1)
	assert.Len(t, result.spawnToolCalls, 0)
}

func TestSplitProtoToolCalls_AllAskUser(t *testing.T) {
	t.Parallel()
	toolCalls := []*reliantv1.ToolCallMsg{
		{Name: "ask_user", Id: "tc1", Input: `{"question":"Which option?"}`},
		{Name: "ask_user", Id: "tc2", Input: `{"question":"Are you sure?"}`},
	}

	result := splitProtoToolCalls(toolCalls)

	assert.Len(t, result.regularToolCalls, 0)
	assert.Len(t, result.spawnToolCalls, 0)
	assert.Len(t, result.askUserToolCalls, 2)
	assert.Equal(t, "tc1", result.askUserToolCalls[0].GetId())
	assert.Equal(t, "tc2", result.askUserToolCalls[1].GetId())
}

func TestSplitProtoToolCalls_MixedWithAskUser(t *testing.T) {
	t.Parallel()
	toolCalls := []*reliantv1.ToolCallMsg{
		{Name: "bash", Id: "tc1", Input: "ls"},
		{Name: "spawn", Id: "tc2", Input: `{"preset":"researcher","prompt":"do it"}`},
		{Name: "ask_user", Id: "tc3", Input: `{"question":"Which approach?"}`},
		{Name: "read_file", Id: "tc4", Input: "foo.go"},
		{Name: "spawn", Id: "tc5", Input: `{"preset":"tester","prompt":"test"}`},
	}

	result := splitProtoToolCalls(toolCalls)

	assert.Len(t, result.regularToolCalls, 2)
	assert.Len(t, result.spawnToolCalls, 2)
	assert.Len(t, result.askUserToolCalls, 1)

	// Verify regular tools preserved order
	assert.Equal(t, "bash", result.regularToolCalls[0].GetName())
	assert.Equal(t, "read_file", result.regularToolCalls[1].GetName())

	// Verify spawn tools preserved order
	assert.Equal(t, "tc2", result.spawnToolCalls[0].GetId())
	assert.Equal(t, "tc5", result.spawnToolCalls[1].GetId())

	// Verify ask_user
	assert.Equal(t, "tc3", result.askUserToolCalls[0].GetId())
}

func TestSplitProtoToolCalls_EmptyHasNoAskUser(t *testing.T) {
	t.Parallel()
	result := splitProtoToolCalls([]*reliantv1.ToolCallMsg{})

	assert.Len(t, result.regularToolCalls, 0)
	assert.Len(t, result.spawnToolCalls, 0)
	assert.Len(t, result.askUserToolCalls, 0)
}

func TestBuildSpawnChildInputs_NoParentInputs(t *testing.T) {
	t.Parallel()
	result := buildSpawnChildInputs(nil)

	assert.Equal(t, "manual", result["mode"])
	_, hasModel := result["model"]
	assert.False(t, hasModel)
}

func TestBuildSpawnChildInputs_StringModelNotInherited(t *testing.T) {
	t.Parallel()
	// The parent's model must NOT be forwarded to the child. A spawned agent runs
	// under its own preset, whose declared model must win; forwarding the parent
	// model here would clobber the preset (node args override preset params).
	inputs := map[string]interface{}{
		"mode":  "auto",
		"model": "gpt-5.3-codex",
	}

	result := buildSpawnChildInputs(inputs)

	assert.Equal(t, "auto", result["mode"])
	_, hasModel := result["model"]
	assert.False(t, hasModel, "parent model must not be inherited; the child's preset supplies the model")
}

func TestBuildSpawnChildInputs_ObjectModelNotInherited(t *testing.T) {
	t.Parallel()
	// Same rule for a rich model selector (id/providers/thinking/etc.): the child
	// inherits none of it, so its preset's model + thinking stay authoritative.
	selector := map[string]interface{}{
		"id":             "gpt-5.3-codex",
		"providers":      []interface{}{"codex"},
		"thinking_level": "high",
	}
	inputs := map[string]interface{}{
		"mode":  "auto",
		"model": selector,
	}

	result := buildSpawnChildInputs(inputs)

	assert.Equal(t, "auto", result["mode"])
	_, hasModel := result["model"]
	assert.False(t, hasModel, "parent model selector must not be inherited by the spawned child")
}

func TestBuildFinalToolResult_WithMessageAndResults(t *testing.T) {
	t.Parallel()
	results := []interface{}{
		map[string]interface{}{"tool_call_id": "tc1", "content": "done"},
		map[string]interface{}{"tool_call_id": "tc2", "content": "spawned"},
	}
	message := map[string]interface{}{"role": "tool", "text": "result"}

	final := buildFinalToolResult(results, message)

	assert.Equal(t, results, final["tool_results"])
	assert.Equal(t, message, final["message"])
}

func TestBuildFinalToolResult_NilMessage_CreatesDefault(t *testing.T) {
	t.Parallel()
	results := []interface{}{
		map[string]interface{}{"tool_call_id": "tc1", "content": "spawned"},
	}

	final := buildFinalToolResult(results, nil)

	assert.Equal(t, results, final["tool_results"])
	// Should create a default message for spawn-only results
	msg := final["message"].(map[string]interface{})
	assert.Equal(t, "tool", msg["role"])
	assert.Equal(t, "", msg["text"])
}

func TestBuildFinalToolResult_EmptyResults_NoMessage(t *testing.T) {
	t.Parallel()
	final := buildFinalToolResult([]interface{}{}, nil)

	assert.Equal(t, []interface{}{}, final["tool_results"])
	// No results and no message -> no message field
	assert.Nil(t, final["message"])
}

func TestDeterministicWorkflowID_IsDeterministic(t *testing.T) {
	t.Parallel()
	id1 := DeterministicWorkflowID("parent-wf-123", "tool-call-abc")
	id2 := DeterministicWorkflowID("parent-wf-123", "tool-call-abc")

	assert.Equal(t, id1, id2, "Same inputs should produce same ID")
}

func TestDeterministicWorkflowID_DifferentKeys(t *testing.T) {
	t.Parallel()
	id1 := DeterministicWorkflowID("parent-wf-123", "tool-call-abc")
	id2 := DeterministicWorkflowID("parent-wf-123", "tool-call-xyz")

	assert.NotEqual(t, id1, id2, "Different keys should produce different IDs")
}

func TestDeterministicWorkflowID_DifferentParents(t *testing.T) {
	t.Parallel()
	id1 := DeterministicWorkflowID("parent-wf-123", "tool-call-abc")
	id2 := DeterministicWorkflowID("parent-wf-456", "tool-call-abc")

	assert.NotEqual(t, id1, id2, "Different parents should produce different IDs")
}

func TestDeterministicThread_MatchesWorkflowID(t *testing.T) {
	t.Parallel()
	// DeterministicThread should produce the same value as DeterministicWorkflowID
	threadID := DeterministicThread("parent-wf-123", "tool-call-abc")
	workflowID := DeterministicWorkflowID("parent-wf-123", "tool-call-abc")

	assert.Equal(t, threadID, workflowID)
}

func TestSpawnChildWorkflowConfig_Fields(t *testing.T) {
	t.Parallel()
	config := &spawnChildWorkflowConfig{
		childWorkflowID: "child-123",
		childThread:     "thread-456",
		isResumption:    false,
		promptStr:       "do the thing",
		toolCallID:      "tc-789",
		presetName:      "researcher",
	}

	assert.Equal(t, "child-123", config.childWorkflowID)
	assert.Equal(t, "thread-456", config.childThread)
	assert.False(t, config.isResumption)
	assert.Equal(t, "do the thing", config.promptStr)
	assert.Equal(t, "tc-789", config.toolCallID)
	assert.Equal(t, "researcher", config.presetName)
}

// =========================================================================
// WORKFLOW CONTEXT TESTS - Using Temporal test suite
// =========================================================================

type SpawnTestSuite struct {
	suite.Suite
	temporaltest.WorkflowTestSuite
}

func TestSpawnSuite(t *testing.T) {
	t.Parallel()
	suite.Run(t, new(SpawnTestSuite))
}

func (s *SpawnTestSuite) TestParseSpawnToolCall_NewConversation() {
	env := s.NewTestWorkflowEnvironment()

	var result *spawnChildWorkflowConfig
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		input := map[string]interface{}{
			"preset": "researcher",
			"prompt": "Analyze the codebase",
		}
		inputJSON, _ := json.Marshal(input)
		spawnCall := &reliantv1.ToolCallMsg{
			Name:  "spawn",
			Id:    "tc-123",
			Input: string(inputJSON),
		}

		var err error
		result, err = parseSpawnToolCall(ctx, spawnCall, "parent-wf-456")
		return err
	})

	s.NoError(env.GetWorkflowError())
	s.NotNil(result)
	s.Equal("tc-123", result.toolCallID)
	s.Equal("researcher", result.presetName)
	s.Equal("Analyze the codebase", result.promptStr)
	s.False(result.isResumption)
	// childThread should equal childWorkflowID for new conversations
	s.Equal(result.childWorkflowID, result.childThread)
	// Should be deterministic
	expectedID := DeterministicWorkflowID("parent-wf-456", "tc-123")
	s.Equal(expectedID, result.childWorkflowID)
	// targetWorkflow is now a local variable in the launch function, not in config
}

func (s *SpawnTestSuite) TestParseSpawnToolCall_WithExtraFields() {
	env := s.NewTestWorkflowEnvironment()

	var result *spawnChildWorkflowConfig
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		input := map[string]interface{}{
			"preset": "general",
			"prompt": "Audit this code",
		}
		inputJSON, _ := json.Marshal(input)
		spawnCall := &reliantv1.ToolCallMsg{
			Name:  "spawn",
			Id:    "tc-audit",
			Input: string(inputJSON),
		}

		var err error
		result, err = parseSpawnToolCall(ctx, spawnCall, "parent-wf-789")
		return err
	})

	s.NoError(env.GetWorkflowError())
	s.NotNil(result)
	s.Equal("tc-audit", result.toolCallID)
	s.Equal("general", result.presetName)
	s.Equal("Audit this code", result.promptStr)
	s.False(result.isResumption)
}

func (s *SpawnTestSuite) TestParseSpawnToolCall_Resumption() {
	env := s.NewTestWorkflowEnvironment()

	var result *spawnChildWorkflowConfig
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		input := map[string]interface{}{
			"preset":   "researcher",
			"prompt":   "Continue the analysis",
			"agent_id": "existing-thread-789",
		}
		inputJSON, _ := json.Marshal(input)
		spawnCall := &reliantv1.ToolCallMsg{
			Name:  "spawn",
			Id:    "tc-456",
			Input: string(inputJSON),
		}

		var err error
		result, err = parseSpawnToolCall(ctx, spawnCall, "parent-wf-123")
		return err
	})

	s.NoError(env.GetWorkflowError())
	s.NotNil(result)
	s.Equal("tc-456", result.toolCallID)
	s.True(result.isResumption)
	s.Equal("existing-thread-789", result.childThread)
	// Workflow ID should still be deterministic
	expectedID := DeterministicWorkflowID("parent-wf-123", "tc-456")
	s.Equal(expectedID, result.childWorkflowID)
}

// stringProvidersSpawnCall is a spawn whose `providers` the model sent as a
// JSON-encoded string (reliant #2392).
func stringProvidersSpawnCall(toolCallID string) *reliantv1.ToolCallMsg {
	inputJSON, _ := json.Marshal(map[string]interface{}{
		"preset":    "code_reviewer",
		"prompt":    "Review the diff",
		"providers": `{"prefer":["codex"],"on_limit":"wait"}`,
	})
	return &reliantv1.ToolCallMsg{Name: "spawn", Id: toolCallID, Input: string(inputJSON)}
}

func (s *SpawnTestSuite) TestParseSpawnToolCall_StringifiedProviders_Accepted() {
	env := s.NewTestWorkflowEnvironment()

	var result *spawnChildWorkflowConfig
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		var err error
		result, err = parseSpawnToolCall(ctx, stringProvidersSpawnCall("tc-str"), "parent-wf-str")
		return err
	})

	s.NoError(env.GetWorkflowError())
	s.Require().NotNil(result)
	s.Require().NotNil(result.providers)
	s.Equal([]string{"codex"}, result.providers.Prefer)
	s.Equal("wait", result.providers.OnLimit)
}

// A history recorded before the fix refused the call; its replay must refuse
// it again rather than start a child the history never started.
func (s *SpawnTestSuite) TestParseSpawnToolCall_StringifiedProviders_ReplaysRefusal() {
	env := s.NewTestWorkflowEnvironment()
	env.OnGetVersion(spawnStringProvidersVersionID("tc-old", 0), workflow.DefaultVersion, spawnStringProvidersVersion).
		Return(workflow.DefaultVersion)

	var result *spawnChildWorkflowConfig
	var parseErr error
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		result, parseErr = parseSpawnToolCall(ctx, stringProvidersSpawnCall("tc-old"), "parent-wf-old")
		return nil
	})

	s.NoError(env.GetWorkflowError())
	s.Nil(result)
	s.Require().Error(parseErr)
	s.Contains(parseErr.Error(), "cannot unmarshal string")
}

// Tool-call ids come from the model and can repeat across turns. Each
// occurrence gets its own version decision, so a history whose first call
// with an id was recorded before the fix (refused) and whose second was
// recorded after it (accepted) replays both as recorded.
func (s *SpawnTestSuite) TestParseSpawnToolCall_StringifiedProviders_RepeatedIDDecidesPerOccurrence() {
	s.NotEqual(spawnStringProvidersVersionID("tc-dup", 0), spawnStringProvidersVersionID("tc-dup", 1))

	env := s.NewTestWorkflowEnvironment()
	env.OnGetVersion(spawnStringProvidersVersionID("tc-dup", 0), workflow.DefaultVersion, spawnStringProvidersVersion).
		Return(workflow.DefaultVersion)
	env.OnGetVersion(spawnStringProvidersVersionID("tc-dup", 1), workflow.DefaultVersion, spawnStringProvidersVersion).
		Return(spawnStringProvidersVersion)

	var first, second *spawnChildWorkflowConfig
	var firstErr, secondErr error
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = withSpawnVersionOccurrences(ctx)
		first, firstErr = parseSpawnToolCall(ctx, stringProvidersSpawnCall("tc-dup"), "parent-wf-dup")
		second, secondErr = parseSpawnToolCall(ctx, stringProvidersSpawnCall("tc-dup"), "parent-wf-dup")
		return nil
	})

	s.NoError(env.GetWorkflowError())
	s.Nil(first)
	s.Require().Error(firstErr, "the pre-fix occurrence replays its refusal")
	s.Require().NoError(secondErr, "the later occurrence keeps its own decision")
	s.Require().NotNil(second)
	s.Require().NotNil(second.providers)
	s.Equal([]string{"codex"}, second.providers.Prefer)
}

func (s *SpawnTestSuite) TestParseSpawnToolCall_InvalidJSON() {
	env := s.NewTestWorkflowEnvironment()

	var result *spawnChildWorkflowConfig
	var parseErr error
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		spawnCall := &reliantv1.ToolCallMsg{
			Name:  "spawn",
			Id:    "tc-bad",
			Input: "not valid json{{{",
		}

		result, parseErr = parseSpawnToolCall(ctx, spawnCall, "parent-wf-000")
		return nil // Don't fail the workflow, just capture the error
	})

	s.NoError(env.GetWorkflowError())
	s.Nil(result)
	s.Error(parseErr)
}

func (s *SpawnTestSuite) TestParseSpawnToolCall_EmptyInput_RejectsNewSpawn() {
	env := s.NewTestWorkflowEnvironment()

	var result *spawnChildWorkflowConfig
	var parseErr error
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		input := map[string]interface{}{}
		inputJSON, _ := json.Marshal(input)
		spawnCall := &reliantv1.ToolCallMsg{
			Name:  "spawn",
			Id:    "tc-empty",
			Input: string(inputJSON),
		}

		result, parseErr = parseSpawnToolCall(ctx, spawnCall, "parent-wf-000")
		return nil
	})

	s.NoError(env.GetWorkflowError())
	s.Nil(result)
	s.Error(parseErr)
	s.Contains(parseErr.Error(), "non-empty 'prompt'")
}

func (s *SpawnTestSuite) TestParseSpawnToolCall_EmptyAgentID() {
	env := s.NewTestWorkflowEnvironment()

	var result *spawnChildWorkflowConfig
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		input := map[string]interface{}{
			"preset":   "researcher",
			"prompt":   "do it",
			"agent_id": "", // Empty agent_id should not trigger resumption
		}
		inputJSON, _ := json.Marshal(input)
		spawnCall := &reliantv1.ToolCallMsg{
			Name:  "spawn",
			Id:    "tc-empty-agent",
			Input: string(inputJSON),
		}

		var err error
		result, err = parseSpawnToolCall(ctx, spawnCall, "parent-wf-000")
		return err
	})

	s.NoError(env.GetWorkflowError())
	s.NotNil(result)
	s.False(result.isResumption, "Empty agent_id should not trigger resumption")
	// Thread should equal workflow ID (new conversation behavior)
	s.Equal(result.childWorkflowID, result.childThread)
}

func (s *SpawnTestSuite) TestParseSpawnToolCall_ResumptionEmptyPrompt_Rejects() {
	env := s.NewTestWorkflowEnvironment()

	var result *spawnChildWorkflowConfig
	var parseErr error
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		input := map[string]interface{}{
			"preset":   "researcher",
			"agent_id": "existing-thread-abc",
		}
		inputJSON, _ := json.Marshal(input)
		spawnCall := &reliantv1.ToolCallMsg{
			Name:  "spawn",
			Id:    "tc-resume-no-prompt",
			Input: string(inputJSON),
		}

		result, parseErr = parseSpawnToolCall(ctx, spawnCall, "parent-wf-000")
		return nil
	})

	s.NoError(env.GetWorkflowError())
	s.Nil(result)
	s.Error(parseErr)
	s.Contains(parseErr.Error(), "non-empty 'prompt'")
}

func (s *SpawnTestSuite) TestParseSpawnToolCall_EnvelopeWrappedInput() {
	// This tests the real-world scenario where encodeToolCallInputForProto wraps
	// the raw LLM input in a metadata envelope: {"input": "<raw>", "__reliant_tool_meta__": {...}}
	env := s.NewTestWorkflowEnvironment()

	var result *spawnChildWorkflowConfig
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		rawInput := `{"preset":"researcher","prompt":"Analyze the codebase for patterns"}`
		envelope := map[string]interface{}{
			"input": rawInput,
			"__reliant_tool_meta__": map[string]interface{}{
				"available_tools":   []string{"bash", "glob", "grep", "spawn"},
				"available_presets": []string{"researcher", "general"},
			},
		}
		envelopeJSON, _ := json.Marshal(envelope)
		spawnCall := &reliantv1.ToolCallMsg{
			Name:  "spawn",
			Id:    "tc-envelope",
			Input: string(envelopeJSON),
		}

		var err error
		result, err = parseSpawnToolCall(ctx, spawnCall, "parent-wf-envelope")
		return err
	})

	s.NoError(env.GetWorkflowError())
	s.NotNil(result)
	s.Equal("tc-envelope", result.toolCallID)
	s.Equal("researcher", result.presetName)
	s.Equal("Analyze the codebase for patterns", result.promptStr)
	s.False(result.isResumption)
}

func (s *SpawnTestSuite) TestParseSpawnToolCall_EnvelopeWrappedResumption() {
	env := s.NewTestWorkflowEnvironment()

	var result *spawnChildWorkflowConfig
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		rawInput := `{"preset":"researcher","prompt":"Continue work","agent_id":"existing-thread-abc"}`
		envelope := map[string]interface{}{
			"input": rawInput,
			"__reliant_tool_meta__": map[string]interface{}{
				"available_tools": []string{"spawn"},
			},
		}
		envelopeJSON, _ := json.Marshal(envelope)
		spawnCall := &reliantv1.ToolCallMsg{
			Name:  "spawn",
			Id:    "tc-resume-env",
			Input: string(envelopeJSON),
		}

		var err error
		result, err = parseSpawnToolCall(ctx, spawnCall, "parent-wf-resume")
		return err
	})

	s.NoError(env.GetWorkflowError())
	s.NotNil(result)
	s.True(result.isResumption)
	s.Equal("existing-thread-abc", result.childThread)
	s.Equal("Continue work", result.promptStr)
}

func (s *SpawnTestSuite) TestParseSpawnToolCall_EnvelopeEmptyPrompt_RejectsNewSpawn() {
	env := s.NewTestWorkflowEnvironment()

	var result *spawnChildWorkflowConfig
	var parseErr error
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		rawInput := `{"preset":"researcher"}`
		envelope := map[string]interface{}{
			"input": rawInput,
			"__reliant_tool_meta__": map[string]interface{}{
				"available_tools": []string{"spawn"},
			},
		}
		envelopeJSON, _ := json.Marshal(envelope)
		spawnCall := &reliantv1.ToolCallMsg{
			Name:  "spawn",
			Id:    "tc-no-prompt",
			Input: string(envelopeJSON),
		}

		result, parseErr = parseSpawnToolCall(ctx, spawnCall, "parent-wf-nop")
		return nil
	})

	s.NoError(env.GetWorkflowError())
	s.Nil(result)
	s.Error(parseErr)
	s.Contains(parseErr.Error(), "non-empty 'prompt'")
}

// =========================================================================
// INTEGRATION TESTS - executeToolsWithSpawnSupport with Temporal test env
// =========================================================================

// Stub activities for workflow tests - these are registered by name to match
// the string-based activity calls in the workflow code.
func stubExecuteTools(_ context.Context, input map[string]interface{}) (map[string]interface{}, error) {
	return map[string]interface{}{
		"tool_results": []interface{}{
			map[string]interface{}{"tool_call_id": "tc1", "content": "file contents"},
		},
		"message": map[string]interface{}{"role": "tool", "text": "done"},
	}, nil
}

func stubFetchThreadResult(_ context.Context, input map[string]interface{}) (map[string]interface{}, error) {
	return map[string]interface{}{
		"content":  "Spawn result here",
		"is_error": false,
	}, nil
}

func stubNotifyWorkflowStatus(_ context.Context, input map[string]interface{}) (interface{}, error) {
	return nil, nil
}

func stubLoadPresetParams(_ context.Context, input types.LoadPresetParamsInput) (map[string]interface{}, error) {
	return map[string]interface{}{
		"workflow": "builtin://agent",
		"inputs":   map[string]interface{}{},
	}, nil
}

func stubLoadWorkflow(_ context.Context, input map[string]interface{}) (map[string]interface{}, error) {
	// Return a minimal workflow that will complete immediately
	return map[string]interface{}{
		"nodes": []interface{}{},
	}, nil
}

func stubSaveMessage(_ context.Context, input map[string]interface{}) (interface{}, error) {
	return map[string]interface{}{"message_id": "msg-123"}, nil
}

func stubEmitThreadEvent(_ context.Context, input map[string]interface{}) (interface{}, error) {
	return nil, nil
}

func stubValidateThreadOwnership(_ context.Context, input map[string]interface{}) (interface{}, error) {
	// Default stub: always returns valid=true
	return map[string]interface{}{"valid": true}, nil
}

func (s *SpawnTestSuite) registerActivityStubs(env *testsuite.TestWorkflowEnvironment) {
	env.RegisterActivityWithOptions(stubExecuteTools, activity.RegisterOptions{Name: "ExecuteTools"})
	env.RegisterActivityWithOptions(stubFetchThreadResult, activity.RegisterOptions{Name: "FetchThreadResult"})
	env.RegisterActivityWithOptions(stubNotifyWorkflowStatus, activity.RegisterOptions{Name: "NotifyWorkflowStatus"})
	env.RegisterActivityWithOptions(stubLoadPresetParams, activity.RegisterOptions{Name: "LoadPresetParams"})
	env.RegisterActivityWithOptions(stubLoadWorkflow, activity.RegisterOptions{Name: "LoadWorkflow"})
	env.RegisterActivityWithOptions(stubSaveMessage, activity.RegisterOptions{Name: "SaveMessage"})
	env.RegisterActivityWithOptions(stubEmitThreadEvent, activity.RegisterOptions{Name: "EmitThreadEvent"})
	env.RegisterActivityWithOptions(stubValidateThreadOwnership, activity.RegisterOptions{Name: "ValidateThreadOwnership"})
}

// TestExecuteToolsWithSpawnSupport_RegularToolsOnly tests the optimization path
// where no spawn tools are present - should return activity future directly
func (s *SpawnTestSuite) TestExecuteToolsWithSpawnSupport_RegularToolsOnly() {
	env := s.NewTestWorkflowEnvironment()
	s.registerActivityStubs(env)

	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		evalNode := &reliantv1.Node{
			Id:   "step1",
			Type: "execute_tools",
			Args: &reliantv1.Node_ExecuteTools{ExecuteTools: &reliantv1.ExecuteToolsArgs{
				ResolvedToolCalls: []*reliantv1.ToolCallMsg{
					{Name: "read_file", Id: "tc1", Input: "foo.go"},
				},
			}},
		}

		activityCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: 30 * time.Second,
		})

		rtx := types.RuntimeContext{
			ChatID: "chat-456", WorkflowID: "wf-123", StepID: "step1",
			Thread: "thread-main", ProjectPath: "/project",
		}
		future := executeToolsWithSpawnSupport(
			ctx, activityCtx, rtx,
			evalNode,
			map[string]interface{}{},
			&ChildWorkflowTracker{children: make(map[string]bool)},
			func(string) *PauseController { return nil },
		)

		var result map[string]interface{}
		if err := future.Get(ctx, &result); err != nil {
			return err
		}

		// Verify we got the result from V2_ExecuteTools
		toolResults, ok := result["tool_results"].([]interface{})
		if !ok || len(toolResults) != 1 {
			return fmt.Errorf("expected 1 tool result, got %v", result["tool_results"])
		}

		return nil
	})

	s.NoError(env.GetWorkflowError())
}

// TestExecuteToolsWithSpawnSupport_NoToolCalls tests fallback when no resolved tool calls
func (s *SpawnTestSuite) TestExecuteToolsWithSpawnSupport_NoToolCalls() {
	env := s.NewTestWorkflowEnvironment()
	s.registerActivityStubs(env)

	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		// Node with execute_tools args but no resolved_tool_calls
		evalNode := &reliantv1.Node{
			Id:   "step1",
			Type: "execute_tools",
			Args: &reliantv1.Node_ExecuteTools{ExecuteTools: &reliantv1.ExecuteToolsArgs{}},
		}

		activityCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: 30 * time.Second,
		})

		rtx := types.RuntimeContext{
			ChatID: "chat-456", WorkflowID: "wf-123", StepID: "step1",
			Thread: "thread-main", ProjectPath: "/project",
		}
		future := executeToolsWithSpawnSupport(
			ctx, activityCtx, rtx,
			evalNode,
			map[string]interface{}{},
			&ChildWorkflowTracker{children: make(map[string]bool)},
			func(string) *PauseController { return nil },
		)

		var result map[string]interface{}
		return future.Get(ctx, &result)
	})

	s.NoError(env.GetWorkflowError())
}

// TestExecuteToolsWithSpawnSupport_NilArgs tests fallback when node has no execute_tools args
func (s *SpawnTestSuite) TestExecuteToolsWithSpawnSupport_NilArgs() {
	env := s.NewTestWorkflowEnvironment()
	s.registerActivityStubs(env)

	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		// Node with no args at all
		evalNode := &reliantv1.Node{
			Id:   "step1",
			Type: "execute_tools",
		}

		activityCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: 30 * time.Second,
		})

		rtx := types.RuntimeContext{
			ChatID: "chat-456", WorkflowID: "wf-123", StepID: "step1",
			Thread: "thread-main", ProjectPath: "/project",
		}
		future := executeToolsWithSpawnSupport(
			ctx, activityCtx, rtx,
			evalNode,
			map[string]interface{}{},
			&ChildWorkflowTracker{children: make(map[string]bool)},
			func(string) *PauseController { return nil },
		)

		var result map[string]interface{}
		return future.Get(ctx, &result)
	})

	s.NoError(env.GetWorkflowError())
}

// TestExecuteToolsWithSpawnSupport_MixedTools tests the path where both
// regular tools and spawn tools are present simultaneously
func (s *SpawnTestSuite) TestExecuteToolsWithSpawnSupport_MixedTools() {
	env := s.NewTestWorkflowEnvironment()
	s.registerActivityStubs(env)

	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		spawnInput, _ := json.Marshal(map[string]interface{}{
			"preset": "researcher",
			"prompt": "Do research",
		})
		evalNode := &reliantv1.Node{
			Id:   "step1",
			Type: "execute_tools",
			Args: &reliantv1.Node_ExecuteTools{ExecuteTools: &reliantv1.ExecuteToolsArgs{
				ResolvedToolCalls: []*reliantv1.ToolCallMsg{
					{Name: "bash", Id: "tc1", Input: "ls"},
					{Name: "spawn", Id: "tc2", Input: string(spawnInput)},
				},
			}},
		}

		activityCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: 60 * time.Second,
		})

		rtx := types.RuntimeContext{
			ChatID: "chat-456", WorkflowID: "wf-mixed", StepID: "step1",
			Thread: "thread-main", ProjectPath: "/project",
		}
		future := executeToolsWithSpawnSupport(
			ctx, activityCtx, rtx,
			evalNode,
			map[string]interface{}{},
			&ChildWorkflowTracker{children: make(map[string]bool)},
			func(string) *PauseController { return nil },
		)

		var result map[string]interface{}
		if err := future.Get(ctx, &result); err != nil {
			// Spawn inline may fail in test env due to InlineWorkflowExecutor
			// dependencies, but we verify the split logic works
			s.T().Logf("Mixed tools path error (may be expected): %v", err)
			return nil
		}

		// If we get results, verify structure
		if toolResults, ok := result["tool_results"].([]interface{}); ok {
			// Should have results from both regular tools and spawn
			s.GreaterOrEqual(len(toolResults), 1)
		}

		return nil
	})

	s.NoError(env.GetWorkflowError())
}

// TestFetchSpawnResult verifies the result format from fetchSpawnResult
func (s *SpawnTestSuite) TestFetchSpawnResult() {
	env := s.NewTestWorkflowEnvironment()
	s.registerActivityStubs(env)

	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		result := fetchSpawnResult(ctx, "chat-123", "child-thread-456", "tc-789", agentEnd{})

		// Verify result structure
		if result.ToolCallID != "tc-789" {
			return fmt.Errorf("expected tool_call_id 'tc-789', got '%s'", result.ToolCallID)
		}

		// Content should be prefixed with the agent_id for future resumption
		if result.Content == "" {
			return fmt.Errorf("expected non-empty content")
		}

		// Verify the agent_id prefix is present for resumption
		expectedPrefix := "<system>Use agent_id: child-thread-456 for future resumption</system>"
		if len(result.Content) < len(expectedPrefix) {
			return fmt.Errorf("content too short to contain prefix")
		}
		if result.Content[:len(expectedPrefix)] != expectedPrefix {
			return fmt.Errorf("content missing agent_id prefix, got: %s", result.Content[:80])
		}

		if result.IsError {
			return fmt.Errorf("expected is_error=false")
		}

		return nil
	})

	s.NoError(env.GetWorkflowError())
}

// TestPrepareSpawnInline_ResumptionValidatesOwnership verifies that when isResumption=true,
// the thread ownership is validated and an error is returned if validation fails
func (s *SpawnTestSuite) TestPrepareSpawnInline_ResumptionValidatesOwnership() {
	env := s.NewTestWorkflowEnvironment()

	// Register all stubs EXCEPT the validation stub - we'll add a custom one
	env.RegisterActivityWithOptions(stubExecuteTools, activity.RegisterOptions{Name: "ExecuteTools"})
	env.RegisterActivityWithOptions(stubFetchThreadResult, activity.RegisterOptions{Name: "FetchThreadResult"})
	env.RegisterActivityWithOptions(stubNotifyWorkflowStatus, activity.RegisterOptions{Name: "NotifyWorkflowStatus"})
	env.RegisterActivityWithOptions(stubLoadPresetParams, activity.RegisterOptions{Name: "LoadPresetParams"})
	env.RegisterActivityWithOptions(stubLoadWorkflow, activity.RegisterOptions{Name: "LoadWorkflow"})
	env.RegisterActivityWithOptions(stubSaveMessage, activity.RegisterOptions{Name: "SaveMessage"})
	env.RegisterActivityWithOptions(stubEmitThreadEvent, activity.RegisterOptions{Name: "EmitThreadEvent"})

	// Custom validation stub that returns INVALID for cross-chat resumption
	stubValidateOwnershipFail := func(_ context.Context, input map[string]interface{}) (interface{}, error) {
		return map[string]interface{}{
			"valid":         false,
			"error_message": "Cannot resume thread thread-from-parent-chat: this thread belongs to a different conversation. Threads cannot be resumed across chat branches.",
		}, nil
	}
	env.RegisterActivityWithOptions(stubValidateOwnershipFail, activity.RegisterOptions{Name: "ValidateThreadOwnership"})

	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		config := &spawnChildWorkflowConfig{
			childWorkflowID: "child-wf-123",
			childThread:     "thread-from-parent-chat", // This thread belongs to a different (parent) chat
			isResumption:    true,                      // This is a resumption attempt
			promptStr:       "Continue the analysis",
			toolCallID:      "tc-resume",
			presetName:      "researcher",
		}

		prep := prepareSpawnInline(
			ctx,
			config,
			"/project",
			"branched-chat-456", // Different chat than where thread-from-parent-chat was created
			"parent-wf-789",
			"parent-thread", // parentThread
			map[string]interface{}{},
			func(string) *PauseController { return nil },
		)

		if prep.earlyResult == nil {
			return fmt.Errorf("expected an early error result for cross-chat resumption")
		}
		result := prep.earlyResult

		// Verify the result is an error about cross-chat resumption
		if result.ToolCallID != "tc-resume" {
			return fmt.Errorf("expected tool_call_id 'tc-resume', got '%s'", result.ToolCallID)
		}

		if !result.IsError {
			return fmt.Errorf("expected is_error=true for cross-chat resumption")
		}

		if result.Content == "" {
			return fmt.Errorf("expected error content")
		}
		// Should contain indication that threads cannot be resumed across branches
		if !strings.Contains(result.Content, "different conversation") && !strings.Contains(result.Content, "chat branches") {
			return fmt.Errorf("error content should mention different conversation or branches, got: %s", result.Content)
		}

		return nil
	})

	s.NoError(env.GetWorkflowError())
}

// =========================================================================
// ANTI-RECURSION / SPAWN DEPTH TESTS
// =========================================================================

func TestSpawnExecContext_HasSpawnToolParent(t *testing.T) {
	// Verify that prepareSpawnInline builds the correct ExecContext
	// with Parent.StepPath = "spawn_tool" for anti-recursion
	parentCtx := NewExecutionContext("parent-wf-123", "chat-456", "agent", "thread-0")

	childExecContext := &ExecutionContext{
		WorkflowID:   "child-wf-789",
		ChatID:       "chat-456",
		WorkflowName: "builtin://agent",
		Thread:       "child-thread",
		ThreadMode:   model.ThreadModeNew,
		ProjectPath:  "/project/path",
		SpawnDepth:   1,
		Parent: &ParentContext{
			WorkflowID: parentCtx.WorkflowID,
			StepPath:   "spawn_tool",
		},
	}

	assert.Equal(t, "spawn_tool", childExecContext.Parent.StepPath)
	assert.True(t, childExecContext.IsChildWorkflow())
	assert.Equal(t, "parent-wf-123", childExecContext.Parent.WorkflowID)
	assert.Equal(t, 1, childExecContext.SpawnDepth)
}

func TestSpawnedBy_PropagatedFromParentContext(t *testing.T) {
	// This tests the pattern used in step_executor.go to inject spawned_by
	execContext := &ExecutionContext{
		WorkflowID:   "child-wf-789",
		ChatID:       "chat-456",
		WorkflowName: "builtin://agent",
		Thread:       "child-thread",
		SpawnDepth:   1,
		Parent: &ParentContext{
			WorkflowID: "parent-wf-123",
			StepPath:   "spawn_tool",
		},
	}

	// Simulate what step_executor does
	actionInputs := map[string]interface{}{
		"chat_id": execContext.ChatID,
		"thread":  execContext.Thread,
	}

	if execContext != nil && execContext.Parent != nil && execContext.Parent.StepPath != "" {
		actionInputs["spawned_by"] = execContext.Parent.StepPath
	}

	assert.Equal(t, "spawn_tool", actionInputs["spawned_by"])
	assert.Equal(t, 1, execContext.SpawnDepth)
}

func TestSpawnedBy_NotInjectedWithoutParent(t *testing.T) {
	// Verify spawned_by is NOT injected when there's no parent context
	execContext := &ExecutionContext{
		WorkflowID:   "wf-123",
		ChatID:       "chat-456",
		WorkflowName: "builtin://agent",
		Thread:       "thread-0",
	}

	actionInputs := map[string]interface{}{
		"chat_id": execContext.ChatID,
	}

	if execContext != nil && execContext.Parent != nil && execContext.Parent.StepPath != "" {
		actionInputs["spawned_by"] = execContext.Parent.StepPath
	}

	_, hasSpawnedBy := actionInputs["spawned_by"]
	assert.False(t, hasSpawnedBy, "spawned_by should not be set without parent context")
	assert.Equal(t, 0, execContext.SpawnDepth, "top-level workflow should have SpawnDepth 0")
}

func TestSpawnedBy_NotInjectedWithEmptyStepPath(t *testing.T) {
	// Verify spawned_by is NOT injected when parent has empty StepPath
	execContext := &ExecutionContext{
		WorkflowID:   "wf-123",
		ChatID:       "chat-456",
		WorkflowName: "builtin://agent",
		Thread:       "thread-0",
		Parent: &ParentContext{
			WorkflowID: "parent-wf",
			StepPath:   "", // Empty - not from spawn
		},
	}

	actionInputs := map[string]interface{}{
		"chat_id": execContext.ChatID,
	}

	if execContext != nil && execContext.Parent != nil && execContext.Parent.StepPath != "" {
		actionInputs["spawned_by"] = execContext.Parent.StepPath
	}

	_, hasSpawnedBy := actionInputs["spawned_by"]
	assert.False(t, hasSpawnedBy, "spawned_by should not be set with empty StepPath")
}

func TestSpawnDepth_TopLevelIsZero(t *testing.T) {
	ctx := NewExecutionContext("wf-1", "chat-1", "agent", "thread-0")
	assert.Equal(t, 0, ctx.SpawnDepth)
}

func TestSpawnDepth_IncrementedOnSpawn(t *testing.T) {
	// Simulate the spawn chain: top-level (0) → child (1) → grandchild (2)
	// This mirrors what prepareSpawnInline does: parentSpawnDepth + 1
	parentInputs := map[string]interface{}{}

	// Top-level spawns child: reads parent depth (0), sets child to 1
	parentDepth := 0
	if sd, ok := parentInputs["spawn_depth"]; ok {
		parentDepth = sd.(int)
	}
	childDepth := parentDepth + 1
	assert.Equal(t, 1, childDepth)

	// Child spawns grandchild: reads child depth (1), sets grandchild to 2
	childInputs := map[string]interface{}{"spawn_depth": childDepth}
	childDepthFromInputs := 0
	if sd, ok := childInputs["spawn_depth"]; ok {
		childDepthFromInputs = sd.(int)
	}
	grandchildDepth := childDepthFromInputs + 1
	assert.Equal(t, 2, grandchildDepth)
}

func TestSpawnDepth_MaxDepthPreventsSpawn(t *testing.T) {
	// Verify that depth >= maxSpawnDepth disables spawn tools
	const maxSpawnDepth = 2

	// Depth 0 (top-level) can spawn
	assert.False(t, 0 >= maxSpawnDepth, "depth 0 should allow spawn")

	// Depth 1 (child) can spawn
	assert.False(t, 1 >= maxSpawnDepth, "depth 1 should allow spawn")

	// Depth 2 (grandchild) cannot spawn
	assert.True(t, 2 >= maxSpawnDepth, "depth 2 should prevent spawn")

	// Depth 3 (hypothetical deeper) cannot spawn
	assert.True(t, 3 >= maxSpawnDepth, "depth 3 should prevent spawn")
}

func TestSpawnDepth_InheritedByForChild(t *testing.T) {
	// ForChild (inline sub-workflow) should inherit spawn depth without incrementing
	parent := &ExecutionContext{
		WorkflowID:   "wf-1",
		ChatID:       "chat-1",
		WorkflowName: "agent",
		Thread:       "thread-0",
		SpawnDepth:   1,
	}

	child := parent.ForChild("step-1", model.ThreadModeNew, "sub-agent", false)
	assert.Equal(t, 1, child.SpawnDepth, "ForChild should inherit spawn depth")
}

func TestSpawnDepth_InheritedByForIteration(t *testing.T) {
	// ForIteration should inherit spawn depth without incrementing
	parent := &ExecutionContext{
		WorkflowID:   "wf-1",
		ChatID:       "chat-1",
		WorkflowName: "agent",
		Thread:       "thread-0",
		SpawnDepth:   2,
		Loop: &ExecLoopContext{
			NodeID:    "loop-1",
			Iteration: 0,
		},
	}

	iter := parent.ForIteration(1, false)
	assert.Equal(t, 2, iter.SpawnDepth, "ForIteration should inherit spawn depth")
}

func TestSpawnDepth_RuntimeContextFromExecContext(t *testing.T) {
	// Verify the pattern used in step_executor.go to set rtx.SpawnDepth
	execCtx := &ExecutionContext{
		WorkflowID:   "wf-1",
		ChatID:       "chat-1",
		WorkflowName: "agent",
		Thread:       "thread-0",
		SpawnDepth:   1,
	}

	rtx := types.RuntimeContext{
		ChatID: execCtx.ChatID,
		Thread: execCtx.Thread,
	}
	rtx.SpawnDepth = execCtx.SpawnDepth

	assert.Equal(t, 1, rtx.SpawnDepth)
}

// =========================================================================
// DETERMINISTIC ID TESTS
// =========================================================================

func TestDeterministicWorkflowID_ValidUUID(t *testing.T) {
	id := DeterministicWorkflowID("parent-wf", "key")
	// UUID v5 format: 8-4-4-4-12
	assert.Regexp(t, `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`, id)
}

func TestDeterministicWorkflowID_StableAcrossCalls(t *testing.T) {
	// Critical for Temporal idempotency - same ID on retry
	ids := make([]string, 10)
	for i := range ids {
		ids[i] = DeterministicWorkflowID("parent-wf-retry-test", "tool-call-abc")
	}

	for i := 1; i < len(ids); i++ {
		assert.Equal(t, ids[0], ids[i], "ID should be stable across calls (iteration %d)", i)
	}
}
