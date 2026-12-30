---
title: Scenario Schema
description: Reference documentation for workflow testing scenarios
weight: 60
---

<!--
=============================================================================
GENERATED FILE - DO NOT EDIT DIRECTLY

Source: internal/workflow/scenario/types.go
Generator: tools/docgen/scenarios
Regenerate: task generate:docs:scenario-schema
=============================================================================
-->

Scenarios define test cases for workflows. They provide simulated events (mocking LLM and tool interactions)
and expectations (assertions about what should happen).

## Scenario

Scenario defines a complete test case for a workflow.

A scenario provides simulated events that mock external interactions (LLM calls,
tool executions) and expectations that verify the workflow behaves correctly.

Example - Basic LLM response test:

```yaml
name: simple_response
description: Tests basic LLM response handling
events:
  - node: call_llm
    type: llm_response
    text: "Hello!"
expect:
  outcome: completed
  reached: [call_llm]
```

Example - Agent loop with multiple iterations:

```yaml
name: agent_two_iterations
description: Agent uses a tool then completes
events:
  - node: agent_loop.call_llm
    type: llm_response
    tool_calls: [{name: bash, input: {command: ls}}]
  - node: agent_loop.execute_tools
    type: tool_result
    tool: bash
    output: {result: "file.txt"}
  - node: agent_loop.call_llm
    type: llm_response
    text: "Done!"
expect:
  outcome: completed
  reached: [agent_loop.call_llm, agent_loop.execute_tools]
```

Example - Partial testing with state:

```yaml
name: test_from_middle
description: Test from a specific point with pre-populated state
start_at: process_result
state:
  call_llm:
    message: {role: assistant, content: "Previous response"}
events:
  - node: process_result
    output: {formatted: "Processed: Previous response"}
expect:
  outcome: completed
```

### Fields

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `name` | string | Yes | Name uniquely identifies this scenario. Required. |
| `apiVersion` | string | No | ApiVersion specifies the schema version. Optional, for future compatibility. |
| `description` | string | No | Description documents what this scenario tests. |
| `events` | SimulatedEvent[] | Yes | Events lists the simulated events in execution order. Required. |
| `expect` | Expectation | No | Expect defines the expected outcome and assertions. Optional. |
| `inputs` | object | No | Inputs overrides workflow inputs for this scenario. Optional. |
| `trigger` | TriggerFiring | No | Trigger starts the run the way one of the workflow's declared triggers |
| `start_at` | string | No | StartAt begins execution at a specific node instead of the entry point. Optional. |
| `state` | map[string]object | No | State pre-populates node outputs before execution. Optional. |
| `previous` | object | No | Previous is what the activation's previous run saved, for a workflow |

---

## SimulatedEvent

SimulatedEvent represents a single mocked event in a test scenario.

Events target specific nodes and provide mock outputs. There are two modes:
 1. Raw output mode: Set Output directly with the activity's output structure
 2. Typed mode: Set Type with typed fields (text, tool_calls, tool_output)

Typed mode is automatically converted to the appropriate output structure.

Example - LLM response with text:

  - node: call_llm

```yaml
type: llm_response
text: "Hello, how can I help you?"
```

Example - LLM response with tool calls:

  - node: agent_loop.call_llm

```yaml
type: llm_response
tool_calls:
```
  - name: bash

```yaml
input: {command: "ls -la"}
```

Example - Tool result:

  - node: agent_loop.execute_tools

```yaml
type: tool_result
tool: bash
output: {result: "file1.txt\nfile2.txt"}
```

Example - Raw output mode:

  - node: custom_node

```yaml
output:
message:
role: assistant
content: "Custom response"
```

### Fields

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `node` | string | No | Node targets a specific node using dot-notation for qualified IDs. |
| `output` | object | No | Output is the raw mock output (mutually exclusive with Type). |
| `type` | string | No | Type specifies the event type for automatic conversion. |
| `text` | string | No | Text is the LLM response text (for type: llm_response). |
| `tool_calls` | SimToolCall[] | No | ToolCalls are tool invocations from the LLM (for type: llm_response). |
| `tool` | string | No | Tool is the tool name (for type: tool_result). |
| `tool_output` | object | No | ToolOutput is the tool execution result (for type: tool_result). |
| `is_error` | boolean | No | IsError marks a tool_result as failed (for type: tool_result). |
| `black_box` | boolean | No | BlackBox mocks a loop or workflow node AS A UNIT: its body is not |
| `iteration` | integer | No | Iteration is the loop iteration, from 0, that this event answers. |

---

## SimToolCall

SimToolCall represents a tool call in a simulated LLM response.

Example:

```yaml
tool_calls:
  - name: bash
    input: {command: "echo hello"}
  - name: search
    input: {query: "test results"}
```

