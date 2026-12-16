// Copyright (c) 2026 Reliant Labs

import { describe, expect, it } from "vitest";

import { dashboardsLegacyGroupKey, legacyGroupMiddleware, legacyGroupSearch, mlLegacyGroupKey, runsLegacyGroupKey } from "../legacyGroupKey";

const GROUP_ID = "6f1c2d3e-4a5b-4c6d-8e7f-901a2b3c4d5e";
const EVAL_RUN = "/forge/ml/evals/runs/ev-1";

describe("legacyGroupSearch: an old page-local ?group= moves to the page's key", () => {
  it("moves the value and keeps every other key", () => {
    expect(legacyGroupSearch({ group: "experiment", projects: "p1", q: "lr" }, mlLegacyGroupKey("/forge/ml/runs"))).toEqual({ projects: "p1", q: "lr", groupBy: "experiment" });
  });

  it("leaves a project group alone", () => {
    expect(legacyGroupSearch({ group: GROUP_ID }, mlLegacyGroupKey("/forge/ml/runs"))).toBeNull();
    expect(legacyGroupSearch({ group: GROUP_ID }, runsLegacyGroupKey)).toBeNull();
    expect(legacyGroupSearch({ group: "grp-storefront" }, dashboardsLegacyGroupKey)).toBeNull();
    expect(legacyGroupSearch({ state: ["failed"] }, runsLegacyGroupKey)).toBeNull();
  });

  it("lets a page key already in the URL win", () => {
    expect(legacyGroupSearch({ group: false, groupRepeats: true }, runsLegacyGroupKey)).toEqual({ groupRepeats: true });
  });

  it("workflow runs: group=false is groupRepeats=false", () => {
    expect(legacyGroupSearch({ group: false, range: "7d" }, runsLegacyGroupKey)).toEqual({ range: "7d", groupRepeats: false });
  });

  it("dashboards: a list section is section", () => {
    expect(legacyGroupSearch({ group: "services" }, dashboardsLegacyGroupKey)).toEqual({ section: "services" });
  });

  it("ML: every grouping is groupBy; an eval run's slice beside task is slice", () => {
    for (const value of ["experiment", "category", "severity", "none", "nodes"]) expect(mlLegacyGroupKey("/forge/ml/recommendations")(value, {})).toBe("groupBy");
    expect(legacyGroupSearch({ task: "mmlu", group: "stem" }, mlLegacyGroupKey(EVAL_RUN))).toEqual({ task: "mmlu", slice: "stem" });
    // Without a task, or off an eval run, or a project group id: the shell's group.
    expect(legacyGroupSearch({ group: "stem" }, mlLegacyGroupKey(EVAL_RUN))).toBeNull();
    expect(legacyGroupSearch({ task: "x", group: "stem" }, mlLegacyGroupKey("/forge/ml/runs"))).toBeNull();
    expect(legacyGroupSearch({ task: "mmlu", group: GROUP_ID }, mlLegacyGroupKey(EVAL_RUN))).toBeNull();
  });
});

describe("legacyGroupMiddleware: the redirect away from an old ?group= does not get it back", () => {
  const middleware = legacyGroupMiddleware(runsLegacyGroupKey);
  const leaving = (from: Record<string, unknown>, to: Record<string, unknown>) => middleware({ search: from, next: () => ({ ...to }) });

  it("names group as undefined when the URL being left holds an old page value", () => {
    const next = leaving({ group: false, projects: "p1" }, { groupRepeats: false, projects: "p1" });
    expect(next).toEqual({ groupRepeats: false, projects: "p1", group: undefined });
    expect("group" in next).toBe(true);
  });

  it("leaves a project group to be carried, and a next search that names group as it is", () => {
    expect("group" in leaving({ group: "6f1c2d3e-4a5b-4c6d-8e7f-901a2b3c4d5e" }, { state: ["failed"] })).toBe(false);
    expect(leaving({ group: false }, { group: "g1" })).toEqual({ group: "g1" });
  });
});
