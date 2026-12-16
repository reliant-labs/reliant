// Copyright (c) 2026 Reliant Labs

/**
 * The blended Environments grid's model (EnvironmentsBlendedPage.tsx): apps ×
 * environments from the org-wide read the blend scope already makes
 * (useApps: ListEnvironments + GetStatus), so the grid costs no request per app.
 *
 * Rows are the shown apps, worst first; columns the long-lived environment
 * names any of them has, in lifecycle order (dev, staging, …, prod); a cell
 * is that app's environment of that name: its verdict, release and age.
 * Previews are named per branch, so they are a count per app.
 */

import type { AppEnv } from "@/services/forge/apps";
import type { HostedVerdict } from "@/services/forge/topology";

import type { BlendedApp } from "../Console/blend";

/** Where a name sits in the usual path to production; unknown names sit between, alphabetically. */
const LIFECYCLE_RANK: Record<string, number> = {
  local: 0,
  dev: 1,
  development: 1,
  test: 2,
  qa: 2,
  e2e: 2,
  staging: 3,
  stage: 3,
  preprod: 4,
  canary: 6,
  prod: 7,
  production: 7,
};

/** Environment names in lifecycle order: dev, staging, then any other, then prod. */
export function orderEnvironmentNames(names: Iterable<string>): string[] {
  const rank = (name: string) => LIFECYCLE_RANK[name.toLowerCase()] ?? 5;
  return [...new Set(names)].sort((a, b) => rank(a) - rank(b) || a.localeCompare(b));
}

/** How badly a verdict needs someone: known-bad first, then unknown, then the rest. */
const VERDICT_RANK: Record<HostedVerdict, number> = { degraded: 0, diverged: 1, unknown: 2, converging: 3, converged: 4 };

export interface EnvironmentsGridRow {
  app: BlendedApp;
  /** Its long-lived environments by name. */
  cells: ReadonlyMap<string, AppEnv>;
  previews: number;
}

export interface EnvironmentsGrid {
  columns: string[];
  /** Whether any app has a preview: the grid shows a Previews column. */
  previews: boolean;
  rows: EnvironmentsGridRow[];
}

/** The worst verdict among an app's environments' (its rank). */
function worst(row: EnvironmentsGridRow): number {
  let rank = VERDICT_RANK.converged + 1;
  for (const env of row.cells.values()) if (!env.loading) rank = Math.min(rank, VERDICT_RANK[env.verdict]);
  return rank;
}

/** The grid of `apps` (their summaries' long-lived environments), the apps whose environments need someone first. */
export function environmentsGrid(apps: readonly BlendedApp[]): EnvironmentsGrid {
  const names: string[] = [];
  const rows = apps.map((app): EnvironmentsGridRow => {
    const cells = new Map<string, AppEnv>();
    for (const env of app.summary?.envs ?? []) {
      if (env.preview) continue;
      names.push(env.name);
      cells.set(env.name, env);
    }
    return { app, cells, previews: app.summary?.previews ?? 0 };
  });
  // Stable: apps equally well keep the shell's order.
  const ranked = rows.map((row, index) => ({ row, index, rank: worst(row) }));
  ranked.sort((a, b) => a.rank - b.rank || a.index - b.index);
  return { columns: orderEnvironmentNames(names), previews: rows.some((row) => row.previews > 0), rows: ranked.map(({ row }) => row) };
}
