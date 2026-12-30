import { expect, it } from "@jest/globals";
import { ChatActivity, WorkflowState, WorkflowStopReason } from "../src/gen/reliant/v1/chat_pb";
import { runControl } from "../src/lib/run-controls";

it.each([
  [WorkflowState.ACTIVE, WorkflowStopReason.UNSPECIFIED, ChatActivity.AWAITING_INPUT, "stop"],
  [WorkflowState.STOPPED, WorkflowStopReason.PAUSED, ChatActivity.AWAITING_INPUT, "resume"],
  [WorkflowState.STOPPED, WorkflowStopReason.CANCELLED, ChatActivity.RUNNING, null],
  [WorkflowState.PENDING, WorkflowStopReason.UNSPECIFIED, ChatActivity.RUNNING, null],
  [WorkflowState.UNSPECIFIED, WorkflowStopReason.UNSPECIFIED, ChatActivity.RUNNING, "stop"],
  [WorkflowState.UNSPECIFIED, WorkflowStopReason.UNSPECIFIED, ChatActivity.PAUSED, "resume"],
  [
    WorkflowState.UNSPECIFIED,
    WorkflowStopReason.UNSPECIFIED,
    ChatActivity.QUEUED_FOR_MACHINE,
    null,
  ],
] as const)(
  "maps state %s reason %s and activity %s to %s",
  (workflowState, workflowStopReason, activity, expected) => {
    expect(runControl({ workflowState, workflowStopReason, activity })).toBe(expected);
  },
);
