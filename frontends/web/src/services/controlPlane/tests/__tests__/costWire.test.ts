// Copyright (c) 2026 Reliant Labs

/**
 * GetTestCost on the wire (costService.ts's hand-written descriptor, wire.ts's
 * costOf and costRequest): the contract's protojson as control-plane sends it
 * (camelCase, int64 as strings, timestamps as RFC 3339) parses into the plain
 * types, a CPU figure over no CPU run is no figure, and the request carries
 * the window as a Duration and only the filters that are set.
 */

import { describe, expect, it } from "vitest";
import { create, fromJson, toJson, type JsonValue } from "@bufbuild/protobuf";

import { GET_TEST_COST, GetTestCostRequestSchema, GetTestCostResponseSchema, TestsCostService } from "../costService";
import { costOf, costRequest } from "../wire";

/** A GetTestCost answer as control-plane's Connect handler writes it. */
const ANSWER: { [key: string]: JsonValue; lanes: JsonValue[] } = {
  since: "2026-10-19T15:30:00Z",
  lanes: [
    {
      project: "shop",
      lane: "e2e",
      event: "main",
      runs: "120",
      runsPerDay: 4,
      wall: { totalMs: "64800000", medianMs: "540000", p90Ms: "720000" },
      cpu: { totalMs: "223200000", medianMs: "1860000", p90Ms: "2400000" },
      cpuRuns: "120",
      failedRuns: "5",
      realFailedRuns: "2",
      flakyRuns: "3",
      lastRealFailureAt: "2026-11-12T12:30:00Z",
      hosts: ["ci-1"],
      costShare: 0.3,
      costBasis: "cpu",
      prFailedRuns: "0",
    },
    {
      project: "shop",
      lane: "lint-golangci",
      event: "pr",
      runs: "540",
      runsPerDay: 18,
      wall: { totalMs: "97200000", medianMs: "180000", p90Ms: "240000" },
      // A server that zeroes the stat rather than leaving it out: no CPU run, so no figure.
      cpu: { totalMs: "0", medianMs: "0", p90Ms: "0" },
      costShare: 0.09,
      costBasis: "wall",
      candidate: true,
      noTests: true,
    },
  ],
  tests: [
    {
      test: { id: "go:example.com/shop/internal/search:TestSearchIndexRebuild", lang: "go", package: "example.com/shop/internal/search", name: "TestSearchIndexRebuild" },
      project: "shop",
      lanes: ["integration"],
      runs: "600",
      runsPerDay: 20,
      duration: { totalMs: "28800000", medianMs: "48000", p90Ms: "64000" },
      flakeState: "TEST_FLAKE_STATE_FLAKY",
      costShare: 0.09,
      candidate: true,
      prFailures: "1",
    },
  ],
  totals: { runs: "660", wallMs: "162000000", cpuMs: "223200000", cpuRuns: "120", testMs: "28800000" },
  minTestMs: "100",
  notes: ["pr-check runs carry no branch yet"],
};

describe("GetTestCost's descriptor", () => {
  it("is TestsService/GetTestCost, a read", () => {
    expect(TestsCostService.typeName).toBe("controlplane.v1.TestsService");
    expect(TestsCostService.method.getTestCost.name).toBe("GetTestCost");
    expect(`${TestsCostService.typeName}/${TestsCostService.method.getTestCost.name}`).toBe(GET_TEST_COST);
    // The org interceptor fills a request's org_id field: the request must have one.
    expect(GetTestCostRequestSchema.fields.find((f) => f.name === "org_id")?.number).toBe(7);
  });
});

describe("costOf", () => {
  const report = costOf(fromJson(GetTestCostResponseSchema, ANSWER));

  it("maps protojson's int64 strings, timestamps and enums", () => {
    expect(report.sinceMs).toBe(Date.parse("2026-10-19T15:30:00Z"));
    const [e2e] = report.lanes;
    expect(e2e).toMatchObject({ lane: "e2e", event: "main", runs: 120, runsPerDay: 4, cpuRuns: 120, realFailedRuns: 2, flakyRuns: 3, prFailedRuns: 0, costShare: 0.3, costBasis: "cpu" });
    expect(e2e!.wall).toEqual({ totalMs: 64_800_000, medianMs: 540_000, p90Ms: 720_000 });
    expect(e2e!.cpu?.medianMs).toBe(1_860_000);
    expect(e2e!.lastRealFailureMs).toBe(Date.parse("2026-11-12T12:30:00Z"));
    expect(report.tests[0]).toMatchObject({ runs: 600, flakeState: "flaky", prFailures: 1, realFailures: 0, candidate: true, lastRealFailureMs: null });
    expect(report.tests[0]!.test.name).toBe("TestSearchIndexRebuild");
    expect(report.totals).toEqual({ runs: 660, wallMs: 162_000_000, cpuMs: 223_200_000, cpuRuns: 120, testMs: 28_800_000 });
    expect(report.minTestMs).toBe(100);
    expect(report.notes).toEqual(["pr-check runs carry no branch yet"]);
  });

  it("has no CPU figure over no CPU run, and reads an omitted field as zero", () => {
    const lint = report.lanes[1]!;
    expect(lint.cpu).toBeNull();
    expect(lint).toMatchObject({ cpuRuns: 0, prFailedRuns: 0, realFailedRuns: 0, noTests: true, candidate: true, costBasis: "wall", lastRealFailureMs: null });
  });

  it("calls any basis but cpu wall, and has no CPU total when no run carried one", () => {
    const res = fromJson(GetTestCostResponseSchema, { ...ANSWER, lanes: [{ ...(ANSWER.lanes[0] as Record<string, JsonValue>), costBasis: "cycles" }], totals: { runs: "3", wallMs: "9", cpuMs: "0", cpuRuns: "0" } });
    const mapped = costOf(res);
    expect(mapped.lanes[0]!.costBasis).toBe("wall");
    expect(mapped.totals.cpuMs).toBeNull();
  });
});

describe("costRequest", () => {
  it("sends the window as a Duration and only the filters that are set", () => {
    const json = toJson(GetTestCostRequestSchema, create(GetTestCostRequestSchema, costRequest({ orgId: null, project: "shop", windowDays: 30, top: 50 })));
    expect(json).toEqual({ project: "shop", window: "2592000s", top: 50 });
    const narrowed = toJson(GetTestCostRequestSchema, create(GetTestCostRequestSchema, costRequest({ orgId: "org-1", project: "shop", windowDays: 7, event: "pr", lane: "unit" })));
    expect(narrowed).toEqual({ project: "shop", window: "604800s", event: "pr", lane: "unit", orgId: "org-1" });
  });

  it("names several projects each once, sorted, with project empty", () => {
    const req = costRequest({ orgId: null, project: "ignored", projects: ["web", "api", "web"], windowDays: 90 });
    expect(req).toMatchObject({ project: "", projects: ["api", "web"] });
  });
});
