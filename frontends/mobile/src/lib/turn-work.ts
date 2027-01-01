import type { ChatState } from "@reliantlabs/sdk/client";
import { turnWorkTimes } from "@reliantlabs/app-core/turn-work";

import { ContentBlockType, DisplayStyle, MessageRole, ToolCallStatus } from "../gen/reliant/v1/chat_pb";
import { activityStepLabels } from "./activity-step-label";
import { transcriptKind } from "./transcript-visibility";
import { isRoutineAgentMail, transcriptMessages } from "./transcript-rows";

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

/** Group visible work in transcript order. Body descriptors are owner-only opt-in. */
export function groupTurnWork(
  state: ChatState,
  messages = transcriptMessages(state),
  includeDetails = false,
): { byMessage: ReadonlyMap<string, TurnWork>; foldedReports: ReadonlySet<string> } {
  const foldedReports = new Set<string>();
  const threadKey = (message: Message) =>
    !message.thread || message.thread === "0" ? state.chatId : message.thread;
  type Turn = {
    anchor: string;
    partTimes: (string | undefined)[];
    eventTimes: (string | undefined)[];
    blocks: Block[];
    reports: { id: string; text: string; afterTools: number }[];
  };
  let open: { key: string; turn: Turn } | undefined;
  const completed: Turn[] = [];
  const finish = () => {
    if (open) completed.push(open.turn);
    open = undefined;
  };
  const turnFor = (key: string, anchor: string): Turn => {
    if (!open) open = { key, turn: { anchor, partTimes: [], eventTimes: [], blocks: [], reports: [] } };
    return open.turn;
  };
  for (const message of messages) {
    const key = threadKey(message);
    const kind = transcriptKind(message);
    if (message.role === MessageRole.TOOL) continue;
    const report = isRoutineAgentMail(message)
      ? message.contentBlocks.filter(({ type }) => type === ContentBlockType.TEXT)
          .map(({ content }) => content ?? "").join("\n\n").trim()
      : "";
    // Routine mail is classified before generic hidden rows, as on web.
    if (!report && kind === "hidden") continue;
    // Empty rows and filtered spawn bodies cannot split another thread.
    const hasContent = message.contentBlocks.some(
      (block) => block.content || block.toolName || block.toolCallId || block.input,
    );
    if (open && open.key !== key && (report || message.role !== MessageRole.ASSISTANT || message.displayStyle || message.attachments.length || hasContent)) finish();
    if (
      ("surfacedSpawn" in message && message.surfacedSpawn) ||
      ("surfacedQuestion" in message && message.surfacedQuestion) ||
      ("surfacedWait" in message && message.surfacedWait)
    ) {
      finish();
      continue;
    }
    if (report) {
      const turn = turnFor(key, message.id);
      turn.eventTimes.push(message.createdAt);
      turn.reports.push({ id: message.id, text: report, afterTools: turn.blocks.length });
      continue;
    }
    if (message.role !== MessageRole.ASSISTANT || kind !== "message") {
      finish();
      continue;
    }
    const visible =
      message.contentBlocks.some((b) => b.type === ContentBlockType.TEXT && !!b.content?.trim()) ||
      message.attachments.length > 0;
    const calls = message.contentBlocks.filter(
      (b) => b.type === ContentBlockType.TOOL_CALL && !!b.toolCallId,
    );
    if (visible) finish();
    if (calls.length) {
      const turn = turnFor(key, message.id);
      turn.partTimes.push(message.createdAt);
      turn.blocks.push(...calls);
    }
    if (visible) finish();
  }
  finish();
  // The SDK's result index is chat-wide, including messages outside this
  // presentation. Never resolve a reused call ID through that global index.
  const owners = new Map<string, { message: Message; count: number }>();
  const results = new Map<string, { message: Message; block: Block }[]>();
  const saved = new Set(state.messages.map(({ id }) => id));
  for (const message of [
    ...state.messages,
    ...Object.values(state.streaming).filter(({ id }) => !saved.has(id)),
  ]) {
    for (const block of message.contentBlocks) {
      if (block.type === ContentBlockType.TOOL_CALL && block.toolCallId) {
        const previous = owners.get(block.toolCallId);
        owners.set(block.toolCallId, { message, count: (previous?.count ?? 0) + 1 });
      }
      if (message.role === MessageRole.TOOL && block.type === ContentBlockType.TOOL_RESULT && block.toolCallId) {
        const entries = results.get(block.toolCallId) ?? [];
        entries.push({ message, block });
        results.set(block.toolCallId, entries);
      }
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
  const byMessage = new Map<string, TurnWork>();
  for (const turn of completed) {
    // As on web, a lone report stays visible, but two or more form a fold
    // even when there were no tool calls between them.
    if (!turn.blocks.length && turn.reports.length < 2) continue;
    const anchor = turn.anchor;
    for (const report of turn.reports) foldedReports.add(report.id);
    const tools: ToolStep[] = [];
    const agents: { id: string; name: string; status: string }[] = [];
    const seen = new Set<string>();
    for (const block of turn.blocks) {
      const id = block.toolCallId!;
      if (seen.has(id)) continue;
      seen.add(id);
      const owner = owners.get(id);
      const unambiguous = owner?.count === 1;
      const live = unambiguous ? state.toolCalls.get(id) : undefined;
      const result = unambiguous ? state.toolResults[id] : undefined;
      const detailOutput = includeDetails && unambiguous ? detailResult(id, owner.message) : undefined;
      const status =
        live?.status ??
        (result ? (result.is_error ? "failed" : "completed") : undefined) ??
        (block.toolCallStatus === undefined ? undefined : durableStatus[block.toolCallStatus]) ??
        "unknown";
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
      tools.push({ id, name, status, ...labels, ...(detail ? { detail } : {}) });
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
    const { startMs, endMs } = turnWorkTimes(
      turn.partTimes,
      turn.eventTimes,
      turn.blocks.map((block) => block.completedAt),
    );
    const startedAt = startMs === null ? undefined : new Date(startMs).toISOString();
    const completedAt = endMs === null ? undefined : new Date(endMs).toISOString();
    byMessage.set(anchor, {
      id: anchor,
      tools,
      agents,
      ...(turn.reports.length ? { reports: turn.reports } : {}),
      ...(startedAt ? { startedAt } : {}),
      ...(completedAt ? { completedAt } : {}),
    });
  }
  return { byMessage, foldedReports };
}
