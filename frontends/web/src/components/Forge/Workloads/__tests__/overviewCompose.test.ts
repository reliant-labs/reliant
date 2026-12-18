// Copyright (c) 2026 Reliant Labs

import { describe, expect, it } from "vitest";

import type { ReleaseRecord } from "@/services/forge/releases";

import type { TestsAttentionItem } from "../../Tests/surfaces/surfacesModel";
import { collapseTestsAttention, compareAttention, groupReleases } from "../overviewCompose";
import type { AttentionItem } from "../workloadModel";

const item = (key: string, kind: AttentionItem["kind"], tone: AttentionItem["tone"]): AttentionItem => ({
  key,
  kind,
  tone,
  subject: key,
  what: "",
  envName: "prod",
  detail: "",
  workload: kind === "alert" ? null : key,
});

const tests = (key: string, names: string[], subject = "", what = ""): TestsAttentionItem => ({ key, tone: "warning", subject, what, detail: "", href: "/", tests: names });

const release = (project: string, version: string, createdAt: string): ReleaseRecord =>
  ({ project, version, createdAt, subject: `${project} ${version}`, author: "maya" }) as ReleaseRecord;

describe("compareAttention", () => {
  it("ranks a crash, then a failing gate, then an alert, then a degraded workload", () => {
    const items = [item("degraded", "workload", "warning"), item("alert", "alert", "warning"), item("migrate", "job", "danger"), item("crash", "workload", "danger")];
    expect([...items].sort(compareAttention).map((candidate) => candidate.key)).toEqual(["crash", "migrate", "alert", "degraded"]);
  });
});

describe("collapseTestsAttention", () => {
  it("makes the same flaky test in three apps ONE amber row naming the newest and how many more", () => {
    const rows = collapseTestsAttention([
      { app: "shop", name: "shop", items: [tests("tests/flaky-recent", ["TestCreateOrder_RetryOnTimeout"])] },
      { app: "billing", name: "billing", items: [tests("tests/flaky-recent", ["TestCharge"])] },
      { app: "search", name: "search", items: [tests("tests/flaky-recent", ["TestReindex"])] },
    ]);
    expect(rows).toEqual([
      {
        kind: "flaky",
        key: "tests/flaky",
        tone: "warning",
        subject: "Flaky tests",
        where: "in 3 apps",
        detail: "TestCreateOrder_RetryOnTimeout +2",
        apps: ["shop", "billing", "search"],
      },
    ]);
  });

  it("names the one app a kind is in, and keeps the kinds apart, flaky first", () => {
    const rows = collapseTestsAttention([
      { app: "shop", name: "shop", items: [tests("tests/coverage", [], "Coverage on main", "fell 3.0 points"), tests("tests/flaky-recent", ["TestA", "TestB"])] },
      { app: "billing", name: "billing", items: [] },
    ]);
    expect(rows.map((row) => [row.key, row.where, row.detail])).toEqual([
      ["tests/flaky", "in shop", "TestA +1"],
      ["tests/coverage", "in shop", "Coverage on main fell 3.0 points"],
    ]);
  });

  it("has nothing to say when no app has a Tests row", () => {
    expect(collapseTestsAttention([{ app: "shop", name: "shop", items: [] }])).toEqual([]);
  });
});

describe("groupReleases", () => {
  const apps = new Map([
    ["shop", { name: "shop", live: { "v1.8.4": ["dev"], "v1.8.3": ["prod", "staging"] } as Record<string, string[]> }],
    ["billing", { name: "billing", live: { "v1.8.3": ["dev"] } as Record<string, string[]> }],
  ]);
  const group = (releases: ReleaseRecord[], limit = 5) =>
    groupReleases(
      releases,
      (candidate) => apps.get(candidate.project),
      (app, candidate) => app.live[candidate.version] ?? [],
      limit
    );

  it("lists a version shipped to several apps once, with every app and everywhere it is live", () => {
    const rows = group([
      release("shop", "v1.8.4", "2026-12-17T10:00:00Z"),
      release("billing", "v1.8.4", "2026-12-17T09:59:00Z"),
      release("shop", "v1.8.3", "2026-12-16T10:00:00Z"),
      release("billing", "v1.8.3", "2026-12-16T09:00:00Z"),
    ]);
    expect(rows.map((row) => row.version)).toEqual(["v1.8.4", "v1.8.3"]);
    expect(rows[0]!.apps.map(({ app }) => app.name)).toEqual(["shop", "billing"]);
    expect(rows[0]!.newest.project).toBe("shop");
    expect(rows[1]!.live).toEqual(["dev", "prod", "staging"]);
  });

  it("leaves out an app it does not know and stops at the limit", () => {
    const rows = group([release("ledger", "v9.0.0", "2026-12-18T00:00:00Z"), release("shop", "v1.8.4", "2026-12-17T00:00:00Z"), release("shop", "v1.8.3", "2026-12-16T00:00:00Z")], 1);
    expect(rows.map((row) => row.version)).toEqual(["v1.8.4"]);
  });
});
