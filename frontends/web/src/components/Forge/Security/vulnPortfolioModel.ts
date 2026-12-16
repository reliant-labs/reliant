// Copyright (c) 2026 Reliant Labs

/**
 * The blended Vulnerabilities page's words for the group summary
 * (VulnerabilitiesBlendedPage.tsx) over GetVulnerabilityPortfolio
 * (control-plane#4024), read by useVulnerabilityPortfolio and mapped in
 * services/controlPlane/vulnerabilities/wire.ts. The counting rule is the
 * server's: within an app each finding counts once across the environments
 * the reader may read; the totals sum the apps, so one advisory in two apps
 * is two exposures. Nothing here counts findings.
 */

import type { ScanState, SeverityCounts, VulnPortfolioProject } from "@/services/controlPlane/vulnerabilities/types";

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
export function scanWords(row: Pick<VulnPortfolioProject, "hasData" | "coverage" | "scanState" | "narrowed">, databaseStale = false): string {
  if (!row.hasData) return SCAN_WORDS.none;
  const { artifacts, scanned } = row.coverage;
  const parts = [`scanned ${scanned} of ${artifacts} ${artifacts === 1 ? "artifact" : "artifacts"}`];
  const state = databaseStale && row.scanState === "scanned" ? "stale" : row.scanState;
  if (state !== "scanned") parts.push(SCAN_WORDS[state]);
  if (row.narrowed) parts.push("your environments only");
  return parts.join(" · ");
}
