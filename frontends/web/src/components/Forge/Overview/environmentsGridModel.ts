// Copyright (c) 2026 Reliant Labs

/**
 * The aggregate Environments grid's model: projects × environments from ONE
 * ListEnvironments answer (hooks/release-queries.ts useEnvironmentsAcross).
 *
 * Rows are the projects in scope, columns the long-lived environment names
 * any of them has (dev, staging, prod… in lifecycle order), and a cell is
 * what that project's environment of that name records: deployed (it has a
 * promotion), not deployed yet, or held. Previews are short-lived and named
 * per branch, so they share one column, a count per project. Nothing here is
 * observed health: the one-project page reads that per environment.
 */

import { DeployEnvironmentLifetime, type DeployEnvironment } from "@/gen/controlplane/controlplane/v1/deploy_pb";

import type { SeveralApp } from "../Console/severalProjects";

export type EnvCellState = "deployed" | "not-deployed" | "on-hold";

export interface EnvCell {
  id: string;
  name: string;
  project: string;
  state: EnvCellState;
  /** Promotions need a person's approval here. */
  protected: boolean;
}

export interface EnvironmentsGrid {
  /** The long-lived environment names, in lifecycle order. */
  columns: string[];
  /** Whether any project in scope has a preview: the grid shows a Previews column. */
  previews: boolean;
  /** A project's long-lived environments by name, by app. */
  cells: ReadonlyMap<string, ReadonlyMap<string, EnvCell>>;
  /** A project's previews, by app. */
  previewsOf: ReadonlyMap<string, readonly EnvCell[]>;
}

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

/** A preview: the server says so (lifetime), or it expires (only previews may). */
export function isPreview(env: Pick<DeployEnvironment, "lifetime" | "expiresAt">): boolean {
  return env.lifetime === DeployEnvironmentLifetime.PREVIEW || env.expiresAt !== undefined;
}

/** What a cell records: a hold wins, then whether it has ever been promoted to. */
export function envCellState(env: Pick<DeployEnvironment, "holds" | "currentPromotionId">): EnvCellState {
  if ((env.holds ?? []).length > 0) return "on-hold";
  return env.currentPromotionId ? "deployed" : "not-deployed";
}

/** The grid for `apps` from their environments. */
export function environmentsGrid(environments: readonly DeployEnvironment[], apps: readonly SeveralApp[]): EnvironmentsGrid {
  const inScope = new Set(apps.map((app) => app.app));
  const cells = new Map<string, Map<string, EnvCell>>();
  const previewsOf = new Map<string, EnvCell[]>();
  const names: string[] = [];
  for (const env of environments) {
    if (!inScope.has(env.project)) continue;
    const cell: EnvCell = { id: env.id, name: env.name, project: env.project, state: envCellState(env), protected: env.protected };
    if (isPreview(env)) {
      previewsOf.set(env.project, [...(previewsOf.get(env.project) ?? []), cell]);
      continue;
    }
    names.push(env.name);
    const row = cells.get(env.project) ?? new Map<string, EnvCell>();
    row.set(env.name, cell);
    cells.set(env.project, row);
  }
  return { columns: orderEnvironmentNames(names), previews: previewsOf.size > 0, cells, previewsOf };
}

export const ENV_CELL_WORDS: Record<EnvCellState, string> = {
  deployed: "Deployed",
  "not-deployed": "Not deployed",
  "on-hold": "On hold",
};

export const ENV_CELL_MEANS: Record<EnvCellState, string> = {
  deployed: "A release has been promoted here. Open the environment for its health and its last deploy.",
  "not-deployed": "Recorded, with no release promoted here yet.",
  "on-hold": "Promotions here are held until someone resolves the hold.",
};
