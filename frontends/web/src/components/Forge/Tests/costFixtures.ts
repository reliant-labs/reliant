// Copyright (c) 2026 Reliant Labs

/**
 * Tests › Cost's fixtures: GetTestCost's answers for shopfront as WIRE
 * messages (services/controlPlane/tests/wire.ts WireCostResponse), so the
 * page maps them through the same costOf it maps control-plane's with, and
 * the test features GetCapabilities advertises beside them.
 *
 *   full           every part: CPU on most lanes (one lane wall-only, one with
 *                  CPU on some of its runs), real and PR-check failures,
 *                  flakes, and four costly rows that caught nothing
 *   no-cpu         the same suite uploaded by a forge that records no CPU:
 *                  every row is ranked by wall time and says so
 *   no-candidates  every costly row caught something
 *   empty          the service answers, and no run was uploaded in the window
 *   absent         a control plane that stores test runs but does not
 *                  advertise "test-cost": the page never calls GetTestCost
 *
 * Everything is built inside functions: fixtures.ts imports this module and
 * this one reads its constants, so nothing may be read at module load.
 */

import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import type { CostRequest } from "@/services/controlPlane/tests/types";
import { WireFlakeState, type WireCaseCost, type WireCostResponse, type WireCostStat, type WireLaneCost } from "@/services/controlPlane/tests/wire";

import { FIXTURE_NOW, FIXTURE_PROJECT } from "./fixtures";
import { fixtureTestKey } from "./runFlakeFixtures";

export type CostScenario = "full" | "no-cpu" | "no-candidates" | "empty" | "absent";
export const COST_SCENARIOS: readonly CostScenario[] = ["full", "no-cpu", "no-candidates", "empty", "absent"];

const SECOND = 1_000;
const MINUTE = 60 * SECOND;
const DAY = 86_400_000;

/** The test features a control plane with TestsService advertises, and "test-cost" unless the scenario is `absent`. */
export function fixtureTestFeatures(scenario: CostScenario): string[] {
  const base = ["test-results", "test-coverage", "flake-scores", "release-test-evidence"];
  return scenario === "absent" ? base : [...base, "lane-resources", "test-cost"];
}

/** A stat over `runs` runs whose median is `median` ms (p90 a third above it). */
function stat(runs: number, median: number): WireCostStat {
  return { totalMs: BigInt(Math.round(runs * median * 1.08)), medianMs: BigInt(median), p90Ms: BigInt(Math.round(median * 1.33)) };
}

interface LaneSpec {
  lane: string;
  event: string;
  runs: number;
  wall: number;
  /** Median CPU ms, and the runs that carried it (all of them when omitted); none: wall only. */
  cpu?: { median: number; runs?: number };
  real?: number;
  pr?: number;
  flaky?: number;
  lastRealDaysAgo?: number;
  share: number;
  candidate?: boolean;
  noTests?: boolean;
  hosts?: string[];
}

function lane(spec: LaneSpec, windowDays: number, withCpu: boolean, now: number): WireLaneCost {
  const cpuRuns = withCpu && spec.cpu ? (spec.cpu.runs ?? spec.runs) : 0;
  const real = spec.real ?? 0;
  const pr = spec.pr ?? 0;
  const flaky = spec.flaky ?? 0;
  return {
    project: FIXTURE_PROJECT,
    lane: spec.lane,
    event: spec.event,
    runs: BigInt(spec.runs),
    runsPerDay: spec.runs / windowDays,
    wall: stat(spec.runs, spec.wall),
    cpu: cpuRuns > 0 ? stat(cpuRuns, spec.cpu!.median) : undefined,
    cpuRuns: BigInt(cpuRuns),
    failedRuns: BigInt(real + pr + flaky),
    realFailedRuns: BigInt(real),
    prFailedRuns: BigInt(pr),
    flakyRuns: BigInt(flaky),
    lastRealFailureAt: spec.lastRealDaysAgo === undefined ? undefined : timestampFromMs(now - spec.lastRealDaysAgo * DAY - 3 * 60 * MINUTE),
    hosts: spec.hosts ?? ["ci-runner-1", "ci-runner-2"],
    costShare: spec.share,
    // CPU only when every run carried it (control-plane#5228): a lane with CPU on some runs ranks by wall.
    costBasis: cpuRuns > 0 && cpuRuns === spec.runs ? "cpu" : "wall",
    candidate: spec.candidate ?? false,
    noTests: spec.noTests ?? false,
  };
}

interface TestSpec {
  dir: string;
  name: string;
  lanes: string[];
  runs: number;
  median: number;
  real?: number;
  pr?: number;
  /** Failures that were flakes or host failures. */
  flaky?: number;
  state?: number;
  lastRealDaysAgo?: number;
  share: number;
  candidate?: boolean;
}

function test(spec: TestSpec, windowDays: number, now: number): WireCaseCost {
  const real = spec.real ?? 0;
  const pr = spec.pr ?? 0;
  return {
    test: fixtureTestKey(spec.dir, spec.name, 40),
    project: FIXTURE_PROJECT,
    lanes: spec.lanes,
    runs: BigInt(spec.runs),
    runsPerDay: spec.runs / windowDays,
    duration: stat(spec.runs, spec.median),
    failures: BigInt(real + pr + (spec.flaky ?? 0)),
    realFailures: BigInt(real),
    prFailures: BigInt(pr),
    flakeState: spec.state ?? WireFlakeState.HEALTHY,
    lastRealFailureAt: spec.lastRealDaysAgo === undefined ? undefined : timestampFromMs(now - spec.lastRealDaysAgo * DAY),
    costShare: spec.share,
    candidate: spec.candidate ?? false,
  };
}

