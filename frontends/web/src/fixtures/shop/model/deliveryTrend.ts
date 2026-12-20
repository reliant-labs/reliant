// Copyright (c) 2026 Reliant Labs

/**
 * shop's delivery trend and value stream (GetDeliveryTrend,
 * ListDeliveryChanges) over the SAME ledger as model/delivery.ts: the
 * promotions demoLedger lists, classified the way control-plane's
 * internal/dora classifies them, bucketed by UTC day or ISO week, grouped by
 * environment or workload, and each release's commits walked to every
 * environment they reached. The series of no grouping totals what shopDora
 * says for the same scope, as the server's does.
 */

import type {
  DeliveryBucket,
  DeliveryChange,
  DeliveryChangeStage,
  DeliveryChangesPage,
  DeliveryGroupBy,
  DeliveryTrend,
  DeliveryTrendSeries,
  DoraPoint,
} from "@/services/controlPlane/observability/deliveryTypes";
import type { TimeWindow } from "@/services/controlPlane/observability/types";

import {
  commitAgeMs,
  DAY,
  DEMO_ENV_IDS,
  DEMO_RELEASES,
  DEMO_REPO,
  DEMO_SERVICE_NAMES,
  demoLedger,
  demoRelease,
  HOUR,
  MINUTE,
  type DemoLedgerEntry,
} from "../shopStory";

const ENV_NAME: Record<string, string> = { "env-dev": "dev", "env-staging": "staging", "env-prod": "prod" };

/** Newest release first, as DEMO_RELEASES lists them: a higher rank is an older release. */
const rankOf = (version: string) => DEMO_RELEASES.findIndex((r) => r.version === version);

type Classified = DemoLedgerEntry & { class: "deployment" | "rollback" | "reapply" };

/**
 * One environment's promotions as one workload saw them (or the whole
 * environment, for `workload` null): the whole-release promotions plus the
 * scoped ones naming the workload, each judged against what that stream was
 * running. A recorded rollback, or a release older than the running one, is a
 * rollback; the running release again is a re-apply.
 */
function classifyStream(entries: DemoLedgerEntry[]): Classified[] {
  let running: string | null = null;
  return entries.map((p) => {
    const older = running !== null && rankOf(p.version) > rankOf(running);
    const cls: Classified["class"] = p.kind === "rollback" || older ? "rollback" : p.version === running ? "reapply" : "deployment";
    running = p.version;
    return { ...p, class: cls };
  });
}

function streamOf(now: number, envId: string, workload: string | null): Classified[] {
  const entries = demoLedger(now).filter((p) => p.envId === envId && (!p.targets.length || (workload !== null && p.targets.includes(workload))));
  return classifyStream(entries);
}

const median = (xs: number[]) => {
  if (!xs.length) return null;
  const s = [...xs].sort((a, b) => a - b);
  const m = Math.floor(s.length / 2);
  return s.length % 2 ? s[m]! : (s[m - 1]! + s[m]!) / 2;
};

/** A release's head commit time (every shop release records one). */
const commitTimeOf = (now: number, version: string) => now - commitAgeMs(demoRelease(version)!, 0);

/** The four figures over [startMs, endMs) for the streams given. */
function pointOf(now: number, streams: Classified[][], startMs: number, endMs: number, failureHours: number): DoraPoint {
  let deployments = 0;
  let rollbacks = 0;
  let reapplies = 0;
  let failed = 0;
  const leads: number[] = [];
  const restores: number[] = [];
  for (const stream of streams) {
    stream.forEach((p, index) => {
      if (p.atMs < startMs || p.atMs >= endMs) return;
      if (p.class === "rollback") rollbacks += 1;
      if (p.class === "reapply") reapplies += 1;
      if (p.class !== "deployment") return;
      deployments += 1;
      leads.push(p.atMs - commitTimeOf(now, p.version));
      const next = stream[index + 1];
      if (next && next.class === "rollback" && next.atMs - p.atMs <= failureHours * HOUR) {
        failed += 1;
        restores.push(next.atMs - p.atMs);
      }
    });
  }
  return {
    startMs,
    endMs,
    deployments,
    rollbacks,
    reapplies,
    failedChanges: failed,
    changeFailureRate: deployments ? failed / deployments : null,
    leadTimeMeasured: leads.length,
    leadTimeUnknown: 0,
    leadTimeMedianMs: median(leads),
    timeToRestoreMedianMs: median(restores),
  };
}

/** The buckets of `window`: UTC days, or ISO weeks from Monday; the first and last clipped to the window. */
function bucketsOf(window: TimeWindow, bucket: DeliveryBucket): { startMs: number; endMs: number }[] {
  const out: { startMs: number; endMs: number }[] = [];
  let start = Math.floor(window.startMs / DAY) * DAY;
  if (bucket === "week") start -= ((new Date(start).getUTCDay() + 6) % 7) * DAY;
  const width = bucket === "week" ? 7 * DAY : DAY;
  for (let edge = start; edge < window.endMs; edge += width) {
    out.push({ startMs: Math.max(edge, window.startMs), endMs: Math.min(edge + width, window.endMs) });
  }
  return out;
}

