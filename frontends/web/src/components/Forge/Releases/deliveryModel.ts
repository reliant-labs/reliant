// Copyright (c) 2026 Reliant Labs

/**
 * The pure rules of the Releases page's Delivery tab (DeliveryTab.tsx): what
 * its URL says, how a GetDeliveryTrend answer becomes four charts and a table,
 * and how one ListDeliveryChanges change reads as a timeline.
 *
 * The figures are the server's (control-plane's internal/dora): the console
 * buckets nothing, recomputes nothing, and never turns an unmeasured figure
 * into 0. A bucket with no deployments has no change failure rate, and a
 * bucket with no measured commit has no lead time: those points are gaps in
 * the line, not dips to zero.
 */

import type {
  DeliveryBucket,
  DeliveryChange,
  DeliveryChangeStage,
  DeliveryTrend,
  DeliveryTrendSeries,
  DoraPoint,
} from "@/services/controlPlane/observability/deliveryTypes";
import type { ChartSeries } from "../Observability/charts/UPlotChart";
import { CHART_PALETTE } from "../Observability/charts/chartPalette";
import { formatSpan } from "../Observability/deliveryScope";
import type { TimelineEntry } from "./releaseModel";

const DAY_MS = 86_400_000;

// ── The URL ─────────────────────────────────────────────────────────────────

/** The Releases page's tabs: the list (the default, no `tab` in the URL) and Delivery. */
export const RELEASES_TABS = ["releases", "delivery"] as const;
export type ReleasesTab = (typeof RELEASES_TABS)[number];
export const RELEASES_TAB_LABELS: Record<ReleasesTab, string> = { releases: "Releases", delivery: "Delivery" };

/** The windows the tab offers. The server measures at most 366 days. */
export const DELIVERY_RANGES = ["30d", "90d", "365d"] as const;
export type DeliveryRange = (typeof DELIVERY_RANGES)[number];
export const DELIVERY_RANGE_DAYS: Record<DeliveryRange, number> = { "30d": 30, "90d": 90, "365d": 365 };
export const DELIVERY_RANGE_LABELS: Record<DeliveryRange, string> = { "30d": "30 days", "90d": "90 days", "365d": "1 year" };

/** What the tab draws one series per. */
export const DELIVERY_GROUPINGS = ["environment", "workload"] as const;
export type DeliveryGrouping = (typeof DELIVERY_GROUPINGS)[number];
export const DELIVERY_GROUPING_LABELS: Record<DeliveryGrouping, string> = { environment: "Environment", workload: "Workload" };

/**
 * The failure window the tab asks for: 0, each environment's own (its declared
 * DORA policy's, 24 hours without one). A number here would override every
 * environment's window, so the console never sends one.
 */
export const DELIVERY_FAILURE_HOURS = 0;

/** The Delivery tab's search keys, beside the list's own. Absent keys are the defaults. */
export interface DeliverySearch {
  tab?: ReleasesTab;
  range?: DeliveryRange;
  bucket?: DeliveryBucket;
  by?: DeliveryGrouping;
}

export interface DeliveryQuery {
  range: DeliveryRange;
  days: number;
  bucket: DeliveryBucket;
  groupBy: DeliveryGrouping;
}

/**
 * The query the URL names. An unknown value reads as its default, so a link
 * from an older or newer console still opens the tab. The bucket defaults to
 * what the server would pick: a day up to 92 days, a week beyond.
 */
export function deliveryQueryOf(search: DeliverySearch): DeliveryQuery {
  const range = (DELIVERY_RANGES as readonly string[]).includes(search.range ?? "") ? search.range! : "30d";
  const days = DELIVERY_RANGE_DAYS[range];
  const bucket = search.bucket === "day" || search.bucket === "week" ? search.bucket : days <= 92 ? "day" : "week";
  const groupBy = (DELIVERY_GROUPINGS as readonly string[]).includes(search.by ?? "") ? search.by! : "environment";
  return { range, days, bucket, groupBy };
}

