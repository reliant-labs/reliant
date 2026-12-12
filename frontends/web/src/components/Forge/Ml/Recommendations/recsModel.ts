// Copyright (c) 2026 Reliant Labs

/**
 * The Recommendations inbox's view-model (02-views §9): filters read from
 * and written to the URL, impact as the sort key (money first, then GPU-hours,
 * then the other units by severity), grouping by category or severity, the
 * Coverage category folded into one "Telemetry coverage" row, the header
 * numbers, and a unified diff split into lines to colour. Pure; tested in
 * __tests__/recsModel.test.ts.
 */

import {
  MlFindingCategory,
  MlFindingEventKind,
  MlFindingState,
  MlFixKind,
  MlFindingSeverity,
  MlImpactUnit,
  MlSubjectKind,
  type MlFinding,
} from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";

import { findingCategoryOf, fmtGpuHours, fmtUsd, has, severityOf, severityRank, tsMs } from "../kit";

// ── URL state ─────────────────────────────────────────────────────────────────

export type GroupBy = "category" | "severity" | "none";
export type SortBy = "impact" | "severity" | "age";
/** active: open, assigned, fix proposed. */
export type StateFilter = "active" | "snoozed" | "resolved" | "fixed" | "dismissed" | "all";
const STATE_FILTERS: readonly StateFilter[] = ["active", "snoozed", "resolved", "fixed", "dismissed", "all"];

export interface RecFilters {
  severity?: string;
  category?: string;
  cluster?: string;
  /** An env id (MlFinding.env), or "none" for findings whose cluster reports no single env. */
  env?: string;
  /** "me", "none" (unassigned) or a user id. */
  assignee?: string;
  state: StateFilter;
  sort: SortBy;
}

const CATEGORY_SLUGS: Record<string, MlFindingCategory> = {
  health: MlFindingCategory.HEALTH,
  waste: MlFindingCategory.WASTE,
  scheduling: MlFindingCategory.SCHEDULING,
  startup: MlFindingCategory.STARTUP,
  training: MlFindingCategory.TRAINING_EFFICIENCY,
  inference: MlFindingCategory.INFERENCE,
  coverage: MlFindingCategory.COVERAGE,
  reliability: MlFindingCategory.RELIABILITY,
};
export const CATEGORY_SLUG_OF = Object.fromEntries(Object.entries(CATEGORY_SLUGS).map(([k, v]) => [v, k])) as Record<MlFindingCategory, string>;
const SEVERITY_SLUGS: Record<string, MlFindingSeverity> = { critical: MlFindingSeverity.CRITICAL, warning: MlFindingSeverity.WARNING, info: MlFindingSeverity.INFO };

/** `?filter=sev=critical;cat=waste;cluster=…;state=all;sort=age` → filters (unknown parts ignored). */
export function parseFilter(raw: string | undefined): RecFilters {
  const out: RecFilters = { state: "active", sort: "impact" };
  for (const part of (raw ?? "").split(";")) {
    const [k, v] = part.split("=");
    if (!v) continue;
    if (k === "sev" && SEVERITY_SLUGS[v] !== undefined) out.severity = v;
    if (k === "cat" && CATEGORY_SLUGS[v] !== undefined) out.category = v;
    if (k === "cluster") out.cluster = v;
    if (k === "env") out.env = v;
    if (k === "who") out.assignee = v;
    if (k === "state" && STATE_FILTERS.includes(v as StateFilter)) out.state = v as StateFilter;
    if (k === "sort" && ["impact", "severity", "age"].includes(v)) out.sort = v as SortBy;
  }
  return out;
}

export function serializeFilter(f: RecFilters): string | undefined {
  const parts = [f.severity && `sev=${f.severity}`, f.category && `cat=${f.category}`, f.cluster && `cluster=${f.cluster}`, f.env && `env=${f.env}`, f.assignee && `who=${f.assignee}`, f.state !== "active" && `state=${f.state}`, f.sort !== "impact" && `sort=${f.sort}`].filter(Boolean);
  return parts.length ? parts.join(";") : undefined;
}

export const parseGroup = (raw: string | undefined): GroupBy => (raw === "severity" || raw === "none" ? raw : "category");

