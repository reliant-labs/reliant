// Copyright (c) 2025 Reliant Labs

/**
 * The Overview's and the workload page's model: pure functions over what
 * ObservabilityService.ListWorkloads / GetWorkload return, so every rule the
 * pages apply is one testable line rather than a branch in JSX.
 *
 * THE HEALTH VERDICT IS THE SERVER'S. Workload.health is computed once, on the
 * control plane, from the deploy ledger, the replica counts and the restarts
 * (WorkloadHealth in the proto). Nothing here re-derives it from restarts or
 * events: the list, the detail page, the environment strip and "Needs
 * attention" all read the same field, so they cannot disagree.
 */

import type { StatusTone } from "@/components/forge-ui/status";
import type { AlertInstance } from "@/services/controlPlane/observability/alertingTypes";
import type {
  DeclaredSpecGap,
  DeclaredWorkload,
  ResourceUsage,
  Workload,
  WorkloadContainer,
  WorkloadHealth,
  WorkloadJob,
  WorkloadKind,
  WorkloadPod,
} from "@/services/controlPlane/observability/types";

import type { ObjectDelta, ReleaseComparison, ReleasePromotion } from "@/services/forge/releases";
import type { RangePreset } from "@/services/controlPlane/observability/window";

import { ENV_ALL } from "../Console/envScope";
import { alertService } from "../Observability/Home/homeModel";
import { checksOf, promoterOf, type ChecksSummary } from "../Releases/releaseModel";
import { HEALTH_STATUS, healthStatusOf } from "./health";
import { jobFailurePhrase } from "./plainHealth";

export { HEALTH_STATUS, healthStatusOf };

// ── Vocabulary ──────────────────────────────────────────────────────────────

/** The workload page's tabs, in order (the URL's `tab`). */
export const WORKLOAD_TABS = ["overview", "logs", "traces", "profiles", "events", "history", "config"] as const;
export type WorkloadTab = (typeof WORKLOAD_TABS)[number];

/** The Overview's filters, as the URL spells them. */
export const OVERVIEW_STATUS_FILTERS = ["attention"] as const;
export const OVERVIEW_KIND_FILTERS = ["deployment", "statefulset", "daemonset", "job", "cronjob", "process"] as const;

/** Worst first: the order "Needs attention" and a status filter rank by. */
const HEALTH_RANK: Record<WorkloadHealth, number> = {
  crash_looping: 0,
  degraded: 1,
  pending: 2,
  unknown: 3,
  suspended: 4,
  healthy: 5,
};

export const KIND_LABEL: Record<WorkloadKind, string> = {
  deployment: "Deployment",
  statefulset: "StatefulSet",
  daemonset: "DaemonSet",
  cronjob: "CronJob",
  job: "Job",
  unknown: "",
};

/** A Job or CronJob runs to completion: it belongs in the Jobs table, never in Services. */
export function isJobKind(kind: WorkloadKind): boolean {
  return kind === "job" || kind === "cronjob";
}

/** What someone should look at: a degraded or crash-looping workload. Pending is a rollout in flight, not a fault. */
export function needsAttention(workload: Pick<Workload, "health">): boolean {
  return workload.health === "degraded" || workload.health === "crash_looping";
}

// ── Figures ─────────────────────────────────────────────────────────────────

/** "2/3" ready of desired, "2" when nothing says how many are wanted, "—" when nothing is known. */
export function replicasText(workload: Pick<Workload, "readyReplicas" | "desiredReplicas">): string {
  const { readyReplicas: ready, desiredReplicas: desired } = workload;
  if (desired !== null) return `${ready ?? 0}/${desired}`;
  return ready !== null ? String(ready) : "—";
}

/** Whether fewer replicas are ready than wanted. */
export function replicasShort(workload: Pick<Workload, "readyReplicas" | "desiredReplicas">): boolean {
  return workload.desiredReplicas !== null && (workload.readyReplicas ?? 0) < workload.desiredReplicas;
}

/** The most recent termination across the containers: the reason the restarts column names. */
export function lastExitOf(workload: Pick<Workload, "containers">): { reason: string; atMs: number | null } | null {
  let best: WorkloadContainer | null = null;
  for (const c of workload.containers) {
    if (!c.lastTerminatedReason) continue;
    if (!best || (c.lastTerminatedAtMs ?? 0) > (best.lastTerminatedAtMs ?? 0)) best = c;
  }
  return best ? { reason: best.lastTerminatedReason, atMs: best.lastTerminatedAtMs } : null;
}

