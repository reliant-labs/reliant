// Copyright (c) 2026 Reliant Labs

/**
 * What Tests › Cost computes from GetTestCost's answer, free of React: the
 * URL's window and gate, the figures' words, what each row caught, and the
 * command a costly row that caught nothing is acted on with.
 *
 * The rules it keeps:
 *
 *   - a CPU figure and a wall figure are never added or compared: each row
 *     says which one its share is in (`costBasis`);
 *   - a failure that was a flake or a host failure is not a catch, and a
 *     PR-check failure is counted apart, because a PR that changed behaviour
 *     and updated the test looks the same as a catch until control-plane#5219;
 *   - a figure the server did not send is a dash, never a zero.
 */

import { formatAgo, formatDuration } from "../Observability/format";
import type { CostBasis, CostEvent, CostStat, LaneCost, TestCost } from "@/services/controlPlane/tests/types";

import { shellArg } from "./flakyModel";

/** The windows the page offers, in days; 30 is the default (an unset `?window=`). */
export const COST_WINDOWS = [7, 30, 90] as const;
export type CostWindow = (typeof COST_WINDOWS)[number];
export const DEFAULT_COST_WINDOW: CostWindow = 30;
/** As the URL holds them: "7d", "30d", "90d". */
export const COST_WINDOW_PARAMS = ["7d", "30d", "90d"] as const;
export type CostWindowParam = (typeof COST_WINDOW_PARAMS)[number];

/** The gate kinds the Gate filter offers; unset is every gate. */
export const COST_EVENTS = ["main", "release", "pr"] as const satisfies readonly CostEvent[];
export const COST_EVENT_LABEL: Record<CostEvent, string> = { main: "Main", release: "Release", pr: "PR check" };

/** Tests › Cost's own search, as the URL holds it. Each is optional; absent is the default. */
export interface CostSearch {
  /** The window; unset is 30 days. */
  window?: CostWindowParam;
  /** One gate kind; unset is every gate. */
  event?: CostEvent;
}

export const COST_SEARCH_KEYS = ["window", "event"] as const satisfies readonly (keyof CostSearch)[];

/** The CostSearch keys of a raw search object; a value that does not fit is absent. */
export function pickCostSearch(raw: Record<string, unknown>): CostSearch {
  const out: CostSearch = {};
  if ((COST_WINDOW_PARAMS as readonly unknown[]).includes(raw.window)) out.window = raw.window as CostWindowParam;
  if ((COST_EVENTS as readonly unknown[]).includes(raw.event)) out.event = raw.event as CostEvent;
  return out;
}

/** The window's days. */
export function costWindowDays(search: CostSearch): CostWindow {
  return search.window ? (Number(search.window.slice(0, -1)) as CostWindow) : DEFAULT_COST_WINDOW;
}

/** "7d" for 7: the URL's form, and forge's `--since`. */
export const windowParam = (days: CostWindow): CostWindowParam => `${days}d` as CostWindowParam;

/** A span of CI time a reader can say aloud: "850ms", "4m 12s", "3h 05m", "412h". */
export function formatSpan(ms: number): string {
  if (!Number.isFinite(ms)) return "—";
  if (ms < 3_600_000) return formatDuration(ms);
  const hours = Math.floor(ms / 3_600_000);
  const minutes = Math.round((ms % 3_600_000) / 60_000);
  if (hours >= 100) return `${Math.round(ms / 3_600_000).toLocaleString()}h`;
  return minutes === 60 ? `${hours + 1}h` : `${hours}h ${String(minutes).padStart(2, "0")}m`;
}

/** A share of the window's cost, 0–1: "42%", "3.1%", "<0.1%". */
export function formatShare(share: number): string {
  if (!Number.isFinite(share) || share <= 0) return "0%";
  const pct = share * 100;
  if (pct < 0.1) return "<0.1%";
  if (pct < 10) return `${pct.toFixed(1)}%`;
  return `${Math.round(pct)}%`;
}

/** Runs per day, one decimal under 10: "0.4", "12". */
export function formatPerDay(perDay: number): string {
  if (!Number.isFinite(perDay) || perDay <= 0) return "0";
  return perDay < 10 ? (Math.round(perDay * 10) / 10).toString() : Math.round(perDay).toLocaleString();
}

/** What a cost basis is called beside a figure. */
export const BASIS_WORD: Record<CostBasis, string> = { cpu: "cpu", wall: "wall" };

export const BASIS_MEANS: Record<CostBasis, string> = {
  cpu: "Ranked by CPU time: the runs carried it (captured by a forge that records it).",
  wall: "Ranked by wall time: none of its runs carried CPU time.",
};

/** The gate kind a lane's runs were uploaded with, in words; "" is a run uploaded with no `--event`. */
export function gateWords(event: string): string {
  switch (event) {
    case "main":
      return "main";
    case "release":
      return "release";
    case "pr":
      return "PR check";
    case "local":
      return "local";
    case "":
      return "unmarked";
    default:
      return event;
  }
}

/** The exact words for a catch: a red run outside a PR check that was not a flake or a host failure. */
export const REAL_FAILURE_WORDS = "failed outside a PR check, not as a flake";

/** Why a PR-check failure is counted apart. */
export const PR_FAILURE_MEANS =
  "Failed in a PR check, not as a flake. A PR check can't yet tell a catch from a PR that changed behaviour and updated the test (control-plane#5219), so these are counted apart.";