/** shopfront's lanes over 30 days, costliest first: what `full` ranks. */
function laneSpecs(): LaneSpec[] {
  return [
    { lane: "e2e", event: "main", runs: 120, wall: 9 * MINUTE, cpu: { median: 31 * MINUTE }, real: 2, flaky: 3, lastRealDaysAgo: 6, share: 0.3 },
    { lane: "integration", event: "pr", runs: 540, wall: 4 * MINUTE + 10 * SECOND, cpu: { median: 14 * MINUTE, runs: 410 }, pr: 7, flaky: 1, share: 0.22 },
    { lane: "integration-slow", event: "release", runs: 60, wall: 18 * MINUTE, cpu: { median: 52 * MINUTE }, share: 0.14, candidate: true },
    { lane: "unit", event: "pr", runs: 540, wall: 2 * MINUTE, cpu: { median: 9 * MINUTE }, pr: 12, lastRealDaysAgo: 11, real: 1, share: 0.12 },
    { lane: "lint-golangci", event: "pr", runs: 540, wall: 3 * MINUTE, cpu: { median: 7 * MINUTE }, share: 0.09, candidate: true, noTests: true },
    { lane: "e2e-visual", event: "main", runs: 30, wall: 12 * MINUTE, share: 0.05 },
    { lane: "generate", event: "pr", runs: 540, wall: 40 * SECOND, cpu: { median: 70 * SECOND }, pr: 2, share: 0.04, noTests: true },
    { lane: "unit", event: "", runs: 14, wall: 2 * MINUTE + 20 * SECOND, cpu: { median: 8 * MINUTE }, share: 0.04, hosts: ["laptop-7f3a"] },
  ];
}

/** shopfront's costliest tests over 30 days. Per-test cost is wall time. */
function testSpecs(): TestSpec[] {
  return [
    { dir: "e2e", name: "TestCheckoutFlow", lanes: ["e2e"], runs: 120, median: 2 * MINUTE + 40 * SECOND, real: 1, lastRealDaysAgo: 6, share: 0.11 },
    { dir: "internal/search", name: "TestSearchIndexRebuild", lanes: ["integration", "integration-slow"], runs: 600, median: 48 * SECOND, share: 0.09, candidate: true },
    { dir: "internal/billing", name: "TestRefund", lanes: ["unit", "integration"], runs: 1080, median: 22 * SECOND, pr: 3, share: 0.06 },
    { dir: "internal/jobs", name: "TestSyncJob", lanes: ["integration"], runs: 540, median: 31 * SECOND, flaky: 4, state: WireFlakeState.FLAKY, share: 0.05, candidate: true },
    { dir: "internal/webhooks", name: "TestWebhookReplay", lanes: ["integration"], runs: 540, median: 9 * SECOND, real: 2, lastRealDaysAgo: 3, share: 0.03 },
    { dir: "internal/media", name: "TestImageResize", lanes: ["unit"], runs: 554, median: 6 * SECOND, share: 0.02 },
  ];
}

/**
 * GetTestCost for `project` in `scenario`, over the request's window and gate,
 * as of `now` (the Tests fixtures' fixed clock; a preview passes its pack's).
 */
export function fixtureCostWire(
  scenario: Exclude<CostScenario, "absent">,
  req: Pick<CostRequest, "windowDays" | "event">,
  { now = FIXTURE_NOW, project = FIXTURE_PROJECT }: { now?: number; project?: string } = {}
): WireCostResponse {
  const days = req.windowDays || 30;
  // The window scales the counts: a 7-day window ran about a quarter of what 30 days did.
  const scale = days / 30;
  const since = timestampFromMs(now - days * DAY);
  if (scenario === "empty") {
    return { since, lanes: [], tests: [], totals: { runs: 0n, wallMs: 0n, cpuMs: 0n, cpuRuns: 0n, testMs: 0n }, minTestMs: 100n, notes: [] };
  }
  const withCpu = scenario !== "no-cpu";
  const caughtAll = scenario === "no-candidates";
  const kept = laneSpecs().filter((spec) => !req.event || spec.event === req.event);
  // Shares are of the window's cost under the gate asked for: one gate's lanes share all of it.
  const whole = kept.reduce((total, spec) => total + spec.share, 0) || 1;
  const lanes = kept
    .map((spec) => ({ ...spec, share: spec.share / whole, runs: Math.max(1, Math.round(spec.runs * scale)), ...(caughtAll && spec.candidate ? { candidate: false, real: 1, lastRealDaysAgo: 2 } : {}) }))
    .map((spec) => ({ ...lane(spec, days, withCpu, now), project }));
  const tests = testSpecs()
    .map((spec) => ({ ...spec, runs: Math.max(1, Math.round(spec.runs * scale)), ...(caughtAll && spec.candidate ? { candidate: false, pr: 1 } : {}) }))
    .map((spec) => ({ ...test(spec, days, now), project }));
  const sum = (values: bigint[]) => values.reduce((a, b) => a + b, 0n);
  const cpuRuns = sum(lanes.map((l) => l.cpuRuns));
  return {
    since,
    lanes,
    tests,
    totals: {
      runs: sum(lanes.map((l) => l.runs)),
      wallMs: sum(lanes.map((l) => l.wall?.totalMs ?? 0n)),
      cpuMs: sum(lanes.map((l) => l.cpu?.totalMs ?? 0n)),
      cpuRuns,
      testMs: sum(tests.map((t) => t.duration?.totalMs ?? 0n)),
    },
    minTestMs: 100n,
    notes: withCpu
      ? ["Per-test durations under 100 ms are not rolled up.", "Test medians and p90s are estimated from half-octave buckets, within about 41%.", "pr-check runs carry no branch or PR number yet: a PR-check failure may be a PR that updated the test (control-plane#5219)."]
      : ["No run in this window carried CPU time: every row is ranked by wall time."],
  };
}
