// Copyright (c) 2026 Reliant Labs

/**
 * What the Inference pages draw, as pure functions of the contract's
 * messages: the list's header numbers, a revision's SLI deltas, the Changes
 * comparison side by side, cold start as bar segments, the KV-per-replica
 * heatmap and the slow-request list's filters.
 */

import {
  MlCollection,
  MlSubjectKind,
  type MlArmMetric,
  type MlChangesComparison,
  type MlInferenceCheck,
  type MlInferenceService,
  type MlRevision,
  type MlSeries,
  type MlSliDelta,
} from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";

import { subjectOfAlertLabels } from "@/services/controlPlane/ml/telemetry";

import type { HeatmapRow, MlTone } from "../kit";
import { fmtUnit, has } from "../kit/format";

// ── Services list ─────────────────────────────────────────────────────────────

/**
 * The known service a serving subject belongs to, or null. A service is its
 * own owner; a revision or replica ID is rooted at its service's full ID
 * (`<service id>/<child>`), and a service ID may itself contain "/", so the
 * owner is the longest known ID the subject's ID extends at a "/" boundary.
 */
export function owningServiceId(subject: { kind: MlSubjectKind; id: string } | null | undefined, serviceIds: Iterable<string>): string | null {
  if (!subject) return null;
  switch (subject.kind) {
    case MlSubjectKind.INFERENCE_SERVICE:
      for (const id of serviceIds) if (id === subject.id) return id;
      return null;
    case MlSubjectKind.REVISION:
    case MlSubjectKind.REPLICA: {
      let owner: string | null = null;
      for (const id of serviceIds) {
        if (id !== "" && subject.id.startsWith(`${id}/`) && (owner === null || id.length > owner.length)) owner = id;
      }
      return owner;
    }
    default:
      return null;
  }
}

/** Whether a serving alert's subject belongs to one of the org's known services. */
export function servingAlertBelongsToServices(labels: Readonly<Record<string, string>>, serviceIds: ReadonlySet<string>): boolean {
  return owningServiceId(subjectOfAlertLabels(labels), serviceIds) !== null;
}

/**
 * A value's x on a confidence-interval row's shared scale, in the 0–100 user
 * space CiBars draws in: lo is 0, hi is 100, a degenerate scale (lo = hi) puts
 * everything at 0, and a value outside [lo, hi] (or not finite) is clamped.
 */
export function ciScaleX(value: number, lo: number, hi: number): number {
  const span = hi - lo;
  if (!Number.isFinite(value) || !Number.isFinite(span) || span <= 0) return 0;
  return Math.min(100, Math.max(0, ((value - lo) / span) * 100));
}

export interface ServicesKpis {
  services: number;
  rps: number;
  worstSlo?: MlInferenceService;
  worstTtft?: MlInferenceService;
  /** Cost-weighted over the generative services: Σ$ / Σtokens. */
  blendedUsdPerMillion: number;
  gpus: number;
  /** GPU-weighted busy ratio. */
  busy: number;
  usd24h: number;
  /** Whether any service's cost is priced (a price sheet covers it). */
  priced: boolean;
}

export function servicesKpis(services: readonly MlInferenceService[]): ServicesKpis {
  // NaN (not collected) when no service measured its requests, never 0.
  const rps = services.some((x) => has(x.rps)) ? services.reduce((s, x) => s + (has(x.rps) ? x.rps : 0), 0) : NaN;
  const slo = services.filter((s) => has(s.sloAttainment));
  const worstSlo = [...slo].sort((a, b) => a.sloAttainment - b.sloAttainment)[0];
  const worstTtft = [...services.filter((s) => has(s.ttftP95Ms))].sort((a, b) => b.ttftP95Ms - a.ttftP95Ms)[0];
  // $/1M = $/h ÷ (tok/s·3600/1e6), so tokens/h = $/h ÷ ($/1M) × 1e6.
  let usd = 0;
  let millions = 0;
  for (const s of services) {
    if (!has(s.usdPerMillionTokens) || s.usdPerMillionTokens <= 0 || !s.cost) continue;
    usd += s.cost.usd;
    millions += s.cost.usd / s.usdPerMillionTokens;
  }
  const gpus = services.reduce((sum, s) => sum + s.accelerators, 0);
  const busy = gpus ? services.reduce((sum, s) => sum + (has(s.busyRatio) ? s.busyRatio * s.accelerators : 0), 0) / gpus : NaN;
  return { services: services.length, rps, worstSlo, worstTtft, blendedUsdPerMillion: millions ? usd / millions : NaN, gpus, busy, usd24h: services.reduce((s, x) => s + (x.cost?.usd ?? 0), 0), priced: services.some((x) => x.cost?.priced) };
}