// ── The charts ──────────────────────────────────────────────────────────────

/** The four DORA figures, in the order the tab draws them. */
export const DELIVERY_METRICS = ["deployments", "lead-time", "change-failure", "restore"] as const;
export type DeliveryMetric = (typeof DELIVERY_METRICS)[number];

export const DELIVERY_METRIC_LABELS: Record<DeliveryMetric, string> = {
  deployments: "Deployments",
  "lead-time": "Lead time",
  "change-failure": "Change failure rate",
  restore: "Time to restore",
};

const METRIC_VALUE: Record<DeliveryMetric, (point: DoraPoint) => number | null> = {
  deployments: (p) => p.deployments,
  "lead-time": (p) => p.leadTimeMedianMs,
  "change-failure": (p) => p.changeFailureRate,
  restore: (p) => p.timeToRestoreMedianMs,
};

/** The UTC midnight a bucket's day starts at (the first bucket is clipped to the window, so its start is not one). */
function bucketAnchor(startMs: number, bucket: DeliveryBucket): number {
  const day = Math.floor(startMs / DAY_MS) * DAY_MS;
  if (bucket === "day") return day;
  // ISO weeks start on Monday: getUTCDay is 0 for Sunday.
  const sinceMonday = (new Date(day).getUTCDay() + 6) % 7;
  return day - sinceMonday * DAY_MS;
}

export interface DeliveryChart {
  metric: DeliveryMetric;
  /** Epoch seconds, each bucket's UTC midnight. */
  timestamps: number[];
  series: ChartSeries[];
  /** Whether any bucket of any series has a value: a chart of only gaps says so instead. */
  hasData: boolean;
}

/** The series in the order the tab lists them, each with a colour that stays its own across the four charts. */
export function orderedSeries(trend: DeliveryTrend, envOrder: readonly string[] = []): DeliveryTrendSeries[] {
  const rank = (s: DeliveryTrendSeries) => {
    const at = envOrder.indexOf(s.label);
    return at < 0 ? envOrder.length : at;
  };
  return [...trend.series].sort((a, b) =>
    trend.groupBy === "environment"
      ? rank(a) - rank(b) || a.label.localeCompare(b.label)
      : b.total.deployments - a.total.deployments || a.label.localeCompare(b.label)
  );
}

/** One chart per figure, one line (or, for deployments, one stacked bar) per series. */
export function deliveryCharts(trend: DeliveryTrend, series: readonly DeliveryTrendSeries[]): DeliveryChart[] {
  // Every series carries every bucket, in order; the first names the buckets.
  const buckets = series[0]?.points ?? [];
  const timestamps = buckets.map((p) => bucketAnchor(p.startMs, trend.bucket) / 1000);
  return DELIVERY_METRICS.map((metric) => {
    const lines: ChartSeries[] = series.map((s, index) => ({
      label: s.label || "All environments",
      values: s.points.map(METRIC_VALUE[metric]),
      color: CHART_PALETTE[index % CHART_PALETTE.length],
      dotted: index >= CHART_PALETTE.length,
    }));
    const hasData = lines.some((line) => line.values.some((v) => v !== null && (metric !== "deployments" || v > 0)));
    return { metric, timestamps, series: lines, hasData };
  });
}

// ── The table ───────────────────────────────────────────────────────────────

export interface DeliveryRow extends Record<string, unknown> {
  key: string;
  label: string;
  deployments: number;
  perDay: number;
  rollbacks: number;
  reapplies: number;
  failedChanges: number;
  changeFailureRate: number | null;
  leadTimeMedianMs: number | null;
  leadTimeMeasured: number;
  leadTimeUnknown: number;
  timeToRestoreMedianMs: number | null;
  failureDefinition: string;
}

