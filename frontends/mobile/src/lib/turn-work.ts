import { sortMessagesForDisplay, type ChatState } from "@reliantlabs/sdk/client";
import { mergeStreamingMessages } from "@reliantlabs/app-core/transcript-message";
import { toolStepState, turnWorkTimes, type ToolStepState } from "@reliantlabs/app-core/turn-work";
import type { TurnWork as FoldedRun } from "@reliantlabs/app-core/transcript-timeline";

import { ContentBlockType, DisplayStyle, MessageRole, ToolCallStatus } from "../gen/reliant/v1/chat_pb";
import { activityStepLabels } from "./activity-step-label";
import type { TranscriptState } from "./transcript-rows";

/** What a native work fold draws: one shared run of work, joined to its state. */
export interface TurnWork {
  id: string;
  tools: readonly ToolStep[];
  agents: readonly { id: string; name: string; status: string }[];
  reports?: readonly { id: string; text: string; afterTools: number }[];
  /** Server timestamps; an opening message can start the clock before tool timing arrives. */
  startedAt?: string;
  completedAt?: string;
}

type ToolStep = {
  id: string;
  name: string;
  status: string;
  /** Set when `status` alone does not say: a call with no news yet is running. */
  state?: ToolStepState;
  label?: string;
  liveLabel?: string;
  detail?: {
    inputBlockId?: string;
    resultBlockId?: string;
    input?: string;
    output?: string;
    inputElided?: boolean;
    outputElided?: boolean;
    outputTruncated?: boolean;
  };
};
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

export function durableToolStatus(block: Pick<Block, "toolCallStatus">): string | undefined {
  return block.toolCallStatus === undefined ? undefined : durableStatus[block.toolCallStatus];
}

/** Every held message before filtering, with the visible streaming copy winning. */
export function heldMessages(state: Pick<ChatState, "chatId" | "messages" | "streaming">): Message[] {
  // The SDK keeps saved messages in display order; in-flight ones follow them.
  const live = Object.values(state.streaming);
  return mergeStreamingMessages(
    state.messages,
    live.length > 1 ? sortMessagesForDisplay(live, state.chatId) : live,
  );
}

/** Calls by id. An id held by more than one call is never joined to keyed state. */
export function toolCallOwners(messages: readonly Message[]): ReadonlyMap<string, { message: Message; count: number }> {
  const owners = new Map<string, { message: Message; count: number }>();
  for (const message of messages) for (const block of message.contentBlocks) {
    if (block.type !== ContentBlockType.TOOL_CALL || !block.toolCallId) continue;
    owners.set(block.toolCallId, { message, count: (owners.get(block.toolCallId)?.count ?? 0) + 1 });
  }
  return owners;
}

/**
 * Join the shared pass's runs of work to this chat's state. Body descriptors and
 * argument labels are owner-only opt-in.
 */
export function createWorkProjection(state: TranscriptState, includeDetails: boolean) {
  const held = heldMessages(state);
  const owners = toolCallOwners(held);
  // The SDK's result index is chat-wide, including messages outside this
  // presentation. Never resolve a reused call ID through that global index.
  const results = new Map<string, { message: Message; block: Block }[]>();
  for (const message of held) {
    if (message.role !== MessageRole.TOOL) continue;
    for (const block of message.contentBlocks) {
      if (block.type !== ContentBlockType.TOOL_RESULT || !block.toolCallId) continue;
      const entries = results.get(block.toolCallId) ?? [];
      entries.push({ message, block });
      results.set(block.toolCallId, entries);
    }
  }
  // Root threads are relative to the source chat, including inherited history.
  const sourceThread = (message: Message) =>
    !message.thread || message.thread === "0" ? message.chatId : message.thread;
  const detailResult = (id: string, callMessage: Message): Block | undefined => {
    const entries = results.get(id) ?? [];
    if (!callMessage.chatId || !entries.length) return undefined;
    const first = entries[0];
    if (!first.message.id || !first.block.id || entries.some(({ message, block }) =>
      !block.id || block.id !== first.block.id || !message.chatId ||
      message.chatId !== callMessage.chatId || sourceThread(message) !== sourceThread(callMessage) ||
      message.displayStyle === DisplayStyle.HIDDEN || message.id !== first.message.id
    )) return undefined;
    return first.block;
  };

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

  /** `partCalls`: the calls each of the run's parts holds, in order. */
  return (run: FoldedRun<Message>, partCalls: readonly (readonly Block[])[]): TurnWork => {
    const blocks = partCalls.flat();
    const tools: ToolStep[] = [];
    const agents: { id: string; name: string; status: string }[] = [];
    const seen = new Set<string>();
    for (const block of blocks) {
      const id = block.toolCallId || block.id;
      if (seen.has(id)) continue;
      seen.add(id);
      const owner = owners.get(id);
      const unambiguous = owner?.count === 1;
      const live = unambiguous ? state.toolCalls.get(id) : undefined;
      const result = unambiguous ? state.toolResults[id] : undefined;
      const detailOutput = includeDetails && unambiguous ? detailResult(id, owner.message) : undefined;
      const known =
        live?.status ??
        (result ? (result.is_error ? "failed" : "completed") : undefined) ??
        durableToolStatus(block);
      const detail =
        includeDetails && unambiguous && (block.id || block.input || detailOutput)
          ? {
              inputBlockId: block.id || undefined,
              resultBlockId: detailOutput?.id || undefined,
              input: block.bodyElided ? undefined : block.input,
              output: detailOutput?.bodyElided ? undefined : detailOutput?.content,
              inputElided: block.bodyElided,
              outputElided: detailOutput?.bodyElided,
              outputTruncated: detailOutput?.truncated,
            }
          : undefined;
      const name = block.toolName || live?.toolName || "Tool";
      const labels = includeDetails ? activityStepLabels(name, block.input) : undefined;
      tools.push({
        id,
        name,
        status: known ?? "unknown",
        // A reused id's status cannot be told; a call with no news yet is running.
        state: toolStepState({ name, status: unambiguous ? known : "unknown", result }),
        ...labels,
        ...(detail ? { detail } : {}),
      });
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
    const reports = (run.events ?? []).map(({ message, afterPart }) => ({
      id: message.id,
      text: message.contentBlocks.filter(({ type }) => type === ContentBlockType.TEXT)
        .map(({ content }) => content ?? "").join("\n\n").trim(),
      afterTools: partCalls.slice(0, afterPart).reduce((count, calls) => count + calls.length, 0),
    }));
    const { startMs, endMs } = turnWorkTimes(
      run.parts.map((part) => part.message.createdAt),
      (run.events ?? []).map((event) => event.message.createdAt),
      blocks.map((block) => block.completedAt),
    );
    const startedAt = startMs === null ? undefined : new Date(startMs).toISOString();
    const completedAt = endMs === null ? undefined : new Date(endMs).toISOString();
    return {
      id: run.key,
      tools,
      agents,
      ...(reports.length ? { reports } : {}),
      ...(startedAt ? { startedAt } : {}),
      ...(completedAt ? { completedAt } : {}),
    };
  };
}