const goHours = (h: number) => `${h}h0m0s`;

export const SHOP_DELIVERY_DEFINITIONS = {
  deploymentFrequency:
    "Deployments per day: promotions in the window that put a different release in an environment, summed across the environments in scope and divided by the window length in days. A rollback (a promotion recorded as one, or of a release older than the one running) and a re-apply of the release already running are not deployments.",
  leadTime:
    "Time from the release's source commit time to its promotion (promoted_at), over the deployments in the window whose commit time is known. Deployments whose release recorded no commit time are counted as unknown and excluded; no value is inferred for them.",
  changeFailureRate: (h: number) =>
    `Share of deployments in the window that were rolled back within ${goHours(h)} of being promoted (a promotion recorded as a rollback, or of a release older than the one running).`,
  timeToRestore: (h: number) =>
    `Time from a failed change's promotion to the rollback that restored the previous release, over the failed changes in the window (a failed change is one rolled back within ${goHours(h)} of being promoted). Measured from the release ledger; it does not use alerts.`,
  workloads:
    "A workload's deployments are the whole-release promotions of its environment plus the scoped ones whose targets name it, each classified against what that workload was running; a whole-release promotion counts once for every workload it moved, so the figures do not sum to the environment's.",
};

export interface ShopTrendRequest {
  envIds: string[];
  window?: TimeWindow;
  bucket?: DeliveryBucket;
  groupBy: DeliveryGroupBy;
  workloads: string[];
  failureHours: number;
}

/** GetDeliveryTrend over shop's ledger. */
export function shopTrend(now: number, req: ShopTrendRequest): DeliveryTrend {
  const window = req.window ?? { startMs: now - 30 * DAY, endMs: now };
  const bucket = req.bucket ?? ((window.endMs - window.startMs) / DAY <= 92 ? "day" : "week");
  const envIds = req.envIds.length ? DEMO_ENV_IDS.filter((id) => req.envIds.includes(id)) : [...DEMO_ENV_IDS];
  const byWorkload = req.groupBy === "workload" || req.workloads.length > 0;
  const workloads = req.workloads.length ? DEMO_SERVICE_NAMES.filter((w) => req.workloads.includes(w)) : [...DEMO_SERVICE_NAMES];
  const buckets = bucketsOf(window, bucket);
  const seriesOf = (groupKey: string, label: string, project: string, streams: Classified[][]): DeliveryTrendSeries => ({
    groupKey,
    label,
    project,
    points: buckets.map((b) => pointOf(now, streams, b.startMs, b.endMs, req.failureHours)),
    total: pointOf(now, streams, window.startMs, window.endMs, req.failureHours),
    failureDefinition: SHOP_DELIVERY_DEFINITIONS.changeFailureRate(req.failureHours),
  });
  const streamsFor = (ids: readonly string[]) => ids.flatMap((envId) => (byWorkload ? workloads.map((w) => streamOf(now, envId, w)) : [streamOf(now, envId, null)]));
  let series: DeliveryTrendSeries[];
  if (req.groupBy === "environment") {
    series = envIds.map((envId) => seriesOf(envId, ENV_NAME[envId] ?? envId, "shop", streamsFor([envId])));
  } else if (req.groupBy === "workload") {
    series = workloads.map((w) => seriesOf(w, w, "", envIds.map((envId) => streamOf(now, envId, w)))).sort((a, b) => a.groupKey.localeCompare(b.groupKey));
  } else {
    series = [seriesOf("", "", "", streamsFor(envIds))];
  }
  return {
    windowStartMs: window.startMs,
    windowEndMs: window.endMs,
    bucket,
    groupBy: req.groupBy,
    failureWindowHours: req.failureHours,
    series,
    truncated: false,
    definitions: {
      deploymentFrequency: SHOP_DELIVERY_DEFINITIONS.deploymentFrequency,
      leadTime: SHOP_DELIVERY_DEFINITIONS.leadTime,
      changeFailureRate: SHOP_DELIVERY_DEFINITIONS.changeFailureRate(req.failureHours),
      timeToRestore: SHOP_DELIVERY_DEFINITIONS.timeToRestore(req.failureHours),
      workloads: byWorkload ? SHOP_DELIVERY_DEFINITIONS.workloads : "",
    },
  };
}

// ── The value stream ─────────────────────────────────────────────────────────

/**
 * The pull request each shop commit was squash-merged from. The deps bump went
 * straight to main, so it is a commit change, as a direct push reads.
 */
const PR_OF: Readonly<Record<string, number>> = {
  "9c2e41d07a3f": 418,
  "51ab0e9c11d2": 418,
  e7d93a2b5c18: 412,
  a40f6c2d9e77: 409,
  c51f08e3a96b: 401,
  "8d3e17b42a90": 398,
  "07e2b9d4f1a0": 391,
};

export const SHOP_CHANGES_DEFINITION =
  "A change is a pull request a release's recorded commit range merged (read from its commit subjects), a commit of the range naming none, or the release's own commit when it recorded no range. Committed is its oldest commit; promoted is the first deployment to an environment of its release or a later one; verified and regressed are that promotion's release-health verdict; rolled back is a rollback within the failure window. A regressed, rolled-back or alert stage fails the change only when that environment's DORA policy counts it.";