/**
 * The container closest to its limit for one resource — the one a meter in a
 * one-row-per-workload table should show. A container with no limit ranks
 * below any that has one.
 */
export function worstUsage(workload: Pick<Workload, "containers">, resource: "cpu" | "memory"): ResourceUsage | null {
  let best: ResourceUsage | null = null;
  for (const c of workload.containers) {
    const usage = c[resource];
    if (!usage) continue;
    if (!best || (usage.limitUtilizationLatest ?? -1) > (best.limitUtilizationLatest ?? -1)) best = usage;
  }
  return best;
}

/** "41s", "3m 12s", "1h 4m" — a Job's duration. */
export function formatSeconds(seconds: number): string {
  const s = Math.max(0, Math.round(seconds));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return s % 60 ? `${m}m ${s % 60}s` : `${m}m`;
  const h = Math.floor(m / 60);
  return m % 60 ? `${h}h ${m % 60}m` : `${h}h`;
}

/** "250m", "1 core", "1.5 cores" from millicores; "" for an undeclared 0. */
export function formatMillicores(millicores: number): string {
  if (!millicores) return "";
  if (millicores < 1000) return `${millicores}m`;
  const cores = millicores / 1000;
  return `${Number.isInteger(cores) ? cores : cores.toFixed(1)} ${cores === 1 ? "core" : "cores"}`;
}

/** "512Mi", "1Gi" — Kubernetes' binary units, as the declaration spells them; "" for an undeclared 0. */
export function formatQuantityBytes(bytes: number): string {
  if (!bytes) return "";
  const units = ["", "Ki", "Mi", "Gi", "Ti"];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1 && Number.isInteger(value / 1024)) {
    value /= 1024;
    unit += 1;
  }
  if (unit === 0 && bytes >= 1024) {
    // Not a whole number of KiB: round to the nearest MiB-ish unit for display.
    while (value >= 1024 && unit < units.length - 1) {
      value /= 1024;
      unit += 1;
    }
    return `${value.toFixed(1)}${units[unit]}`;
  }
  return `${value}${units[unit]}`;
}

/** A pod's age: since it was first seen, to its last sample when it is gone. */
export function podAgeMs(pod: Pick<WorkloadPod, "state" | "firstSeenMs" | "lastSeenMs">, now: number): number | null {
  if (pod.firstSeenMs === null) return null;
  const end = pod.state === "running" ? now : (pod.lastSeenMs ?? now);
  return Math.max(0, end - pod.firstSeenMs);
}

/** "5m", "3h", "2d" — an age, without "ago". */
export function formatAge(ms: number): string {
  const minutes = Math.floor(ms / 60_000);
  if (minutes < 1) return "<1m";
  if (minutes < 60) return `${minutes}m`;
  const hours = Math.floor(minutes / 60);
  if (hours < 48) return `${hours}h`;
  return `${Math.floor(hours / 24)}d`;
}

// ── Rows ────────────────────────────────────────────────────────────────────

/**
 * A row of the Services table: an observed workload, or — for an environment
 * Reliant does not place, where nothing may report — a workload its last
 * recorded render DECLARES and nothing has observed (`unobserved`).
 */
export type ServiceRow = Workload & { unobserved?: boolean };

/** A declared-only row: no verdict, no figures, said as what it is. */
function unobservedRow(env: StripEnv, name: string): ServiceRow {
  return {
    envId: env.id,
    envName: env.name,
    workload: name,
    namespace: "",
    serviceVersion: "",
    replicasObserved: 0,
    restartsInWindow: 0,
    containers: [],
    latestWarning: null,
    kind: "unknown",
    health: "unknown",
    healthReason: "Declared by the last recorded render; nothing has observed it",
    healthCause: "none",
    healthDetail: "",
    readyReplicas: null,
    desiredReplicas: null,
    releaseVersion: "",
    releaseBasis: "none",
    pods: [],
    declared: null,
    unobserved: true,
  };
}

/**
 * The long-running workloads in scope, by name and then environment. For an
 * environment Reliant does not place (self-managed), every workload its render
 * declares that sent no telemetry is listed too, as unobserved: an empty list
 * would read as "this environment runs nothing".
 */
