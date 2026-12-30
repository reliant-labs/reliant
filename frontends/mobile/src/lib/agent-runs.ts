import type { ChatState } from "@reliantlabs/sdk/client";
import { ContentBlockType, MessageRole } from "../gen/reliant/v1/chat_pb";
import { transcriptKind } from "./transcript-visibility";

export type AgentRun = { id: string; title: string; status?: string };

/** Only threads explicitly identified by the server as spawns are agents. */
export function agentRuns(state: ChatState, rootWorkflowId?: string): AgentRun[] {
  const root = state.threads.find(
    (thread) => thread.chat_id === state.chatId && thread.origin === "main" && !!thread.thread,
  );
  const rootId = root?.thread || rootWorkflowId || "0";
  const result: AgentRun[] = [
    { id: rootId, title: "Main agent", status: root?.status || undefined },
  ];
  for (const thread of state.threads) {
    if (
      thread.chat_id !== state.chatId ||
      thread.origin !== "spawn" ||
      !thread.thread ||
      thread.thread === rootId
    )
      continue;
    result.push({
      id: thread.thread,
      title: thread.title || thread.thread_title || thread.agent_name || "Sub-agent",
      status: thread.status || undefined,
    });
  }
  return result;
}

export function isMainAgentMessage(
  state: ChatState,
  message: ChatState["messages"][number],
  rootWorkflowId?: string,
): boolean {
  if (message.chatId !== state.chatId) return false;
  const rootId = agentRuns(state, rootWorkflowId)[0].id;
  return (
    message.thread === rootId ||
    !message.thread ||
    message.thread === "0" ||
    message.thread === state.chatId
  );
}

/** The loaded window only; never substitute messages from another thread. */
export function agentRunMessages(state: ChatState, threadId: string, rootWorkflowId?: string) {
  const saved = new Set(state.messages.map((message) => message.id));
  return [
    ...state.messages,
    ...Object.values(state.streaming).filter((message) => !saved.has(message.id)),
  ]
    .filter(
      (message) =>
        message.chatId === state.chatId &&
        (threadId === agentRuns(state, rootWorkflowId)[0].id
          ? isMainAgentMessage(state, message, rootWorkflowId)
          : message.thread === threadId) &&
        transcriptKind(message) !== "hidden",
    )
    .map((message) => ({
      id: message.id,
      markdown: message.role === MessageRole.ASSISTANT && transcriptKind(message) === "message",
      text: message.contentBlocks
        .filter((block) => block.type === ContentBlockType.TEXT)
        .map((block) => block.content ?? "")
        .join("\n\n"),
    }))
    .filter((message) => message.text.trim());
}
