// Copyright (c) 2026 Reliant Labs

/**
 * timelineModel: one commit's runs as gates on time axes. Lanes side by side
 * and one after another, a lane still running, a run without CPU time, a
 * lane with no tests, a run with no start, two gates of one commit, the
 * `gate` envelope, and forge's measured main gate.
 */

import { describe, expect, it } from "vitest";

import type { TestRun } from "@/services/controlPlane/tests/types";
import { runOf } from "@/services/controlPlane/tests/wire";

import { axisTicks, commitTimeline, eventWords, formatOffset, formatWall, SESSION_GAP_MS } from "../timelineModel";
import { FIXTURE_GATE_COMMIT, FIXTURE_GATE_NOW, fixtureGateRunsWire } from "../timelineFixtures";

const MIN = 60_000;
const T0 = Date.UTC(2026, 11, 17, 13, 0);

let seq = 0;
function run(lane: string, fromMin: number, toMin: number | null, fields: Partial<TestRun> = {}): TestRun {
  seq += 1;
  return {
    runId: `run-${seq}`,
    project: "forge",
    gitCommit: "abc1234",
    treeHash: "",
    dirty: false,
    branch: "main",
    baseSha: "",
    lane,
    source: "ci",
    environmentId: "",
    ci: null,
    startedMs: T0 + fromMin * MIN,
    finishedMs: toMin === null ? null : T0 + toMin * MIN,
    exitCode: 0,
    outcome: "passed",
    ingestState: "ingested",
    ingestError: "",
    totals: { passed: 1, failed: 0, skipped: 0, retryPassed: 0 },
    coveragePercent: null,
    forgeVersion: "",
    uploadedBy: "",
    createdMs: null,
    event: "main",
    host: "ci-1",
    noTests: false,
    resources: null,
    ...fields,
  };
}

