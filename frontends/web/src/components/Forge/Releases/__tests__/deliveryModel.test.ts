// Copyright (c) 2026 Reliant Labs

/** The Delivery tab's pure rules: its URL, the tiles (sparkline gaps, the previous-period comparison), the table's rows and a change's timeline. */

import { describe, expect, it } from "vitest";

import type { DeliveryChange, DeliveryTrend, DeliveryTrendSeries, DoraPoint } from "@/services/controlPlane/observability/deliveryTypes";

import {
  changeEnvSteps,
  changeHref,
  changeRef,
  changeTimeline,
  deliveryQueryOf,
  deliveryRows,
  deliveryTiles,
  formatMetric,
  longestWait,
  mixedDefinitions,
  orderedSeries,
} from "../deliveryModel";

const DAY = 86_400_000;
const HOUR = 3_600_000;
// Wednesday 2026-12-02, 15:00 UTC: inside an ISO week that started Monday 2026-11-30.
const T = Date.UTC(2026, 11, 2, 15);

function point(over: Partial<DoraPoint> = {}): DoraPoint {
  return {
    startMs: T,
    endMs: T + DAY,
    deployments: 0,
    rollbacks: 0,
    reapplies: 0,
    failedChanges: 0,
    changeFailureRate: null,
    leadTimeMeasured: 0,
    leadTimeUnknown: 0,
    leadTimeMedianMs: null,
    timeToRestoreMedianMs: null,
    ...over,
  };
}

function series(label: string, points: DoraPoint[], total: Partial<DoraPoint> = {}, failureDefinition = "rolled back within 24h"): DeliveryTrendSeries {
  return { groupKey: `env-${label}`, label, project: "shop", points, total: point(total), failureDefinition };
}

function trend(over: Partial<DeliveryTrend> = {}): DeliveryTrend {
  return {
    windowStartMs: T,
    windowEndMs: T + 10 * DAY,
    bucket: "day",
    groupBy: "environment",
    failureWindowHours: 24,
    series: [],
    truncated: false,
    definitions: { deploymentFrequency: "", leadTime: "", changeFailureRate: "", timeToRestore: "", workloads: "" },
    ...over,
  };
}

describe("deliveryQueryOf", () => {
  it("defaults to 30 days by day, per environment", () => {
    expect(deliveryQueryOf({})).toEqual({ range: "30d", days: 30, bucket: "day", groupBy: "environment" });
  });

  it("buckets by week past 92 days, as the server would, unless the URL names a bucket", () => {
    expect(deliveryQueryOf({ range: "365d" }).bucket).toBe("week");
    expect(deliveryQueryOf({ range: "365d", bucket: "day" }).bucket).toBe("day");
  });

  it("reads an unknown value as its default, so an odd link still opens the tab", () => {
    expect(deliveryQueryOf({ range: "7d" as never, by: "author" as never, bucket: "hour" as never })).toEqual({ range: "30d", days: 30, bucket: "day", groupBy: "environment" });
  });
});