/** Below target is a warning; below target by more than the budget is danger. */
export function sloTone(attainment: number, target: number): MlTone {
  if (!has(attainment) || !has(target)) return "neutral";
  if (attainment >= target) return "success";
  return target - attainment > 0.005 ? "danger" : "warning";
}

export const kvTone = (kv: number): MlTone | undefined => (!has(kv) ? undefined : kv >= 0.9 ? "danger" : kv >= 0.8 ? "warning" : undefined);

// ── Ray Serve ─────────────────────────────────────────────────────────────────

/**
 * A Ray Serve service is a KubeRay RayService the control plane OBSERVES in
 * the cluster (control-plane internal/mlserving ray.go): id
 * "ray:<cluster>/<namespace>/<name>", runtime "Ray Serve", no model, env,
 * promotion or verdict. Its revisions are its Ray clusters, the active one
 * (serving) and, during an upgrade, the pending one; what the wire has no
 * field for rides in each revision's config facts, under these labels.
 */
export const RAY_SERVE_RUNTIME = "Ray Serve";

export const RAY_FACT = {
  role: "Role",
  cluster: "RayCluster",
  rayVersion: "Ray version",
  head: "Head",
  workers: "Workers",
  state: "Service state",
  stateReason: "Service state reason",
  serveEndpoints: "Serve endpoints",
  upgradeStrategy: "Upgrade strategy",
  appPrefix: "Serve app ",
} as const;

export const isRayServe = (s: Pick<MlInferenceService, "id" | "runtime">) => s.runtime.startsWith(RAY_SERVE_RUNTIME) || s.id.startsWith("ray:");

/** A revision's config fact by label, or "". */
export const factOf = (r: Pick<MlRevision, "config"> | undefined, label: string) => r?.config.find((f) => f.label === label)?.value ?? "";

export interface RayRevision {
  rev: MlRevision;
  /** "active" or "pending" (another value reads as itself). */
  role: string;
  /** The RayCluster's name. */
  cluster: string;
  /** "ready", "not ready", or "" when the cluster is not in the inventory. */
  head: string;
}

export const rayRevision = (rev: MlRevision): RayRevision => ({
  rev,
  role: factOf(rev, RAY_FACT.role),
  cluster: factOf(rev, RAY_FACT.cluster) || rev.id.slice(rev.id.lastIndexOf("/") + 1),
  head: factOf(rev, RAY_FACT.head),
});

/** A Ray revision's label: the RayCluster, with the release it runs when known. */
export const rayRevisionLabel = (r: RayRevision) => (r.rev.release ? `${r.cluster} · ${r.rev.release}` : r.cluster);

export interface RayServeState {
  /** The control plane's state: running, upgrading, not_ready, starting. */
  state: string;
  label: string;
  tone: MlTone;
  /** KubeRay's reason ("BothActivePendingClustersExist"). */
  reason: string;
  active?: RayRevision;
  pending?: RayRevision;
  serveEndpoints: string;
}

/**
 * A Ray Serve service's state, read from its revisions (the service state
 * rides on the first). Upgrading is live state (info), not a problem; not
 * ready is a warning; a state this client does not know reads as itself.
 */
export function rayServeState(revisions: readonly MlRevision[]): RayServeState {
  const rays = revisions.map(rayRevision);
  const state = rays.map((r) => factOf(r.rev, RAY_FACT.state)).find(Boolean) ?? "";
  const reason = rays.map((r) => factOf(r.rev, RAY_FACT.stateReason)).find(Boolean) ?? "";
  const serveEndpoints = rays.map((r) => factOf(r.rev, RAY_FACT.serveEndpoints)).find(Boolean) ?? "";
  const known: Record<string, { label: string; tone: MlTone }> = {
    running: { label: "Running", tone: "success" },
    upgrading: { label: "Upgrading", tone: "info" },
    not_ready: { label: "Not ready", tone: "warning" },
    starting: { label: "Starting", tone: "neutral" },
  };
  const k = known[state] ?? { label: state || "Not reported", tone: "neutral" as const };
  return { state, ...k, reason, serveEndpoints, active: rays.find((r) => r.role === "active"), pending: rays.find((r) => r.role === "pending") };
}

/** The Serve applications of a Ray revision: name and "STATUS · Deployment STATUS, ...". */
export const rayApplications = (rev: MlRevision) =>
  rev.config.filter((f) => f.label.startsWith(RAY_FACT.appPrefix)).map((f) => ({ name: f.label.slice(RAY_FACT.appPrefix.length), status: f.value }));

