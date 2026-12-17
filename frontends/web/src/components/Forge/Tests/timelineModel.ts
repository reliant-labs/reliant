// Copyright (c) 2026 Reliant Labs

/**
 * One commit's runs on a shared time axis, free of React: what Tests › Runs'
 * timeline card (TestsTimeline.tsx) draws when the list is filtered to a
 * commit. It answers "the longest lane took 15 minutes, so where did the
 * gate's 90 go?": which lanes ran when, side by side or one after another.
 *
 * GROUPS. A commit can be gated more than once (main's gate, then the
 * release gate; a re-run), and each gate is its own timeline, never one axis
 * stretched across both. Runs are grouped by commit, event and host, then
 * split into sessions: sorted by start, a run joins the session before it
 * when it starts no later than SESSION_GAP_MS after everything in that
 * session so far has finished, else it opens a new one. So lanes that wait
 * for each other (lint after the race lanes) stay one gate, and a re-run an
 * hour later is a second one. Two gates of one commit, event and host that
 * overlap in time merge: there is nothing on a run that tells them apart.
 *
 * A run with no start time cannot be placed: it is counted, not drawn. A run
 * with no finish time is still running, drawn up to `now`.
 *
 * THE ENVELOPE. A lane named `gate` (no tests, wall only) is the gate
 * command itself, around every other lane: it is drawn, but it is neither
 * added to the lanes' sum (it would count every lane twice) nor the end of
 * the critical path (it always finishes last).
 */

import type { TestRun } from "@/services/controlPlane/tests/types";

import { formatDuration } from "../Observability/format";

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;

/** Lanes that wrap the others: drawn, never summed, never the critical path. */
export const ENVELOPE_LANES: ReadonlySet<string> = new Set(["gate"]);

/** How long after a session's last finish a run may start and still belong to it. */
export const SESSION_GAP_MS = 5 * MINUTE;

/** How a bar reads: its outcome, or that it has not finished. */
export type TimelineState = "passed" | "failed" | "running" | "undetermined";

export interface TimelineRow {
  run: TestRun;
  /** The lane, with "#n" when the lane ran more than once in the group: "cli-race #2". */
  label: string;
  startMs: number;
  /** When it finished, or `now` while it is running. */
  endMs: number;
  wallMs: number;
  state: TimelineState;
  /** CPU time (user + system); null when the run carried none. */
  cpuMs: number | null;
  /** Cores used on average over its wall time; null without CPU or wall time. */
  cores: number | null;
  /** Where the bar starts and how wide it is, as fractions of the group's axis. */
  offset: number;
  width: number;
}

export interface TimelineTick {
  /** Fraction of the axis. */
  offset: number;
  /** Time since the group's first start: "+15m". */
  label: string;
}

export interface TimelineGroup {
  key: string;
  gitCommit: string;
  /** The gate the runs were uploaded under; "" when they named none. */
  event: string;
  host: string;
  startMs: number;
  endMs: number;
  /** First start to last finish: the gate's wall time. */
  spanMs: number;
  /** Every lane's wall time added up: what the span would be with nothing in parallel. */
  sumWallMs: number;
  /** The run that finished last: the end of the critical path. */
  lastRow: TimelineRow;
  /** Some lane has not finished yet. */
  running: boolean;
  rows: TimelineRow[];
  ticks: TimelineTick[];
}

export interface CommitTimeline {
  /** Newest gate first. */
  groups: TimelineGroup[];
  /** Runs with no start time: they cannot be placed on an axis. */
  undated: TestRun[];
}

function stateOf(run: TestRun, running: boolean): TimelineState {
  if (running) return "running";
  if (run.ingestState !== "ingested") return "undetermined";
  return run.outcome === "passed" ? "passed" : run.outcome === "failed" ? "failed" : "undetermined";
}

const TICK_STEPS_MIN = [1, 2, 5, 10, 15, 30, 60, 120, 240];

/** Time since a gate's first start, to the minute: "+0m", "+15m", "+1h", "+1h 30m". */
export function formatOffset(ms: number): string {
  const minutes = Math.round(ms / MINUTE);
  if (minutes < 60) return `+${minutes}m`;
  const hours = Math.floor(minutes / 60);
  const rest = minutes % 60;
  return rest ? `+${hours}h ${rest}m` : `+${hours}h`;
}

/** Ticks at a round step, at most 8 of them after the origin. */
export function axisTicks(spanMs: number): TimelineTick[] {
  if (spanMs <= 0) return [{ offset: 0, label: "+0m" }];
  const step = (TICK_STEPS_MIN.find((minutes) => spanMs / (minutes * MINUTE) <= 8) ?? TICK_STEPS_MIN[TICK_STEPS_MIN.length - 1]!) * MINUTE;
  const ticks: TimelineTick[] = [];
  for (let at = 0; at <= spanMs; at += step) ticks.push({ offset: at / spanMs, label: formatOffset(at) });
  return ticks;
}