/** The window the after side of a release-health check closes at, after its promotion (the server's default). */
const VERDICT_AFTER_MS = 15 * MINUTE;

function stagesOf(now: number, version: string, cutMs: number, oldestCommitMs: number, envIds: readonly string[], failureHours: number): DeliveryChangeStage[] {
  const base = { envId: "", envName: "", releaseVersion: version, promotionId: "", targets: [] as string[], alertRule: "", countsAsFailure: false };
  const stages: DeliveryChangeStage[] = [
    { ...base, kind: "committed", atMs: oldestCommitMs, releaseVersion: "" },
    { ...base, kind: "release_cut", atMs: cutMs },
  ];
  const rank = rankOf(version);
  for (const envId of envIds) {
    const stream = demoLedger(now).filter((p) => p.envId === envId);
    // The first deployment there of this release, or of a later one (lower rank) cut on top of it.
    const first = stream.find((p) => p.atMs >= cutMs && rankOf(p.version) <= rank);
    if (!first) continue;
    const where = { envId, envName: first.envName, releaseVersion: first.version, promotionId: first.promotionId, targets: [...first.targets], alertRule: "", countsAsFailure: false };
    stages.push({ ...where, kind: "promoted", atMs: first.atMs });
    if (first.gate !== "none") {
      const verdictAt = first.atMs + VERDICT_AFTER_MS;
      // No shop environment declares a DORA policy, so a regression is shown but does not fail the change: the default counts rollbacks only.
      if (verdictAt <= now) stages.push({ ...where, kind: first.gate.status === "passed" ? "verified" : "regressed", atMs: verdictAt });
    }
    if (!first.targets.length) {
      const next = stream.find((p) => p.atMs > first.atMs && !p.targets.length);
      if (next && next.kind === "rollback" && rankOf(next.version) > rank && next.atMs - first.atMs <= failureHours * HOUR) {
        stages.push({ ...where, kind: "rolled_back", atMs: next.atMs, promotionId: next.promotionId, countsAsFailure: true });
      }
    }
  }
  return stages.sort((a, b) => (a.atMs ?? 0) - (b.atMs ?? 0));
}

/** Every change of every shop release cut in `window`, newest release first, newest commit first within one. */
export function shopChangesAll(now: number, envIds: string[], window: TimeWindow, failureHours: number): DeliveryChange[] {
  const scoped = envIds.length ? DEMO_ENV_IDS.filter((id) => envIds.includes(id)) : [...DEMO_ENV_IDS];
  const out: DeliveryChange[] = [];
  for (const release of DEMO_RELEASES) {
    const cutMs = now - release.age;
    if (cutMs < window.startMs || cutMs > window.endMs) continue;
    const groups = new Map<string, { pr: number; commits: { sha: string; subject: string; author: string; index: number }[] }>();
    release.commits.forEach((commit, index) => {
      const pr = PR_OF[commit.sha] ?? 0;
      const key = pr ? `pr-${pr}` : `commit-${commit.sha}`;
      const group = groups.get(key) ?? { pr, commits: [] };
      group.commits.push({ ...commit, index });
      groups.set(key, group);
    });
    for (const [key, group] of groups) {
      const head = group.commits[0]!;
      const commits = group.commits.map((c) => ({ sha: c.sha, subject: c.subject, author: c.author, timeMs: now - commitAgeMs(release, c.index) }));
      const oldest = Math.min(...commits.map((c) => c.timeMs!));
      const stages = stagesOf(now, release.version, cutMs, oldest, scoped, failureHours);
      out.push({
        id: `rel-${release.version}/${key}`,
        kind: group.pr ? "pull_request" : "commit",
        prNumber: group.pr,
        repository: DEMO_REPO,
        title: head.subject,
        author: head.author,
        commits,
        project: "shop",
        releaseId: `rel-${release.version}`,
        releaseVersion: release.version,
        stages,
        failed: stages.some((s) => s.countsAsFailure),
      });
    }
  }
  return out;
}

/** ListDeliveryChanges over shop's ledger: a page of `pageSize` (50 by default), the token an offset. */
export function shopChanges(
  now: number,
  req: { envIds: string[]; window?: TimeWindow; pageSize: number; pageToken: string; failureHours: number }
): DeliveryChangesPage {
  const all = shopChangesAll(now, req.envIds, req.window ?? { startMs: now - 30 * DAY, endMs: now }, req.failureHours);
  const offset = Number(req.pageToken) || 0;
  const size = req.pageSize || 50;
  const page = all.slice(offset, offset + size);
  const envIds = req.envIds.length ? DEMO_ENV_IDS.filter((id) => req.envIds.includes(id)) : [...DEMO_ENV_IDS];
  const failureDefinitions = Object.fromEntries(envIds.map((id) => [id, SHOP_DELIVERY_DEFINITIONS.changeFailureRate(req.failureHours)]));
  return { changes: page, nextPageToken: offset + size < all.length ? String(offset + size) : "", definition: SHOP_CHANGES_DEFINITION, failureDefinitions };
}