// ── Revisions ─────────────────────────────────────────────────────────────────

/** A delta as a relative change: (after − before) / before. */
export const relDelta = (d: Pick<MlSliDelta, "before" | "after">) => (d.before ? (d.after - d.before) / Math.abs(d.before) : 0);

/** "+4.1%", "−23%", "±0%". */
export function fmtDelta(ratio: number, digits?: number): string {
  if (!has(ratio)) return "—";
  const pct = ratio * 100;
  const d = digits ?? (Math.abs(pct) < 10 ? 1 : 0);
  if (Math.abs(pct) < 0.05) return "±0%";
  return `${pct > 0 ? "+" : "−"}${Math.abs(pct).toFixed(d)}%`;
}

/** A delta's dot: a significant regression is a warning, a significant improvement success, the rest neutral. */
export function deltaTone(d: Pick<MlSliDelta, "significant" | "regression">): MlTone {
  if (!d.significant) return "neutral";
  return d.regression ? "warning" : "success";
}

// ── Release-health checks ─────────────────────────────────────────────────────

/**
 * An inference check's status (forge pkg/releasehealth, judged per service by
 * the control plane). not_evaluated (missing, thin or unreadable metrics) is
 * neutral and says so: it is never drawn as a pass. A status this client does
 * not know reads as itself, neutral.
 */
export function checkStatusOf(status: string): { label: string; tone: MlTone } {
  switch (status) {
    case "pass":
      return { label: "Pass", tone: "success" };
    case "warn":
      return { label: "Warn", tone: "warning" };
    case "fail":
      return { label: "Fail", tone: "danger" };
    case "not_evaluated":
      return { label: "Not evaluated", tone: "neutral" };
    default:
      return { label: status || "Unknown", tone: "neutral" };
  }
}

export interface ChecksSummary {
  total: number;
  pass: number;
  warn: number;
  fail: number;
  notEvaluated: number;
  /** Not evaluated, and the env's fail_on gates it: what keeps a verdict "not proven". */
  gatingNotEvaluated: number;
}

export function checksSummary(checks: readonly Pick<MlInferenceCheck, "status" | "gating">[]): ChecksSummary {
  const s: ChecksSummary = { total: checks.length, pass: 0, warn: 0, fail: 0, notEvaluated: 0, gatingNotEvaluated: 0 };
  for (const c of checks) {
    if (c.status === "pass") s.pass++;
    else if (c.status === "warn") s.warn++;
    else if (c.status === "fail") s.fail++;
    else {
      s.notEvaluated++;
      if (c.gating) s.gatingNotEvaluated++;
    }
  }
  return s;
}

/** "4 pass · 1 warn · 1 not evaluated (1 gating)", or "" with no check. */
export function fmtChecksSummary(s: ChecksSummary): string {
  const parts = [s.fail && `${s.fail} fail`, s.warn && `${s.warn} warn`, s.notEvaluated && `${s.notEvaluated} not evaluated${s.gatingNotEvaluated ? ` (${s.gatingNotEvaluated} gating)` : ""}`, s.pass && `${s.pass} pass`].filter(Boolean);
  return parts.join(" · ");
}

/** The limit a check holds its after figure to: at least for throughput, at most for the rest; "—" when it was not set. */
export function fmtCheckLimit(c: Pick<MlInferenceCheck, "code" | "threshold" | "unit">): string {
  if (!has(c.threshold)) return "—";
  return `${c.code === "inference_throughput" ? "≥" : "≤"} ${fmtUnit(c.threshold, c.unit)}`;
}

/** Live revisions first (most traffic first), then ended ones (newest first). */
export function orderRevisions(revisions: readonly MlRevision[]): MlRevision[] {
  // A share not collected (NaN: a Ray incremental upgrade's split) sorts as none, keeping the server's order.
  const live = revisions.filter((r) => !r.endedAt).sort((a, b) => (has(b.trafficShare) ? b.trafficShare : 0) - (has(a.trafficShare) ? a.trafficShare : 0));
  const ended = revisions.filter((r) => !!r.endedAt).sort((a, b) => Number(b.endedAt!.seconds) - Number(a.endedAt!.seconds));
  return [...live, ...ended];
}

/** The current revision's delta for an SLI label ("TTFT p95"). */
export const deltaFor = (rev: MlRevision | undefined, label: string) => rev?.deltas.find((d) => d.label === label);

// ── Changes ───────────────────────────────────────────────────────────────────