export function serviceRows(workloads: readonly Workload[], env: string, envs: readonly StripEnv[]): ServiceRow[] {
  const envOrder = envs.map((candidate) => candidate.name);
  const order = (name: string) => {
    const index = envOrder.indexOf(name);
    return index < 0 ? envOrder.length : index;
  };
  const observed: ServiceRow[] = workloads.filter((w) => !isJobKind(w.kind) && (env === ENV_ALL || w.envName === env));
  const unobserved = envs
    .filter((candidate) => !candidate.placed && (env === ENV_ALL || candidate.name === env))
    .flatMap((candidate) =>
      candidate.declared
        .filter((name) => !workloads.some((w) => w.envName === candidate.name && w.workload === name))
        .map((name) => unobservedRow(candidate, name))
    );
  return [...observed, ...unobserved].sort((a, b) => a.workload.localeCompare(b.workload) || order(a.envName) - order(b.envName));
}

/** One declared Job in one environment: its latest run, and how its recent runs went. */
export interface JobRow {
  key: string;
  envName: string;
  workload: string;
  latest: WorkloadJob;
  runs: number;
  failedRuns: number;
}

/** The latest run per (environment, job), newest first. The list arrives newest first, so the first run seen is the latest. */
export function jobRows(jobs: readonly WorkloadJob[], env: string): JobRow[] {
  const rows = new Map<string, JobRow>();
  for (const job of jobs) {
    if (env !== ENV_ALL && job.envName !== env) continue;
    const key = `${job.envName}/${job.workload}`;
    const row = rows.get(key);
    if (row) {
      row.runs += 1;
      if (job.result === "failed") row.failedRuns += 1;
    } else {
      rows.set(key, { key, envName: job.envName, workload: job.workload, latest: job, runs: 1, failedRuns: job.result === "failed" ? 1 : 0 });
    }
  }
  return [...rows.values()];
}

export const JOB_STATUS: Record<WorkloadJob["result"], { tone: StatusTone; label: string }> = {
  succeeded: { tone: "success", label: "Succeeded" },
  failed: { tone: "danger", label: "Failed" },
  running: { tone: "neutral", label: "Running" },
  unknown: { tone: "neutral", label: "Unknown" },
};

/**
 * The server's verdict for a Job or CronJob, in a run's words, for when no
 * run is in the window. The server judges a job on its runs (its latest
 * run, else what the deploy ledger last saw), never on its replicas: a
 * completed run with no pod running is healthy, which reads "Succeeded" — or
 * "Scheduled" for a CronJob, whose healthy is "installed, between runs".
 */
const JOB_VERDICT: Record<WorkloadHealth, { tone: StatusTone; label: string }> = {
  healthy: { tone: "success", label: "Succeeded" },
  degraded: { tone: "danger", label: "Failed" },
  crash_looping: { tone: "danger", label: "Failing" },
  pending: { tone: "neutral", label: "Running" },
  suspended: { tone: "neutral", label: "Suspended" },
  unknown: { tone: "neutral", label: "Unknown" },
};

/**
 * How a Job or CronJob reads (owner, 2026-11-24: a completed job read yellow
 * on the Overview because no pod of it was running). Its latest run decides
 * when one is in the window — succeeded, failed, running — else the server's
 * verdict in a run's words. Never its replicas: a job has no replica claim.
 */
export function jobStatusOf(workload: Pick<Workload, "kind" | "health">, latest: WorkloadJob | null): { tone: StatusTone; label: string } {
  if (latest && latest.result !== "unknown") return JOB_STATUS[latest.result];
  if (workload.kind === "cronjob" && workload.health === "healthy") return { tone: "success", label: "Scheduled" };
  return JOB_VERDICT[workload.health];
}

/** The latest run of each (environment, job), keyed `env/workload`, from ListWorkloads' runs (newest first). */
export function latestRunsByWorkload(jobs: readonly WorkloadJob[]): Map<string, WorkloadJob> {
  return new Map(jobRows(jobs, ENV_ALL).map((row) => [row.key, row.latest] as const));
}

export type StatusFilter = (typeof OVERVIEW_STATUS_FILTERS)[number];
export type KindFilter = (typeof OVERVIEW_KIND_FILTERS)[number];

