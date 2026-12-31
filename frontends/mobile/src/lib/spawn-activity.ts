import { getActivityDisplayText } from "@reliantlabs/app-core/thread-activity";
import type { ChatState } from "@reliantlabs/sdk/client";
import { ContentBlockType, ToolCallStatus } from "../gen/reliant/v1/chat_pb";
import type { TranscriptMessage } from "./transcript-rows";

export interface SpawnActivity {
  id?: string;
  name: string;
  status: string;
  activity?: string;
  startedAt?: string;
  completedAt?: string;
}

const terminal = new Set(["completed", "failed", "cancelled"]);
export function spawnIsLive(status: string): boolean {
  return [
    "running",
    "active",
    "started",
    "pending",
    "executing",
    "preparing",
    "requested",
    "writing_input",
  ].includes(status.toLowerCase());
}

/** Build indexes once per state, retaining only unambiguous same-chat associations. */
export function spawnProjection(
  state: Pick<
    ChatState,
    "chatId" | "messages" | "streaming" | "threads" | "toolCalls" | "workflowStatus"
  >,
) {
  const counts = new Map<string, number>();
  const saved = new Set(state.messages.map((m) => m.id));
  for (const message of [
    ...state.messages,
    ...Object.values(state.streaming).filter((m) => !saved.has(m.id)),
  ]) {
    for (const block of message.contentBlocks) {
      if (block.type === ContentBlockType.TOOL_CALL && block.toolCallId)
        counts.set(block.toolCallId, (counts.get(block.toolCallId) || 0) + 1);
    }
  }
  type Thread = ChatState["threads"][number];
  const children = new Map<string, Thread | null>();
  const calls = new Map<string, Thread | null>();
  const add = (map: Map<string, Thread | null>, key: string | undefined, thread: Thread) => {
    if (!key) return;
    const prior = map.get(key);
    map.set(key, prior === undefined || prior === thread ? thread : null);
  };
  for (const thread of state.threads) {
    if (thread.chat_id !== state.chatId || thread.origin !== "spawn") continue;
    add(children, thread.thread, thread);
    add(children, thread.workflow_id, thread);
    add(calls, thread.spawned_by_tool_call_id, thread);
  }
  return (message: TranscriptMessage): SpawnActivity | undefined => {
    if (!message.surfacedSpawn) return undefined;
    const block = message.contentBlocks[0];
    if (!block?.toolCallId) return undefined;
    const unambiguous = counts.get(block.toolCallId) === 1;
    const live = unambiguous ? state.toolCalls.get(block.toolCallId) : undefined;
    const childId = unambiguous ? block.childWorkflowId || live?.childWorkflowId : undefined;
    const thread = unambiguous
      ? childId
        ? children.get(childId)
        : calls.get(block.toolCallId)
      : undefined;
    const workflow = thread ? state.workflowStatus[thread.workflow_id || thread.thread] : undefined;
    let title: string | undefined;
    if (!block.bodyElided && block.input) {
      try {
        const input: unknown = JSON.parse(block.input);
        if (input && typeof input === "object") {
          const fields = input as { title?: unknown; preset?: unknown };
          const candidate = fields.title || fields.preset;
          if (typeof candidate === "string" && candidate.trim()) title = candidate.trim();
        }
      } catch {
        /* Partial streamed input is not yet a name. */
      }
    }
    const durable =
      block.toolCallStatus === ToolCallStatus.FAILED
        ? "failed"
        : block.toolCallStatus === ToolCallStatus.CANCELLED
          ? "cancelled"
          : block.toolCallStatus === ToolCallStatus.COMPLETED
            ? "completed"
            : block.toolCallStatus === ToolCallStatus.EXECUTING
              ? "executing"
              : "pending";
    const workflowStatus = workflow?.status;
    const status =
      workflowStatus && (terminal.has(workflowStatus) || workflowStatus === "paused")
        ? workflowStatus
        : thread?.status || workflowStatus || live?.status || durable;
    return {
      name:
        title ||
        thread?.thread_title ||
        thread?.title ||
        thread?.agent_name ||
        thread?.workflow_name ||
        "Sub-agent",
      status,
      startedAt: thread?.created_at || block.startedAt || undefined,
      completedAt:
        workflowStatus && terminal.has(workflowStatus)
          ? workflow?.timestamp
          : thread?.completed_at || block.completedAt || undefined,
    };
  };
}

/** Live spawned children outlast an idle parent; paused and terminal workflow events win. */
export function activeSpawns(
  state: Pick<ChatState, "chatId" | "threads" | "workflowStatus">,
): SpawnActivity[] {
  return state.threads
    .filter((thread) => {
      if (
        thread.chat_id !== state.chatId ||
        thread.origin !== "spawn" ||
        !thread.thread ||
        !["running", "active"].includes(thread.status)
      )
        return false;
      const workflow = state.workflowStatus[thread.workflow_id || thread.thread];
      return !workflow || (!terminal.has(workflow.status) && workflow.status !== "paused");
    })
    .map((thread) => ({
      id: thread.thread,
      name:
        thread.thread_title ||
        thread.title ||
        thread.agent_name ||
        thread.workflow_name ||
        "Sub-agent",
      status: thread.status,
      activity: getActivityDisplayText(thread.current_activity ?? null) ?? "Running",
      startedAt: thread.created_at,
    }));
}
