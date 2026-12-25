// Copyright (c) 2026 Reliant Labs

/**
 * THE PHONE'S SCOPE IN THE URL (owner, 2026-11-24: the URL is the only source
 * of view state; the stores follow it, and a pick only navigates).
 *
 * The phone's screens read the params the desktop shell does
 * (lib/urlState/shellScope.ts), which the root route carries on every
 * navigation that does not name them:
 *
 *   `?projects=<id>|<id>,<id>|all` which projects' chats the list and search show
 *   `?group=<id>`, `?tag=<tag>`    a group's or a tag's projects, as picked in the
 *                           drawer's switcher; `projects` beside it is the one
 *                           project of it in view
 *   `/m/new?project=<id>`   the project a new chat starts in, as on desktop
 *                           `/new?project=`; it wins over `projects`, which
 *                           stays for Back to the list
 *   `/m/new?chatGroup=<id>` the project group it starts on instead, picked
 *                           there; with neither, the list's `group`
 *
 * So a reload, Back and a shared link show what the screen showed. The
 * stores follow the URL in one place, MobileScopeSync.
 */

import { useMemo } from "react";
import { useSearch } from "@tanstack/react-router";

import { useProjectGroups } from "@/hooks/project-group-queries";
import { useProjects } from "@/hooks/project-queries";
import { defaultChatScope } from "@/lib/chatScope";
import { resolveLens, type ScopeGroup, type ScopeProject } from "@/lib/projectGroups";
import { oneProjectOf } from "@/lib/urlState/shellScopeStore";
import { lensKey, lensOfKey, lensOfSearch, projectsParam, scopeOfSearch, type ScopeLens, type ShellScope } from "@/lib/urlState/shellScope";
import type { SearchRecord } from "@/lib/urlState/searchParams";

/** What a URL's scope params show on the phone. */
export interface MobileView {
  scope: ShellScope;
  /** The group or tag the scope came from: `scope` is its projects, or the one zoomed into. */
  lens: ScopeLens | null;
  /** False while the lens's projects are not known yet: `scope` is then empty. */
  ready: boolean;
  /** The URL names a group that is not the viewer's to see (deleted, say): every project is shown instead. */
  missing: boolean;
  /** Set when `ready` waits on a project list that could not be read: a tag's projects are known only from it. */
  failure: { retry: () => void; retrying: boolean } | null;
}

/** The view of `scope` and `lens` (a URL's), as useShellProject decides it: a lens shows its projects, unless one of them is named. */
export function mobileViewOf(
  scope: ShellScope | undefined,
  lens: ScopeLens | undefined,
  groups: readonly ScopeGroup[] | undefined,
  projects: readonly ScopeProject[] | undefined,
): Omit<MobileView, "failure"> {
  if (!lens || scope?.mode === "one") return { scope: scope ?? { mode: "all" }, lens: lens ?? null, ready: true, missing: false };
  const { ids, ready, missing } = resolveLens(lens, groups, projects);
  if (missing) return { scope: { mode: "all" }, lens: null, ready: true, missing };
  return { scope: { mode: "many", projectIds: ids }, lens, ready, missing };
}

/** Re-renders with the view `search` names. */
export function useMobileViewOf(search: SearchRecord): MobileView {
  const { groups } = useProjectGroups();
  const { projects, isLoading, error, failed, isFetching, refetch } = useProjects();
  // A list that could not be read says nothing about which projects there are.
  const unknown = isLoading || (!!error && projects.length === 0);
  // The parsed params are rebuilt on every render; their keys are what change.
  const scope = scopeOfSearch(search);
  const lens = lensOfSearch(search);
  const scopeKey = scope ? (projectsParam.serialize(scope) ?? null) : null;
  const lensId = lens ? lensKey(lens) : null;
  const view = useMemo(
    () =>
      mobileViewOf(
        scopeKey === null ? undefined : projectsParam.parse(scopeKey),
        lensId === null ? undefined : lensOfKey(lensId),
        groups,
        unknown ? undefined : projects,
      ),
    [scopeKey, lensId, groups, projects, unknown],
  );
  const stuck = failed && !view.ready && view.lens?.kind === "tag";
  return useMemo(() => ({ ...view, failure: stuck ? { retry: refetch, retrying: isFetching } : null }), [view, stuck, refetch, isFetching]);
}

/** Re-renders with what the URL shows (every project when it names nothing). */
export function useMobileView(): MobileView {
  return useMobileViewOf(useSearch({ strict: false }) as SearchRecord);
}

/** An id `search` names under `key`, if any (a lone numeric id arrives JSON-parsed). */
function idOf(search: SearchRecord | null | undefined, key: string): string | undefined {
  const raw = search?.[key];
  const value = typeof raw === "number" ? String(raw) : raw;
  return typeof value === "string" && value ? value : undefined;
}

/** `/m/new`'s `?project=`, if it names one. */
export function newChatProjectParam(search: SearchRecord | null | undefined): string | undefined {
  return idOf(search, "project");
}

/**
 * The project group a new chat starts on, or null for a project: the one
 * picked on `/m/new` (`?chatGroup=`), else, unless a project was picked
 * (`?project=`), the chat list's group, as the desktop composer defaults to
 * the shell's (lib/chatScope defaultChatScope). A group the viewer does not
 * see, or one with no project for them, is passed over once `groups` loads.
 */
export function newChatGroupOf(search: SearchRecord | null | undefined, groups: readonly ScopeGroup[] | undefined): string | null {
  const lens = lensOfSearch(search);
  const listed = newChatProjectParam(search) || lens?.kind !== "group" ? null : lens.groupId;
  const scope = defaultChatScope({ shellGroupId: idOf(search, "chatGroup") ?? listed, groups, projectId: null });
  return scope?.kind === "group" ? scope.groupId : null;
}

/**
 * The project a new chat starts in: `?project=`, else the URL scope's one
 * project, else the context project. Once the projects are listed, a URL's
 * that is not (removed, another org's) is passed over.
 */
export function newChatProjectOf({
  project,
  scope,
  contextProjectId,
  listed,
}: {
  project: string | undefined;
  scope: ShellScope | undefined;
  contextProjectId: string | null | undefined;
  /** The projects listed, once loaded. */
  listed: ReadonlySet<string> | undefined;
}): string | null {
  for (const id of [project, scope ? oneProjectOf(scope) : null]) {
    if (id && (!listed || listed.has(id))) return id;
  }
  return contextProjectId ?? null;
}