export interface ServiceFilters {
  q?: string;
  status?: StatusFilter;
  kind?: KindFilter;
}

export function filterServices(rows: readonly ServiceRow[], filters: ServiceFilters): ServiceRow[] {
  const q = filters.q?.trim().toLowerCase() ?? "";
  return rows.filter(
    (w) =>
      (!q || w.workload.toLowerCase().includes(q) || w.releaseVersion.toLowerCase().includes(q)) &&
      (filters.status !== "attention" || needsAttention(w)) &&
      (!filters.kind || w.kind === filters.kind)
  );
}

/** The kinds present among `rows`, for the kind filter's options. */
export function kindsOf(rows: readonly Workload[]): KindFilter[] {
  const kinds = new Set<KindFilter>();
  for (const w of rows) if (w.kind === "deployment" || w.kind === "statefulset" || w.kind === "daemonset") kinds.add(w.kind);
  return [...kinds].sort();
}

// ── Needs attention ─────────────────────────────────────────────────────────

export interface AttentionItem {
  key: string;
  tone: StatusTone;
  kind: "alert" | "workload" | "job";
  /** The workload, job or alert rule named in bold. */
  subject: string;
  /** What is wrong, after the subject: "crash-looping", "failed", "firing". */
  what: string;
  envName: string;
  /** The muted figure on the right: "14 restarts", "Failed after exhausting its retries", "since 52m". */
  detail: string;
  /** For a workload or job, its name (the page it opens); for an alert, null (the Alerts page). */
  workload: string | null;
  /**
   * When the trouble was last seen, for linking it to the promotion before it:
   * a workload's latest warning, a job run's start. Absent when nothing
   * timestamps it.
   */
  troubleAtMs?: number;
  /** The release the workload or job run was on, "" when unknown. */
  release?: string;
  /** Over a set of apps (hooks/appSet.tsx), an alert's member: its environment is the merged one. */
  app?: string;
}

/**
 * What needs someone, worst first: alerts firing, then crash-looping and
 * degraded workloads, then Jobs whose latest run failed. A Job that failed and
 * then succeeded is recovered and is not listed.
 */
export function attentionItems(
  workloads: readonly Workload[],
  jobs: readonly JobRow[],
  firing: readonly AlertInstance[],
  envNameOf: (envId: string) => string | undefined,
  now: number
): AttentionItem[] {
  const items: AttentionItem[] = [];
  for (const alert of firing) {
    const since = alert.firingAtMs ? Math.max(0, now - alert.firingAtMs) : null;
    items.push({
      key: `alert/${alert.envId}/${alert.fingerprint || alert.rule}`,
      tone: "warning",
      kind: "alert",
      subject: alert.rule,
      what: "firing",
      envName: envNameOf(alert.envId) ?? "",
      detail: since === null ? (alertService(alert) ?? "") : `for ${formatAge(since)}`,
      workload: null,
      ...(alert.app ? { app: alert.app } : {}),
    });
  }
  const unhealthy = workloads.filter((w) => !isJobKind(w.kind) && needsAttention(w));
  unhealthy.sort((a, b) => HEALTH_RANK[a.health] - HEALTH_RANK[b.health] || b.restartsInWindow - a.restartsInWindow || a.workload.localeCompare(b.workload));
  for (const w of unhealthy) {
    const status = HEALTH_STATUS[w.health];
    items.push({
      key: `workload/${w.envName}/${w.workload}`,
      tone: status.tone,
      kind: "workload",
      subject: w.workload,
      what: status.label.toLowerCase(),
      envName: w.envName,
      detail: w.healthReason || (w.restartsInWindow ? `${w.restartsInWindow} restarts` : ""),
      workload: w.workload,
      troubleAtMs: w.latestWarning?.timeMs || undefined,
      release: w.releaseVersion,
    });
  }
  for (const job of jobs) {
    if (job.latest.result !== "failed") continue;
    items.push({
      key: `job/${job.key}`,
      tone: "danger",
      kind: "job",
      subject: job.workload,
      what: "failed",
      envName: job.envName,
      detail: jobFailurePhrase(job.latest.reason),
      workload: job.workload,
      troubleAtMs: job.latest.startedAtMs ?? undefined,
      release: job.latest.releaseVersion,
    });
  }
  return items;
}