describe("deliveryTiles", () => {
  const prod = series(
    "prod",
    [
      point({ startMs: T, deployments: 2, leadTimeMedianMs: 30 * 60_000, changeFailureRate: 0.5, timeToRestoreMedianMs: HOUR }),
      point({ startMs: T + DAY, deployments: 0 }),
    ],
    { deployments: 2, failedChanges: 1, changeFailureRate: 0.5, leadTimeMedianMs: 30 * 60_000, timeToRestoreMedianMs: HOUR }
  );
  const byMetric = (tiles: ReturnType<typeof deliveryTiles>) => Object.fromEntries(tiles.map((t) => [t.metric, t]));

  it("keeps an unmeasured bucket a gap in the sparkline, never a zero, anchored at its UTC midnight", () => {
    const tiles = byMetric(deliveryTiles(prod, undefined, "day"));
    expect(tiles.deployments!.spark).toEqual([2, 0]);
    expect(tiles["lead-time"]!.spark).toEqual([30 * 60_000, null]);
    expect(tiles["change-failure"]!.spark).toEqual([0.5, null]);
    expect(tiles.restore!.spark).toEqual([HOUR, null]);
    expect(tiles.deployments!.timestamps).toEqual([Date.UTC(2026, 11, 2) / 1000, Date.UTC(2026, 11, 3) / 1000]);
  });

  it("anchors a week bucket at its Monday", () => {
    expect(deliveryTiles(series("prod", [point({ startMs: T })]), undefined, "week")[0]!.timestamps).toEqual([Date.UTC(2026, 10, 30) / 1000]);
  });

  it("compares with the period before only when that period has the figure", () => {
    // The period before: 1 deployment, none failed (a 0% rate), its lead time measured, nothing restored.
    const before = point({ deployments: 1, failedChanges: 0, changeFailureRate: 0, leadTimeMedianMs: HOUR });
    const tiles = byMetric(deliveryTiles(prod, before, "day"));
    expect(tiles.deployments!.delta).toEqual({ text: "+1", direction: "up", good: true, significant: true });
    expect(tiles["lead-time"]!.delta).toEqual({ text: "−30m", direction: "down", good: true, significant: true });
    expect(tiles["change-failure"]!.delta).toEqual({ text: "+50pt", direction: "up", good: false, significant: true });
    // The period before restored nothing: no figure, so no comparison.
    expect(tiles.restore!.delta).toBeNull();
  });

  it("makes no comparison without a period before, nor for a figure this period lacks", () => {
    expect(deliveryTiles(prod, undefined, "day").every((t) => t.delta === null)).toBe(true);
    const quiet = series("prod", [point()], { deployments: 0 });
    const tiles = byMetric(deliveryTiles(quiet, point({ deployments: 3, changeFailureRate: 0 }), "day"));
    expect(tiles["change-failure"]!.value).toBeNull();
    expect(tiles["change-failure"]!.delta).toBeNull();
    expect(tiles.deployments!.delta).toMatchObject({ text: "−3", direction: "down", good: false });
  });

  it("leaves a small change grey and says when nothing moved", () => {
    const tiles = byMetric(deliveryTiles(series("prod", [], { deployments: 11, changeFailureRate: 0.1 }), point({ deployments: 10, changeFailureRate: 0.08 }), "day"));
    expect(tiles.deployments!.delta).toMatchObject({ text: "+1", significant: false });
    expect(tiles["change-failure"]!.delta).toMatchObject({ text: "+2pt", significant: false });
    const same = byMetric(deliveryTiles(series("prod", [], { deployments: 4 }), point({ deployments: 4 }), "day"));
    expect(same.deployments!.delta).toEqual({ text: "no change", direction: null, good: null, significant: false });
  });

  it("says a sparkline of only gaps (or only zero deployments) has nothing to draw", () => {
    expect(deliveryTiles(series("prod", [point(), point()]), undefined, "day").map((t) => t.hasSpark)).toEqual([false, false, false, false]);
  });

  it("writes each figure in its own words", () => {
    expect([formatMetric("deployments", 11), formatMetric("lead-time", 90 * 60_000), formatMetric("change-failure", 0.25), formatMetric("restore", null)]).toEqual([
      "11",
      "1h 30m",
      "25%",
      "—",
    ]);
  });
});

describe("orderedSeries and deliveryRows", () => {
  it("lists environments in the console's order, and workloads busiest first", () => {
    const envs = trend({ series: [series("dev", []), series("prod", []), series("staging", [])] });
    expect(orderedSeries(envs, ["prod", "staging", "dev"]).map((s) => s.label)).toEqual(["prod", "staging", "dev"]);
    const workloads = trend({ groupBy: "workload", series: [series("api", [], { deployments: 2 }), series("worker", [], { deployments: 5 })] });
    expect(orderedSeries(workloads).map((s) => s.label)).toEqual(["worker", "api"]);
  });

  it("makes one row per series from its whole-window total, deployments per day over the window", () => {
    const rows = deliveryRows(trend(), [series("prod", [], { deployments: 5, failedChanges: 1, changeFailureRate: 0.2, rollbacks: 1 })]);
    expect(rows).toEqual([
      expect.objectContaining({ key: "env-prod", label: "prod", deployments: 5, perDay: 0.5, failedChanges: 1, changeFailureRate: 0.2, rollbacks: 1, timeToRestoreMedianMs: null }),
    ]);
  });

  it("notices series counted by different failure definitions", () => {
    expect(mixedDefinitions([series("prod", []), series("dev", [])])).toBe(false);
    expect(mixedDefinitions([series("prod", [], {}, "a"), series("dev", [], {}, "b")])).toBe(true);
  });
});

// ── The value stream ────────────────────────────────────────────────────────

function change(over: Partial<DeliveryChange> = {}): DeliveryChange {
  return {
    id: "rel-1/pr-12",
    kind: "pull_request",
    prNumber: 12,
    repository: "github.com/acme/shop",
    title: "feat: a thing",
    author: "ada",
    commits: [{ sha: "0123456789abcdef", subject: "feat: a thing", author: "ada", timeMs: T - 2 * HOUR }],
    project: "shop",
    releaseId: "rel-1",
    releaseVersion: "v1",
    stages: [],
    failed: false,
    ...over,
  };
}

