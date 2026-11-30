// Copyright (c) 2026 Reliant Labs

/**
 * The scorecard's pure rules (scorecardModel.ts): coverage weighted by
 * statements, never averaged and never mixed with lines; the change on the
 * window before; which environment a row reads; twins told apart; and the
 * sort, with rows that have no figure last whichever way.
 */

import { describe, expect, it } from "vitest";

import type { PortfolioCoverage } from "@/services/controlPlane/tests/types";

import {
  combinedCoverage,
  displayNames,
  envForRow,
  errorChange,
  errorChangeWords,
  isActive,
  shortPath,
  sortRows,
  type ScorecardRow,
} from "../scorecardModel";

const cov = (lang: string, covered: number, statements: number, granularity = "statement"): PortfolioCoverage => ({
  lang,
  granularity,
  combined: { covered, statements, percent: (covered / statements) * 100 },
  projects: 1,
});

describe("combinedCoverage", () => {
  it("weights by statements across languages, where an average of percents would not", () => {
    // Go 900 / 1,000 (90%) and TypeScript 10 / 100 (10%): 910 / 1,100 = 82.7%, not the 50% an average says.
    const combined = combinedCoverage([cov("go", 900, 1_000), cov("ts", 10, 100)])!;
    expect(combined.covered).toBe(910);
    expect(combined.statements).toBe(1_100);
    expect(combined.percent).toBeCloseTo(82.727, 2);
    expect(combined.parts.map((part) => part.name)).toEqual(["Go", "TypeScript"]);
  });

  it("lists line-counted languages beside it, never summed in", () => {
    const combined = combinedCoverage([cov("go", 50, 100), cov("py", 1, 1_000, "line")])!;
    expect(combined.percent).toBe(50);
    expect(combined.byLine).toEqual([{ lang: "py", name: "Python", percent: 0.1 }]);
  });

  it("is null with nothing counted by statement", () => {
    expect(combinedCoverage(undefined)).toBeNull();
    expect(combinedCoverage([cov("py", 1, 10, "line")])).toBeNull();
  });
});

describe("errorChange", () => {
  it("compares the window with the one before", () => {
    expect(errorChangeWords(errorChange(528, 143)!)).toBe("↑ 3.7×");
    expect(errorChangeWords(errorChange(60, 100)!)).toBe("↓ 40%");
    expect(errorChangeWords(errorChange(5, 0)!)).toBe("new");
    expect(errorChangeWords(errorChange(0, 5)!)).toBe("none now");
    expect(errorChangeWords(errorChange(101, 100)!)).toBe("flat");
    expect(errorChange(null, 3)).toBeNull();
  });
});

describe("envForRow", () => {
  const envs = [{ name: "staging" }, { name: "live" }];
  it("reads the named environment, and prod falls back to the first", () => {
    expect(envForRow([...envs, { name: "prod" }], "prod")?.name).toBe("prod");
    expect(envForRow(envs, "prod")?.name).toBe("staging");
    expect(envForRow(envs, "live")?.name).toBe("live");
    expect(envForRow(envs, "dev")).toBeUndefined();
  });
});

describe("displayNames", () => {
  it("names twins by their path, and leaves every other name alone", () => {
    const names = displayNames([
      { key: "a", name: "taskapp", app: "taskapp", path: "/home/alex/code/taskapp" },
      { key: "b", name: "taskapp", app: "taskapp", path: "/Users/alex/work/taskapp" },
      { key: "c", name: "shop", app: "shop", path: "/home/alex/shop" },
    ]);
    expect([...names.values()]).toEqual(["taskapp (~/code/taskapp)", "taskapp (~/work/taskapp)", "shop"]);
    expect(shortPath("/srv/x")).toBe("/srv/x");
  });
});

function row(key: string, extra: Partial<ScorecardRow> = {}): ScorecardRow {
  return {
    project: { key, name: key, app: key, deployed: true },
    label: key,
    env: { id: `${key}-prod`, name: "prod", preview: false, verdict: "converged", release: "", links: [], loading: false, unread: false },
    requests: 10,
    errors: 0,
    priorErrors: 0,
    p95: 100,
    p50: 10,
    errorTrend: null,
    tests: undefined,
    vulns: undefined,
    costNanos: null,
    hasReleases: false,
    ...extra,
  };
}

describe("sortRows", () => {
  const rows = [row("a", { errors: 3, p95: 50 }), row("b", { errors: 9, p95: 400 }), row("c", { requests: 0, errors: 0 }), row("d", { project: { key: "d", name: "d", app: "d", deployed: false } })];

  it("sorts by the column, the rows with no figure last either way", () => {
    expect(sortRows(rows, { key: "errors", dir: "desc" }).map((r) => r.label)).toEqual(["b", "a", "c", "d"]);
    expect(sortRows(rows, { key: "errors", dir: "asc" }).map((r) => r.label)).toEqual(["c", "a", "b", "d"]);
    // c had no traffic: no p95, so last with d.
    expect(sortRows(rows, { key: "p95", dir: "asc" }).map((r) => r.label)).toEqual(["a", "b", "c", "d"]);
    expect(sortRows(rows, { key: "p95", dir: "desc" }).map((r) => r.label)).toEqual(["b", "a", "c", "d"]);
  });

  it("calls a project active when deployed, tested or released", () => {
    const idle = row("e", { project: { key: "e", name: "e", app: "e", deployed: false } });
    expect(isActive(idle)).toBe(false);
    expect(isActive({ ...idle, hasReleases: true })).toBe(true);
    expect(isActive(rows[0]!)).toBe(true);
  });
});