/** One line of what a row caught, worded for a reader. */
export interface ValueLine {
  key: "real" | "pr" | "flaky" | "last" | "none";
  count?: number;
  words: string;
  title?: string;
}

const plural = (n: number, one: string, many: string) => `${n.toLocaleString()} ${n === 1 ? one : many}`;

function lastWords(lastMs: number | null, now: number): ValueLine | null {
  return lastMs === null ? null : { key: "last", words: `last real failure ${formatAgo(lastMs, now)}` };
}

/** What a lane caught over the window: its real failures, its PR-check failures, its flakes, and the last real failure. */
export function laneValue(lane: LaneCost, windowDays: number, now: number): ValueLine[] {
  const lines: ValueLine[] = [];
  if (lane.realFailedRuns > 0) lines.push({ key: "real", count: lane.realFailedRuns, words: REAL_FAILURE_WORDS, title: lane.noTests ? "Red runs of a lane with no tests (its exit code), outside a PR check." : undefined });
  if (lane.prFailedRuns > 0) lines.push({ key: "pr", count: lane.prFailedRuns, words: lane.prFailedRuns === 1 ? "PR-check failure" : "PR-check failures", title: PR_FAILURE_MEANS });
  if (lane.flakyRuns > 0) lines.push({ key: "flaky", count: lane.flakyRuns, words: lane.flakyRuns === 1 ? "flaky run" : "flaky runs", title: "Red runs judged a flake, a host failure or a correlated infrastructure failure: not a catch." });
  const last = lastWords(lane.lastRealFailureMs, now);
  if (last) lines.push(last);
  if (lines.length === 0) lines.push({ key: "none", words: `never failed in ${windowDays} days` });
  return lines;
}

/** What a test caught over the window, as laneValue words a lane's. Its flake state is drawn beside it. */
export function testValue(test: TestCost, windowDays: number, now: number): ValueLine[] {
  const lines: ValueLine[] = [];
  if (test.realFailures > 0) lines.push({ key: "real", count: test.realFailures, words: REAL_FAILURE_WORDS });
  if (test.prFailures > 0) lines.push({ key: "pr", count: test.prFailures, words: test.prFailures === 1 ? "PR-check failure" : "PR-check failures", title: PR_FAILURE_MEANS });
  const flakes = test.failures - test.realFailures - test.prFailures;
  if (flakes > 0) lines.push({ key: "flaky", count: flakes, words: flakes === 1 ? "flaky failure" : "flaky failures", title: "Failures judged a flake, a host failure or a correlated infrastructure failure: not a catch." });
  const last = lastWords(test.lastRealFailureMs, now);
  if (last) lines.push(last);
  if (lines.length === 0) lines.push({ key: "none", words: `never failed in ${windowDays} days` });
  return lines;
}

/** A lane's name as a row shows it: "unit", or "shop · unit" in a list across projects. */
export function laneName(lane: Pick<LaneCost, "project" | "lane">, withProject: boolean): string {
  return withProject && lane.project ? `${lane.project} · ${lane.lane}` : lane.lane || "unnamed lane";
}

/** A stat's median and total, or null when there is none. */
export function statWords(stat: CostStat | null): { median: string; total: string } | null {
  return stat ? { median: formatSpan(stat.medianMs), total: formatSpan(stat.totalMs) } : null;
}

/** "cpu in 12 of 40 runs": how much of a lane its CPU figures cover. */
export function cpuCoverageWords(lane: Pick<LaneCost, "cpuRuns" | "runs">): string {
  return lane.cpuRuns >= lane.runs ? `cpu in every run` : `cpu in ${lane.cpuRuns.toLocaleString()} of ${plural(lane.runs, "run", "runs")}`;
}

// ── The action a candidate is offered ────────────────────────────────────────

/** A costly row that caught nothing: what to do about it, and the command that starts it. */
export interface CandidateAction {
  hint: string;
  command: string | null;
}

/**
 * A test that cost the most and caught nothing: delete it if it guards
 * nothing a cheaper test does not (as a flaky test is deleted), or quarantine
 * it while that is decided (`forge test quarantine add`, which the project's
 * lanes then skip).
 */
export function testAction(test: Pick<TestCost, "test">, windowDays: number): CandidateAction {
  const reason = `costly; caught nothing in ${windowDays}d (Tests › Cost)`;
  return {
    hint: "Delete it if a cheaper test guards the same behaviour, as a flaky test is deleted. Or quarantine it while you decide:",
    command: `reliant forge test quarantine add ${shellArg(test.test.id)} --reason ${shellArg(reason)}`,
  };
}

/**
 * A lane that cost the most and caught nothing: review what it runs, or move
 * it to the nightly lane. A test lane's review starts from its slowest tests
 * over the same window; a lane with no tests (lint, build) has none to list.
 */
export function laneAction(lane: Pick<LaneCost, "lane" | "event" | "noTests">, windowDays: number): CandidateAction {
  if (lane.noTests) {
    return { hint: "It runs no tests (a lint, build or generate step). Review whether every gate needs it, or move it to the nightly lane.", command: null };
  }
  const event = (COST_EVENTS as readonly string[]).includes(lane.event) ? ` --event ${lane.event}` : "";
  return {
    hint: "Review its slowest tests, or move it to the nightly lane:",
    command: `reliant forge test report --slow --lane ${shellArg(lane.lane)}${event} --since ${windowDays}d`,
  };
}
