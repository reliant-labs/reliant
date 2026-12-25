// Copyright (c) 2026 Reliant Labs

/**
 * How the Overview composes what it lists (console revamp U6), free of React:
 * one app's Overview and the Overview across several (Workloads/blend) rank,
 * collapse and group the same way.
 *
 *   compareAttention       "Needs attention" by severity: what is broken
 *                          (a crash, a failing gate) before what is firing,
 *                          before what is degraded.
 *   collapseTestsAttention each app's Tests rows as ONE row per kind across
 *                          the apps: the same flaky test in three apps is one
 *                          amber row, not three blocks.
 *   groupReleases          a version shipped to several apps is one release
 *                          row naming every app it shipped to.
 */

import type { ReleaseRecord } from "@/services/forge/releases";

import { orderEnvs } from "../Console/envOrder";
import type { TestsAttentionItem } from "../Tests/surfaces/surfacesModel";
import type { AttentionItem } from "./workloadModel";

// ── Needs attention, by severity ────────────────────────────────────────────

/**
 * An item's place in "Needs attention", lowest first:
 *
 *   0  a workload that is broken (crash-looping, failing: tone danger)
 *   1  a failing gate: a job whose latest run failed (a migration, a check)
 *   2  an alert firing
 *   3  a degraded workload (tone warning)
 *
 * Tests rows follow all of these; they are their own list (TestsAttentionRows,
 * collapseTestsAttention).
 */
export function attentionSeverity(item: AttentionItem): number {
  if (item.kind === "alert") return 2;
  if (item.tone === "danger") return item.kind === "job" ? 1 : 0;
  return 3;
}

/** Worst first (attentionSeverity); a stable sort keeps attentionItems' own order within a rank. */
export function compareAttention(a: AttentionItem, b: AttentionItem): number {
  return attentionSeverity(a) - attentionSeverity(b);
}

// ── Tests rows across apps ──────────────────────────────────────────────────

export type TestsRowKind = "flaky" | "suspected" | "quarantine" | "coverage";

/** One kind of Tests row, across every app that has it. */
export interface TestsSummaryRow {
  kind: TestsRowKind;
  key: string;
  /** Always amber: a test is never the crash loop's red. */
  tone: "warning";
  /** Named in bold: "Flaky tests". */
  subject: string;
  /** After the subject: "in 3 apps", "in shop". */
  where: string;
  /** The muted detail: the newest test and how many more ("TestCreateOrder_RetryOnTimeout +2"). */
  detail: string;
  /** The apps it covers, by app name, in the page's order. */
  apps: string[];
}

const KIND_ORDER: readonly TestsRowKind[] = ["flaky", "suspected", "quarantine", "coverage"];
const KIND_SUBJECT: Record<TestsRowKind, string> = {
  flaky: "Flaky tests",
  suspected: "Suspected flaky tests",
  quarantine: "Quarantines overdue",
  coverage: "Coverage fell",
};

/** Which kind a Tests row is, from its key (surfacesModel testsAttentionItems). */
export function testsRowKind(item: Pick<TestsAttentionItem, "key">): TestsRowKind {
  if (item.key === "tests/flaky-recent") return "flaky";
  if (item.key === "tests/suspected") return "suspected";
  if (item.key.startsWith("tests/quarantine/")) return "quarantine";
  return "coverage";
}

/**
 * Every app's Tests rows (in the page's app order) as one row per kind,
 * flaky first. `name` is how the page names an app ("shop"); a kind only one
 * app has says which, several say how many.
 */
export function collapseTestsAttention(byApp: readonly { app: string; name: string; items: readonly TestsAttentionItem[] }[]): TestsSummaryRow[] {
  const kinds = new Map<TestsRowKind, { apps: { app: string; name: string }[]; names: string[]; first: TestsAttentionItem; count: number }>();
  for (const { app, name, items } of byApp) {
    for (const item of items) {
      const kind = testsRowKind(item);
      const entry = kinds.get(kind) ?? { apps: [], names: [], first: item, count: 0 };
      if (!entry.apps.some((candidate) => candidate.app === app)) entry.apps.push({ app, name });
      const tests = item.tests ?? [];
      entry.names.push(...tests);
      entry.count += tests.length || 1;
      kinds.set(kind, entry);
    }
  }
  return KIND_ORDER.flatMap((kind) => {
    const entry = kinds.get(kind);
    if (!entry) return [];
    const lead = entry.names[0] ?? `${entry.first.subject} ${entry.first.what}`;
    return [
      {
        kind,
        key: `tests/${kind}`,
        tone: "warning" as const,
        subject: KIND_SUBJECT[kind],
        where: entry.apps.length === 1 ? `in ${entry.apps[0]!.name}` : `in ${entry.apps.length} apps`,
        detail: entry.count > 1 ? `${lead} +${entry.count - 1}` : lead,
        apps: entry.apps.map((candidate) => candidate.app),
      },
    ];
  });
}

// ── Releases across apps ────────────────────────────────────────────────────

/** One version as "Recent releases" lists it: every app it shipped to, and where it is live in each. */
export interface ReleaseGroup<A> {
  version: string;
  /** The newest of its apps' releases: when, what it changed and who cut it. */
  newest: ReleaseRecord;
  apps: { app: A; release: ReleaseRecord; live: string[] }[];
  /** Every environment it is live in, in any of its apps, in the console's environment order. */
  live: string[];
}

/**
 * `releases` (newest first) as one row per version, at most `limit` rows. A
 * release whose app `appOf` does not know is left out. `liveOf` names the
 * environments a release is live in, in its app.
 */
export function groupReleases<A>(
  releases: readonly ReleaseRecord[],
  appOf: (release: ReleaseRecord) => A | undefined,
  liveOf: (app: A, release: ReleaseRecord) => readonly string[],
  limit: number
): ReleaseGroup<A>[] {
  const groups = new Map<string, ReleaseGroup<A>>();
  for (const release of releases) {
    const app = appOf(release);
    if (app === undefined) continue;
    let group = groups.get(release.version);
    if (!group) {
      if (groups.size >= limit) continue;
      group = { version: release.version, newest: release, apps: [], live: [] };
      groups.set(release.version, group);
    }
    const live = [...liveOf(app, release)];
    group.apps.push({ app, release, live });
    group.live = orderEnvs([...new Set([...group.live, ...live])]);
  }
  return [...groups.values()];
}
