// Copyright (c) 2026 Reliant Labs

/**
 * What the Queues page draws, as pure functions of GetMlQueues: the header
 * numbers, one row per cluster queue × flavor, the pending workloads by
 * classified reason, and pod-start stages as bar segments and Gantt rows
 * (also used by Inference's cold start).
 */

import { MlCollection, MlPendingReason, type MlClusterQueue, type MlFlavorQuota, type MlPendingWorkload, type MlPodStart, type MlPodStartWaterfall, type MlQueuesSummary } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";

import type { BarSegment, GanttRow, GanttStateStyle } from "../kit";
import { fmtBytes } from "../kit/format";
import { pendingReasonOf } from "../kit/labels";

/** A wait, short: "0s", "41s", "3m 10s", "18m", "1h 12m", "2d 4h". */
export function fmtWait(seconds: number | undefined | null): string {
  if (seconds === undefined || seconds === null || !Number.isFinite(seconds)) return "—";
  const s = Math.max(0, Math.round(seconds));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 10) return s % 60 ? `${m}m ${s % 60}s` : `${m}m`;
  if (m < 60) return `${m}m`;
  const h = Math.floor(m / 60);
  if (h < 48) return m % 60 ? `${h}h ${m % 60}m` : `${h}h`;
  return `${Math.floor(h / 24)}d ${h % 24}h`;
}

/**
 * Whether a flavor's quota (nominal, borrowing limit, lendable, borrowed) is
 * known. Only NOT_COLLECTED says it is not: a server older than the field
 * sends UNSPECIFIED with the quota it had, so that reads as collected.
 * `used` is collected either way.
 */
export type QuotaState = "collected" | "not-collected" | "not-applicable";

export const quotaStateOf = (f: Pick<MlFlavorQuota, "quotaCollection">): QuotaState =>
  f.quotaCollection === MlCollection.NOT_COLLECTED ? "not-collected" : f.quotaCollection === MlCollection.NOT_APPLICABLE ? "not-applicable" : "collected";

export interface QueueRow {
  key: string;
  queue: MlClusterQueue;
  flavor: string;
  resource: string;
  quota: QuotaState;
  /** What would report the quota while it is not collected. */
  missingSource: string;
  nominal: number;
  used: number;
  borrowed: number;
  lendable: number;
  borrowingLimit: number;
  /** used / (nominal + borrowing limit): how full it can get; null when the quota is not known. */
  fill: number | null;
}

/** One row per (queue, flavor, resource): most queues have one GPU flavor. */
export function queueRows(queues: readonly MlClusterQueue[]): QueueRow[] {
  return queues.flatMap((q) =>
    q.flavors.map((f) => {
      const quota = quotaStateOf(f);
      return {
        key: q.flavors.length > 1 ? `${q.id}#${f.flavor}#${f.resource}` : q.id,
        queue: q,
        flavor: f.flavor,
        resource: f.resource,
        quota,
        missingSource: f.missingSource,
        nominal: f.nominal,
        used: f.used,
        borrowed: f.borrowed,
        lendable: f.lendable,
        borrowingLimit: f.borrowingLimit,
        fill: quota !== "collected" ? null : f.nominal + f.borrowingLimit > 0 ? f.used / (f.nominal + f.borrowingLimit) : 0,
      };
    }),
  );
}

/** Whether every flavor of the queue has its quota (fair share needs it). */
export const queueQuotaKnown = (q: MlClusterQueue) => q.flavors.every((f) => quotaStateOf(f) === "collected");

export interface QuotaGap {
  /** What would report the quota. */
  source: string;
  /** The queues whose quota it would report, by name. */
  queues: string[];
}

/** The queues whose quota is not collected, by what would report it. */
export function quotaGaps(queues: readonly MlClusterQueue[]): QuotaGap[] {
  const by = new Map<string, Set<string>>();
  for (const q of queues) {
    for (const f of q.flavors) {
      if (quotaStateOf(f) !== "not-collected") continue;
      const set = by.get(f.missingSource) ?? new Set<string>();
      set.add(q.name);
      by.set(f.missingSource, set);
    }
  }
  return [...by.entries()].map(([source, names]) => ({ source, queues: [...names].sort() }));
}

