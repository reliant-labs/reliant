// Copyright (c) 2026 Reliant Labs

/**
 * Tests › Cost's model (costModel.ts): the URL's window and gate, the
 * figures' words, what a row caught (a flake is never a catch, a PR-check
 * failure is counted apart), and the command a costly row that caught nothing
 * is offered.
 */

import { describe, expect, it } from "vitest";

import type { LaneCost, TestCost } from "@/services/controlPlane/tests/types";

import { costWindowDays, formatPerDay, formatShare, formatSpan, laneAction, laneValue, pickCostSearch, REAL_FAILURE_WORDS, testAction, testValue } from "../costModel";

const NOW = Date.UTC(2026, 10, 18, 15, 30);
const DAY = 86_400_000;

const lane = (fields: Partial<LaneCost> = {}): LaneCost => ({
  project: "shop",
  lane: "unit",
  event: "pr",
  runs: 540,
  runsPerDay: 18,
  wall: { totalMs: 1, medianMs: 1, p90Ms: 1 },
  cpu: null,
  cpuRuns: 0,
  failedRuns: 0,
  realFailedRuns: 0,
  prFailedRuns: 0,
  flakyRuns: 0,
  lastRealFailureMs: null,
  hosts: [],
  costShare: 0.1,
  costBasis: "wall",
  candidate: false,
  noTests: false,
  ...fields,
});

const test = (fields: Partial<TestCost> = {}): TestCost => ({
  test: { id: "go:example.com/shop/internal/search:TestSearchIndexRebuild", lang: "go", package: "example.com/shop/internal/search", name: "TestSearchIndexRebuild", file: "", line: 0 },
  project: "shop",
  lanes: ["integration"],
  runs: 600,
  runsPerDay: 20,
  duration: null,
  failures: 0,
  realFailures: 0,
  prFailures: 0,
  flakeState: "healthy",
  lastRealFailureMs: null,
  costShare: 0.09,
  candidate: true,
  ...fields,
});

describe("the URL", () => {
  it("keeps a window and a gate it knows, and drops anything else", () => {
    expect(pickCostSearch({ window: "7d", event: "pr" })).toEqual({ window: "7d", event: "pr" });
    expect(pickCostSearch({ window: "14d", event: "local", other: 1 })).toEqual({});
  });

  it("reads an unset window as 30 days", () => {
    expect(costWindowDays({})).toBe(30);
    expect(costWindowDays({ window: "90d" })).toBe(90);
  });
});

describe("words", () => {
  it("says a span of CI time aloud", () => {
    expect(formatSpan(850)).toBe("850ms");
    expect(formatSpan(4 * 60_000 + 12_000)).toBe("4m 12s");
    expect(formatSpan(3 * 3_600_000 + 5 * 60_000)).toBe("3h 05m");
    expect(formatSpan(412 * 3_600_000)).toBe("412h");
  });

  it("never rounds a share or a rate to nothing it is not", () => {
    expect(formatShare(0.3)).toBe("30%");
    expect(formatShare(0.031)).toBe("3.1%");
    expect(formatShare(0.0004)).toBe("<0.1%");
    expect(formatShare(0)).toBe("0%");
    expect(formatPerDay(0.43)).toBe("0.4");
    expect(formatPerDay(18)).toBe("18");
  });
});

describe("what a row caught", () => {
  it("counts a real failure in the owner's words, PR-check failures and flakes apart", () => {
    const lines = laneValue(lane({ realFailedRuns: 2, prFailedRuns: 7, flakyRuns: 3, lastRealFailureMs: NOW - 6 * DAY }), 30, NOW);
    expect(lines.map((line) => [line.key, line.count, line.words])).toEqual([
      ["real", 2, REAL_FAILURE_WORDS],
      ["pr", 7, "PR-check failures"],
      ["flaky", 3, "flaky runs"],
      ["last", undefined, "last real failure 6d ago"],
    ]);
    expect(REAL_FAILURE_WORDS).toBe("failed outside a PR check, not as a flake");
  });

  it("says a row that never failed never failed, over the window", () => {
    expect(laneValue(lane(), 7, NOW)).toEqual([{ key: "none", words: "never failed in 7 days" }]);
  });

  it("counts a test's flakes as what is left of its failures, never as a catch", () => {
    const lines = testValue(test({ failures: 4, flakeState: "flaky" }), 30, NOW);
    expect(lines).toEqual([expect.objectContaining({ key: "flaky", count: 4 })]);
  });
});

describe("a candidate's action", () => {
  it("offers a test the quarantine command, quoted for a shell", () => {
    const action = testAction(test(), 30);
    expect(action.command).toBe(`reliant forge test quarantine add go:example.com/shop/internal/search:TestSearchIndexRebuild --reason 'costly; caught nothing in 30d (Tests › Cost)'`);
    expect(action.hint).toMatch(/Delete it/);
  });

  it("offers test lanes a local report without promising a window or gate filter", () => {
    for (const event of ["release", "main", "pr", "", "local"]) {
      const action = laneAction(lane({ lane: "integration-slow", event }));
      expect(action.command).toBe("reliant forge test report");
      expect(action.hint).toContain("latest locally recorded source's report");
      expect(action.hint).toContain("all lanes, not this window or gate");
    }
  });

  it("offers a lane with no tests the review, and no test command", () => {
    const action = laneAction(lane({ lane: "lint-golangci", noTests: true }));
    expect(action.command).toBeNull();
    expect(action.hint).toMatch(/nightly lane/);
  });
});
