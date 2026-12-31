import { ChatActivity, WorkflowState, WorkflowStopReason } from "../gen/reliant/v1/chat_pb";
import { activityLabel } from "./agent-history";
import type { RunDetail } from "./run-detail";

/** Match RunHeader's precedence, using native labels for server-shaped activity. */
export function runDetailStatus({
  activity,
  workflowState,
  workflowStopReason,
}: Pick<RunDetail, "activity" | "workflowState" | "workflowStopReason">): string {
  if (
    activity === ChatActivity.WAITING_FOR_DAEMON ||
    activity === ChatActivity.QUEUED_FOR_MACHINE ||
    activity === ChatActivity.WAITING_FOR_USAGE_LIMIT
  ) {
    return activityLabel[activity] ?? "Status unavailable";
  }
  switch (workflowState) {
    case WorkflowState.PENDING:
      return "Queued";
    case WorkflowState.ACTIVE:
      return activity === ChatActivity.AWAITING_INPUT ? "Needs you" : "Running";
    case WorkflowState.STOPPED:
      switch (workflowStopReason) {
        case WorkflowStopReason.COMPLETED:
          return "Completed";
        case WorkflowStopReason.FAILED:
          return "Failed";
        case WorkflowStopReason.PAUSED:
          return "Paused";
        case WorkflowStopReason.CANCELLED:
          return "Cancelled";
      }
  }
  return "Status unavailable";
}