const stage = (kind: DeliveryChange["stages"][number]["kind"], atMs: number, env = "", over: Partial<DeliveryChange["stages"][number]> = {}) => ({
  kind,
  atMs,
  envId: env ? `env-${env}` : "",
  envName: env,
  releaseVersion: "v1",
  promotionId: env ? `p-${env}-${kind}` : "",
  targets: [] as string[],
  alertRule: "",
  // A failure signal counts unless a test says its environment's policy does not.
  countsAsFailure: kind === "regressed" || kind === "rolled_back" || kind === "alert_fired",
  ...over,
});

describe("changeHref and changeRef", () => {
  it("links a GitHub pull request, or the commit of a change that names none", () => {
    expect(changeHref(change())).toBe("https://github.com/acme/shop/pull/12");
    expect(changeHref(change({ repository: "https://github.com/acme/shop.git" }))).toBe("https://github.com/acme/shop/pull/12");
    expect(changeHref(change({ kind: "commit", prNumber: 0 }))).toBe("https://github.com/acme/shop/commit/0123456789abcdef");
    expect(changeRef(change({ kind: "commit", prNumber: 0 }))).toBe("0123456");
    expect(changeRef(change())).toBe("#12");
  });

  it("links nothing off github.com, or without a repository", () => {
    expect(changeHref(change({ repository: "gitlab.com/acme/shop" }))).toBeNull();
    expect(changeHref(change({ repository: "" }))).toBeNull();
    expect(changeHref(change({ kind: "release", prNumber: 0, commits: [] }))).toBeNull();
  });
});

describe("a change's timeline", () => {
  const c = change({
    stages: [
      stage("committed", T - 2 * HOUR),
      stage("release_cut", T - HOUR),
      stage("promoted", T, "staging", { targets: ["api"] }),
      stage("verified", T + 15 * 60_000, "staging"),
      stage("promoted", T + 5 * HOUR, "prod", { releaseVersion: "v2" }),
      stage("regressed", T + 5.25 * HOUR, "prod"),
      stage("rolled_back", T + 6 * HOUR, "prod"),
    ],
    failed: true,
  });

  it("says how long each stage came after the one before, and what carried it", () => {
    const entries = changeTimeline(c);
    expect(entries.map((e) => e.title)).toEqual([
      "Committed",
      "Release cut",
      "Promoted to staging",
      "Verified in staging",
      "Promoted to prod",
      "Regressed in prod",
      "Rolled back in prod",
    ]);
    expect(entries[1]!.detail).toBe("1h later · v1");
    expect(entries[2]!.detail).toBe("1h later · scoped to api");
    expect(entries[4]!.detail).toBe("4h 45m later · with v2");
    expect(entries.map((e) => e.tone)).toEqual(["neutral", "ok", "ok", "ok", "ok", "bad", "bad"]);
  });

  it("gives each environment it reached one step, the worst outcome there winning", () => {
    expect(changeEnvSteps(c)).toEqual([
      { envId: "env-staging", envName: "staging", sinceStartMs: 2 * HOUR, outcome: "verified", failed: false },
      { envId: "env-prod", envName: "prod", sinceStartMs: 7 * HOUR, outcome: "rolled_back", failed: true },
    ]);
  });

  it("shows a signal the environment's DORA policy does not count, in neutral, and does not fail the step", () => {
    const quiet = change({ stages: [stage("promoted", T, "prod"), stage("regressed", T + HOUR, "prod", { countsAsFailure: false })] });
    const regressed = changeTimeline(quiet)[1]!;
    expect(regressed).toMatchObject({ title: "Regressed in prod", tone: "neutral" });
    expect(regressed.detail).toContain("not a failure by prod's DORA policy");
    expect(changeEnvSteps(quiet)[0]).toMatchObject({ outcome: "regressed", failed: false });
  });

  it("names the alert rule that fired, and ranks it over a regression", () => {
    const alerted = change({
      stages: [stage("promoted", T, "prod"), stage("regressed", T + HOUR, "prod", { countsAsFailure: false }), stage("alert_fired", T + 2 * HOUR, "prod", { alertRule: "HighErrorRate" })],
    });
    expect(changeTimeline(alerted)[2]).toMatchObject({ title: "HighErrorRate fired in prod", tone: "bad" });
    expect(changeEnvSteps(alerted)[0]).toMatchObject({ outcome: "alert_fired", failed: true });
  });

  it("finds where it waited longest", () => {
    expect(longestWait(c)).toEqual({ ms: 4.75 * HOUR, before: "Promoted to prod" });
    expect(longestWait(change({ stages: [stage("release_cut", T)] }))).toBeNull();
  });

  it("measures from the cut when no commit time was recorded", () => {
    expect(changeEnvSteps(change({ stages: [stage("release_cut", T), stage("promoted", T + HOUR, "dev")] }))[0]!.sinceStartMs).toBe(HOUR);
  });
});