/** Whether the read must ask for closed findings. */
export const needsClosed = (f: RecFilters) => f.state === "resolved" || f.state === "fixed" || f.state === "dismissed" || f.state === "all";

/** How many filters are set (for "Clear filters · n"). */
export const activeFilterCount = (f: RecFilters, q: string | undefined) => [f.severity, f.category, f.cluster, f.env, f.assignee, f.state !== "active" ? f.state : undefined, q].filter(Boolean).length;

// ── Filtering and sorting ─────────────────────────────────────────────────────

const ACTIVE = new Set([MlFindingState.OPEN, MlFindingState.ASSIGNED, MlFindingState.FIX_PROPOSED]);

export function stateMatches(state: MlFindingState, filter: StateFilter): boolean {
  switch (filter) {
    case "active":
      return ACTIVE.has(state);
    case "snoozed":
      return state === MlFindingState.SNOOZED;
    case "resolved":
      return state === MlFindingState.RESOLVED;
    case "fixed":
      return state === MlFindingState.FIXED;
    case "dismissed":
      return state === MlFindingState.DISMISSED;
    default:
      return true;
  }
}

/** Whether `x`'s assignee is what the filter asks: "me" (the caller's user id), "none" (unassigned) or one user id. */
export function assigneeMatches(x: MlFinding, filter: string | undefined, meId: string | undefined): boolean {
  if (!filter) return true;
  if (filter === "none") return !x.assignee;
  if (filter === "me") return !!meId && x.assignee === meId;
  return x.assignee === filter;
}

/** Whether `x`'s env is what the filter asks: "none" (no single env) or one env id. */
export function envMatches(x: Pick<MlFinding, "env">, filter: string | undefined): boolean {
  if (!filter) return true;
  return filter === "none" ? !x.env : x.env === filter;
}

/**
 * The envs the findings name, sorted. Empty for a server older than
 * MlFinding.env, whose findings carry none: the page then shows no env
 * column and no env filter.
 */
export const findingEnvs = (findings: readonly Pick<MlFinding, "env">[]): string[] => [...new Set(findings.map((f) => f.env).filter(Boolean))].sort();

/** An env as a person reads it: "<project>/<name>" when the org's environments name it, else its id. */
export function envLabel(env: string, names: ReadonlyMap<string, string>): string {
  return env ? (names.get(env) ?? env) : "no single env";
}

export function filterFindings(findings: readonly MlFinding[], f: RecFilters, q?: string, meId?: string): MlFinding[] {
  const needle = q?.trim().toLowerCase();
  return findings.filter(
    (x) =>
      stateMatches(x.state, f.state) &&
      assigneeMatches(x, f.assignee, meId) &&
      (!f.severity || x.severity === SEVERITY_SLUGS[f.severity]) &&
      (!f.category || x.category === CATEGORY_SLUGS[f.category]) &&
      (!f.cluster || x.clusterIds.includes(f.cluster)) &&
      envMatches(x, f.env) &&
      (!needle || [x.title, x.summary, x.ruleId, ...x.subjects.map((s) => s.label || s.id)].some((t) => t.toLowerCase().includes(needle))),
  );
}

const orZero = (v: number | undefined) => (has(v) ? v : 0);

/**
 * Money per day, the comparable impact; GPU-hours priced at nothing break its
 * ties. Unpriced (NaN on the wire: no price sheet) counts as nothing here, so
 * sorting and sums stay numbers; the page says "unpriced", never "$0".
 */
export const impactUsd = (f: MlFinding) => orZero(f.impact?.usdPerDay);

/** GPU-hours a day, 0 when not reported (NaN or unset). */
export const impactGpuHours = (f: MlFinding) => orZero(f.impact?.gpuHoursPerDay);

/** A finding's money is known only when its usd_per_day is a positive number. */
export const isPriced = (f: MlFinding) => impactUsd(f) > 0;

/**
 * The impact as one short text: control-plane's own words when it sends
 * them, else GPU-hours, "blind spot" for a coverage gap, or "unpriced".
 * Never "$0" for an unpriced finding.
 */
