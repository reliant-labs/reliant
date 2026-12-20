# Conversation Recovery

This package holds no recovery code. It used to document a
`RecoverConversationState` entry point, an `assistant_message_streams` table
and a `tool_calls.cancellation_reason` column; none of them exist in this
repository. What is left is `conversation_recovery_prod_test.go`, a skipped
test and the bug report it records.

An interrupted turn (a restart mid-stream, a tool call that never got its
result) is repaired in two places instead:

- **Persisted repair, when a run ends.** The `Cleanup` activity
  (`internal/workflow/runtime/activities/handlers/cleanup.go`) finds every
  tool_call block in the chat (or one thread) with no matching tool_result,
  skips calls that are still live (a non-terminal `tool_calls` row, or a spawn
  whose child workflow is still running), writes a tool message with a
  synthetic error result for each real orphan (`createRepairToolMessage`), and
  cancels the run's pending approvals.
- **Request-time repair, on every LLM call.** `internal/llm/historyrepair`
  makes a copy of the history safe to send: a call with no result gets a stub
  error result, a result answering no call is dropped, and so on. The stored
  history is never changed by it.

A message's streaming state is derived from its content blocks, not stored:
`core.ComputeStreamingState` (`internal/db/core/streaming_state.go`).