/** One row per series, from its whole-window total: the per-environment or per-workload figures. */
export function deliveryRows(trend: DeliveryTrend, series: readonly DeliveryTrendSeries[]): DeliveryRow[] {
  const days = Math.max((trend.windowEndMs - trend.windowStartMs) / DAY_MS, 0);
  return series.map((s) => ({
    key: s.groupKey || "all",
    label: s.label || "All environments",
    deployments: s.total.deployments,
    perDay: days > 0 ? s.total.deployments / days : 0,
    rollbacks: s.total.rollbacks,
    reapplies: s.total.reapplies,
    failedChanges: s.total.failedChanges,
    changeFailureRate: s.total.changeFailureRate,
    leadTimeMedianMs: s.total.leadTimeMedianMs,
    leadTimeMeasured: s.total.leadTimeMeasured,
    leadTimeUnknown: s.total.leadTimeUnknown,
    timeToRestoreMedianMs: s.total.timeToRestoreMedianMs,
    failureDefinition: s.failureDefinition,
  }));
}

/** Whether the series were counted by more than one failed-change definition (environments declaring different DORA policies). */
export function mixedDefinitions(series: readonly DeliveryTrendSeries[]): boolean {
  return new Set(series.map((s) => s.failureDefinition).filter(Boolean)).size > 1;
}

// ── The value stream ────────────────────────────────────────────────────────

/**
 * Where a change is reviewed: its pull request (or its commit) on GitHub. Only
 * a github.com repository gets a link; any other host's URL shape is not known
 * here, so it is named without one.
 */
export function changeHref(change: Pick<DeliveryChange, "repository" | "prNumber" | "commits" | "kind">): string | null {
  const match = /^(?:https?:\/\/)?github\.com\/([^/\s]+\/[^/\s]+?)(?:\.git)?\/?$/.exec(change.repository.trim());
  if (!match) return null;
  const base = `https://github.com/${match[1]}`;
  if (change.kind === "pull_request" && change.prNumber > 0) return `${base}/pull/${change.prNumber}`;
  const sha = change.commits[0]?.sha;
  return sha ? `${base}/commit/${sha}` : null;
}

/** What a change is called in its row: "#1234", or the commit's short sha. */
export function changeRef(change: Pick<DeliveryChange, "kind" | "prNumber" | "commits">): string {
  if (change.kind === "pull_request" && change.prNumber > 0) return `#${change.prNumber}`;
  const sha = change.commits[0]?.sha ?? "";
  return sha ? sha.slice(0, 7) : "";
}

const iso = (ms: number | null) => (ms === null ? undefined : new Date(ms).toISOString());

/** The stages that can fail a change: bad news only when the environment's DORA policy counts them (countsAsFailure). */
const FAILURE_SIGNALS: ReadonlySet<DeliveryChangeStage["kind"]> = new Set(["regressed", "rolled_back", "alert_fired"]);

/** How a stage reads in the timeline: what happened, and whether it is good news. */
const STAGE_WORDS: Record<DeliveryChangeStage["kind"], { title: (env: string, stage: DeliveryChangeStage) => string; tone: TimelineEntry["tone"] }> = {
  committed: { title: () => "Committed", tone: "neutral" },
  release_cut: { title: () => "Release cut", tone: "ok" },
  promoted: { title: (env) => `Promoted to ${env}`, tone: "ok" },
  verified: { title: (env) => `Verified in ${env}`, tone: "ok" },
  regressed: { title: (env) => `Regressed in ${env}`, tone: "bad" },
  rolled_back: { title: (env) => `Rolled back in ${env}`, tone: "bad" },
  alert_fired: { title: (env, stage) => (stage.alertRule ? `${stage.alertRule} fired in ${env}` : `An alert fired in ${env}`), tone: "bad" },
  unknown: { title: (env) => (env ? `A step in ${env}` : "A step"), tone: "neutral" },
};

/** Whether a stage is a failure signal its environment's policy does not count: shown, in neutral, and said. */
export function uncountedSignal(stage: DeliveryChangeStage): boolean {
  return FAILURE_SIGNALS.has(stage.kind) && !stage.countsAsFailure;
}

/**
 * The change's stages as the release page's timeline entries (Chain), oldest
 * first, each saying how long it came after the one before: where the change
 * waited. A promotion by a later release, or a scoped one, says so.
 */