// ── The environment strip ───────────────────────────────────────────────────

export interface StripEnv {
  id: string;
  name: string;
  /** The release live there, "" when nothing was promoted. */
  release: string;
  /** Over a set of apps (hooks/appSet.tsx), every member's release live there; absent: `release` alone. */
  releases?: string[];
  promotedAt?: string;
  promotedBy: string;
  preview: boolean;
  /** Reliant places (hosts) it: persistent or preview. A self-managed environment is not placed. */
  placed: boolean;
  /** The workloads its last recorded render declares, by name. */
  declared: string[];
}

export interface StripCell {
  env: StripEnv;
  tone: StatusTone;
  label: string;
  services: number;
  failedJobs: number;
  /** Nothing reports from it: no workload and no job in the window. */
  silent: boolean;
}

/** One cell per environment: its worst workload, its live release, and its failed jobs. */
export function stripCell(env: StripEnv, workloads: readonly Workload[], jobs: readonly JobRow[]): StripCell {
  const mine = workloads.filter((w) => w.envName === env.name && !isJobKind(w.kind));
  const failing = mine.filter((w) => w.health === "crash_looping").length;
  const degraded = mine.filter((w) => w.health === "degraded").length;
  const failedJobs = jobs.filter((j) => j.envName === env.name && j.latest.result === "failed").length;
  const silent = mine.length === 0 && !jobs.some((j) => j.envName === env.name);
  // Nothing reports from a self-managed environment without the node agent;
  // what it declares is still known, and is not "No data".
  if (silent && !env.placed && env.declared.length > 0) {
    return { env, tone: "neutral", label: "Unobserved", services: env.declared.length, failedJobs, silent };
  }
  if (failing) return { env, tone: "danger", label: `${failing} failing`, services: mine.length, failedJobs, silent };
  if (degraded) return { env, tone: "warning", label: `${degraded} degraded`, services: mine.length, failedJobs, silent };
  if (failedJobs) return { env, tone: "danger", label: `${failedJobs} job${failedJobs === 1 ? "" : "s"} failed`, services: mine.length, failedJobs, silent };
  if (silent) return { env, tone: "neutral", label: "No data", services: 0, failedJobs, silent };
  return { env, tone: "success", label: "Healthy", services: mine.length, failedJobs, silent };
}

/** The previews' one shared cell: the worst of them. */
export function previewsCell(previews: readonly StripEnv[], workloads: readonly Workload[], jobs: readonly JobRow[]): StripCell | null {
  if (previews.length === 0) return null;
  const cells = previews.map((env) => stripCell(env, workloads, jobs));
  const rank: Record<StatusTone, number> = { danger: 0, warning: 1, success: 2, neutral: 3 };
  const worst = [...cells].sort((a, b) => rank[a.tone] - rank[b.tone])[0]!;
  const unhealthy = cells.filter((c) => c.tone === "danger" || c.tone === "warning").length;
  return {
    env: { id: "", name: "previews", release: "", promotedBy: "", preview: true, placed: true, declared: [] },
    tone: worst.tone,
    label: unhealthy ? `${unhealthy} need${unhealthy === 1 ? "s" : ""} attention` : worst.tone === "success" ? "Healthy" : worst.label,
    services: cells.reduce((sum, c) => sum + c.services, 0),
    failedJobs: cells.reduce((sum, c) => sum + c.failedJobs, 0),
    silent: cells.every((c) => c.silent),
  };
}

// ── The declaration ─────────────────────────────────────────────────────────

/**
 * The GitHub repository a declaration was rendered from, as owner/repo, or
 * null when it is not on GitHub or not recorded. Accepts the forms a bundle
 * records: https URLs, `github.com/o/r`, and ssh remotes, with or without .git.
 */
export function githubRepoOf(sourceRepo: string): string | null {
  const match = /github\.com[/:]([\w.-]+)\/([\w.-]+?)(?:\.git)?\/?$/.exec(sourceRepo.trim());
  return match ? `${match[1]}/${match[2]}` : null;
}