interface Placed {
  run: TestRun;
  startMs: number;
  endMs: number;
  running: boolean;
}

function groupOf(key: string, placed: Placed[]): TimelineGroup {
  const startMs = Math.min(...placed.map((p) => p.startMs));
  const endMs = Math.max(...placed.map((p) => p.endMs));
  const spanMs = endMs - startMs;
  const seen = new Map<string, number>();
  const repeated = new Set(placed.map((p) => p.run.lane).filter((lane, i, lanes) => lanes.indexOf(lane) !== i));
  const rows = placed.map(({ run, startMs: start, endMs: end, running }): TimelineRow => {
    const lane = run.lane || "unnamed lane";
    const nth = (seen.get(lane) ?? 0) + 1;
    seen.set(lane, nth);
    const wallMs = end - start;
    const cpuMs = run.resources ? run.resources.cpuUserMs + run.resources.cpuSystemMs : null;
    return {
      run,
      label: repeated.has(run.lane) ? `${lane} #${nth}` : lane,
      startMs: start,
      endMs: end,
      wallMs,
      state: stateOf(run, running),
      cpuMs,
      cores: cpuMs !== null && wallMs > 0 ? cpuMs / wallMs : null,
      offset: spanMs > 0 ? (start - startMs) / spanMs : 0,
      width: spanMs > 0 ? wallMs / spanMs : 1,
    };
  });
  const lanes = rows.filter((row) => !ENVELOPE_LANES.has(row.run.lane));
  const counted = lanes.length > 0 ? lanes : rows;
  // The last to finish ends the critical path; on a tie, the one that started last (it waited longest).
  const lastRow = counted.reduce((last, row) => (row.endMs > last.endMs || (row.endMs === last.endMs && row.startMs > last.startMs) ? row : last));
  const first = placed[0]!.run;
  return {
    key,
    gitCommit: first.gitCommit,
    event: first.event,
    host: first.host,
    startMs,
    endMs,
    spanMs,
    sumWallMs: counted.reduce((sum, row) => sum + row.wallMs, 0),
    lastRow,
    running: rows.some((row) => row.state === "running"),
    rows,
    ticks: axisTicks(spanMs),
  };
}

/** `runs` (any order, typically one commit's) as gates on time axes. */
export function commitTimeline(runs: readonly TestRun[], now: number, gapMs = SESSION_GAP_MS): CommitTimeline {
  const undated: TestRun[] = [];
  const byKey = new Map<string, Placed[]>();
  for (const run of runs) {
    if (run.startedMs === null) {
      undated.push(run);
      continue;
    }
    const running = run.finishedMs === null;
    // A finish before the start is a bad clock: a zero-length bar, not a negative one.
    const endMs = Math.max(run.startedMs, running ? now : run.finishedMs!);
    const key = [run.gitCommit, run.event, run.host].join("\u0000");
    const list = byKey.get(key) ?? [];
    list.push({ run, startMs: run.startedMs, endMs, running });
    byKey.set(key, list);
  }

  const groups: TimelineGroup[] = [];
  for (const [key, placed] of byKey) {
    const envelope = (p: Placed) => (ENVELOPE_LANES.has(p.run.lane) ? 0 : 1);
    placed.sort((a, b) => a.startMs - b.startMs || envelope(a) - envelope(b) || a.endMs - b.endMs || a.run.lane.localeCompare(b.run.lane));
    let session: Placed[] = [];
    let sessionEnd = -Infinity;
    let n = 0;
    for (const p of placed) {
      if (session.length > 0 && p.startMs > sessionEnd + gapMs) {
        groups.push(groupOf(`${key}\u0000${n++}`, session));
        session = [];
        sessionEnd = -Infinity;
      }
      session.push(p);
      sessionEnd = Math.max(sessionEnd, p.endMs);
    }
    if (session.length > 0) groups.push(groupOf(`${key}\u0000${n}`, session));
  }
  groups.sort((a, b) => b.startMs - a.startMs);
  return { groups, undated };
}

/** A wall time: formatDuration's words under an hour, "1h 6m" from one. */
export function formatWall(ms: number): string {
  if (ms < HOUR) return formatDuration(ms);
  const minutes = Math.round(ms / MINUTE);
  const rest = minutes % 60;
  return rest ? `${Math.floor(minutes / 60)}h ${rest}m` : `${minutes / 60}h`;
}

/** The gate's name in words, as a heading: "Main gate", "Release gate", "PR check", "Local run", or "Runs" when unmarked. */
export function eventWords(event: string): string {
  switch (event) {
    case "main":
      return "Main gate";
    case "release":
      return "Release gate";
    case "pr":
      return "PR check";
    case "local":
      return "Local run";
    case "":
      return "Runs";
    default:
      return `${event.charAt(0).toUpperCase()}${event.slice(1)} gate`;
  }
}
