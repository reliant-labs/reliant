// Copyright (c) 2026 Reliant Labs

/**
 * The pure half of the Overview's scorecard (ProjectsOverview.tsx, owner
 * mockup "A · Scorecard", 2026-11-30): what one project's row says, which
 * projects are active, the order the rows sort in, and the pinned "All
 * projects" row.
 *
 * Every figure is a backend's. The browser only ever ADDS counts the backend
 * returned per project (cost, findings, covered and counted statements) and
 * divides two such sums once, for coverage across languages, which is what
 * "weighted by statements" means. It never averages a percentage, and it
 * never combines latency across projects: the total row's p95 is "not
 * summed". Totals of tests and vulnerabilities are the portfolio reads' own.
 */

import type { PortfolioCoverage, PortfolioProject, PortfolioTotals } from "@/services/controlPlane/tests/types";
import type { SeverityCounts, VulnPortfolioProject, VulnPortfolioTotals } from "@/services/controlPlane/vulnerabilities/types";
import type { AppEnv } from "@/services/forge/apps";
import type { HostedVerdict } from "@/services/forge/topology";

import { languageName } from "../../Tests/portfolioModel";
import type { SeveralApp } from "../severalProjects";

/** The windows the scorecard's request figures cover: traces are kept 7 days, so none is longer. */
export const OVERVIEW_WINDOWS = ["24h", "7d"] as const;
export type OverviewWindow = (typeof OVERVIEW_WINDOWS)[number];

export const WINDOW_WORDS: Record<OverviewWindow, string> = { "24h": "24 hours", "7d": "7 days" };

/** What one project's row reads, each figure null until (or unless) its read answers. */
export interface ScorecardRow {
  project: SeveralApp;
  /** The name the row shows: the project's, with its path when another project in scope has the same name. */
  label: string;
  /** The environment the row reads (envForRow), when the project has one. */
  env: AppEnv | undefined;
  /** In the window: requests, errors, p95 and p50 (ms), the errors of the window before it, and the errors per bucket. */
  requests: number | null;
  errors: number | null;
  priorErrors: number | null;
  p95: number | null;
  p50: number | null;
  errorTrend: readonly number[] | null;
  /** The project's GetTestPortfolio row. */
  tests: PortfolioProject | undefined;
  /** The project's GetVulnerabilityPortfolio row. */
  vulns: VulnPortfolioProject | undefined;
  /** Its hosting cost this month to date, in nanodollars (GetProjectCost). */
  costNanos: bigint | null;
  /** It cut a release (the releases read lists one). */
  hasReleases: boolean;
}

/**
 * The environment a project's row reads: the one named `env`. The default,
 * prod, falls back to the project's first environment, as the Overview always
 * has (a project whose long-lived environment is not called prod still
 * shows); any other name the scope control picks is read exactly.
 */
export function envForRow<E extends { name: string }>(envs: readonly E[] | undefined, env: string): E | undefined {
  if (!envs) return undefined;
  const named = envs.find((candidate) => candidate.name === env);
  if (named || env !== "prod") return named;
  return envs[0];
}

/** Whether the project's app is deployed in the environment the row reads. */
export function isDeployed(row: Pick<ScorecardRow, "project" | "env">): boolean {
  return !!row.project.deployed && !!row.env;
}

/** Active: deployed, or tested (a recorded run), or released (a cut). Every other project folds into the idle row. */
export function isActive(row: ScorecardRow): boolean {
  return isDeployed(row) || !!row.tests?.hasRuns || row.hasReleases;
}

/** "~/work/taskapp" for a path under a home directory; the path as it is otherwise. */
export function shortPath(path: string): string {
  return path.replace(/^\/(?:home|Users)\/[^/]+(?=\/|$)/, "~");
}

/**
 * The name each project shows: its own, and for two projects of one name (two
 * checkouts of the same app) its path beside it, so the rows can be told apart.
 */
export function displayNames(projects: readonly SeveralApp[]): Map<string, string> {
  const counts = new Map<string, number>();
  for (const project of projects) counts.set(project.name, (counts.get(project.name) ?? 0) + 1);
  return new Map(
    projects.map((project) => {
      const twin = (counts.get(project.name) ?? 0) > 1 && project.path;
      return [project.key, twin ? `${project.name} (${shortPath(project.path!)})` : project.name];
    }),
  );
}

// ── Figures ─────────────────────────────────────────────────────────────────

/** Coverage across a project's (or the portfolio's) languages, weighted by statements. */
export interface CombinedCoverage {
  covered: number;
  statements: number;
  /** covered / statements, 0–100. */
  percent: number;
  /** Each language summed in, in the server's order. */
  parts: { lang: string; name: string; covered: number; statements: number; percent: number }[];
  /** Languages counted by line: a line is not a statement, so they are listed, never summed in. */
  byLine: { lang: string; name: string; percent: number }[];
}