### Fields

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `name` | string | Yes | Name is the tool name (e.g., "shell", "search", "edit"). |
| `input` | object | No | Input contains the tool's input parameters. |

---

## Expectation

Expectation defines what to verify after a scenario runs.

All fields are optional - specify only what you want to assert.
Node references support qualified IDs for inner loop and workflow nodes.

Example - Assert completion and reached nodes:

```yaml
expect:
  outcome: completed
  reached: [call_llm, process_result]
  not_reached: [error_handler]
```

Example - Assert error state:

```yaml
expect:
  outcome: error
  error_contains: "rate limit exceeded"
  error_node: call_llm
```

Example - Assert specific output values:

```yaml
expect:
  outcome: completed
  node_outputs:
    classify:
      category: "question"
      confidence: 0.95
```

### Fields

| Field | Type | Required | Description |
|-------|------|----------|-------------|
| `outcome` | string | No | Outcome specifies whether the workflow should complete or error. |
| `reached` | string[] | No | Reached lists nodes that must be scheduled during the scenario (completed, skipped, or errored). |
| `not_reached` | string[] | No | NotReached lists nodes that must NOT be scheduled during the scenario. |
| `completed` | string[] | No | Completed lists nodes that must have executed successfully. |
| `skipped` | string[] | No | Skipped lists nodes that must have been skipped due to a false condition. |
| `error_contains` | string | No | ErrorContains specifies a substring that should appear in the error message. |
| `error_node` | string | No | ErrorNode specifies which node should produce the error. |
| `node_outputs` | map[string]object | No | NodeOutputs specifies expected output values for specific nodes. |
| `outputs` | object | No | Outputs specifies expected values for the workflow's declared outputs. |
| `messages` | object | No | Messages asserts on the messages the run saved to the thread, keyed by |
| `on_failure` | OnFailureExpectation | No | OnFailure asserts on the workflow's `on_failure` handler: whether it ran |
| `finally` | FinallyExpectation | No | Finally asserts on the workflow's `finally` handler: whether it ran and |
| `carry` | object | No | Carry asserts on what the run saved with the workflow's carry: each |

---

## Targeting Nodes

The `node` field on events targets specific nodes by ID:

- **Top-level nodes**: `node: "call_llm"`
- **Inner loop nodes**: `node: "loop_id.inner_node_id"` (dot-separated)
- **Inner workflow nodes**: `node: "workflow_id.inner_node_id"` (for `type: workflow` with `inline:`)
- **Nested structures**: `node: "outer.inner.node_id"`

Scenarios run on the real workflow runtime; only activities (LLM calls, tool execution, …) are mocked. Inline loops and inline workflow nodes always execute their inner nodes, evaluating conditions and tracking skipped nodes by qualified ID.
A ref-based node (`ref: builtin://agent`) is black-boxed by default: an event on the node itself (`node: "review"`) supplies its whole output. If the scenario targets qualified inner nodes (`node: "review.agent_loop.call_llm"`), the referenced workflow executes for real instead. A loop node can be black-boxed the same way with `black_box: true` — the event then supplies the loop's aggregate output (`_results`, `_iterations`, declared outputs).
Events are always keyed by node path, never by ref URL: `node: "builtin://agent"` is a validation error.

**Event matching:**
- Events with a `node` field are matched to that specific node
- Events without a `node` field are consumed sequentially in order
- Multiple events with the same node are consumed in order per-node (use for multi-iteration loops)

---

## Event Types

| Type | Description | Required Fields |
|------|-------------|-----------------|
| `llm_response` | Simulate a Call LLM node returning text and/or tool_calls | `text` or `tool_calls` |
| `tool_result` | Simulate an Execute Tools node returning one tool's result; add `is_error: true` for a failed call | `tool`, `tool_output` (`output` is accepted as a shorthand) |
| (none) | Any other node: `output` is the node's whole output, checked against its output schema (an approval's `status`, an ask_question's `response`, a run's `exit_code`) | `output` |

---

## Complete Example

```yaml
name: agent_tool_usage
description: Tests agent loop with tool execution

events:
  # First iteration: LLM requests a tool
  - node: agent_loop.call_llm
    type: llm_response
    tool_calls:
      - name: bash
        input: {command: "ls -la"}
  
  # Tool returns result
  - node: agent_loop.execute_tools
    type: tool_result
    tool: bash
    output: {result: "file1.txt\nfile2.txt"}
  
  # Second iteration: LLM completes
  - node: agent_loop.call_llm
    type: llm_response
    text: "I found 2 files: file1.txt and file2.txt"

expect:
  outcome: completed
  reached:
    - agent_loop.call_llm
    - agent_loop.execute_tools
    - agent_loop.save_result
  not_reached:
    - error_handler
  node_outputs:
    agent_loop:
      iterations: 2
```
