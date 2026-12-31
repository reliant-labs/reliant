import type { ChatState } from "@reliantlabs/sdk/client";

import { ContentBlockType, MessageRole, ToolCallStatus } from "../gen/reliant/v1/chat_pb";
import { activityStepLabel } from "./activity-step-label";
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
    openedAt?: string;
    blocks: Block[];
    reports: { id: string; text: string; afterTools: number }[];
  };
  const turns = new Map<string, Turn>();
  const completed: Turn[] = [];
  const finish = (key: string) => {
    const previous = turns.get(key);
    if (previous) completed.push(previous);
    turns.delete(key);
  };
  for (const message of messages) {
    const key = threadKey(message);
    const kind = transcriptKind(message);
    if (message.role === MessageRole.TOOL) continue;
    if ("surfacedSpawn" in message && message.surfacedSpawn) {
      finish(key);
      continue;
    }
    if (isRoutineAgentMail(message)) {
      const report = message.contentBlocks
        .filter(({ type }) => type === ContentBlockType.TEXT)
        .map(({ content }) => content ?? "")
        .join("\n\n")
        .trim();
      if (report) {
        const turn = turns.get(key) ?? {
          anchor: message.id,
          openedAt: message.createdAt,
          blocks: [],
          reports: [],
        };
        turn.reports.push({ id: message.id, text: report, afterTools: turn.blocks.length });
        turns.set(key, turn);
        continue;
      }
    }
    // Web removes hidden messages before grouping, so they cannot split work.
    if (kind === "hidden") continue;
    if (message.role !== MessageRole.ASSISTANT || kind !== "message") {
      finish(key);
      continue;
    }
    const visible =
      message.contentBlocks.some((b) => b.type === ContentBlockType.TEXT && !!b.content?.trim()) ||
      message.attachments.length > 0;
    const calls = message.contentBlocks.filter(
      (b) => b.type === ContentBlockType.TOOL_CALL && !!b.toolCallId,
    );
    if (visible) finish(key);
    if (calls.length) {
      const turn = turns.get(key) ?? {
        anchor: message.id,
        openedAt: message.createdAt,
        blocks: [],
        reports: [],
      };
      turn.blocks.push(...calls);
      turns.set(key, turn);
    }
    if (visible) finish(key);
  }
  completed.push(...turns.values());
  // The SDK's result index is chat-wide, including messages outside this
  // presentation. Never resolve a reused call ID through that global index.
  const owners = new Map<string, number>();
  const saved = new Set(state.messages.map(({ id }) => id));
  for (const message of [
    ...state.messages,
    ...Object.values(state.streaming).filter(({ id }) => !saved.has(id)),
  ]) {
    for (const block of message.contentBlocks) {
      if (block.type === ContentBlockType.TOOL_CALL && block.toolCallId) {
        owners.set(block.toolCallId, (owners.get(block.toolCallId) ?? 0) + 1);
      }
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
      const unambiguous = owners.get(id) === 1;
      const live = unambiguous ? state.toolCalls.get(id) : undefined;
      const result = unambiguous ? state.toolResults[id] : undefined;
      const status =
        live?.status ??
        (result ? (result.is_error ? "failed" : "completed") : undefined) ??
        (block.toolCallStatus === undefined ? undefined : durableStatus[block.toolCallStatus]) ??
        "unknown";
      const detail =
        includeDetails && unambiguous && (block.id || block.input || result)
          ? {
              inputBlockId: block.id || undefined,
              resultBlockId: result?.block_id,
              input: block.bodyElided ? undefined : block.input,
              output: result?.elided ? undefined : result?.content,
              inputElided: block.bodyElided,
              outputElided: result?.elided,
              outputTruncated: result?.truncated,
            }
          : undefined;
      const name = block.toolName || live?.toolName || "Tool";
      const label = includeDetails ? activityStepLabel(name, block.input) : undefined;
      tools.push({ id, name, status, ...(label ? { label } : {}), ...(detail ? { detail } : {}) });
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
    const starts = turn.blocks
      .map((block) => block.startedAt)
      .filter((s): s is string => !!s && Number.isFinite(Date.parse(s)));
    const ends = turn.blocks
      .map((block) => block.completedAt)
      .filter((s): s is string => !!s && Number.isFinite(Date.parse(s)));
    // A partial set of completion times cannot represent the whole activity.
    const startedAt =
      starts.length === turn.blocks.length
        ? starts.sort((a, b) => Date.parse(a) - Date.parse(b))[0]
        : turn.openedAt && Number.isFinite(Date.parse(turn.openedAt))
          ? turn.openedAt
          : undefined;
    const completedAt =
      ends.length === turn.blocks.length
        ? ends.sort((a, b) => Date.parse(b) - Date.parse(a))[0]
        : undefined;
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
