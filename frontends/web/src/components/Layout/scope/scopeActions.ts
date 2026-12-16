// Copyright (c) 2026 Reliant Labs

/**
 * WHERE A SCOPE PICK GOES (project groups, owner 2026-11-29): the one set of
 * moves the scope switcher (sidebar header, ⌘K), the breadcrumb and the nav's
 * scope section share, so they never disagree about what "open Platform"
 * means on the page on screen.
 *
 *   all       every project: `?projects=all` (a chat page shows them from the home)
 *   lens      a group or a tag: `?group=` / `?tag=`; on an app's console, the
 *             same section in a member's app (the console's route names one)
 *   project   one project on its own: its chats, or the same console section
 *             in its app (pickTarget)
 *   zoom      one project INSIDE the lens: the lens kept as the way back up
 *   combine   add a project to the projects in view (a choice of several)
 *   zoom out  one level up: a project in a lens → the lens → all projects
 *
 * Every move is a push, so Back undoes it. lensTarget and zoomTarget are pure.
 */

import { useCallback, useMemo } from "react";

import { useChatProjectFilter, useChatProjectFilterStore } from "@/hooks/useChatProjectFilter";
import { useProjectGroups } from "@/hooks/project-group-queries";
import { chatShellRouteOf } from "@/lib/chatRoute";
import { homePath, projectChatsPath } from "@/lib/paths";
import { resolveLens, tagRuleLabel, type ScopeGroup } from "@/lib/projectGroups";
import { useShellScopeStore } from "@/lib/urlState/shellScopeStore";
import { idsOfScope, type ScopeLens, type ShellScope } from "@/lib/urlState/shellScope";
import { appRowKey, type AppOnlyCatalogRow, type ProjectCatalog, type ProjectCatalogRow } from "@/services/projects/catalog";

import { consolePageOf, consolePath } from "../../Forge/Console/paths";
import { useSelectorCatalog, type ProjectSelection } from "../../Projects/ProjectSelector";
import { navigateWithLens, navigateWithShellScope } from "../shellScopeNav";
import { ALL_PROJECTS_PICK, scopeProjectsOf, sectionInAnotherApp, sectionsAppOf, useShellLastPick } from "../sidebar/shellProject";

/** Where picking `selection` goes from `pathname`, and the key it becomes. */
export function pickTarget(selection: ProjectSelection, pathname: string): { key: string; href: string } {
  const key = selection.kind === "project" ? selection.row.key : (selection.project?.key ?? appRowKey(selection.app.name));
  const app = selection.kind === "project" ? sectionsAppOf(selection.row) : selection.app.name;
  const projectId = selection.kind === "project" ? selection.row.project.id : (selection.project?.project.id ?? null);
  const onConsole = consolePageOf(pathname);
  if (onConsole && app) return { key, href: consolePath(app, sectionInAnotherApp(onConsole.page)) };
  if (projectId) return { key, href: projectChatsPath(projectId) };
  return { key, href: consolePath(app ?? "", { kind: "overview" }) };
}

function projectRows(catalog: ProjectCatalog | undefined): ProjectCatalogRow[] {
  return (catalog?.rows ?? []).filter((row): row is ProjectCatalogRow => row.kind === "project");
}

/**
 * Where showing a lens of `memberIds` goes from `pathname`: a chat page shows
 * them from the chat home; an app's console stays on its section, in the
 * route's app when it is a member's, else in the first member's; any other
 * page stays (undefined).
 */
export function lensTarget(pathname: string, memberIds: readonly string[], catalog: ProjectCatalog | undefined): string | undefined {
  if (chatShellRouteOf(pathname)) return homePath();
  const onConsole = consolePageOf(pathname);
  if (!onConsole) return undefined;
  const members = projectRows(catalog).filter((row) => memberIds.includes(row.project.id));
  const apps = members.map(sectionsAppOf).filter((app): app is string => !!app);
  if (apps.length === 0 || apps.includes(onConsole.project)) return consolePath(onConsole.project, sectionInAnotherApp(onConsole.page));
  return consolePath(apps[0], sectionInAnotherApp(onConsole.page));
}

/** Where zooming into `row` goes: its app's console on the same section (its Overview from a page that is not one), else its chats. */
export function zoomTarget(pathname: string, row: ProjectCatalogRow): string {
  const app = sectionsAppOf(row);
  const onConsole = consolePageOf(pathname);
  if (app) return consolePath(app, onConsole ? sectionInAnotherApp(onConsole.page) : { kind: "overview" });
  return projectChatsPath(row.project.id);
}

export interface ScopeNow {
  scope: ShellScope | null;
  lens: ScopeLens | null;
}

/** What the shell shows now (the nav publishes it: lib/urlState/shellScopeStore.ts). */
export function useScopeNow(): ScopeNow {
  const published = useShellScopeStore((state) => state.published);
  return useMemo(() => ({ scope: published?.scope ?? null, lens: published?.lens ?? null }), [published]);
}