/** A resource amount: GPUs and CPUs as counts (up to 2 decimals), memory as bytes. */
export function fmtQuantity(value: number, resource: string): string {
  if (resource === "memory" || resource.endsWith("-memory")) return fmtBytes(value);
  return Number.isInteger(value) ? String(value) : String(Math.round(value * 100) / 100);
}

const GPU_RESOURCE = "nvidia.com/gpu";

/** The flavor as a cell names it: the flavor alone for GPUs, with its resource otherwise. */
export const flavorLabel = (r: Pick<QueueRow, "flavor" | "resource">) => (!r.resource || r.resource === GPU_RESOURCE ? r.flavor : `${r.flavor} · ${r.resource}`);

/** The stable key a reason filter uses in the URL (`?filter=insufficient-quota`). */
export const reasonKey = (reason: MlPendingReason) => pendingReasonOf(reason).label.toLowerCase().replace(/\s+/g, "-");

export interface ReasonCount {
  reason: MlPendingReason;
  key: string;
  label: string;
  workloads: number;
  gpus: number;
}

/** Pending workloads by classified reason, most GPUs first. */
export function reasonCounts(pending: readonly MlPendingWorkload[]): ReasonCount[] {
  const by = new Map<MlPendingReason, ReasonCount>();
  for (const p of pending) {
    const row = by.get(p.reason) ?? { reason: p.reason, key: reasonKey(p.reason), label: pendingReasonOf(p.reason).label, workloads: 0, gpus: 0 };
    row.workloads++;
    row.gpus += p.gpus;
    by.set(p.reason, row);
  }
  return [...by.values()].sort((a, b) => b.gpus - a.gpus);
}

const REASON_HELP: Partial<Record<MlPendingReason, string>> = {
  [MlPendingReason.UNSPECIFIED]: "Kueue has not admitted it, and its message (which says why) is not in the cluster inventory, so the wait is not classified.",
  [MlPendingReason.INACTIVE_QUEUE]: "Its LocalQueue or ClusterQueue is inactive (its Active condition is False): Kueue admits nothing from it until the queue is active again.",
};

/** Kueue's message for a pending workload, or what its reason means when the server sent none. */
export const reasonText = (p: Pick<MlPendingWorkload, "reason" | "reasonMessage">) => p.reasonMessage || REASON_HELP[p.reason] || "";

/** The GPUs a pending workload asks for, "—" when the server did not read its resource requests. */
export const pendingGpus = (p: Pick<MlPendingWorkload, "gpus" | "flavor">) => (p.gpus > 0 ? `${p.gpus}${p.flavor ? `×${p.flavor}` : ""}` : "—");

/** The pending workloads a reason filter keeps (all when unset or unknown). */
export function filterPending(pending: readonly MlPendingWorkload[], filter: string | undefined): MlPendingWorkload[] {
  if (!filter || !pending.some((p) => reasonKey(p.reason) === filter)) return [...pending];
  return pending.filter((p) => reasonKey(p.reason) === filter);
}

/** What the selection (`?sel`) names: a queue, a pending workload, or nothing. */
export function selectionOf(sel: string | undefined, queues: readonly MlClusterQueue[], pending: readonly MlPendingWorkload[]): { queue?: MlClusterQueue; workload?: MlPendingWorkload } {
  if (!sel) return {};
  const queue = queues.find((q) => q.id === sel);
  if (queue) return { queue };
  const workload = pending.find((p) => p.subject?.id === sel || p.name === sel);
  return workload ? { workload, queue: queues.find((q) => q.id === workload.queueId) } : {};
}

