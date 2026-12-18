// Copyright (c) 2026 Reliant Labs

/**
 * One gate's runs, as WIRE run summaries: forge's main gate of commit
 * 00a26fe4b on 2026-12-17 (UTC), as measured. The longest lane took about
 * 42 minutes; the gate took 66: e2e, guards and the race lanes ran side by
 * side, cli-race waited for its compile, the integration lanes waited for
 * e2e, lint waited for the race lanes and build waited for lint. `gate` and
 * `slot-wait` record no tests (wall only); guards carried no CPU time (an
 * older forge). The Runs page's timeline card (TestsTimeline.tsx) and its
 * model's tests draw it.
 */

import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import { WireIngestState, WireRunOutcome, WireRunSource, type WireRunSummary } from "@/services/controlPlane/tests/wire";

export const FIXTURE_GATE_COMMIT = "00a26fe4b3c1d2e5f60718293a4b5c6d7e8f9012";
export const FIXTURE_GATE_HOST = "forge-ci-1";

/** 2026-12-17 at hh:mm:ss UTC. */
const at = (hh: number, mm: number, ss = 0) => Date.UTC(2026, 11, 17, hh, mm, ss);

/** A moment after the gate finished, for relative times. */
export const FIXTURE_GATE_NOW = at(15, 0);

interface Lane {
  lane: string;
  from: number;
  to: number;
  /** CPU time in minutes (user + system); absent: the run carried none. */
  cpuMin?: number;
  passed?: number;
  noTests?: boolean;
}

const LANES: Lane[] = [
  { lane: "gate", from: at(13, 46, 10), to: at(14, 52, 30), noTests: true },
  { lane: "slot-wait", from: at(13, 46, 10), to: at(13, 48), noTests: true },
  { lane: "e2e", from: at(13, 48), to: at(14, 13), cpuMin: 61, passed: 214 },
  { lane: "guards", from: at(13, 48, 5), to: at(14, 3), passed: 96 },
  ...[0, 1, 2, 3].map((i): Lane => ({
    lane: "compile",
    from: at(13, 48, 10 + i * 5),
    to: at(13, 56, i * 10),
    cpuMin: 30,
    noTests: true,
  })),
  {
    lane: "unit-race",
    from: at(13, 50),
    to: at(14, 14),
    cpuMin: 148,
    passed: 4_120,
  },
  {
    lane: "unit-race",
    from: at(13, 50, 20),
    to: at(14, 13, 40),
    cpuMin: 139,
    passed: 4_120,
  },
  ...[0, 1, 2, 3].map((i): Lane => ({
    lane: "cli-race",
    from: at(13, 56, i * 10),
    to: at(14, 31 + i * 2 + (i === 3 ? 1 : 0)),
    cpuMin: 96 + i * 4,
    passed: 1_310,
  })),
  {
    lane: "integration",
    from: at(14, 13, 10),
    to: at(14, 18),
    cpuMin: 9,
    passed: 388,
  },
  {
    lane: "integration-pg",
    from: at(14, 13, 10),
    to: at(14, 17, 20),
    cpuMin: 6,
    passed: 142,
  },
  {
    lane: "golangci",
    from: at(14, 38, 5),
    to: at(14, 51),
    cpuMin: 70,
    noTests: true,
  },
  {
    lane: "vet",
    from: at(14, 38, 5),
    to: at(14, 44),
    cpuMin: 22,
    noTests: true,
  },
  {
    lane: "build",
    from: at(14, 51, 5),
    to: at(14, 52, 20),
    cpuMin: 4,
    noTests: true,
  },
];

/** The gate's runs, newest first like ListTestRuns. */
export function fixtureGateRunsWire(): WireRunSummary[] {
  return LANES.map((lane, i): WireRunSummary => ({
    runId: `01JFGATE${String(i).padStart(2, "0")}${lane.lane
      .toUpperCase()
      .replace(/[^A-Z]/g, "")
      .padEnd(16, "X")
      .slice(0, 16)}`,
    project: "forge",
    gitCommit: FIXTURE_GATE_COMMIT,
    treeHash: "",
    dirty: false,
    branch: "main",
    baseSha: "",
    lane: lane.lane,
    source: WireRunSource.CI,
    environmentId: "",
    startedAt: timestampFromMs(lane.from),
    finishedAt: timestampFromMs(lane.to),
    exitCode: 0,
    outcome: WireRunOutcome.PASSED,
    ingestState: WireIngestState.INGESTED,
    ingestError: "",
    totals: {
      passed: BigInt(lane.passed ?? 0),
      failed: 0n,
      skipped: 0n,
      retryPassed: 0n,
    },
    forgeVersion: "v1.42.0",
    uploadedBy: "forge-ci",
    createdAt: timestampFromMs(lane.to),
    event: "main",
    host: FIXTURE_GATE_HOST,
    noTests: !!lane.noTests,
    ...(lane.cpuMin !== undefined
      ? {
          resources: {
            cpuUserMs: BigInt(Math.round(lane.cpuMin * 0.9 * 60_000)),
            cpuSystemMs: BigInt(Math.round(lane.cpuMin * 0.1 * 60_000)),
            maxRssKb: 2_048_000n,
          },
        }
      : {}),
  })).sort((a, b) => Number(b.startedAt!.seconds - a.startedAt!.seconds));
}
