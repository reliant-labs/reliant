import { expect, it } from "@jest/globals";
import { ChatActivity, WorkflowState, WorkflowStopReason } from "../src/gen/reliant/v1/chat_pb";
import { runDetailStatus } from "../src/lib/run-detail-status";

it.each([
  [
    WorkflowState.ACTIVE,
    WorkflowStopReason.UNSPECIFIED,
    ChatActivity.WAITING_FOR_DAEMON,
    "Waiting for machine",
  ],
  [
    WorkflowState.STOPPED,
    WorkflowStopReason.FAILED,
    ChatActivity.QUEUED_FOR_MACHINE,
    "Queued for machine",
  ],
  [
    WorkflowState.ACTIVE,
    WorkflowStopReason.UNSPECIFIED,
    ChatActivity.WAITING_FOR_USAGE_LIMIT,
    "Waiting for usage limit",
  ],
  [WorkflowState.PENDING, WorkflowStopReason.UNSPECIFIED, ChatActivity.RUNNING, "Queued"],
  [WorkflowState.ACTIVE, WorkflowStopReason.UNSPECIFIED, ChatActivity.RUNNING, "Running"],
  [WorkflowState.ACTIVE, WorkflowStopReason.UNSPECIFIED, ChatActivity.AWAITING_INPUT, "Needs you"],
  [WorkflowState.STOPPED, WorkflowStopReason.CANCELLED, ChatActivity.RUNNING, "Cancelled"],
  [WorkflowState.STOPPED, WorkflowStopReason.COMPLETED, ChatActivity.RUNNING, "Completed"],
  [WorkflowState.STOPPED, WorkflowStopReason.PAUSED, ChatActivity.RUNNING, "Paused"],
  [WorkflowState.STOPPED, WorkflowStopReason.FAILED, ChatActivity.RUNNING, "Failed"],
  [
    WorkflowState.UNSPECIFIED,
    WorkflowStopReason.UNSPECIFIED,
    ChatActivity.RUNNING,
    "Status unavailable",
  ],
] as const)("shows %s/%s/%s as %s", (workflowState, workflowStopReason, activity, label) => {
  expect(runDetailStatus({ workflowState, workflowStopReason, activity })).toBe(label);
});