/**
 * One coverage figure over every language counted by statement: the covered
 * statements over the statements, summed across languages. Null with none.
 */
export function combinedCoverage(coverage: readonly PortfolioCoverage[] | undefined): CombinedCoverage | null {
  const parts: CombinedCoverage["parts"] = [];
  const byLine: CombinedCoverage["byLine"] = [];
  for (const entry of coverage ?? []) {
    const name = languageName(entry.lang);
    if (entry.granularity === "line") {
      byLine.push({ lang: entry.lang, name, percent: entry.combined.percent });
      continue;
    }
    if (entry.combined.statements <= 0) continue;
    parts.push({ lang: entry.lang, name, covered: entry.combined.covered, statements: entry.combined.statements, percent: entry.combined.percent });
  }
  if (parts.length === 0) return null;
  const covered = parts.reduce((sum, part) => sum + part.covered, 0);
  const statements = parts.reduce((sum, part) => sum + part.statements, 0);
  return { covered, statements, percent: (covered / statements) * 100, parts, byLine };
}

/** A pass rate with its n: the server's runs-weighted rate, and the passed and judged runs behind it. */
export interface PassFigure {
  rate: number;
  passed: number;
  runs: number;
}

export function passFigure(source: Pick<PortfolioTotals, "passRate" | "passRateRuns"> | Pick<PortfolioProject, "passRate" | "passRateRuns"> | undefined): PassFigure | null {
  if (!source || source.passRate === null || source.passRateRuns <= 0) return null;
  return { rate: source.passRate, passed: Math.round(source.passRate * source.passRateRuns), runs: source.passRateRuns };
}

/** How the window's errors compare with the window before it. */
export type ErrorChange = { kind: "up" | "down"; ratio: number } | { kind: "new" } | { kind: "flat" } | { kind: "gone" };

export function errorChange(errors: number | null, prior: number | null): ErrorChange | null {
  if (errors === null || prior === null) return null;
  if (prior === 0) return errors === 0 ? { kind: "flat" } : { kind: "new" };
  if (errors === 0) return { kind: "gone" };
  const ratio = errors / prior;
  if (ratio >= 1.05) return { kind: "up", ratio };
  if (ratio <= 0.95) return { kind: "down", ratio };
  return { kind: "flat" };
}

/** "↑ 3.7×", "↓ 40%", "new", "flat", "none now". */
export function errorChangeWords(change: ErrorChange): string {
  switch (change.kind) {
    case "up":
      return `↑ ${change.ratio >= 10 ? Math.round(change.ratio) : change.ratio.toFixed(1)}×`;
    case "down":
      return `↓ ${Math.round((1 - change.ratio) * 100)}%`;
    case "new":
      return "new";
    case "gone":
      return "none now";
    case "flat":
      return "flat";
  }
}

/** Whether the errors are rising enough to paint the count: new, or at least doubled. */
export function errorsRising(change: ErrorChange | null): boolean {
  return !!change && (change.kind === "new" || (change.kind === "up" && change.ratio >= 2));
}

/** The vulnerability cell: the worst of critical and high as a badge, medium as the count beside it. */
export interface VulnFigure {
  critical: number;
  high: number;
  moderate: number;
}

export function vulnFigure(counts: SeverityCounts | undefined): VulnFigure | null {
  return counts ? { critical: counts.critical, high: counts.high, moderate: counts.medium } : null;
}

/** "$0.04" from nanodollars. */
export function formatNanosUsd(nanos: bigint): string {
  return `$${(Number(nanos) / 1e9).toFixed(2)}`;
}

/** The release live in the row's environment, and when it was promoted there (epoch ms; null unknown). */
export function liveRelease(env: AppEnv | undefined): { version: string; at: number | null } | null {
  if (!env?.release) return null;
  const at = env.deployedAt ? Date.parse(env.deployedAt) : NaN;
  return { version: env.release, at: Number.isFinite(at) ? at : null };
}

// ── Sorting ─────────────────────────────────────────────────────────────────

export const SORT_KEYS = ["project", "health", "errors", "p95", "tests", "coverage", "vulns", "release", "cost"] as const;
export type SortKey = (typeof SORT_KEYS)[number];
export interface Sort {
  key: SortKey;
  dir: "asc" | "desc";
}

/** The order the rows open in: most errors first. */
export const DEFAULT_SORT: Sort = { key: "errors", dir: "desc" };

/** The direction a column sorts in when first picked: names A–Z, figures worst or biggest first. */
export function firstDirection(key: SortKey): Sort["dir"] {
  return key === "project" || key === "tests" || key === "coverage" ? "asc" : "desc";
}

const VERDICT_RANK: Partial<Record<HostedVerdict, number>> = { diverged: 4, degraded: 3, converging: 2, converged: 1 };

