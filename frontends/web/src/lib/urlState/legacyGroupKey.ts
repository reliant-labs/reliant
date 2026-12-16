// Copyright (c) 2026 Reliant Labs

/**
 * `?group=` IS THE SHELL'S PROJECT GROUP (shellScope.ts groupParam), carried
 * on every page (routeSchemas.ts PROJECTS_CARRIED). Pages that once kept
 * their own state under `group` moved it to a key of their own, so using the
 * page no longer drops the person's project group:
 *
 *   Dashboards     the list's section filter   → `section`
 *   ML             a list's grouping           → `groupBy`
 *                  an eval run's sample slice  → `slice`
 *   Workflow runs  repeat grouping off         → `groupRepeats`
 *
 * An old link still opens as it did: a page's `beforeLoad` calls
 * legacyGroupSearch, and when the `?group=` value is one the page used to write
 * (never a project group id) the URL is replaced with that value under the
 * page's key. The redirect is an href, which the root's retainSearchParams
 * (PROJECTS_CARRIED) would fill back with the old `group`; the page's
 * legacyGroupMiddleware stops that.
 */

import { isDashboardGroup } from "@/components/Forge/Observability/Dashboards/dashboardGroups";

/** A search as the router parsed it. */
type Search = Record<string, unknown>;

/** Which page key an old `group` value moves to, or null: the shell's project group. */
type KeyOf = (value: unknown, search: Search) => string | null;

/**
 * `search` (the router's parsed search) with an old page-local `group` moved
 * to the key `keyOf` names for it, or null when there is nothing to move (no
 * `group`, or `keyOf` says it is the shell's project group). A page key
 * already in the URL wins.
 */
export function legacyGroupSearch(search: Search, keyOf: KeyOf): Search | null {
  const value = search.group;
  if (value === undefined) return null;
  const key = keyOf(value, search);
  if (!key) return null;
  const { group: _old, ...rest } = search;
  return { ...rest, [key]: search[key] ?? value };
}

/**
 * The page route's search middleware: a navigation to the page that names no
 * `group`, from a URL whose `group` is an old page value, names `group` as
 * undefined, so the root's retainSearchParams does not carry the old value on
 * (it keeps only keys the next search leaves out). A project group is carried
 * as ever.
 */
export const legacyGroupMiddleware =
  (keyOf: KeyOf) =>
  ({ search, next }: { search: Search; next: (search: Search) => Search }): Search => {
    const result = next(search);
    return !("group" in result) && search.group !== undefined && keyOf(search.group, search) ? { ...result, group: undefined } : result;
  };

/** A project group id is a UUID (internal/handlers/project_group): an old page value never is. */
const looksLikeGroupId = (value: unknown): boolean => typeof value === "string" && /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(value);

/** Every grouping an ML page wrote: the runs list, recommendations, a run's system tab. */
const ML_GROUP_BYS = new Set(["experiment", "category", "severity", "none", "nodes"]);

/**
 * ML (`pathname` the page's, when known): a grouping moves to `groupBy`; on an eval run, beside `task`,
 * any other value that is not a project group id was its sample slice and moves to `slice`.
 */
export const mlLegacyGroupKey =
  (pathname?: string) =>
  (value: unknown, search: Search): string | null => {
    if (typeof value === "string" && ML_GROUP_BYS.has(value)) return "groupBy";
    const slice = (typeof value === "string" || typeof value === "number") && !looksLikeGroupId(value);
    return slice && search.task !== undefined && (pathname === undefined || /\/evals\//.test(pathname)) ? "slice" : null;
  };

/** Workflow runs: `group=false` (repeats not grouped) moves to `groupRepeats`. */
export const runsLegacyGroupKey = (value: unknown): string | null => (typeof value === "boolean" ? "groupRepeats" : null);

/** Dashboards: a section of the list (DASHBOARD_GROUPS) moves to `section`. */
export const dashboardsLegacyGroupKey = (value: unknown): string | null => (isDashboardGroup(value) ? "section" : null);
