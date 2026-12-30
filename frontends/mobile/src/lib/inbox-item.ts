import type { InboxItem } from "../gen/reliant/v1/inbox_pb";

export type ReviewFocus = { kind: "question" | "approval"; id: string };

/** Only chat-backed items can be opened by the native Agents surface. */
export function describeInboxItem(item: InboxItem) {
  const context = item.chatTitle || item.workflowName || item.projectName || "Conversation";
  const fallback = {
    context,
    title: context,
    detail: "",
    action: "Needs attention",
    icon: "exclamationmark.circle" as const,
    focus: undefined,
  };
  switch (item.payload.case) {
    case "approval":
      return {
        ...fallback,
        title: item.payload.value.title || "Review an approval",
        detail: context,
        action: "Approval",
        icon: "checkmark.shield" as const,
        focus: { kind: "approval", id: item.payload.value.approvalId } satisfies ReviewFocus,
      };
    case "question":
      return {
        ...fallback,
        title: item.payload.value.prompt || "Answer a question",
        detail: context,
        action: item.payload.value.async ? "Follow-up question" : "Question",
        icon: "ellipsis.bubble" as const,
        focus: { kind: "question", id: item.payload.value.questionId } satisfies ReviewFocus,
      };
    case "waitingForMachine":
      return {
        ...fallback,
        title: "Waiting for a machine",
        detail: item.payload.value.daemonName
          ? `${context} · ${item.payload.value.daemonName}`
          : context,
        action: "Waiting",
        icon: "clock" as const,
      };
    default:
      return fallback;
  }
}