export interface ArmMetricRow {
  key: string;
  label: string;
  unit: string;
  control: MlArmMetric;
  arms: { arm: string; metric: MlArmMetric }[];
  /** Low and high across every interval: a shared scale for the CI bars. */
  lo: number;
  hi: number;
}

/** One row per metric: the control's value and each other arm's, on one scale. */
export function armMetricRows(c: MlChangesComparison | undefined): ArmMetricRow[] {
  if (!c) return [];
  const control = c.arms.find((a) => a.arm === c.controlArm) ?? c.arms[0];
  if (!control) return [];
  const others = c.arms.filter((a) => a !== control);
  return control.metrics.map((m) => {
    const arms = others.flatMap((a) => {
      const metric = a.metrics.find((x) => x.key === m.key);
      return metric ? [{ arm: a.arm, metric }] : [];
    });
    const all = [m, ...arms.map((a) => a.metric)];
    const lo = Math.min(...all.map((x) => (has(x.ciLow) ? x.ciLow : x.value)));
    const hi = Math.max(...all.map((x) => (has(x.ciHigh) ? x.ciHigh : x.value)));
    const pad = (hi - lo) * 0.15 || Math.abs(hi) * 0.05 || 1;
    return { key: m.key, label: m.label, unit: m.unit, control: m, arms, lo: lo - pad, hi: hi + pad };
  });
}

/** An arm's difference from the control: points for a ratio ("+0.4pt"), relative otherwise ("−14%"). */
export function armDeltaLabel(row: Pick<ArmMetricRow, "unit" | "control">, arm: MlArmMetric): string {
  if (row.unit === "ratio") {
    const pt = (arm.value - row.control.value) * 100;
    if (Math.abs(pt) < 0.05) return "±0pt";
    return `${pt > 0 ? "+" : "−"}${Math.abs(pt).toFixed(1)}pt`;
  }
  return fmtDelta(arm.deltaRatio);
}

/** An arm metric's verdict: better, worse, or no significant difference. */
export function armVerdict(m: MlArmMetric): { label: string; tone: MlTone } {
  if (!m.significant) return { label: "no significant difference", tone: "neutral" };
  return m.better ? { label: "better", tone: "success" } : { label: "worse", tone: "warning" };
}

/** Days since a comparison started (for "running 3 days"). */
export const daysSince = (startMs: number | null, now: number) => (startMs ? Math.max(0, Math.round((now - startMs) / 86_400_000)) : 0);

// ── Charts ────────────────────────────────────────────────────────────────────

/** A series nothing can report for this subject (Triton has no TTFT): its reason, or null. */
export function notApplicable(series: readonly MlSeries[]): string | null {
  if (series.length === 0) return null;
  const na = series.every((s) => s.collection === MlCollection.NOT_APPLICABLE);
  return na ? series[0].missingSource || "Not applicable to this service" : null;
}

/** The series of one key (in a multi-key response). */
export const byKey = (series: readonly MlSeries[], key: string) => series.filter((s) => s.key === key);

/**
 * One heatmap row per series (per replica), averaged into `bucket` columns:
 * 288 five-minute points read better as 96 quarter-hours.
 */
export function heatmapRows(series: readonly MlSeries[], bucket = 3, hrefOf?: (s: MlSeries) => string | undefined, hot?: (s: MlSeries) => boolean): { rows: HeatmapRow[]; columns: string[] } {
  const first = series.find((s) => s.x.length > 0);
  if (!first) return { rows: [], columns: [] };
  const cols = Math.ceil(first.x.length / bucket);
  const columns = Array.from({ length: cols }, (_, c) => {
    const d = new Date(first.x[Math.min(first.x.length - 1, c * bucket)] * 1000);
    return d.toLocaleTimeString("en-US", { hour: "2-digit", minute: "2-digit", hour12: false });
  });
  const rows = series.map((s) => ({
    id: s.subject?.id || s.group,
    label: s.group || s.subject?.label || s.key,
    cells: Array.from({ length: cols }, (_, c) => {
      const vals = s.y.slice(c * bucket, (c + 1) * bucket).filter(Number.isFinite);
      return vals.length ? vals.reduce((a, b) => a + b, 0) / vals.length : null;
    }),
    tone: hot?.(s) ? ("warning" as const) : undefined,
    href: hrefOf?.(s),
  }));
  return { rows, columns };
}

/** The highest finite value of a series set (a peak to call out). */
export function peakOf(series: readonly MlSeries[]): { value: number; series?: MlSeries } {
  let best = { value: NaN } as { value: number; series?: MlSeries };
  for (const s of series)
    for (const y of s.y)
      if (Number.isFinite(y) && !(y <= best.value)) {
        best = { value: y, series: s };
      }
  return best;
}
