// Copyright (c) 2026 Reliant Labs

/**
 * The nav's Tests badge over a set of apps (useTestsNavCount) is served from
 * one GetTestPortfolio and the lead member's summary: it must be the figure
 * the set's merged summary gives (test-queries.ts mergeSummaries), which is
 * what the badge showed when it read every member's summary.
 */

import { describe, expect, it } from "vitest";

import { mergeSummaries } from "@/hooks/test-queries";
import type { PortfolioProject, TestSummary, TestsFlakePolicy } from "@/services/controlPlane/tests/types";

import { testsAttentionCount } from "../surfaces/surfacesModel";
import { setTestsAttentionCount, setTestsLead } from "../surfaces/useTestsNavCount";

interface Member {
  app: string;
  flaky: number;
  suspected: number;
  policy: TestsFlakePolicy;
  /** When its newest report was updated; null: none. */
  reportedMs: number | null;
  ranMs: number | null;
}

const summaryOf = (m: Member) =>
  ({
    branch: "main",
    latest: m.reportedMs === null ? null : { updatedMs: m.reportedMs },
    trend: [],
    releaseMarkers: [],
    passRate: null,
    passRateRuns: 0,
    suspected: m.suspected,
    flaky: m.flaky,
    quarantined: 0,
    lastRun: m.ranMs === null ? null : { startedMs: m.ranMs },
    lowCoverage: [],
    hostFailures30d: 0,
    hostHealth: [],
    flakePolicy: m.policy,
  }) as unknown as TestSummary;

const rowOf = (m: Member) =>
  ({
    project: m.app,
    hasRuns: m.ranMs !== null,
    branch: "main",
    latest: m.reportedMs === null ? null : { updatedMs: m.reportedMs },
    coverage: [],
    passRate: null,
    passRateRuns: 0,
    suspected: m.suspected,
    flaky: m.flaky,
    quarantined: 0,
    lastRun: m.ranMs === null ? null : { startedMs: m.ranMs },
  }) as unknown as PortfolioProject;

/** What the badge showed from every member's summary, and what it shows from the portfolio and the lead's summary. */
function both(members: Member[], focus: string) {
  const merged = mergeSummaries(
    members.map((m) => ({ app: m.app, data: summaryOf(m) })),
    focus,
  );
  const apps = members.map((m) => m.app);
  const rows = [...members].reverse().map(rowOf); // the portfolio's order is not the set's
  const lead = setTestsLead(apps, rows, focus);
  return {
    before: testsAttentionCount(merged, merged.flakePolicy),
    after: setTestsAttentionCount(apps, rows, members.find((m) => m.app === lead)!.policy),
  };
}

describe("the Tests badge over a set", () => {
  it("is the merged summary's figure when the console's app has a report (its policy leads)", () => {
    const members: Member[] = [
      { app: "shop", flaky: 2, suspected: 3, policy: "suspected", reportedMs: 10, ranMs: 10 },
      { app: "billing", flaky: 1, suspected: 4, policy: "flaky", reportedMs: 50, ranMs: 50 },
    ];
    const { before, after } = both(members, "shop");
    expect(before).toBe(10);
    expect(after).toBe(before);
    expect(both(members, "billing")).toEqual({ before: 3, after: 3 });
  });

  it("takes the member reported (or run) last when the console's app has no report", () => {
    const members: Member[] = [
      { app: "shop", flaky: 2, suspected: 3, policy: "flaky", reportedMs: null, ranMs: 5 },
      { app: "billing", flaky: 1, suspected: 4, policy: "suspected", reportedMs: 50, ranMs: 50 },
      { app: "search", flaky: 0, suspected: 1, policy: "flaky", reportedMs: 20, ranMs: 20 },
    ];
    const { before, after } = both(members, "shop");
    expect(after).toBe(before);
    expect(before).toBe(3 + 8);
    // A newer run without a report leads too.
    members[0]!.ranMs = 90;
    expect(both(members, "shop")).toEqual({ before: 3, after: 3 });
  });

  it("counts only the set's members", () => {
    const rows = [rowOf({ app: "shop", flaky: 2, suspected: 0, policy: "flaky", reportedMs: 1, ranMs: 1 }), rowOf({ app: "ledger", flaky: 9, suspected: 9, policy: "flaky", reportedMs: 1, ranMs: 1 })];
    expect(setTestsAttentionCount(["shop", "billing"], rows, "suspected")).toBe(2);
  });
});
