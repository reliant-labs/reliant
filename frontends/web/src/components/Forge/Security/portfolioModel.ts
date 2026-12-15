// Copyright (c) 2026 Reliant Labs

/**
 * What the aggregate Vulnerabilities page (VulnerabilitiesAggregatePage.tsx)
 * draws from one GetVulnerabilityPortfolio answer
 * (hooks/vulnerability-queries.ts useVulnerabilityPortfolio): the totals
 * strip, each row's words, and which state the page is in.
 *
 * Every total is the SERVER's (VulnPortfolioTotals): a finding is counted once
 * per project, and the same advisory in two projects is two exposures. A
 * source scan's figures are never added to a project's environment figures;
 * they are their own row and their own totals. And, as on every Security
 * page, UNKNOWN IS NEVER CLEAN: a row with nothing scanned is never zero
 * findings.
 */

import type { ScanState, SeverityCounts, VulnPortfolio, VulnPortfolioProject } from "@/services/controlPlane/vulnerabilities/types";

import type { AggregateTotal, ProjectAccess } from "../Console/aggregate/AggregatePage";
import type { SeveralApp } from "../Console/severalProjects";
import { SCAN_STATE_LABEL } from "./vulnModel";

/** The severities a row shows a column for. Negligible and unknown still count in every total the server sums. */
export const PORTFOLIO_SEVERITIES = ["critical", "high", "medium", "low"] as const satisfies readonly (keyof SeverityCounts)[];

const count = (value: number) => value.toLocaleString("en-US");

/**
 * What GetVulnerabilityPortfolio is asked for the projects in scope: their
 * forge apps, each once, so the rows and the totals are exactly the projects
 * shown. Every project of an org too large to name is asked as "all": the
 * server lists and totals the 50 with the most recent SBOM, and says so
 * (truncated). A chosen several that large is cut by the hook (capped),
 * never widened to projects nobody chose.
 */
export function portfolioProjects(apps: readonly SeveralApp[], mode: "many" | "all", max = 50): readonly string[] | "all" {
  const named = [...new Set(apps.map((app) => app.app))];
  return mode === "all" && named.length > max ? "all" : named;
}

/** The portfolio's rows by forge project. */
export function rowsByProject(portfolio: VulnPortfolio | undefined): ReadonlyMap<string, VulnPortfolioProject> {
  return new Map((portfolio?.projects ?? []).map((row) => [row.project, row]));
}

/**
 * A project's row state: `ok` when an environment it may read runs a release
 * or it has a source scan; `no-data` for an explicit row with neither;
 * `not-included` when the answer has no row for it (a project past the 50
 * of an "all" read).
 */
export function accessOf(rows: ReadonlyMap<string, VulnPortfolioProject>) {
  return (project: SeveralApp): ProjectAccess => {
    const row = rows.get(project.app);
    if (!row) return "not-included";
    return row.hasData || row.source ? "ok" : "no-data";
  };
}

/** Whether nothing in the answer was ever scanned: no project runs a release with data, and none has a source scan. */
export function nothingScanned(portfolio: VulnPortfolio): boolean {
  return portfolio.totals.projectsWithData === 0 && portfolio.totals.projectsWithSource === 0 && portfolio.projects.every((row) => !row.hasData && !row.source);
}

/** "3 environments, 1 prod": what a row's environment figures cover. */
export function environmentsWords(row: Pick<VulnPortfolioProject, "environments" | "prodEnvironments">): string {
  const envs = `${count(row.environments)} ${row.environments === 1 ? "environment" : "environments"}`;
  return row.prodEnvironments > 0 ? `${envs}, ${count(row.prodEnvironments)} prod` : envs;
}

/**
 * Whether a scan state can vouch for its figures. Anything else (not
 * scanned, pending, failed, a stale database) is said beside them.
 */
export function vouched(state: ScanState): boolean {
  return state === "scanned";
}

/** A scan state as a row's freshness cell says it when it cannot vouch: "Scan failed", "Stale database". */
export function scanWords(state: ScanState): string {
  return SCAN_STATE_LABEL[state];
}

/** "abc1234": a commit as a row shows it. */
export function shortCommit(sha: string): string {
  return sha.slice(0, 7);
}

/** A CI run link the page may follow: http(s) only, since a recording CI job supplies it. */
export function safeRunUrl(url: string): string | null {
  try {
    const parsed = new URL(url);
    return parsed.protocol === "https:" || parsed.protocol === "http:" ? parsed.href : null;
  } catch {
    return null;
  }
}

/** The page's totals strip, all of it the server's. Source scans appear only once a row has one. */
export function portfolioTotals(portfolio: VulnPortfolio): AggregateTotal[] {
  const { totals } = portfolio;
  const strip: AggregateTotal[] = [
    { label: "Critical", value: count(totals.counts.critical) },
    { label: "High", value: count(totals.counts.high) },
    { label: "Critical or high in prod", value: count(totals.inProdCounts.critical + totals.inProdCounts.high) },
    { label: "Fixable", value: count(totals.fixable) },
    { label: "Known exploited (KEV)", value: count(totals.kev) },
    { label: "Would block a promotion", value: count(totals.blocking) },
    { label: "Projects with a deployed release", value: `${count(totals.projectsWithData)} of ${count(totals.projects)}` },
  ];
  if (totals.projectsWithSource > 0) {
    strip.push({
      label: `Critical or high in source scans (${count(totals.projectsWithSource)} ${totals.projectsWithSource === 1 ? "project" : "projects"})`,
      value: count(totals.sourceCounts.critical + totals.sourceCounts.high),
    });
  }
  return strip;
}
