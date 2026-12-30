import {
  ChatActivity,
  WorkflowState,
  WorkflowStopReason,
  type Chat,
} from "../gen/reliant/v1/chat_pb";

export function runControl(chat: Pick<Chat, "activity" | "workflowState" | "workflowStopReason">) {
  if (chat.workflowState === WorkflowState.STOPPED) {
    return chat.workflowStopReason === WorkflowStopReason.PAUSED ? "resume" : null;
  }
  if (chat.workflowState === WorkflowState.ACTIVE) return "stop";
  // Servers predating the state/reason pair still expose chat activity.
  if (chat.workflowState !== WorkflowState.UNSPECIFIED) return null;
  if (chat.activity === ChatActivity.PAUSED) return "resume";
  return chat.activity === ChatActivity.RUNNING ||
    chat.activity === ChatActivity.AWAITING_INPUT ||
    chat.activity === ChatActivity.WAITING_FOR_DAEMON ||
    chat.activity === ChatActivity.WAITING_FOR_USAGE_LIMIT
    ? "stop"
    : null;
}