/**
 * The header numbers. Proto3 cannot tell an unset count from 0, so two are
 * read as unknown rather than 0: free GPUs at 0 while some queue's quota is
 * not collected (the server derives them from quota), and GPUs demanded at 0
 * while workloads wait (the server reads them from each Workload's resource
 * requests, which an older collector does not ship).
 */
export function summaryNumbers(s: MlQueuesSummary | undefined, queues: readonly MlClusterQueue[] = []) {
  const pending = s?.pending ?? 0;
  const demanded = s?.gpusDemanded ?? 0;
  const free = s?.gpusFree ?? 0;
  const demandedKnown = demanded > 0 || pending === 0;
  const freeKnown = free > 0 || !queues.some((q) => q.flavors.some((f) => quotaStateOf(f) === "not-collected"));
  return {
    pending,
    demanded,
    free,
    demandedKnown,
    freeKnown,
    shortfall: demandedKnown && freeKnown ? Math.max(0, demanded - free) : 0,
    waitP50: s?.waitP50Seconds ?? NaN,
    waitP95: s?.waitP95Seconds ?? NaN,
    preemptions: s?.preemptions24h ?? 0,
    lost: s?.gpuHoursLost24h ?? NaN,
  };
}

// ── Pod start ─────────────────────────────────────────────────────────────────

/** The stages' colours, in the order a pod goes through them. */
export const POD_START_STATES: Record<string, GanttStateStyle> = {
  queued: { label: "Queued (Kueue)", fill: "hsl(var(--muted-foreground) / 0.35)", hatched: true },
  scheduling: { label: "Scheduling", fill: "hsl(var(--chart-6))" },
  "node provisioning": { label: "Node provisioning", fill: "hsl(var(--chart-5))" },
  "sandbox/init": { label: "Sandbox / init", fill: "hsl(var(--chart-4))" },
  "image pull": { label: "Image pull", fill: "hsl(var(--chart-3))" },
  "model load": { label: "Model load", fill: "hsl(var(--chart-2))" },
  ready: { label: "Ready", fill: "hsl(var(--chart-1))" },
};

const STAGE_COLOR: Record<string, number> = { scheduling: 5, "node provisioning": 4, "sandbox/init": 3, "image pull": 2, "model load": 1, ready: 0 };

/** Pod-start stages as bar segments by p50 (empty stages dropped). */
export function podStartSegments(ps: MlPodStart | undefined): BarSegment[] {
  if (!ps) return [];
  return ps.stages
    .filter((s) => s.p50Seconds > 0)
    .map((s) => ({ label: s.stage, value: s.p50Seconds, ...(s.stage === "queued" ? { tone: "neutral" as const } : { color: STAGE_COLOR[s.stage] ?? 0 }), title: `${s.stage}: p50 ${s.p50Seconds}s, p95 ${s.p95Seconds}s — ${s.topCause}` }));
}

/** The stage that costs most at p50. */
export function topStage(ps: MlPodStart | undefined) {
  if (!ps || ps.stages.length === 0) return undefined;
  return [...ps.stages].sort((a, b) => b.p50Seconds - a.p50Seconds)[0];
}

/** Waterfalls as Gantt rows on a seconds axis (offsets from each pod's creation). */
export function podStartGantt(waterfalls: readonly MlPodStartWaterfall[], labelOf?: (w: MlPodStartWaterfall) => { label: string; sub?: string; href?: string }): { rows: GanttRow[]; to: number } {
  let to = 1;
  const rows = waterfalls.map((w) => {
    const l = labelOf?.(w) ?? { label: w.pod };
    const spans = w.stages
      .filter((s) => s.seconds > 0)
      .map((s) => {
        to = Math.max(to, s.startSeconds + s.seconds);
        return { start: s.startSeconds, end: s.startSeconds + s.seconds, state: s.stage in POD_START_STATES ? s.stage : "ready", title: `${s.stage}: ${Math.round(s.seconds)}s${s.detail ? ` — ${s.detail}` : ""}`, href: l.href };
      });
    return { id: w.pod, label: l.label, sub: l.sub, spans };
  });
  return { rows, to };
}
