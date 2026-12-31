/**
 * Map workflow activity names to user-friendly display text.
 * Unknown names deliberately fall back to "Thinking" so new server-side
 * activities degrade gracefully.
 *
 * TODO: replace with server-driven display text when the protocol supports it.
 */
export function getActivityDisplayText(activity: string | null): string | null {
  if (!activity) return null;

  const activityMap: Record<string, string> = {
    Compact: "Summarizing conversation",
    V2_Compact: "Summarizing conversation",
    ProcessUserMessage: "Thinking",
    ProcessToolCalls: "Running tools",
    HandleApprovals: "Waiting for approval",
    ExecuteToolCall: "Running tool",
    CallLLM: "Thinking",
    V2_CallLLM: "Thinking",
    ExecuteTools: "Running tools",
    V2_ExecuteTools: "Running tools",
  };

  return Object.hasOwn(activityMap, activity) ? activityMap[activity] : "Thinking";
}
