/** Platform-independent rules and formatting for a work fold. */
import { isSpawnTool } from "./spawn-tool";
import { toolBaseName } from "./tool-action";
import type { TranscriptPolicy } from "./transcript-policy";

/** Sender mail requiring attention remains a boundary rather than joining work.
 * `kind` is the AgentMessageKind protobuf wire value; unknown kinds retain the
 * existing forward-compatible behavior of folding like ordinary mail.
 */
export function isFoldableAgentMail(sender: { threadId: string; kind: number } | undefined, warning: boolean, hasAttachments: boolean): boolean {
  // CANCELLED = 3, FAILED = 4, WAIT_RESULT = 7 (chat.proto).
  return !!sender?.threadId && !warning && !hasAttachments && ![3, 4, 7].includes(sender.kind);
}

export type TurnWorkCountKey = "read" | "searched" | "web" | "ran" | "edited" | "planned" | "spawned" | "other";
export type TurnWorkCounts = Record<TurnWorkCountKey, number>;

export type ToolGroup = "fileView" | "fileWrite" | "searchRead" | "execution" | "planning" | "mcp" | "agent";

const TOOL_GROUPS: ReadonlyArray<readonly [ToolGroup, readonly string[]]> = [
  ["fileView", ["view", "read", "read_files"]],
  ["fileWrite", ["write", "edit", "patch", "find_replace", "move_code"]],
  ["searchRead", ["grep", "glob", "ls", "find_files", "websearch", "fetch", "diagnostics"]],
  ["execution", ["shell", "shell_list", "shell_output", "shell_wait", "wait_for_machine", "shell_kill", "run_command", "worktree"]],
  ["planning", ["create_plan", "update_plan", "get_plan", "update_task", "add_task", "list_tasks"]],
];

/** The kind of work a tool does, by name; null for one no rule knows. */
export function toolGroup(toolName: string): ToolGroup | null {
  const name = toolName.toLowerCase();
  // MCP tools: 'server/tool' or 'mcp__server__tool'.
  if (toolName.includes("/") || name.startsWith("mcp_")) return "mcp";
  if (name === "agent" || name.includes("spawn") || name.includes("subagent") || name.includes("sub_agent")) return "agent";
  return TOOL_GROUPS.find(([, names]) => names.includes(name))?.[0] ?? null;
}

const COUNT_KEYS: Partial<Record<ToolGroup, TurnWorkCountKey>> = {
  fileView: "read",
  searchRead: "searched",
  execution: "ran",
  fileWrite: "edited",
  planning: "planned",
  agent: "spawned",
};

/** Which of a fold's counts a call adds to. */
export function toolCountKey(toolName: string): TurnWorkCountKey {
  const base = toolBaseName(toolName).toLowerCase();
  if (base === "websearch" || base === "fetch") return "web";
  const group = toolGroup(toolName);
  return (group && COUNT_KEYS[group]) || "other";
}

export type ToolStepState = "running" | "done" | "failed" | "stopped";

/**
 * Where one call stands. A dispatched spawn's result only says it was started,
 * so its status (its child's) decides; any other call with a result is done.
 * `unknown` is a status the client cannot tell: neither running nor failed.
 */
export function toolStepState({ name, status, result, dispatched = false }: {
  name: string;
  status?: string;
  result?: { is_error?: boolean };
  /** A spawn call whose child run exists. */
  dispatched?: boolean;
}): ToolStepState {
  if (status === "failed" || (!isSpawnTool(name) && result?.is_error)) return "failed";
  if (status === "completed" || (result && !dispatched)) return "done";
  if (status === "cancelled" || status === "denied" || status === "unknown") return "stopped";
  return "running";
}

