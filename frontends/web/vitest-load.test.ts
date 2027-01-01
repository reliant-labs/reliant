import { describe, expect, it } from "vitest";
import { GATE_LANE_MIN_FACTOR, MAX_LOAD_FACTOR, raiseFileTimeout, timeoutLoadFactor } from "./vitest-load";

describe("timeoutLoadFactor", () => {
  it("is 1x on an idle host outside a gate", () => {
    expect(timeoutLoadFactor([0.5, 0.4, 0.3], 16, false)).toBe(1);
  });

  it("follows the busiest average, so a quiet minute does not hide sustained load", () => {
    // 48 cores: the 1-minute average alone says 1x, the 15-minute one 3x.
    expect(timeoutLoadFactor([20, 90, 115], 48, false)).toBe(3);
  });

  it("gives a gate lane at least 3x, for the load that starts with vitest", () => {
    expect(timeoutLoadFactor([1, 1, 1], 48, true)).toBe(GATE_LANE_MIN_FACTOR);
    expect(timeoutLoadFactor([250, 200, 180], 48, true)).toBe(MAX_LOAD_FACTOR);
  });

  it("is capped at 6x, and ignores averages a platform cannot report", () => {
    expect(timeoutLoadFactor([1000, 1000, 1000], 4, false)).toBe(MAX_LOAD_FACTOR);
    expect(timeoutLoadFactor([Number.NaN, 0, 0], 0, false)).toBe(1);
  });
});

describe("raiseFileTimeout", () => {
  const started = { startMs: 10_000, explicitTimeout: false, explicitAsyncUtil: false };
  function file(load: number, env = started) {
    const got = { config: [] as unknown[], waits: [] as number[], lines: [] as string[] };
    raiseFileTimeout(env, [load, 40, 40], 48, {
      setConfig: (c) => got.config.push(c),
      setAsyncUtilTimeout: (ms) => got.waits.push(ms),
      log: (l) => got.lines.push(l),
    });
    return got;
  }
  const untouched = { config: [], waits: [], lines: [] };

  it("raises a file that starts under more load than the run did, and says so", () => {
    expect(file(150)).toEqual({
      config: [{ testTimeout: 20_000, hookTimeout: 40_000 }],
      waits: [10_000],
      lines: ["test timeout raised to 20000ms for this file (run started at 10000ms): load 150 on 48 CPUs"],
    });
  });

  it("leaves the next file at the run's start value once the load falls, never below it", () => {
    file(150);
    expect(file(75)).toEqual(untouched);
    expect(file(1)).toEqual(untouched);
    // And it is the start value each file is raised from, not the last one's.
    const raised = [{ testTimeout: 20_000, hookTimeout: 40_000 }];
    expect(file(150).config).toEqual(raised);
    expect(file(150).config).toEqual(raised);
  });

  it("keeps an explicit VITEST_TIMEOUT_MS, and a wait budget set by hand", () => {
    expect(file(150, { ...started, explicitTimeout: true })).toEqual(untouched);
    expect(file(150, { ...started, explicitAsyncUtil: true }).waits).toEqual([]);
    expect(file(150, { ...started, startMs: Number.NaN })).toEqual(untouched);
  });
});
