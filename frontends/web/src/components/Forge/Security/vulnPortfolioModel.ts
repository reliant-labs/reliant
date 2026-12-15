// Copyright (c) 2026 Reliant Labs

/**
 * GetVulnerabilityPortfolio read for the blended Vulnerabilities page
 * (VulnerabilitiesBlendedPage.tsx): the group summary over several apps in
 * ONE answer (control-plane#4024). The counting rule is the server's: within
 * an app each finding counts once across the environments the reader may
 * read; the totals sum the apps, so one advisory in two apps is two
 * exposures. Nothing here counts findings: it maps the answer and says it in
 * words.
 */

import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";

import type {
  GetVulnerabilityPortfolioResponse,
  VulnerabilityCoverage,
  VulnerabilityPortfolioProject,
  VulnerabilityPortfolioTotals,
  VulnerabilitySeverityCounts,
} from "@/gen/controlplane/services/vulnerability/v1/vulnerability_pb";
import type { ScanState, SeverityCounts, VulnCoverage } from "@/services/controlPlane/vulnerabilities/types";
import { scanStateOf } from "@/services/controlPlane/vulnerabilities/wire";

/** One app's row: its findings across the environments the reader may read. */
export interface VulnPortfolioApp {
  /** The forge app. */
  project: string;
  /** An environment the reader may read runs a release; false: every figure is zero and means nothing. */
  hasData: boolean;
  /** The reader may read only some of its environments: the figures describe those. */
  narrowed: boolean;
  counts: SeverityCounts;
  /** Findings present, not exempt, in an environment named prod or production. */
  inProdCounts: SeverityCounts;
  kev: number;
  fixable: number;
  blocking: number;
  exempt: number;
  coverage: VulnCoverage;
  /** The least trustworthy state among its environments' current releases. */
  scanState: ScanState;
  lastScannedMs: number | null;
  failingSinceMs: number | null;
  environmentsCounted: number;
}

export interface VulnPortfolioTotals {
  apps: number;
  appsWithData: number;
  counts: SeverityCounts;
  inProdCounts: SeverityCounts;
  kev: number;
  fixable: number;
  blocking: number;
  exempt: number;
  coverage: VulnCoverage;
  scanState: ScanState;
}

export interface VulnPortfolio {
  apps: VulnPortfolioApp[];
  totals: VulnPortfolioTotals;
  /** The newest scans' database is past its freshness bound. */
  databaseStale: boolean;
}

/** GetVulnerabilityPortfolio names at most this many projects. */
export const VULN_PORTFOLIO_MAX_PROJECTS = 50;

const ZERO: SeverityCounts = { critical: 0, high: 0, medium: 0, low: 0, negligible: 0, unknown: 0 };

function ms(ts: Timestamp | undefined): number | null {
  if (!ts) return null;
  const value = timestampMs(ts);
  return value > 0 ? value : null;
}

function countsOf(counts: VulnerabilitySeverityCounts | undefined): SeverityCounts {
  if (!counts) return { ...ZERO };
  return { critical: counts.critical, high: counts.high, medium: counts.medium, low: counts.low, negligible: counts.negligible, unknown: counts.unknown };
}

function coverageOf(coverage: VulnerabilityCoverage | undefined): VulnCoverage {
  return { artifacts: coverage?.artifacts ?? 0, withSbom: coverage?.withSbom ?? 0, scanned: coverage?.scanned ?? 0 };
}

function appOf(row: VulnerabilityPortfolioProject): VulnPortfolioApp {
  return {
    project: row.project,
    hasData: row.hasData,
    narrowed: row.narrowed,
    counts: countsOf(row.counts),
    inProdCounts: countsOf(row.inProdCounts),
    kev: row.kevCount,
    fixable: row.fixableCount,
    blocking: row.blockingCount,
    exempt: row.exemptCount,
    coverage: coverageOf(row.coverage),
    // An app with nothing the reader may read has nothing to judge, whatever the state says.
    scanState: row.hasData ? scanStateOf(row.scanState) : "none",
    lastScannedMs: ms(row.lastScannedAt),
    failingSinceMs: ms(row.failingSince),
    environmentsCounted: row.environmentsCounted,
  };
}

function totalsOf(totals: VulnerabilityPortfolioTotals | undefined): VulnPortfolioTotals {
  return {
    apps: totals?.projects ?? 0,
    appsWithData: totals?.projectsWithData ?? 0,
    counts: countsOf(totals?.counts),
    inProdCounts: countsOf(totals?.inProdCounts),
    kev: totals?.kevCount ?? 0,
    fixable: totals?.fixableCount ?? 0,
    blocking: totals?.blockingCount ?? 0,
    exempt: totals?.exemptCount ?? 0,
    coverage: coverageOf(totals?.coverage),
    scanState: totals && totals.projectsWithData > 0 ? scanStateOf(totals.scanState) : "none",
  };
}

export function portfolioOf(res: GetVulnerabilityPortfolioResponse): VulnPortfolio {
  return { apps: res.projects.map(appOf), totals: totalsOf(res.totals), databaseStale: res.database?.stale ?? false };
}

/** Every severity summed. */
export function countsTotal(counts: SeverityCounts): number {
  return counts.critical + counts.high + counts.medium + counts.low + counts.negligible + counts.unknown;
}

const SCAN_WORDS: Record<ScanState, string> = {
  none: "nothing deployed you can read",
  "no-sbom": "an artifact has no SBOM, so its vulnerabilities are unknown",
  pending: "a scan is pending",
  scanned: "every artifact scanned",
  failed: "the newest scan failed",
  stale: "scanned against a stale database",
};

/**
 * An app's scan state in words: how much is scanned, and what keeps its
 * figures from being trusted ("scanned 3 of 4 artifacts · a scan is
 * pending"). UNKNOWN IS NEVER CLEAN: an app with no data reads as such.
 */
export function scanWords(row: Pick<VulnPortfolioApp, "hasData" | "coverage" | "scanState" | "narrowed">, databaseStale = false): string {
  if (!row.hasData) return SCAN_WORDS.none;
  const { artifacts, scanned } = row.coverage;
  const parts = [`scanned ${scanned} of ${artifacts} ${artifacts === 1 ? "artifact" : "artifacts"}`];
  const state = databaseStale && row.scanState === "scanned" ? "stale" : row.scanState;
  if (state !== "scanned") parts.push(SCAN_WORDS[state]);
  if (row.narrowed) parts.push("your environments only");
  return parts.join(" · ");
}