/**
 * Where to change the declaration (replicas are declared in code,
 * so the console's Scale is "Open PR", never a mutation).
 *
 * Repository, path and commit all come from ONE recorded bundle — the
 * declaration's — never mixed with the release a workload happens to run
 * (after a scoped deploy those are different releases).
 *
 *   edit   GitHub's web editor on the repository's DEFAULT branch, where a
 *          change is proposed as a pull request. Only the default branch:
 *          the branch a release was cut from may be unpushed or deleted, and
 *          the editor commits directly to an unprotected branch. Null when
 *          the default branch is unknown — nothing is guessed.
 *   view   the file at the exact commit the bundle was rendered from.
 */
export function declarationLinks(
  declared: Pick<DeclaredWorkload, "sourceRepo" | "sourceCommit" | "sourcePath">,
  defaultBranch: string | null | undefined
): { edit: string | null; view: string | null } {
  const repo = githubRepoOf(declared.sourceRepo);
  if (!repo || !declared.sourcePath) return { edit: null, view: null };
  const path = declared.sourcePath.replace(/^\/+/, "");
  return {
    edit: defaultBranch ? `https://github.com/${repo}/edit/${encodeURIComponent(defaultBranch)}/${path}` : null,
    view: declared.sourceCommit ? `https://github.com/${repo}/blob/${declared.sourceCommit}/${path}` : null,
  };
}

/** The digest of an image reference (`repo@sha256:…`), or "" when it is not pinned. */
export function digestOf(image: string): string {
  const at = image.lastIndexOf("@");
  return at >= 0 ? image.slice(at + 1) : "";
}

// ── Deploy history ──────────────────────────────────────────────────────────

export interface DeployHistoryEntry {
  id: string;
  version: string;
  /** Who: the automation actor, else the person's name; "" when neither is known. */
  by: string;
  at?: string;
  /** Moved only some components (a scoped deploy), this one among them. */
  scoped: boolean;
  /** Put an OLDER release here than the one it replaced: a rollback (cut order, as the Releases pages judge it). */
  rollback: boolean;
}

/**
 * Every promotion in an environment's ledger (newest first) that moved this
 * workload — whole-release promotions, and scoped ones that named it — with
 * the rollbacks marked. The ledger records no rollback kind: promoting an
 * older release is how one is spelled, so "older" is cut order (`rank`, the
 * release list's index, newest first); a release outside the list is not
 * judged. The ledger records no "via" (CLI, console, CI) either.
 */
export function deployHistory(
  promotions: readonly ReleasePromotion[],
  workload: string,
  rank: ReadonlyMap<string, number>,
  names: ReadonlyMap<string, string>
): DeployHistoryEntry[] {
  const moving = promotions.filter((p) => p.targets.length === 0 || p.targets.includes(workload));
  return moving.map((p, index) => {
    const replaced = moving[index + 1];
    const now = rank.get(p.releaseVersion);
    const before = replaced ? rank.get(replaced.releaseVersion) : undefined;
    return {
      id: p.id,
      version: p.releaseVersion,
      by: promoterOf(p, names),
      at: p.createdAt,
      scoped: p.targets.length > 0,
      rollback: now !== undefined && before !== undefined && replaced!.releaseVersion !== p.releaseVersion && now > before,
    };
  });
}

/** The Overview's window when the URL names none: a day, so "Restarts" reads as restarts today. Here, not in OverviewHome, so a page that reads the same workloads need not load its charts. */
export const OVERVIEW_RANGE: RangePreset = "24h";

/**
 * Why the Config tab cannot show a recorded spec, in words that are true for
 * each case. The spec comes from the bundle's snapshot or, for every bundle
 * plain `forge env deploy` records, from its manifests layer, which the
 * control plane reads at record time and backfills for older bundles: so
 * "the next deploy records the rest" is true only of the unreadable case.
 */
export function specGapNote(gap: DeclaredSpecGap | null, workload: string, env: string): string {
  switch (gap) {
    case "pending":
      return `Reliant has not read the manifests of ${env}'s recorded bundle yet, so only the name, kind and replicas are known. It reads them in the background; the rest appears here without a deploy.`;
    case "unreadable":
      return `${env}'s recorded bundle is in a registry Reliant cannot read, is no longer there, or carries no manifests, so only the name, kind and replicas are known. A deploy that pushes its bundle to the platform registry records the rest.`;
    case "not-in-manifests":
      return `${env}'s recorded bundle names ${workload}, but its rendered manifests hold no object that runs it, so only the name, kind and replicas are known.`;
    default:
      return `${env}'s recorded bundle carries only the name, kind and replicas of ${workload}.`;
  }
}