export function changeTimeline(change: DeliveryChange): TimelineEntry[] {
  let previous: number | null = null;
  return change.stages.map((stage, index) => {
    const words = STAGE_WORDS[stage.kind] ?? STAGE_WORDS.unknown;
    const env = stage.envName || stage.envId;
    const waited = stage.atMs !== null && previous !== null && stage.atMs >= previous ? `${formatSpan(stage.atMs - previous)} later` : "";
    if (stage.atMs !== null) previous = stage.atMs;
    const bits = [
      waited,
      uncountedSignal(stage) && `not a failure by ${env}'s DORA policy`,
      stage.kind === "release_cut" && stage.releaseVersion && stage.releaseVersion,
      stage.kind === "promoted" && stage.releaseVersion && stage.releaseVersion !== change.releaseVersion && `with ${stage.releaseVersion}`,
      stage.targets.length > 0 && `scoped to ${stage.targets.join(", ")}`,
    ].filter((bit): bit is string => !!bit);
    const tone = uncountedSignal(stage) ? "neutral" : words.tone;
    return { key: `${stage.kind}-${stage.envId}-${stage.promotionId || index}`, title: words.title(env, stage), detail: bits.join(" · "), at: iso(stage.atMs), tone };
  });
}

/** One environment the change reached: when, and how it went there. */
export interface ChangeEnvStep {
  envId: string;
  envName: string;
  /** Committed (or cut, when no commit time was recorded) to this environment's promotion. */
  sinceStartMs: number | null;
  /** The most telling thing that happened there: a rollback, then an alert, then a regression, then a pass. */
  outcome: "verified" | "regressed" | "rolled_back" | "alert_fired" | "promoted";
  /** The change failed there by the environment's DORA policy: some stage there counts as failure. */
  failed: boolean;
}

const OUTCOME_RANK: Record<ChangeEnvStep["outcome"], number> = { promoted: 0, verified: 1, regressed: 2, alert_fired: 3, rolled_back: 4 };

/** The environments a change reached, in the order it reached them, for its row's compact strip. */
export function changeEnvSteps(change: DeliveryChange): ChangeEnvStep[] {
  const start = change.stages.find((s) => s.kind === "committed" && s.atMs !== null)?.atMs ?? change.stages.find((s) => s.kind === "release_cut")?.atMs ?? null;
  const steps = new Map<string, ChangeEnvStep>();
  for (const stage of change.stages) {
    if (!stage.envId) continue;
    if (stage.kind === "promoted" && !steps.has(stage.envId)) {
      steps.set(stage.envId, {
        envId: stage.envId,
        envName: stage.envName || stage.envId,
        sinceStartMs: start !== null && stage.atMs !== null && stage.atMs >= start ? stage.atMs - start : null,
        outcome: "promoted",
        failed: false,
      });
      continue;
    }
    const step = steps.get(stage.envId);
    if (!step) continue;
    if (stage.kind in OUTCOME_RANK && OUTCOME_RANK[stage.kind as ChangeEnvStep["outcome"]] > OUTCOME_RANK[step.outcome]) {
      step.outcome = stage.kind as ChangeEnvStep["outcome"];
    }
    if (FAILURE_SIGNALS.has(stage.kind) && stage.countsAsFailure) step.failed = true;
  }
  return [...steps.values()];
}

/** The longest wait between two consecutive stages, for "waited longest before …". Null with fewer than two timed stages. */
export function longestWait(change: DeliveryChange): { ms: number; before: string } | null {
  const timeline = changeTimeline(change);
  let best: { ms: number; before: string } | null = null;
  let previous: number | null = null;
  change.stages.forEach((stage, index) => {
    if (stage.atMs === null) return;
    if (previous !== null && stage.atMs >= previous && (!best || stage.atMs - previous > best.ms)) {
      best = { ms: stage.atMs - previous, before: timeline[index]!.title };
    }
    previous = stage.atMs;
  });
  return best;
}
