// Copyright (c) 2025 Reliant Labs

/**
 * What the Projects page (control-plane docs/design/unified-shell-and-projects.md
 * §8.3) does with the catalog's listed rows that the selector does not: its
 * three sections, and where "Get the code" clones from.
 *
 *   Your projects          the person's own projects;
 *   Shared with the org    teammates' projects shared with them (viewer shape);
 *   Apps without a project org apps none of those projects contain: those
 *                          with a live environment first, then those with
 *                          nothing deployed. Folded, closed until the page
 *                          has a reason to open it. A project row is never
 *                          folded, only app-only rows.
 *
 * Apps scheduled for deletion are in none of these: they are not catalog
 * rows (catalog.ts `scheduled`), and the page lists them apart, as
 * "Recently deleted", to whoever may cancel.
 *
 * Each section keeps listCatalog's order (pinned first, then recent
 * activity), so a filter, a search or a pin moves a row within its section,
 * never across one (in the apps section, within the deployed apps or within
 * the rest). Pure: no React, no RPCs.
 */

import { isScheduledForDeletion, isUndeployedAppRow, rowApps, type AppChipModel, type HostedAppsState, type ListedRow } from "./catalog";

export type ProjectsSectionId = "yours" | "shared" | "apps";

export interface ProjectsSection {
  id: ProjectsSectionId;
  label: string;
  rows: ListedRow[];
  /** Folded: its rows are out of sight until the person opens it. */
  folded?: boolean;
}

const SECTION_LABELS: Record<ProjectsSectionId, string> = {
  yours: "Your projects",
  shared: "Shared with the org",
  apps: "Apps without a project",
};

const SECTION_ORDER: readonly ProjectsSectionId[] = ["yours", "shared", "apps"];

function sectionOf({ row }: ListedRow): ProjectsSectionId {
  if (row.kind === "app") return "apps";
  return row.shared ? "shared" : "yours";
}

/** The page's sections of `listed` (already sorted), in page order; empty ones left out. */
export function projectsPageSections(listed: readonly ListedRow[]): ProjectsSection[] {
  const by: Record<ProjectsSectionId, ListedRow[]> = { yours: [], shared: [], apps: [] };
  for (const entry of listed) by[sectionOf(entry)].push(entry);
  // Running apps lead; the sort is stable, so each part keeps listCatalog's order.
  by.apps.sort((a, b) => Number(isUndeployedAppRow(a.row)) - Number(isUndeployedAppRow(b.row)));
  return SECTION_ORDER.filter((id) => by[id].length > 0).map((id) => ({
    id,
    label: SECTION_LABELS[id],
    rows: by[id],
    ...(id === "apps" ? { folded: true } : {}),
  }));
}

/**
 * The rows the person can see now: every section's, less a folded section's
 * while it is closed. Select all and the bulk selection act on these alone,
 * so Hide and Delete never reach a row out of sight.
 */
export function visibleRows(sections: readonly ProjectsSection[], open: (id: ProjectsSectionId) => boolean): ListedRow[] {
  return sections.flatMap((section) => (!section.folded || open(section.id) ? section.rows : []));
}

/**
 * The repository an app was last cut from: its newest recorded source with a
 * remote (canonical `host/owner/repo`), or null when it has none (a local
 * checkout, CI that sent no source, an older forge).
 */
export function appSourceRemote(app: AppChipModel): string | null {
  return app.hosted?.sources.find((source) => source.remote !== "")?.remote ?? null;
}

// A canonical remote: a hostname (letters, digits, dots, hyphens; an
// optional port), then two or more path segments (owner/repo, or a group's
// subgroups) of letters, digits, dots, underscores and hyphens, never `.` or
// `..`. No scheme, credentials, query, fragment, `@` or backslash.
const CANONICAL_REMOTE = /^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)+(?::\d{1,5})?(?:\/[A-Za-z0-9._-]+){2,}$/i;

/**
 * The clone URL of a canonical `host/owner/repo` remote, or null when the
 * server's string is not one. The remote comes from recorded release
 * metadata, so it is checked before it pre-fills the clone flow: anything
 * else (a scheme, credentials, `..`, a query) is not offered.
 */
export function cloneUrlOf(remote: string): string | null {
  if (!CANONICAL_REMOTE.test(remote)) return null;
  if (remote.split("/").some((segment) => segment === "." || segment === "..")) return null;
  return `https://${remote}`;
}

/** How many apps the rows hold, an app two projects hold counted once. */
export function appCount(listed: readonly ListedRow[]): number {
  return new Set(listed.flatMap(({ row }) => rowApps(row).map((app) => app.name))).size;
}

/**
 * The page header's apps, each name once (an app two projects hold counts
 * once), an app scheduled for deletion in neither number:
 *
 *   deployed              it has a live environment: the rule the apps fold's
 *                         "Select N not deployed" uses, so the two never
 *                         disagree;
 *   notDeployed           every other app: an app-only row in the fold, or a
 *                         project's app (a forge.yaml nobody shipped, or an
 *                         app whose environments are all gone);
 *   notDeployedInProjects those of notDeployed a project holds, which the
 *                         fold does not list, so the header can say where the
 *                         rest are.
 *
 * `known` is false when the org's apps could not be read: nothing can be
 * said to be deployed or not, and the header says only how many there are.
 */
export interface AppTally {
  known: boolean;
  total: number;
  deployed: number;
  notDeployed: number;
  notDeployedInProjects: number;
}

export function appTally(listed: readonly ListedRow[], hostedAppsState: HostedAppsState): AppTally {
  const tally: AppTally = { known: hostedAppsState === "ok", total: 0, deployed: 0, notDeployed: 0, notDeployedInProjects: 0 };
  const seen = new Set<string>();
  for (const { row } of listed) {
    for (const app of rowApps(row)) {
      if (seen.has(app.name) || isScheduledForDeletion(app)) continue;
      seen.add(app.name);
      tally.total += 1;
      if (app.environments.length > 0) tally.deployed += 1;
      else {
        tally.notDeployed += 1;
        if (row.kind === "project") tally.notDeployedInProjects += 1;
      }
    }
  }
  return tally;
}

/**
 * The header's apps in words: "22 deployed apps · 45 not deployed", the
 * second part left out when it is zero, and "(2 in projects)" after it when
 * some of those are a project's (the fold lists only the rest). Unknown
 * state: "67 apps". Nothing at all: "".
 */
export function appTallyLabel(tally: AppTally): string {
  if (tally.total === 0) return "";
  if (!tally.known) return `${tally.total} ${tally.total === 1 ? "app" : "apps"}`;
  const parts = [`${tally.deployed} deployed ${tally.deployed === 1 ? "app" : "apps"}`];
  if (tally.notDeployed > 0) {
    const where = tally.notDeployedInProjects > 0 ? ` (${tally.notDeployedInProjects} in projects)` : "";
    parts.push(`${tally.notDeployed} not deployed${where}`);
  }
  return parts.join(" · ");
}
