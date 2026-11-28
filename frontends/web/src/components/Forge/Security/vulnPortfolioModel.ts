// Copyright (c) 2026 Reliant Labs

/**
 * Pure reading of GetVulnerabilityPortfolio for the aggregate Vulnerabilities
 * page (VulnerabilitiesAggregatePage.tsx): the totals strip, the order of the
 * projects, and a project's coverage in words. Every figure is the server's
 * (each finding counted once per project, totals summed across projects);
 * nothing here counts findings.
 */

import type { ScanState, SeverityCounts, VulnCoverage, VulnPortfolioProject, VulnPortfolioTotals } from "@/services/controlPlane/vulnerabilities/types";

import type { AggregateTotal } from "../Console/aggregate/AggregatePage";
import type { SeveralApp } from "../Console/severalProjects";

const count = (n: number) => n.toLocaleString("en-US");

/** Findings in prod, of every severity: the server's in_prod_counts, read whole. */
export function inProdTotal(counts: SeverityCounts): number {
  return counts.critical + counts.high + counts.medium + counts.low + counts.negligible + counts.unknown;
}

/** The totals strip: severities, then what makes a finding urgent. */
export function vulnTotals(totals: VulnPortfolioTotals): AggregateTotal[] {
  return [
    { label: "Critical", value: count(totals.counts.critical) },
    { label: "High", value: count(totals.counts.high) },
    { label: "Medium", value: count(totals.counts.medium) },
    { label: "Low", value: count(totals.counts.low) },
    { label: "In prod", value: count(inProdTotal(totals.inProdCounts)) },
    { label: "Known exploited", value: count(totals.kev) },
    { label: "Fixable", value: count(totals.fixable) },
    { label: "Blocking", value: count(totals.blocking) },
  ];
}

/** The portfolio's rows by forge project. */
export function portfolioRowsByProject(rows: readonly VulnPortfolioProject[] | undefined): ReadonlyMap<string, VulnPortfolioProject> {
  return new Map((rows ?? []).map((row) => [row.project, row]));
}

/**
 * The projects as the page lists them: most critical findings first, then
 * most high; projects with nothing to read (no data, or not in the answer)
 * last, in the order they came.
 */
export function rankByExposure(apps: readonly SeveralApp[], rows: ReadonlyMap<string, VulnPortfolioProject>): SeveralApp[] {
  const score = (app: SeveralApp) => {
    const row = rows.get(app.app);
    return row?.hasData ? row : null;
  };
  return apps
    .map((app, index) => ({ app, index, row: score(app) }))
    .sort((a, b) => {
      if (!a.row || !b.row) return a.row ? -1 : b.row ? 1 : a.index - b.index;
      return b.row.counts.critical - a.row.counts.critical || b.row.counts.high - a.row.counts.high || a.index - b.index;
    })
    .map(({ app }) => app);
}

const SCAN_WORDS: Partial<Record<ScanState, string>> = {
  "no-sbom": "an artifact has no SBOM",
  pending: "a scan is pending",
  failed: "the newest scan failed",
  stale: "scanned against a stale database",
};

/** "scanned 3 of 4 artifacts", with what keeps the figures from being trusted when the scan state is not clean. */
export function coverageWords(coverage: VulnCoverage, scanState: ScanState): { words: string; caveat: string | null } {
  const words = `scanned ${count(coverage.scanned)} of ${count(coverage.artifacts)} ${coverage.artifacts === 1 ? "artifact" : "artifacts"}`;
  return { words, caveat: SCAN_WORDS[scanState] ?? null };
}
