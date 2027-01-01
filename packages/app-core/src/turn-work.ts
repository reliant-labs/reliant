/** Platform-independent rules and formatting for a work fold. */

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