/** A fold's counts and the step its live line names. */
export function summarizeSteps(
  steps: ReadonlyArray<{ name: string; state: ToolStepState }>,
  { policy, childRunsRunning = 0 }: { policy: Pick<TranscriptPolicy, "childRunsInHeadline">; childRunsRunning?: number },
) {
  const counts: TurnWorkCounts = { read: 0, searched: 0, web: 0, ran: 0, edited: 0, planned: 0, spawned: 0, other: 0 };
  let running = 0;
  let failed = 0;
  let spawnCallsRunning = 0;
  let latestRunning: number | undefined;
  steps.forEach(({ name, state }, index) => {
    counts[toolCountKey(name)] += 1;
    if (state === "failed") failed += 1;
    if (state !== "running") return;
    running += 1;
    latestRunning = index;
    if (isSpawnTool(name)) spawnCallsRunning += 1;
  });
  return {
    total: steps.length,
    running,
    failed,
    spawnsRunning: policy.childRunsInHeadline ? childRunsRunning : spawnCallsRunning,
    counts,
    // Between calls (the model is thinking) the latest finished step stands
    // in, so the live line never blanks out between steps.
    current: latestRunning === undefined
      ? steps.length > 0 ? { index: steps.length - 1, phase: "done" as const } : undefined
      : { index: latestRunning, phase: "live" as const },
  };
}

function parseTime(value: string | undefined): number | null {
  if (!value) return null;
  const ms = Date.parse(value);
  return Number.isNaN(ms) ? null : ms;
}

export function turnWorkTimes(parts: readonly (string | undefined)[], events: readonly (string | undefined)[], completions: readonly (string | undefined)[]) {
  const partStart = parseTime(parts[0]);
  const eventStart = parseTime(events[0]);
  const startMs = partStart === null ? eventStart : eventStart === null ? partStart : Math.min(partStart, eventStart);
  let endMs: number | null = null;
  for (let i = 0; i < completions.length + events.length; i++) {
    const time = parseTime(i < completions.length ? completions[i] : events[i - completions.length]);
    if (time !== null && (endMs === null || time > endMs)) endMs = time;
  }
  return { startMs, endMs: endMs ?? parseTime(parts[parts.length - 1]) };
}

export function turnWorkElapsed(startMs: number | null, endMs: number | null, live: boolean, now: number): number | null {
  return startMs === null ? null : live ? Math.max(0, now - startMs) : endMs !== null && endMs >= startMs ? endMs - startMs : null;
}

export function formatTurnWorkElapsed(ms: number | null): string | null {
  if (ms === null || !Number.isFinite(ms)) return null;
  const seconds = Math.floor(Math.max(0, ms) / 1000);
  const minutes = Math.floor(seconds / 60);
  const remainder = String(seconds % 60).padStart(2, "0");
  return minutes < 60 ? `${minutes}:${remainder}` : `${Math.floor(minutes / 60)}:${String(minutes % 60).padStart(2, "0")}:${remainder}`;
}

function plural(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`;
}

const phrases: ReadonlyArray<[TurnWorkCountKey, (n: number) => string]> = [
  ["read", (n) => `${plural(n, "file", "files")} read`],
  ["searched", (n) => plural(n, "search", "searches")],
  ["web", (n) => plural(n, "web lookup", "web lookups")],
  ["ran", (n) => plural(n, "command", "commands")],
  ["edited", (n) => `${plural(n, "file", "files")} edited`],
  ["planned", (n) => plural(n, "plan update", "plan updates")],
  ["spawned", (n) => plural(n, "sub-agent action", "sub-agent actions")],
  ["other", (n) => plural(n, "other tool", "other tools")],
];

export function formatTurnWorkHeadline(summary: { spawnsRunning: number; current?: string }, opts: { live: boolean; elapsedMs?: number | null }): string {
  if (!opts.live) return "Activity";
  if (summary.spawnsRunning > 0) return `Coordinating ${plural(summary.spawnsRunning, "agent", "agents")}`;
  return summary.current || "Thinking";
}

export function formatTurnWorkCounts(summary: { counts: TurnWorkCounts }, opts: { messages?: number } = {}): string {
  const parts: string[] = [];
  phrases.forEach((entry) => {
    const n = summary.counts[entry[0]];
    if (n > 0) parts.push(entry[1](n));
  });
  const messages = opts.messages ?? 0;
  if (messages > 0) parts.push(plural(messages, "agent message", "agent messages"));
  return parts.join(" · ");
}