export function impactText(f: MlFinding): string {
  if (f.impact?.text) return f.impact.text;
  if (isPriced(f)) return `${fmtUsd(impactUsd(f))}/day`;
  if (impactGpuHours(f) > 0) return `${fmtGpuHours(impactGpuHours(f))}/day`;
  if (f.impact?.unit === MlImpactUnit.BLIND_SPOT || f.category === MlFindingCategory.COVERAGE) return "blind spot";
  return "unpriced";
}

/** Impact first (money, then GPU-hours), severity breaks ties, then the oldest. */
export function compareImpact(a: MlFinding, b: MlFinding): number {
  return impactUsd(b) - impactUsd(a) || impactGpuHours(b) - impactGpuHours(a) || severityRank(a.severity) - severityRank(b.severity) || (tsMs(a.firstSeenAt) ?? 0) - (tsMs(b.firstSeenAt) ?? 0);
}

export function sortFindings(findings: readonly MlFinding[], sort: SortBy): MlFinding[] {
  const out = [...findings];
  if (sort === "severity") return out.sort((a, b) => severityRank(a.severity) - severityRank(b.severity) || compareImpact(a, b));
  if (sort === "age") return out.sort((a, b) => (tsMs(b.firstSeenAt) ?? 0) - (tsMs(a.firstSeenAt) ?? 0));
  return out.sort(compareImpact);
}

/** How long a finding has been firing: now − first_seen, null when first_seen is unknown. */
export function ageMs(f: MlFinding, nowMs: number): number | null {
  const first = tsMs(f.firstSeenAt);
  return first === null ? null : Math.max(0, nowMs - first);
}

// ── Triage ────────────────────────────────────────────────────────────────────

const CLOSED = new Set([MlFindingState.RESOLVED, MlFindingState.FIXED, MlFindingState.DISMISSED]);

export const isClosed = (f: MlFinding) => CLOSED.has(f.state);

export type TriageAction = "assign" | "snooze" | "resolve" | "reopen";

/**
 * The triage actions a finding's state allows (the rpcs' own rules: assign,
 * snooze and resolve on a finding that is not closed; reopen on a closed or
 * snoozed one). The server still decides.
 */
export function triageActions(f: MlFinding): TriageAction[] {
  if (isClosed(f)) return ["reopen"];
  if (f.state === MlFindingState.SNOOZED) return ["assign", "resolve", "reopen"];
  return ["assign", "snooze", "resolve"];
}

export const SNOOZE_CHOICES = [
  { days: 1, label: "1 day" },
  { days: 7, label: "7 days" },
  { days: 30, label: "30 days" },
] as const;

const EVENT_KIND_LABELS: Record<MlFindingEventKind, string> = {
  [MlFindingEventKind.UNSPECIFIED]: "Changed",
  [MlFindingEventKind.OPENED]: "Opened",
  [MlFindingEventKind.CLEARED]: "Cleared",
  [MlFindingEventKind.RECURRED]: "Recurred",
  [MlFindingEventKind.ASSIGNED]: "Assigned",
  [MlFindingEventKind.UNASSIGNED]: "Unassigned",
  [MlFindingEventKind.SNOOZED]: "Snoozed",
  [MlFindingEventKind.RESOLVED]: "Resolved",
  [MlFindingEventKind.REOPENED]: "Reopened",
  [MlFindingEventKind.SNOOZE_ENDED]: "Snooze ended",
  [MlFindingEventKind.FIX_PROPOSED]: "Fix proposed",
  [MlFindingEventKind.FIX_WITHDRAWN]: "Fix withdrawn",
};

export const eventKindLabel = (k: MlFindingEventKind) => EVENT_KIND_LABELS[k] ?? "Changed";

// ── Grouping ──────────────────────────────────────────────────────────────────

export interface FindingGroup {
  key: string;
  label: string;
  findings: MlFinding[];
  usdPerDay: number;
  gpuHoursPerDay: number;
  /** The Coverage category: drawn as one collapsed row until opened. */
  coverage?: boolean;
  /** How many of its findings are critical (a folded coverage row still says so). */
  critical: number;
}

function summarize(key: string, label: string, findings: MlFinding[], coverage?: boolean): FindingGroup {
  return {
    key,
    label,
    findings,
    usdPerDay: findings.reduce((a, f) => a + impactUsd(f), 0),
    gpuHoursPerDay: findings.reduce((a, f) => a + impactGpuHours(f), 0),
    coverage,
    critical: findings.filter((f) => f.severity === MlFindingSeverity.CRITICAL).length,
  };
}

