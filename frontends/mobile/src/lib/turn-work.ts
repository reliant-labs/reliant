import type { ChatState } from "@reliantlabs/sdk/client";

import { ContentBlockType, MessageRole, ToolCallStatus } from "../gen/reliant/v1/chat_pb";

export interface TurnWork {
  id: string;
  tools: readonly { id: string; name: string; status: string }[];
  agents: readonly { id: string; name: string; status: string }[];
}

type Message = ChatState["messages"][number];
type Block = Message["contentBlocks"][number];

const durableStatus: Partial<Record<ToolCallStatus, string>> = {
  [ToolCallStatus.PENDING]: "pending",
  [ToolCallStatus.EXECUTING]: "executing",
  [ToolCallStatus.COMPLETED]: "completed",
  [ToolCallStatus.FAILED]: "failed",
  [ToolCallStatus.CANCELLED]: "cancelled",
  [ToolCallStatus.BACKGROUNDED]: "backgrounded",
};

/** Group only facts belonging to the same thread and user turn. No tool bodies leave this function. */
export function groupTurnWork(state: ChatState): { byMessage: ReadonlyMap<string, TurnWork> } {
  const savedIds = new Set(state.messages.map((message) => message.id));
  const messages = [
    ...state.messages,
    ...Object.values(state.streaming).filter((message) => !savedIds.has(message.id)),
  ];
  const threadKey = (message: Message) =>
    !message.thread || message.thread === "0" ? state.chatId : message.thread;
  type Turn = { visible?: string; firstToolMessage?: string; toolAnchor?: string; blocks: Block[] };
  const turns = new Map<string, Turn>();
  const completed: Turn[] = [];
  for (const message of messages) {
    const key = threadKey(message);
    if (message.role === MessageRole.USER) {
      const previous = turns.get(key);
      if (previous) completed.push(previous);
      turns.set(key, { blocks: [] });
    } else if (message.role === MessageRole.ASSISTANT) {
      const turn = turns.get(key) ?? { blocks: [] };
      turns.set(key, turn);
      if (
        message.contentBlocks.some((b) => b.type === ContentBlockType.TEXT && !!b.content) ||
        message.attachments.length
      ) {
        turn.visible = message.id;
      }
      const calls = message.contentBlocks.filter(
        (b) => b.type === ContentBlockType.TOOL_CALL && !!b.toolCallId,
      );
      if (calls.length) {
        turn.firstToolMessage ??= message.id;
        turn.toolAnchor = message.id;
        turn.blocks.push(...calls);
      }
    }
  }
  completed.push(...turns.values());
  // Global call indexes cannot safely resolve IDs reused in different turns.
  const owners = new Map<string, number>();
  for (const turn of completed) {
    for (const id of new Set(turn.blocks.map((block) => block.toolCallId!))) {
      owners.set(id, (owners.get(id) ?? 0) + 1);
    }
  }

  const threadsByWorkflow = new Map<string, ChatState["threads"][number]>();
  const threadsBySpawn = new Map<string, ChatState["threads"][number]>();
  for (const thread of state.threads) {
    if (thread.thread && !threadsByWorkflow.has(thread.thread))
      threadsByWorkflow.set(thread.thread, thread);
    if (thread.workflow_id && !threadsByWorkflow.has(thread.workflow_id))
      threadsByWorkflow.set(thread.workflow_id, thread);
    if (
      thread.origin === "spawn" &&
      thread.spawned_by_tool_call_id &&
      !threadsBySpawn.has(thread.spawned_by_tool_call_id)
    ) {
      threadsBySpawn.set(thread.spawned_by_tool_call_id, thread);
    }
  }
  const byMessage = new Map<string, TurnWork>();
  for (const turn of completed) {
    const anchor = turn.visible ?? turn.toolAnchor;
    if (!anchor || !turn.firstToolMessage) continue;
    const tools: { id: string; name: string; status: string }[] = [];
    const agents: { id: string; name: string; status: string }[] = [];
    const seen = new Set<string>();
    for (const block of turn.blocks) {
      const id = block.toolCallId!;
      if (seen.has(id)) continue;
      seen.add(id);
      const unambiguous = owners.get(id) === 1;
      const live = unambiguous ? state.toolCalls.get(id) : undefined;
      const result = unambiguous ? state.toolResults[id] : undefined;
      const status =
        live?.status ??
        (result ? (result.is_error ? "failed" : "completed") : undefined) ??
        (block.toolCallStatus === undefined ? undefined : durableStatus[block.toolCallStatus]) ??
        "unknown";
      tools.push({ id, name: block.toolName || live?.toolName || "Tool", status });
      const childId = block.childWorkflowId || live?.childWorkflowId;
      const thread = unambiguous
        ? childId
          ? threadsByWorkflow.get(childId)
          : threadsBySpawn.get(id)
        : undefined;
      const agentId = childId || thread?.thread || thread?.workflow_id;
      if (agentId && !agents.some((agent) => agent.id === agentId)) {
        agents.push({
          id: agentId,
          name:
            thread?.title ||
            thread?.thread_title ||
            thread?.agent_name ||
            thread?.workflow_name ||
            "Agent",
          status: thread?.status || state.workflowStatus[agentId]?.status || "unknown",
        });
      }
    }
    // A reply may move the row; the first tool-bearing message keeps its identity.
    // Unlike tool call IDs, message IDs cannot be reused by different turns.
    byMessage.set(anchor, { id: turn.firstToolMessage, tools, agents });
  }
  return { byMessage };
}
