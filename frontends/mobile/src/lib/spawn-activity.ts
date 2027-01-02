import { getActivityDisplayText } from "@reliantlabs/app-core/thread-activity";
import type { ChatState } from "@reliantlabs/sdk/client";
import { ToolCallStatus } from "../gen/reliant/v1/chat_pb";
import type { TranscriptMessage } from "./transcript-rows";
import { heldMessages, toolCallOwners } from "./turn-work";

export interface SpawnActivity {
  /** The agent's thread. Absent until the agent exists. */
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

const statusLabels: Record<string, string> = {
  pending: "Starting",
  preparing: "Starting",
  writing_input: "Starting",
  requested: "Starting",
  completed: "Completed",
  cancelled: "Cancelled",
  denied: "Denied",
  paused: "Paused",
};

/** What state an agent is in, in the words web uses. */
export function spawnLabel({ id, status }: Pick<SpawnActivity, "id" | "status">): string {
  const key = status.toLowerCase();
  // An agent that failed can be resumed; a call that never became one can't.
  if (key === "failed") return id ? "Stopped on an error" : "Failed";
  return statusLabels[key] ?? (spawnIsLive(key) ? "Running" : "Status unavailable");
}

/** Pausing a chat parks every agent in it, which their own threads don't say. */
export function withRunPaused<T extends SpawnActivity>(spawn: T, paused: boolean): T {
  return paused && spawnIsLive(spawn.status)
    ? { ...spawn, status: "paused", activity: undefined }
    : spawn;
}

/** Build indexes once per state, retaining only unambiguous same-chat associations. */
export function spawnProjection(
  state: Pick<
    ChatState,
    "chatId" | "messages" | "streaming" | "threads" | "toolCalls" | "workflowStatus"
  >,
  /** Name an agent from its call's arguments, which only the chat's owner may read. */
  readInput = true,
) {
  const owners = toolCallOwners(heldMessages(state));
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
    const unambiguous = owners.get(block.toolCallId)?.count === 1;
    const live = unambiguous ? state.toolCalls.get(block.toolCallId) : undefined;
    const childId = unambiguous ? block.childWorkflowId || live?.childWorkflowId : undefined;
    const thread = unambiguous
      ? childId
        ? children.get(childId)
        : calls.get(block.toolCallId)
      : undefined;
    const workflow = thread ? state.workflowStatus[thread.workflow_id || thread.thread] : undefined;
    let title: string | undefined;
    let resumed: string | undefined;
    if (block.input) {
      try {
        const input: unknown = JSON.parse(block.input);
        if (input && typeof input === "object") {
          const fields = input as { title?: unknown; preset?: unknown; agent_id?: unknown };
          const candidate = fields.title || fields.preset;
          if (readInput && !block.bodyElided && typeof candidate === "string" && candidate.trim())
            title = candidate.trim();
          if (typeof fields.agent_id === "string") resumed = fields.agent_id;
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
      // A new agent's thread is named for its first run. A later run keeps the
      // thread it resumed, which the call names.
      id: thread?.thread || (unambiguous && childId ? resumed || childId : undefined),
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

type SpawnState = Pick<ChatState, "chatId" | "threads" | "workflowStatus">;

/** Every agent started in the chat, nested ones included, in the order they started. */
export function chatSpawns(
  state: SpawnState,
  runPaused = false,
): (SpawnActivity & { id: string })[] {
  return state.threads
    .filter(
      (thread) => thread.chat_id === state.chatId && thread.origin === "spawn" && !!thread.thread,
    )
    .map((thread) => {
      const workflow = state.workflowStatus[thread.workflow_id || thread.thread];
      const ended = !!workflow && terminal.has(workflow.status);
      return withRunPaused(
        {
          id: thread.thread,
          name:
            thread.thread_title ||
            thread.title ||
            thread.agent_name ||
            thread.workflow_name ||
            "Sub-agent",
          status:
            workflow && (ended || workflow.status === "paused") ? workflow.status : thread.status,
          activity: getActivityDisplayText(thread.current_activity ?? null) ?? "Running",
          startedAt: thread.created_at,
          completedAt: ended ? workflow.timestamp : thread.completed_at,
        },
        runPaused,
      );
    });
}

export const isWorking = ({ status }: SpawnActivity) => status === "running" || status === "active";

/** Live spawned children outlast an idle parent; paused and terminal workflow events win. */
export const activeSpawns = (state: SpawnState, runPaused = false) =>
  chatSpawns(state, runPaused).filter(isWorking);