export interface ScopeActions {
  goAll: () => void;
  goLens: (lens: ScopeLens) => void;
  goProject: (row: ProjectCatalogRow) => void;
  /** An app with no code here: its console. */
  goApp: (row: AppOnlyCatalogRow) => void;
  /** One project inside the lens on screen (the breadcrumb's Project segment, the nav's scope section). */
  zoomInto: (row: ProjectCatalogRow, to?: string) => void;
  /** Add `row` to the projects in view (⇧↵). */
  combine: (row: ProjectCatalogRow) => void;
  /** One level up; false at the top. */
  zoomOut: () => boolean;
}

export function useScopeActions(pathname: string, onPicked?: () => void): ScopeActions {
  const { catalog } = useSelectorCatalog(undefined);
  const { groups } = useProjectGroups();
  const now = useScopeNow();
  const setLastPick = useShellLastPick((state) => state.set);
  const rememberSeveral = useShellLastPick((state) => state.setSeveral);
  const filter = useChatProjectFilter();
  const done = useCallback(() => onPicked?.(), [onPicked]);

  const goAll = useCallback(() => {
    useChatProjectFilterStore.getState().setMany([]);
    setLastPick(ALL_PROJECTS_PICK);
    // `?projects=all`: a chat page shows every project's chats from the home; any other page stays.
    navigateWithShellScope({ mode: "all" }, chatShellRouteOf(pathname) ? { to: homePath() } : {});
    done();
  }, [pathname, setLastPick, done]);

  const goLens = useCallback(
    (lens: ScopeLens) => {
      useChatProjectFilterStore.getState().setMany([]);
      const members = resolveLens(lens, groups, scopeProjectsOf(catalog)).ids;
      navigateWithLens(lens, { to: lensTarget(pathname, members, catalog) });
      done();
    },
    [groups, catalog, pathname, done],
  );

  const goProject = useCallback(
    (row: ProjectCatalogRow) => {
      const { key, href } = pickTarget({ kind: "project", row }, pathname);
      // Out of a choice of several, without the filter's own navigation.
      useChatProjectFilterStore.getState().setMany([]);
      setLastPick(key);
      // One project: the URL drops the several, All or lens it carried (the page names its own).
      navigateWithShellScope(undefined, { to: href });
      done();
    },
    [pathname, setLastPick, done],
  );

  const goApp = useCallback(
    (row: AppOnlyCatalogRow) => {
      const { key, href } = pickTarget({ kind: "app", app: row.app }, pathname);
      useChatProjectFilterStore.getState().setMany([]);
      setLastPick(key);
      navigateWithShellScope(undefined, { to: href });
      done();
    },
    [pathname, setLastPick, done],
  );

  const zoomInto = useCallback(
    (row: ProjectCatalogRow, to?: string) => {
      if (!now.lens) {
        if (!to) return goProject(row);
        useChatProjectFilterStore.getState().setMany([]);
        setLastPick(row.key);
        navigateWithShellScope(undefined, { to });
      } else {
        navigateWithLens(now.lens, { to: to ?? zoomTarget(pathname, row), zoom: row.project.id });
      }
      done();
    },
    [now.lens, pathname, goProject, setLastPick, done],
  );

  const combine = useCallback(
    (row: ProjectCatalogRow) => {
      const inView = now.lens && now.scope?.mode !== "one" ? resolveLens(now.lens, groups, scopeProjectsOf(catalog)).ids : now.scope ? idsOfScope(now.scope) : [];
      const ids = inView.includes(row.project.id) ? inView : [...inView, row.project.id];
      if (ids.length < 2) return goProject(row);
      filter.set(ids);
      rememberSeveral(ids);
      done();
    },
    [now, groups, catalog, filter, rememberSeveral, goProject, done],
  );

  const zoomOut = useCallback((): boolean => {
    if (now.lens && now.scope?.mode === "one") {
      navigateWithLens(now.lens);
      done();
      return true;
    }
    if (now.lens || (now.scope && now.scope.mode !== "all")) {
      goAll();
      return true;
    }
    return false;
  }, [now, goAll, done]);

  return useMemo(() => ({ goAll, goLens, goProject, goApp, zoomInto, combine, zoomOut }), [goAll, goLens, goProject, goApp, zoomInto, combine, zoomOut]);
}

/** The groups as the switcher lists them, by name; [] until they load. */
export function useScopeGroups(): { groups: ScopeGroup[]; loaded: boolean; available: boolean } {
  const { groups, available } = useProjectGroups();
  return useMemo(() => ({ groups: groups ?? [], loaded: groups !== undefined, available }), [groups, available]);
}

/**
 * What the shell's scope is called, as the breadcrumb names it: the lens's
 * name (a group's, or its tags), "N projects" for a chosen several, "All
 * projects"; null with one project in scope. The one place a console card
 * over several apps (Forge/Console/consoleAppSet.tsx) names what it covers.
 */
export function useScopeName(): string | null {
  const now = useScopeNow();
  const { groups } = useScopeGroups();
  const { catalog } = useSelectorCatalog(undefined);
  return useMemo(() => {
    const scope = now.scope;
    if (!scope || scope.mode === "one") return null;
    if (now.lens) return resolveLens(now.lens, groups, scopeProjectsOf(catalog)).name ?? (now.lens.kind === "group" ? "Group" : tagRuleLabel(now.lens.tags));
    if (scope.mode === "all") return "All projects";
    return `${scope.projectIds.length} ${scope.projectIds.length === 1 ? "project" : "projects"}`;
  }, [now, groups, catalog]);
}