/**
 * Groups of already-sorted findings. By category: groups by money, worst
 * severity breaking ties, Coverage always last and flagged. By severity:
 * critical first. None: one group, Coverage still folded into its own row.
 */
export function groupFindings(sorted: readonly MlFinding[], by: GroupBy): FindingGroup[] {
  const coverage = sorted.filter((f) => f.category === MlFindingCategory.COVERAGE);
  const rest = sorted.filter((f) => f.category !== MlFindingCategory.COVERAGE);
  const coverageGroup = coverage.length ? [summarize("coverage", findingCategoryOf(MlFindingCategory.COVERAGE).label, coverage, true)] : [];
  if (by === "none") return [...(rest.length ? [summarize("all", "All findings", rest)] : []), ...coverageGroup];
  const keyOf = (f: MlFinding) => (by === "severity" ? f.severity : f.category);
  const map = new Map<number, MlFinding[]>();
  for (const f of rest) map.set(keyOf(f), [...(map.get(keyOf(f)) ?? []), f]);
  const groups = [...map.entries()].map(([k, fs]) => summarize(String(k), by === "severity" ? severityOf(k as MlFindingSeverity).label : findingCategoryOf(k as MlFindingCategory).label, fs));
  if (by === "severity") groups.sort((a, b) => severityRank(Number(a.key) as MlFindingSeverity) - severityRank(Number(b.key) as MlFindingSeverity));
  else groups.sort((a, b) => b.usdPerDay - a.usdPerDay || Math.min(...a.findings.map((f) => severityRank(f.severity))) - Math.min(...b.findings.map((f) => severityRank(f.severity))));
  return [...groups, ...coverageGroup];
}

// ── Header numbers ────────────────────────────────────────────────────────────

export interface InboxKpis {
  open: number;
  critical: number;
  usdPerDay: number;
  /** Whether any active finding carries money; false means no price sheet, and the page never shows "$0". */
  priced: boolean;
  gpuHoursPerDay: number;
  runsAtRisk: number;
  coverageGaps: number;
  coverageRatio: number;
}

/** Over the ACTIVE findings, whatever the filters (the page's question is the whole inbox). */
export function inboxKpis(findings: readonly MlFinding[], coverageRatio: number): InboxKpis {
  const active = findings.filter((f) => ACTIVE.has(f.state));
  const runs = new Set(active.filter((f) => f.category !== MlFindingCategory.COVERAGE && f.severity !== MlFindingSeverity.INFO).flatMap((f) => f.subjects.filter((s) => s.kind === MlSubjectKind.RUN).map((s) => s.id)));
  return {
    open: active.length,
    critical: active.filter((f) => f.severity === MlFindingSeverity.CRITICAL).length,
    usdPerDay: active.reduce((a, f) => a + impactUsd(f), 0),
    priced: active.some(isPriced),
    gpuHoursPerDay: active.reduce((a, f) => a + impactGpuHours(f), 0),
    runsAtRisk: runs.size,
    coverageGaps: active.filter((f) => f.category === MlFindingCategory.COVERAGE).length,
    coverageRatio,
  };
}

// ── Fix and diff ──────────────────────────────────────────────────────────────

export const fixKindLabel = (k: MlFixKind | undefined) => (k === MlFixKind.KCL_PR ? "KCL PR" : k === MlFixKind.COMMAND ? "Command" : k === MlFixKind.EXPLAIN ? "Explain" : "—");

export interface DiffLine {
  kind: "file" | "hunk" | "add" | "del" | "ctx";
  text: string;
}

export function parseDiff(diff: string): DiffLine[] {
  return diff
    .replace(/\n$/, "")
    .split("\n")
    .map((text) => ({
      kind: text.startsWith("+++") || text.startsWith("---") ? "file" : text.startsWith("@@") ? "hunk" : text.startsWith("+") ? "add" : text.startsWith("-") ? "del" : "ctx",
      text,
    }));
}

/** "#412" from a GitHub PR URL. */
export function prNumber(url: string): string {
  const m = /\/pull\/(\d+)/.exec(url);
  return m ? `#${m[1]}` : "PR";
}
