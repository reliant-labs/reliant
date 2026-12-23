// Copyright (c) 2025 Reliant Labs

/**
 * What the Projects page (control-plane docs/design/unified-shell-and-projects.md
 * §8.3) does with the catalog's listed rows that the selector does not: its
 * three sections, and where "Get the code" clones from.
 *
 *   Your projects          the person's own projects;
 *   Shared with the org    teammates' projects shared with them (viewer shape);
 *   Apps without code here org apps none of those projects contain, with a
 *                          live environment;
 *   Not deployed           the same, with no live environment: folded, closed
 *                          until opened (or while searching). A project row
 *                          is never folded, only app-only rows.
 *
 * Apps scheduled for deletion are in none of these: they are not catalog
 * rows (catalog.ts `scheduled`), and the page lists them apart, as
 * "Recently deleted", to whoever may cancel.
 *
 * Each section keeps listCatalog's order (pinned first, then recent
 * activity), so a filter, a search or a pin moves a row within its section,
 * never across one. Pure: no React, no RPCs.
 */

import { isUndeployedAppRow, rowApps, type AppChipModel, type ListedRow } from "./catalog";

export type ProjectsSectionId = "yours" | "shared" | "apps" | "not_deployed";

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
  apps: "Apps without code here",
  not_deployed: "Not deployed",
};

const SECTION_ORDER: readonly ProjectsSectionId[] = ["yours", "shared", "apps", "not_deployed"];

function sectionOf({ row }: ListedRow): ProjectsSectionId {
  if (isUndeployedAppRow(row)) return "not_deployed";
  if (row.kind === "app") return "apps";
  return row.shared ? "shared" : "yours";
}

/** The page's sections of `listed` (already sorted), in page order; empty ones left out. */
export function projectsPageSections(listed: readonly ListedRow[]): ProjectsSection[] {
  const by: Record<ProjectsSectionId, ListedRow[]> = { yours: [], shared: [], apps: [], not_deployed: [] };
  for (const entry of listed) by[sectionOf(entry)].push(entry);
  return SECTION_ORDER.filter((id) => by[id].length > 0).map((id) => ({
    id,
    label: SECTION_LABELS[id],
    rows: by[id],
    ...(id === "not_deployed" ? { folded: true } : {}),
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
