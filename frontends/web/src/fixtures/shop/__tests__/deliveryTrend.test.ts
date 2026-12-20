// Copyright (c) 2026 Reliant Labs

/**
 * shop's delivery trend and value stream agree with its DORA: the series of
 * no grouping totals what shopDora says for the same scope (the contract
 * GetDeliveryTrend states), every bucket of the window is present, and each
 * release's commits become changes that reach the environments its ledger
 * says it reached.
 */

import { describe, expect, it } from "vitest";

import { shopDora } from "../model/delivery";
import { shopChanges, shopTrend } from "../model/deliveryTrend";
import { DAY } from "../shopStory";

const NOW = Date.UTC(2026, 10, 18, 15, 30);
const WINDOW = { startMs: NOW - 30 * DAY, endMs: NOW };

describe("shopTrend", () => {
  it.each([[[]], [["env-prod"]], [["env-staging"]]])("totals what shopDora says for envs %j", (envIds) => {
    const t = shopTrend(NOW, { envIds, window: WINDOW, groupBy: "none", workloads: [], failureHours: 24 });
    const d = shopDora(NOW, envIds, WINDOW, 24);
    expect(t.series).toHaveLength(1);
    expect(t.series[0]!.total).toMatchObject({
      deployments: d.deploymentFrequency.deployments,
      rollbacks: d.deploymentFrequency.rollbacks,
      reapplies: d.deploymentFrequency.reapplies,
      failedChanges: d.changeFailureRate.failedChanges,
      changeFailureRate: d.changeFailureRate.rate,
      leadTimeMedianMs: d.leadTime.medianMs,
      timeToRestoreMedianMs: d.timeToRestore.medianMs,
    });
  });

  it("has a point for every day of the window, and per-day deployments that sum to the total", () => {
    const t = shopTrend(NOW, { envIds: [], window: WINDOW, groupBy: "environment", workloads: [], failureHours: 24 });
    expect(t.series.map((s) => s.label)).toEqual(["dev", "staging", "prod"]);
    for (const s of t.series) {
      expect(s.points).toHaveLength(31);
      expect(s.points.reduce((n, p) => n + p.deployments, 0)).toBe(s.total.deployments);
    }
  });

  it("counts a scoped deploy for the workloads it names only", () => {
    const t = shopTrend(NOW, { envIds: ["env-staging"], window: WINDOW, groupBy: "workload", workloads: [], failureHours: 24 });
    const of = (w: string) => t.series.find((s) => s.groupKey === w)!.total;
    // staging's api canary of v1.8.3 is one more api deployment than the worker saw.
    expect(of("api").deployments).toBeGreaterThan(of("worker").deployments);
    expect(t.definitions.workloads).not.toBe("");
  });
});

describe("shopChanges", () => {
  it("lists every release's changes newest first, a page at a time", () => {
    const first = shopChanges(NOW, { envIds: [], window: WINDOW, pageSize: 3, pageToken: "", failureHours: 24 });
    expect(first.changes.map((c) => c.prNumber || c.commits[0]!.sha.slice(0, 7))).toEqual([418, 412, 409]);
    expect(first.nextPageToken).toBe("3");
    const rest = shopChanges(NOW, { envIds: [], window: WINDOW, pageSize: 50, pageToken: first.nextPageToken, failureHours: 24 });
    expect(rest.nextPageToken).toBe("");
    expect(rest.changes.map((c) => c.kind)).toEqual(["commit", "pull_request", "pull_request", "pull_request"]);
  });

  it("walks a change to the environments it reached; with no DORA policy declared, a regression is not a failure", () => {
    const [, v183] = shopChanges(NOW, { envIds: [], window: WINDOW, pageSize: 50, pageToken: "", failureHours: 24 }).changes;
    expect(v183!.stages.map((s) => `${s.kind}${s.envName ? `:${s.envName}` : ""}`)).toEqual([
      "committed",
      "release_cut",
      "promoted:dev",
      "verified:dev",
      "promoted:staging",
      "verified:staging",
      "promoted:prod",
      "regressed:prod",
    ]);
    expect(v183!.stages.find((s) => s.kind === "regressed")!.countsAsFailure).toBe(false);
    expect(v183!.failed).toBe(false);
  });

  it("fails a change rolled back within the window, and names each environment's definition", () => {
    const page = shopChanges(NOW, { envIds: [], window: WINDOW, pageSize: 50, pageToken: "", failureHours: 24 });
    const v182 = page.changes.find((c) => c.prNumber === 401)!;
    expect(v182.stages.find((s) => s.kind === "rolled_back")).toMatchObject({ envName: "staging", countsAsFailure: true });
    expect(v182.failed).toBe(true);
    expect(Object.keys(page.failureDefinitions)).toEqual(["env-dev", "env-staging", "env-prod"]);
  });
});