describe("commitTimeline", () => {
  it("draws lanes that overlap side by side on one axis", () => {
    const { groups } = commitTimeline([run("unit", 0, 10), run("e2e", 0, 20)], T0 + 60 * MIN);
    expect(groups).toHaveLength(1);
    const [gate] = groups;
    expect(gate!.spanMs).toBe(20 * MIN);
    expect(gate!.sumWallMs).toBe(30 * MIN);
    expect(gate!.lastRow.label).toBe("e2e");
    const unit = gate!.rows.find((row) => row.label === "unit")!;
    expect(unit.offset).toBe(0);
    expect(unit.width).toBe(0.5);
  });

  it("draws lanes that wait for each other one after another, and the last ends the critical path", () => {
    const { groups } = commitTimeline([run("build", 30, 32), run("lint", 10, 30), run("race", 0, 10)], T0 + 60 * MIN);
    const [gate] = groups;
    expect(gate!.rows.map((row) => row.label)).toEqual(["race", "lint", "build"]);
    expect(gate!.spanMs).toBe(32 * MIN);
    expect(gate!.sumWallMs).toBe(32 * MIN);
    expect(gate!.lastRow.label).toBe("build");
    const build = gate!.rows[2]!;
    expect(build.offset).toBeCloseTo(30 / 32);
    expect(build.width).toBeCloseTo(2 / 32);
  });

  it("numbers a lane that ran more than once, in start order", () => {
    const { groups } = commitTimeline([run("cli-race", 2, 40), run("cli-race", 0, 42), run("unit", 0, 5)], T0 + 60 * MIN);
    // Same start: the shorter first.
    expect(groups[0]!.rows.map((row) => `${row.label} ${(row.startMs - T0) / MIN}`)).toEqual(["unit 0", "cli-race #1 0", "cli-race #2 2"]);
  });

  it("draws a run with no finish as still running, up to now", () => {
    const { groups } = commitTimeline(
      [
        run("unit", 0, 10),
        run("e2e", 0, null, {
          ingestState: "pending",
          outcome: "undetermined",
        }),
      ],
      T0 + 25 * MIN
    );
    const [gate] = groups;
    expect(gate!.running).toBe(true);
    expect(gate!.spanMs).toBe(25 * MIN);
    const e2e = gate!.rows.find((row) => row.label === "e2e")!;
    expect(e2e.state).toBe("running");
    expect(e2e.wallMs).toBe(25 * MIN);
  });

  it("reads CPU as cores over wall time, and has none without resources", () => {
    const { groups } = commitTimeline(
      [
        run("unit", 0, 10, {
          resources: {
            cpuUserMs: 30 * MIN,
            cpuSystemMs: 10 * MIN,
            maxRssKb: 0,
          },
        }),
        run("e2e", 0, 10),
      ],
      T0 + 60 * MIN
    );
    const unit = groups[0]!.rows.find((row) => row.label === "unit");
    const e2e = groups[0]!.rows.find((row) => row.label === "e2e");
    expect(unit!.cpuMs).toBe(40 * MIN);
    expect(unit!.cores).toBe(4);
    expect(e2e!.cpuMs).toBeNull();
    expect(e2e!.cores).toBeNull();
  });

  it("keeps a lane with no tests on the axis, its outcome its exit code", () => {
    const { groups } = commitTimeline(
      [
        run("golangci", 0, 13, {
          noTests: true,
          outcome: "failed",
          exitCode: 1,
        }),
      ],
      T0 + 60 * MIN
    );
    const [row] = groups[0]!.rows;
    expect(row!.run.noTests).toBe(true);
    expect(row!.state).toBe("failed");
  });

  it("counts a run with no start time instead of placing it", () => {
    const undated = run("unit", 0, 10, { startedMs: null });
    const { groups, undated: left } = commitTimeline([undated, run("e2e", 0, 10)], T0 + 60 * MIN);
    expect(left).toEqual([undated]);
    expect(groups[0]!.rows.map((row) => row.label)).toEqual(["e2e"]);
  });

  it("splits a commit's runs by event and host, and a gap of more than 5 minutes into a second gate, newest first", () => {
    const runs = [
      run("unit", 0, 10),
      run("lint", 10 + SESSION_GAP_MS / MIN, 20), // starts exactly 5 minutes after: the same gate
      run("unit", 90, 100), // a re-run an hour later
      run("unit", 0, 10, { event: "release" }),
      run("unit", 0, 10, { host: "ci-2" }),
    ];
    const { groups } = commitTimeline(runs, T0 + 120 * MIN);
    expect(groups).toHaveLength(4);
    expect(groups[0]!.startMs).toBe(T0 + 90 * MIN);
    const main = groups.filter((g) => g.event === "main" && g.host === "ci-1");
    expect(main.map((g) => g.rows.length)).toEqual([1, 2]);
    expect(new Set(groups.map((g) => g.key)).size).toBe(4);
  });

  it("draws the gate envelope but neither sums it nor ends the critical path with it", () => {
    const { groups } = commitTimeline([run("unit", 1, 10), run("gate", 0, 12, { noTests: true }), run("lint", 10, 11)], T0 + 60 * MIN);
    const [gate] = groups;
    expect(gate!.rows[0]!.label).toBe("gate");
    expect(gate!.spanMs).toBe(12 * MIN);
    expect(gate!.sumWallMs).toBe(10 * MIN);
    expect(gate!.lastRow.label).toBe("lint");
  });

  it("never draws a negative bar for a finish before the start", () => {
    const { groups } = commitTimeline([run("unit", 10, 5)], T0 + 60 * MIN);
    expect(groups[0]!.rows[0]!.wallMs).toBe(0);
    expect(groups[0]!.rows[0]!.width).toBe(1);
  });

  it("lays out forge's measured main gate", () => {
    const { groups, undated } = commitTimeline(fixtureGateRunsWire().map(runOf), FIXTURE_GATE_NOW);
    expect(undated).toEqual([]);
    expect(groups).toHaveLength(1);
    const [gate] = groups;
    expect(gate!.gitCommit).toBe(FIXTURE_GATE_COMMIT);
    expect(formatWall(gate!.spanMs)).toBe("1h 6m");
    expect(gate!.lastRow.label).toBe("build");
    expect(gate!.rows.filter((row) => row.run.lane === "cli-race").map((row) => row.label)).toEqual(["cli-race #1", "cli-race #2", "cli-race #3", "cli-race #4"]);
    // Far more lane time than wall time: the lanes ran side by side.
    expect(gate!.sumWallMs / gate!.spanMs).toBeGreaterThan(4);
  });
});

describe("timeline words", () => {
  it("ticks at a round step, at most 8 after the origin", () => {
    expect(axisTicks(66 * MIN).map((tick) => tick.label)).toEqual(["+0m", "+10m", "+20m", "+30m", "+40m", "+50m", "+1h"]);
    expect(axisTicks(0)).toEqual([{ offset: 0, label: "+0m" }]);
    expect(axisTicks(5 * 60 * MIN).length).toBeLessThanOrEqual(9);
  });

  it("says offsets, walls and gates", () => {
    expect(formatOffset(90 * MIN)).toBe("+1h 30m");
    expect(formatWall(42 * MIN)).toBe("42m");
    expect(formatWall(120 * MIN)).toBe("2h");
    expect(eventWords("main")).toBe("Main gate");
    expect(eventWords("pr")).toBe("PR check");
    expect(eventWords("")).toBe("Runs");
    expect(eventWords("nightly")).toBe("Nightly gate");
  });
});