/** A row's value under `key`: a number, a name, or null (sorted last, whichever way). */
export function sortValue(row: ScorecardRow, key: SortKey): number | string | null {
  switch (key) {
    case "project":
      return row.label.toLowerCase();
    case "health":
      return isDeployed(row) && row.env ? (VERDICT_RANK[row.env.verdict] ?? 0) : null;
    case "errors":
      return isDeployed(row) ? row.errors : null;
    case "p95":
      return isDeployed(row) && row.requests ? row.p95 : null;
    case "tests":
      return passFigure(row.tests)?.rate ?? null;
    case "coverage":
      return combinedCoverage(row.tests?.coverage)?.percent ?? null;
    case "vulns": {
      const vulns = row.vulns?.hasData ? vulnFigure(row.vulns.counts) : null;
      // Critical outranks any number of high, high any number of moderate.
      return vulns ? vulns.critical * 1e12 + vulns.high * 1e6 + vulns.moderate : null;
    }
    case "release":
      return liveRelease(row.env)?.at ?? null;
    case "cost":
      return row.costNanos === null ? null : Number(row.costNanos);
  }
}

/** The rows in `sort`'s order; a row with no value under the key sorts last either way, ties by name. */
export function sortRows(rows: readonly ScorecardRow[], sort: Sort): ScorecardRow[] {
  const sign = sort.dir === "asc" ? 1 : -1;
  return [...rows].sort((a, b) => {
    const va = sortValue(a, sort.key);
    const vb = sortValue(b, sort.key);
    if (va === null || vb === null) {
      if (va !== vb) return va === null ? 1 : -1;
    } else if (va !== vb) {
      const order = typeof va === "string" || typeof vb === "string" ? String(va).localeCompare(String(vb)) : va - vb;
      if (order !== 0) return order * sign;
    }
    return a.label.localeCompare(b.label);
  });
}

// ── The "All projects" row ──────────────────────────────────────────────────

export interface ScorecardTotals {
  active: number;
  idle: number;
  /** Projects deployed in the environment read, how many the control plane judged healthy, and how many degraded or unhealthy. */
  health: { deployed: number; healthy: number; degraded: number };
  /** The backend's errors over every project in scope (one read), the one project with every one of them if so, and how many rows have any. */
  errors: { total: number; allIn: string | null; projects: number } | null;
  tests: PassFigure | null;
  coverage: CombinedCoverage | null;
  vulns: VulnFigure | null;
  /** The newest release live across the rows, and whose. */
  release: { version: string; at: number; project: string } | null;
  /** The rows' costs summed, and whether a deployed project's cost had not answered (the sum is then a lower bound). */
  cost: { nanos: bigint; partial: boolean } | null;
}

export interface TotalsInput {
  /** Every project's row, active and idle. */
  rows: readonly ScorecardRow[];
  /** The errors one observability read counted over every project in scope; null until it answers. */
  errorsTotal: number | null;
  /** GetTestPortfolio's totals, when they describe every project in scope (not capped or truncated). */
  testTotals: PortfolioTotals | undefined;
  /** GetVulnerabilityPortfolio's totals, likewise. */
  vulnTotals: VulnPortfolioTotals | undefined;
}

export function scorecardTotals({ rows, errorsTotal, testTotals, vulnTotals }: TotalsInput): ScorecardTotals {
  const active = rows.filter(isActive);
  const deployed = rows.filter(isDeployed);
  const withErrors = deployed.filter((row) => (row.errors ?? 0) > 0);
  const allIn = errorsTotal !== null && errorsTotal > 0 && withErrors.length === 1 && withErrors[0]!.errors === errorsTotal ? withErrors[0]!.label : null;
  let release: ScorecardTotals["release"] = null;
  for (const row of deployed) {
    const live = liveRelease(row.env);
    if (live?.at != null && (!release || live.at > release.at)) release = { version: live.version, at: live.at, project: row.label };
  }
  const costs = deployed.map((row) => row.costNanos);
  const known = costs.filter((cost): cost is bigint => cost !== null);
  return {
    active: active.length,
    idle: rows.length - active.length,
    health: {
      deployed: deployed.length,
      healthy: deployed.filter((row) => row.env!.verdict === "converged").length,
      degraded: deployed.filter((row) => row.env!.verdict === "degraded" || row.env!.verdict === "diverged").length,
    },
    errors: errorsTotal === null ? null : { total: errorsTotal, allIn, projects: withErrors.length },
    tests: passFigure(testTotals),
    coverage: combinedCoverage(testTotals?.coverage),
    vulns: vulnTotals && vulnTotals.projectsWithData > 0 ? vulnFigure(vulnTotals.counts) : null,
    release,
    cost: known.length === 0 ? null : { nanos: known.reduce((sum, cost) => sum + cost, 0n), partial: known.length < costs.length },
  };
}
