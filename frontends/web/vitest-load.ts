// How much longer than vitest's idle-box 5s a test may take on this host
// (vite.config.ts, "Vitest sizing"). The factor is read once, when vitest
// loads its config, so the sample must already show the load the run will
// meet:
//  - the busiest of the 1-, 5- and 15-minute load averages, not the 1-minute
//    alone: on a shared machine whose load sustains for hours, a quiet minute
//    at start-up gave a 5s budget to a run that then met load 2-3x the core
//    count (reliant merge gate, 2026-11-25: MobileNewChat 649ms alone, timed
//    out at 5000ms; orgInterceptor 1.0s alone, 18.9s in the gate);
//  - under a `forge test capture` lane (the merge gate's web step and the
//    release gate's web lane), at least 3x: those gates start vitest beside
//    typecheck, vet and the Go tests, a load the averages cannot show yet
//    because it starts with vitest.
// Scaling a timeout never weakens an assertion: a test that passes takes the
// time it takes, and only a hang waits longer to fail.
export const MAX_LOAD_FACTOR = 6;
export const GATE_LANE_MIN_FACTOR = 3;

export function timeoutLoadFactor(loadavg: readonly number[], cores: number, inGateLane: boolean): number {
  const peak = Math.max(0, ...loadavg.filter((n) => Number.isFinite(n)));
  const byLoad = Math.ceil(peak / Math.max(1, cores));
  const floor = inGateLane ? GATE_LANE_MIN_FACTOR : 1;
  return Math.min(MAX_LOAD_FACTOR, Math.max(floor, byLoad));
}

export const BASE_TEST_TIMEOUT_MS = 5_000;

/** What raising one test file's limits needs of vitest and Testing Library. */
export interface FileTimeoutHost {
  setConfig: (config: { testTimeout: number; hookTimeout: number }) => void;
  setAsyncUtilTimeout: (ms: number) => void;
  log: (line: string) => void;
}

/**
 * The factor above is read once, when vitest loads its config, and a long run
 * can meet far more load later (2027-01-01: a test took 11.6s against the 10s
 * a run started with, as the load went from ~75 to ~150 on 48 cores). So
 * src/test/setup.ts asks again before each test file, and raises that file's
 * limits when the load now gives more than the run started with. It only
 * raises, from the run's start value; vitest resets the config after each file.
 * A raised limit is said, so a test that has become slow does not hide behind
 * it. `startMs` 0 or NaN, or an explicit VITEST_TIMEOUT_MS: nothing changes.
 */
export function raiseFileTimeout(
  env: { startMs: number; explicitTimeout: boolean; explicitAsyncUtil: boolean },
  loadavg: readonly number[],
  cores: number,
  host: FileTimeoutHost,
): void {
  const ms = BASE_TEST_TIMEOUT_MS * timeoutLoadFactor(loadavg, cores, false);
  if (env.explicitTimeout || !(env.startMs > 0) || ms <= env.startMs) return;
  host.setConfig({ testTimeout: ms, hookTimeout: Math.max(10_000, ms * 2) });
  if (!env.explicitAsyncUtil) host.setAsyncUtilTimeout(Math.round(ms / 2));
  host.log(`test timeout raised to ${ms}ms for this file (run started at ${env.startMs}ms): load ${Math.round(Math.max(...loadavg))} on ${cores} CPUs`);
}