// ── Releases (History tab) ──────────────────────────────────────────────────

/** One promotion that moved this workload in the environment, for the History tab's Releases panel. */
export interface WorkloadReleaseRow extends DeployHistoryEntry {
  /** The release it replaced for this workload, newest-first ledger order; null for the first one recorded. */
  previousVersion: string | null;
  /** The promotion's checks; null when it recorded none. */
  checks: ChecksSummary | null;
  /** The exact bundle the promotion applied, when recorded. */
  bundleId: string;
  bundleDigest: string;
  /** The release's artifacts as the promotion froze them. */
  resolvedArtifacts: Record<string, string>;
}

/**
 * The environment's promotions that moved `workload`, newest first, each with
 * the release it replaced (what a "what changed" comparison runs from), who,
 * when, its checks and whether it was a rollback (deployHistory's rules).
 */
export function workloadReleaseRows(
  promotions: readonly ReleasePromotion[],
  workload: string,
  rank: ReadonlyMap<string, number>,
  names: ReadonlyMap<string, string>
): WorkloadReleaseRow[] {
  const byId = new Map(promotions.map((p) => [p.id, p]));
  const entries = deployHistory(promotions, workload, rank, names);
  return entries.map((entry, index) => {
    const p = byId.get(entry.id)!;
    return {
      ...entry,
      previousVersion: entries[index + 1]?.version ?? null,
      checks: checksOf(p.gates),
      bundleId: p.bundleId,
      bundleDigest: p.bundleDigest,
      resolvedArtifacts: p.resolvedArtifacts ?? {},
    };
  });
}

/** An object belongs to the workload forge tagged it with, or, untagged, to the one it is named like (the server's filter). */
export function deltaOfWorkload(delta: Pick<ObjectDelta, "workload" | "name">, workload: string): boolean {
  return delta.workload === workload || (!delta.workload && delta.name === workload);
}

export type WorkloadChange =
  | { kind: "same-release" }
  | { kind: "first" }
  | { kind: "not-compared"; detail: string }
  | { kind: "unchanged"; unchanged: number }
  | { kind: "changed"; lines: string[]; image: { artifact: string; from: string; to: string } | null };

/**
 * What one promotion changed in this workload, from the release comparison
 * against the release it replaced. Filtered to the workload here as well as
 * by the server, because a control plane that predates the filter returns
 * every object.
 */
export function workloadChange(row: Pick<WorkloadReleaseRow, "version" | "previousVersion">, comparison: ReleaseComparison | null | undefined, workload: string): WorkloadChange | null {
  if (row.previousVersion === null) return { kind: "first" };
  if (row.previousVersion === row.version) return { kind: "same-release" };
  if (!comparison) return null;
  const objects = comparison.objects;
  if (objects.state !== "compared") return { kind: "not-compared", detail: objects.detail };
  if (objects.workload && objects.workload !== workload) {
    return { kind: "not-compared", detail: "The comparison names a different workload." };
  }
  const deltas = objects.deltas.filter((d) => deltaOfWorkload(d, workload));
  if (deltas.length === 0) {
    const scoped = objects.workload === workload && objects.deltas.length === 0;
    return { kind: "unchanged", unchanged: scoped ? objects.unchanged : 0 };
  }
  const image = deltas.flatMap((d) => d.images)[0] ?? null;
  return {
    kind: "changed",
    lines: deltas.map((d) => `${d.change === "unknown" ? "changed" : d.change} ${d.kind} ${d.name}${d.summary ? `: ${d.summary}` : ""}`),
    image,
  };
}

/**
 * The image digest the promotion ran for this workload: what the comparison
 * says its image moved to, else the promotion's frozen artifact named like
 * the workload. "" when neither tells — an artifact named otherwise is not
 * guessed at.
 */
export function workloadDigestOf(row: Pick<WorkloadReleaseRow, "resolvedArtifacts">, change: WorkloadChange | null, workload: string): string {
  if (change?.kind === "changed" && change.image) return change.image.to;
  const frozen = row.resolvedArtifacts[workload] ?? "";
  return frozen.startsWith("sha256:") ? frozen : "";
}
