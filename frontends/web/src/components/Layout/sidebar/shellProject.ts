// Copyright (c) 2026 Reliant Labs

/**
 * THE PROJECT SHELL'S SCOPE (U6b, prototype): which project(s) every row of
 * the left nav is about — its chats, its app's sections.
 *
 *   one    one project (the default). Derived, in order, from:
 *            1. the route — an app's console (`/forge/p/<app>`,
 *               `/o/<org>/apps/<app>`) is the project whose app it is, else
 *               the app alone (an app-only row); `/project/<id>` and
 *               `/projects/<id>` name it; a project chat (`/c/<chatId>`)
 *               names its own project (or its group's lens, below). A general
 *               chat names neither; `/new` carries it in `?project=`;
 *            2. the person's last pick in this tab;
 *            3. the project the app is working in (projectStore), else the
 *               most recently active one.
 *          A route that names a project also becomes the last pick.
 *   many   several projects: "Select several projects…" in the switcher
 *          (hooks/useChatProjectFilter, `?projects=<id>,<id>`).
 *   all    every project ("All projects" in the switcher): `?projects=all`.
 *
 * A LENS (`?group=`, `?tag=`: lib/urlState/shellScope.ts) is several
 * projects named by what they are: the nav resolves it to its members
 * (lib/projectGroups.ts resolveLens: a group's, as the server resolved them
 * for the viewer, or every listed project carrying the tag) and shows them as
 * `many`, so every page across several shows a group. With a lens,
 * `?projects=<id>` is one project zoomed into from it (`one`), the lens kept as
 * the breadcrumb's way back up. A chat started on a project group
 * (Chat.project_group_id) implies its group's lens where its project would
 * have implied one project: a group chat lives under its group.
 *
 * In `many` and `all` the nav's Chats group by project and an app page shows
 * every project in scope (Forge/Console/severalProjects.tsx); the FOCUSED
 * project (the app the nav's sections open) is the route's app, else
 * `?focus=`, else the last one picked.
 *
 * The URL names the scope on every page (`projects`, `focus`: routeSchemas
 * PROJECTS_CARRIED, kept by the root route). Storage only fills a tab's
 * first bare home (this tab's default, else the last scope any tab showed:
 * lib/urlState/shellScope.ts scopeDefault), and the tab's last pick, started
 * from that default, fills a page that names none until a URL of the page
 * load names one; so no tab ever follows another's choice, and Back brings
 * back each entry's scope.
 */

import { useEffect, useMemo } from "react";
import { create } from "zustand";

import { useChat } from "@/hooks/chat-queries";
import { chatShellRouteOf } from "@/lib/chatRoute";
import { orgFreePath } from "@/lib/paths/org";
import { useProjectGroups } from "@/hooks/project-group-queries";
import { groupNotSharedWithViewer, resolveLens, type ScopeGroup, type ScopeProject } from "@/lib/projectGroups";
import { focusOfSearch, lensKey, lensOfKey, lensOfSearch, scopeOfSearch, type ScopeLens } from "@/lib/urlState/shellScope";
import { publishShellScope, seededScope, useShellScopeStore } from "@/lib/urlState/shellScopeStore";
import { useActiveOrgStore } from "@/store/activeOrgStore";
import {
  appRowKey,
  compareByActivity,
  ownAppsOf,
  type AppChipModel,
  type CatalogRow,
  type ProjectCatalog,
  type ProjectCatalogRow,
} from "@/services/projects/catalog";
import { useProjectStore } from "@/store/projectStore";

import { useSelectorCatalog } from "../../Projects/ProjectSelector";
import type { MarkPeer } from "../ProjectMark";
import { consolePageOf, type ConsolePage } from "../../Forge/Console/paths";
import { isSampleApp, SAMPLE_APP, SAMPLE_APP_LABEL } from "../../Forge/Sample/sampleApp";

/** A project by id, or an app with no code here by name. */
export type ShellProjectRef = { kind: "project"; id: string } | { kind: "app"; name: string };

const APP_KEY_PREFIX = appRowKey("");

/** The ref's key in the catalog's terms: a project id, or `app:<name>`. */
export function refKey(ref: ShellProjectRef): string {
  return ref.kind === "project" ? ref.id : appRowKey(ref.name);
}

export function refOfKey(key: string): ShellProjectRef {
  return key.startsWith(APP_KEY_PREFIX) ? { kind: "app", name: key.slice(APP_KEY_PREFIX.length) } : { kind: "project", id: key };
}

function decode(segment: string): string {
  try {
    return decodeURIComponent(segment);
  } catch {
    return segment;
  }
}

/** What the route says: a project or app, a chat whose project is still to be read, or nothing. */
export type RouteProject = { ref: ShellProjectRef; explicit: boolean } | { chatId: string } | null;

const PROJECT_PAGE = /^\/projects?\/([^/]+)/;

/**
 * `explicit`: the route is about the project itself (its chats, its page), so
 * it ends a choice of several; a chat or an app page within the choice does not.
 */
export function routeProjectOf(pathname: string, search: Record<string, unknown>): RouteProject {
  const console = consolePageOf(pathname);
  if (console) return { ref: { kind: "app", name: console.project }, explicit: false };
  const project = PROJECT_PAGE.exec(orgFreePath(pathname));
  if (project) return { ref: { kind: "project", id: decode(project[1]) }, explicit: true };
  const chat = chatShellRouteOf(pathname);
  if (chat?.kind === "chat") return { chatId: chat.chatId };
  if (chat?.kind === "new" && typeof search.project === "string" && search.project) {
    return { ref: { kind: "project", id: search.project }, explicit: false };
  }
  return null;
}

/** Whether `pathname` is a chat page: a chat, a thread, the new-chat view, the chat home. */
export function isChatPage(pathname: string): boolean {
  return chatShellRouteOf(pathname) !== null;
}

/**
 * The catalog row `ref` names. An app resolves to the project whose own code
 * deploys it (ownAppsOf: not a parent checkout that merely holds its repo),
 * else to a project holding it anywhere, else to its own app-only row.
 */
export function rowForRef(catalog: ProjectCatalog | undefined, ref: ShellProjectRef): CatalogRow | undefined {
  if (!catalog) return undefined;
  if (ref.kind === "project") return catalog.rows.find((row) => row.kind === "project" && row.project.id === ref.id);
  const holds = (apps: readonly AppChipModel[]) => apps.some((app) => app.name === ref.name && app.link !== "not_hosted");
  const projects = catalog.rows.filter((row): row is ProjectCatalogRow => row.kind === "project");
  const owner = projects.find((row) => holds(ownAppsOf(row))) ?? projects.find((row) => holds(row.apps));
  return owner ?? catalog.rows.find((row) => row.kind === "app" && row.app.name === ref.name);
}

/** The project's deployed app: a live app of its own (an app-only row is its app); null when none is deployed. */
export function deployedAppOf(row: CatalogRow | undefined): string | null {
  if (!row) return null;
  if (row.kind === "app") return row.app.name;
  const live = ownAppsOf(row).find((app) => app.state === "live");
  if (live) return live.name;
  if (row.partial && row.project.is_forge && row.project.forge_project_name) return row.project.forge_project_name.trim() || null;
  return null;
}

/**
 * The app the nav's sections open for `row`: its deployed app, else the app
 * its own forge.yaml names (not deployed yet; a nested repository's app is
 * not the project's, ownAppsOf), else the project's own name. Every
 * project has the same sections (owner, 2026-11-20); on an app with nothing
 * deployed each page says what it will show and how to deploy.
 */
export function sectionsAppOf(row: CatalogRow | undefined): string | null {
  if (!row) return null;
  const deployed = deployedAppOf(row);
  if (deployed) return deployed;
  if (row.kind === "project") return ownAppsOf(row)[0]?.name ?? (row.project.forge_project_name?.trim() || row.name);
  return null;
}

/** The console section to land on in another app: the same section, never one that names this app's objects. */
export function sectionInAnotherApp(page: ConsolePage): ConsolePage {
  switch (page.kind) {
    case "workload":
      return { kind: "overview" };
    case "release":
      return { kind: "releases" };
    case "environment":
      return { kind: "environments" };
    case "dashboard":
      return { kind: "obs-view", view: "dashboards" };
    case "service":
      return { kind: "services" };
    default:
      return page;
  }
}

// ── The last pick ───────────────────────────────────────────────────────────

/**
 * Whether a route's project may become the last pick (or the focus): any but
 * the forge tour's sample app (Forge/Sample/sampleApp.ts), so leaving the tour
 * leaves no sample in the nav, on a reload or in another tab.
 */
export function remembersPick(key: string): boolean {
  return key !== refKey({ kind: "app", name: SAMPLE_APP });
}

/** The last pick's value for "All projects". */
export const ALL_PROJECTS_PICK = "__all__";
/** The last pick's value for a choice of several (the chat filter's, remembered in `sidebar.projects`). */
export const SEVERAL_PROJECTS_PICK = "__several__";

interface LastPickState {
  /** A project key, ALL_PROJECTS_PICK, or SEVERAL_PROJECTS_PICK. */
  key: string | null;
  /** The projects of the last choice of several (the tab's copy of `sidebar.projects`' filter). */
  several: string[];
  /** The project last picked on its own (the switcher, a section's "open alone"): the focus of a choice of several. */
  focus: string | null;
  set: (key: string) => void;
  setFocus: (key: string) => void;
  /** Choose several: SEVERAL_PROJECTS_PICK, remembering which. */
  setSeveral: (ids: readonly string[]) => void;
  /**
   * A URL of this page load has named a scope: from then on the URL alone
   * decides (Back to an entry that names none shows one project). Until
   * then the pick, started from the tab's default, fills a page that names
   * none.
   */
  urlDecided: boolean;
}

/**
 * The tab's memory of the pick: no storage of its own. It starts from the
 * tab's default (seededScope: this tab's last scope, else the last one any
 * tab showed) for the signed-in user and org, and is started again from
 * that org's when the tab switches org.
 */
function pickOfDefault(): Pick<LastPickState, "key" | "several" | "focus"> {
  const { scope, focus } = seededScope();
  if (!scope) return { key: null, several: [], focus: focus ?? null };
  if (scope.mode === "all") return { key: ALL_PROJECTS_PICK, several: [], focus: focus ?? null };
  if (scope.mode === "many") return { key: SEVERAL_PROJECTS_PICK, several: [...scope.projectIds], focus: focus ?? null };
  return { key: scope.projectId, several: [], focus: scope.projectId };
}

export const useShellLastPick = create<LastPickState>((set) => ({
  ...pickOfDefault(),
  urlDecided: false,
  set: (key) => {
    const project = key !== ALL_PROJECTS_PICK && key !== SEVERAL_PROJECTS_PICK;
    set((state) => ({ key, focus: project ? key : state.focus }));
  },
  setFocus: (focus) => set({ focus }),
  setSeveral: (ids) => set({ key: SEVERAL_PROJECTS_PICK, several: [...ids] }),
}));

useActiveOrgStore.subscribe((state, prev) => {
  if (state.userId !== prev.userId || state.effectiveId !== prev.effectiveId) useShellLastPick.setState(pickOfDefault());
});

// ── The hook ────────────────────────────────────────────────────────────────

export type ShellMode = "one" | "many" | "all";

export interface ShellProject {
  mode: ShellMode;
  /** many: the chosen project ids; all: every project's; one: the project's, or none. */
  ids: readonly string[];
  /** The focused project's catalog key (a project id, or `app:<name>`); null with no project at all. */
  key: string | null;
  /** The focused project's name. */
  name: string | null;
  /** The focused code project, whose chats one-project mode lists; null for an app with no code here. */
  projectId: string | null;
  /** The app the nav's sections open (sectionsAppOf); null with no project. */
  app: string | null;
  /** Whether `app` has been deployed (the console on screen counts as known). */
  deployed: boolean;
  row: CatalogRow | undefined;
  catalog: ProjectCatalog | undefined;
  /** The lens the URL names (a group or a tag), whether the nav shows it (`many`) or a project zoomed into from it (`one`). */
  lens: ScopeLens | null;
  /** The lens's name: the group's, or its tags; null for a group not known (yet). */
  lensName: string | null;
  /** The lens's group, once known. */
  lensGroup: ScopeGroup | null;
  /** The lens's projects, in its order (the breadcrumb's and the nav's list); [] with no lens. */
  lensIds: readonly string[];
  /** Whether the lens's projects are known (its group and the project list have loaded). */
  lensReady: boolean;
}

function firstRow(catalog: ProjectCatalog | undefined): CatalogRow | undefined {
  if (!catalog) return undefined;
  return [...catalog.rows].sort((a, b) => (a.kind === b.kind ? compareByActivity(a, b) : a.kind === "project" ? -1 : 1))[0];
}

function refOfRow(row: CatalogRow): ShellProjectRef {
  return row.kind === "project" ? { kind: "project", id: row.project.id } : { kind: "app", name: row.app.name };
}

/** The catalog's projects as the lens model reads them (id, name, tags). */
export function scopeProjectsOf(catalog: ProjectCatalog | undefined): ScopeProject[] | undefined {
  if (!catalog) return undefined;
  return catalog.rows.flatMap((row) => (row.kind === "project" ? [{ id: row.project.id, name: row.name, tags: row.project.tags }] : []));
}

export function useShellProject(pathname: string, search: Record<string, unknown>): ShellProject {
  const { catalog } = useSelectorCatalog(undefined);
  const route = useMemo(() => routeProjectOf(pathname, search), [pathname, search]);
  const chatId = route && "chatId" in route ? route.chatId : undefined;
  const { data: chat } = useChat(chatId);
  // A general chat's backing project is hidden, not a picker selection.
  const scopedChat = chatId && chat?.id === chatId && !chat.generalChat ? chat : undefined;
  const chatProjectId = scopedChat?.projectId;
  const chatGroupId = scopedChat?.projectGroupId || undefined;
  const lastPick = useShellLastPick((state) => state.key);
  const pickedFocus = useShellLastPick((state) => state.focus);
  const setLastPick = useShellLastPick((state) => state.set);
  const contextProjectId = useProjectStore((state) => state.currentProject?.id ?? null);
  // What the URL names: `?projects=` (all, or several) and `?focus=`. Every
  // page carries them (the root's retainSearchParams), so the URL alone
  // decides: a page that names neither shows one project, and Back brings
  // back the scope each entry had. A tab's first bare home is filled from
  // the tab's default (hooks/useChatProjectFilter).
  const urlScope = scopeOfSearch(search);
  const urlAll = urlScope?.mode === "all";
  const urlProjectId = urlScope?.mode === "one" ? urlScope.projectId : null;
  const urlFocus = focusOfSearch(search) ?? null;
  // Until a URL of this page load names a scope, the tab's pick fills a page that names none.
  const urlDecided = useShellLastPick((state) => state.urlDecided);
  const severalPick = useShellLastPick((state) => state.several);
  const fromPick = !urlScope && !urlDecided;
  // The lens (a group or a tag) and the projects it shows.
  const urlLens = useMemo(() => lensOfSearch(search) ?? null, [search]);
  const { groups } = useProjectGroups();
  // A group chat lives under its group (owner, 2026-12-16): where the chat's
  // own project would decide the scope (the URL names no scope or lens, and
  // the tab's pick is not All or several), its group's lens does instead.
  // A group the viewer does not see (deleted, or not shared with them) falls
  // back to the chat's project; while the groups load it is taken as seen.
  const pickedSeveral = fromPick && (lastPick === ALL_PROJECTS_PICK || (lastPick === SEVERAL_PROJECTS_PICK && severalPick.length >= 2));
  const chatGroupSeen = !!chatGroupId && (groups === undefined || groups.some((group) => group.id === chatGroupId));
  const chatLensId = !urlLens && !urlScope && !pickedSeveral && chatGroupSeen ? chatGroupId : undefined;
  const lens = useMemo(
    (): ScopeLens | null => urlLens ?? (chatLensId ? { kind: "group", groupId: chatLensId } : null),
    [urlLens, chatLensId],
  );
  const lensId = lens ? lensKey(lens) : null;
  const scopeProjects = useMemo(() => scopeProjectsOf(catalog), [catalog]);
  const lensView = useMemo(
    () => (lens ? resolveLens(lens, groups, scopeProjects) : null),
    // lens is rebuilt from the search each render; its key is what changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [lensId, groups, scopeProjects],
  );
  const lensIdsKey = lensView?.ids.join(",") ?? "";
  const focus = urlFocus ?? pickedFocus;
  const consoleApp = consolePageOf(pathname)?.project ?? null;

  const routeRef: ShellProjectRef | null =
    route && "ref" in route ? route.ref : chatProjectId ? { kind: "project", id: chatProjectId } : null;
  const routeRefKey = routeRef ? refKey(routeRef) : null;
  const explicit = !!route && "explicit" in route && route.explicit;

  // A lens shows its projects, unless the URL zooms into one of them.
  const lensSeveral = !!lens && !explicit && urlScope?.mode !== "one";
  const severalIds = lensSeveral
    ? lensIdsKey
      ? lensIdsKey.split(",")
      : []
    : urlScope?.mode === "many"
      ? urlScope.projectIds
      : fromPick && lastPick === SEVERAL_PROJECTS_PICK
        ? severalPick
        : [];
  const mode: ShellMode = explicit
    ? "one"
    : lensSeveral
      ? "many"
      : urlAll
      ? "all"
      : severalIds.length >= 2
        ? "many"
        : fromPick && lastPick === ALL_PROJECTS_PICK
          ? "all"
          : "one";
  const filterKey = severalIds.join(",");

  // The URL's All and focus are the tab's last pick too (Billing reads it; a pick of one project starts from it).
  useEffect(() => {
    if (urlScope && !useShellLastPick.getState().urlDecided) useShellLastPick.setState({ urlDecided: true });
    if (explicit) return;
    if (urlAll && lastPick !== ALL_PROJECTS_PICK) setLastPick(ALL_PROJECTS_PICK);
    if (urlFocus && urlFocus !== pickedFocus && remembersPick(urlFocus)) useShellLastPick.getState().setFocus(urlFocus);
  }, [urlScope, explicit, urlAll, urlFocus, lastPick, pickedFocus, setLastPick]);

  const resolved = useMemo((): ShellProject => {
    const allIds = (catalog?.rows ?? []).flatMap((row) => (row.kind === "project" ? [row.project.id] : []));
    const ids = mode === "many" ? (filterKey ? filterKey.split(",") : []) : mode === "all" ? allIds : [];
    const candidates: ShellProjectRef[] = [];
    // A carried single-project scope is as authoritative as All or several.
    // Only an explicit project path overrides it; a chat/app can be opened
    // within another project's shell without changing the list's scope.
    const scopeRef: ShellProjectRef | null = !explicit && urlProjectId ? { kind: "project", id: urlProjectId } : null;
    if (scopeRef) candidates.push(scopeRef);
    if (routeRef) candidates.push(routeRef);
    // In a choice of several, the focus is the last project picked among them.
    if (mode !== "one" && focus) candidates.push(refOfKey(focus));
    // While a chat's project is being read, the nav keeps the last pick rather than jumping.
    if (lastPick && lastPick !== ALL_PROJECTS_PICK && lastPick !== SEVERAL_PROJECTS_PICK) candidates.push(refOfKey(lastPick));
    if (mode === "many") candidates.push(...ids.map((id): ShellProjectRef => ({ kind: "project", id })));
    if (contextProjectId) candidates.push({ kind: "project", id: contextProjectId });
    let ref: ShellProjectRef | null = null;
    let row: CatalogRow | undefined;
    for (const candidate of candidates) {
      if (mode === "many" && candidate !== routeRef && candidate.kind === "project" && !ids.includes(candidate.id)) continue;
      const found = rowForRef(catalog, candidate);
      // URL refs hold even when the catalog does not list them yet.
      if (found || candidate === routeRef || candidate === scopeRef || !catalog) {
        ref = candidate;
        row = found;
        break;
      }
    }
    if (!ref) {
      row = firstRow(catalog);
      if (row) ref = refOfRow(row);
    }
    const lensPart = {
      lens,
      lensName: lensView?.name ?? null,
      lensGroup: lensView?.group ?? null,
      lensIds: lensIdsKey ? lensIdsKey.split(",") : [],
      lensReady: !!lensView?.ready,
    };
    const base = { mode, ids: mode === "one" ? [] : ids, catalog, ...lensPart };
    if (!ref) return { ...base, key: null, name: null, projectId: null, app: consoleApp, deployed: !!consoleApp, row: undefined };
    const key = row ? row.key : refKey(ref);
    const projectId = row ? (row.kind === "project" ? row.project.id : null) : ref.kind === "project" ? ref.id : null;
    const name = row ? row.name : ref.kind === "app" ? (isSampleApp(ref.name) ? SAMPLE_APP_LABEL : ref.name) : null;
    // The console on screen always has its sections, whatever the catalog says.
    const app = consoleApp ?? sectionsAppOf(row) ?? (ref.kind === "app" ? ref.name : null);
    const deployed = !!deployedAppOf(row) || (!!consoleApp && !row);
    return { ...base, ids: mode === "one" ? (projectId ? [projectId] : []) : ids, key, name, projectId, app, deployed, row };
    // routeRef is rebuilt every render; its key is what changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [routeRefKey, explicit, urlProjectId, lastPick, focus, contextProjectId, catalog, consoleApp, mode, filterKey, lensId, lensView, lensIdsKey]);

  // In one-project mode a route that names a project becomes the last pick;
  // in a choice of several only an explicit one does (and ends the choice).
  // The tour's sample app never does (remembersPick).
  useEffect(() => {
    if (!routeRefKey || !resolved.key || !remembersPick(resolved.key)) return;
    if (mode === "one" ? resolved.key !== lastPick : explicit) setLastPick(resolved.key);
  }, [routeRefKey, resolved.key, lastPick, setLastPick, mode, explicit]);

  return resolved;
}

/**
 * The sidebar's call: what the nav shows is the scope every other reader
 * takes (lib/urlState/shellScopeStore.ts shellScopeNow), and this tab's
 * default for an empty URL. An app with no code here names no project, so
 * the readers keep the chat list's filter.
 */
export function usePublishShellScope(shell: ShellProject, search: Record<string, unknown>): void {
  const named = shell.mode === "one" ? null : (focusOfSearch(search) ?? useShellLastPick.getState().focus ?? null);
  // The tour's sample app is never published as a focus: the published scope is every tab's default for an empty URL.
  const focus = named && remembersPick(named) ? named : null;
  const scopeKey =
    shell.mode === "one" ? (shell.projectId ? `one:${shell.projectId}` : "") : shell.mode === "many" ? `many:${shell.ids.join(",")}` : "all";
  const lensId = shell.lens ? lensKey(shell.lens) : "";
  // A lens whose projects are still loading keeps what is on screen: an empty list would read as every project.
  const waiting = !!shell.lens && shell.mode === "many" && !shell.lensReady;
  useEffect(() => {
    if (waiting) return;
    if (!scopeKey) return publishShellScope(null);
    const [mode, ids = ""] = scopeKey.split(":");
    publishShellScope({
      scope:
        mode === "one"
          ? { mode: "one", projectId: ids }
          : mode === "many"
            ? { mode: "many", projectIds: ids.split(",").filter(Boolean) }
            : { mode: "all" },
      focus,
      lens: lensId ? (lensOfKey(lensId) ?? null) : null,
    });
  }, [scopeKey, focus, lensId, waiting]);
  useEffect(() => () => publishShellScope(null), []);
}

/**
 * Whether the shell shows several projects, and which (for pages under the
 * route outlet: an app page across several, the Overview of several): what the nav
 * on screen publishes (usePublishShellScope).
 */
export function useShellSeveral(): { mode: "many" | "all" | null; rows: ProjectCatalogRow[] } {
  const published = useShellScopeStore((state) => state.published);
  const { catalog } = useSelectorCatalog(undefined);
  const mode = published?.scope.mode === "many" ? "many" : published?.scope.mode === "all" ? "all" : null;
  const filterKey = published?.scope.mode === "many" ? published.scope.projectIds.join(",") : "";
  const rows = useMemo(() => {
    if (!mode || !catalog) return [];
    const ids = filterKey ? filterKey.split(",") : [];
    return catalog.rows.filter(
      (row): row is ProjectCatalogRow => row.kind === "project" && (mode === "all" || ids.includes(row.project.id)),
    );
  }, [mode, catalog, filterKey]);
  return { mode, rows };
}

/**
 * The name of the lens the nav on screen publishes (usePublishShellScope): a
 * group's name, or its tags; null with no lens, or a group not known (yet).
 * What a page across several calls the scope (ConsoleFrame's breadcrumb).
 */
export function useShellLensName(): string | null {
  const lens = useShellScopeStore((state) => state.published?.lens ?? null);
  const { groups } = useProjectGroups();
  const { catalog } = useSelectorCatalog(undefined);
  const lensId = lens ? lensKey(lens) : "";
  return useMemo(
    () => (lens ? resolveLens(lens, groups, scopeProjectsOf(catalog)).name : null),
    // The lens object is rebuilt on each publish; its key is what changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [lensId, groups, catalog],
  );
}

/**
 * The group the nav on screen shows (its published lens) when it is an org
 * group none of whose projects is shared with the viewer
 * (lib/projectGroups.ts groupNotSharedWithViewer): the page says so instead
 * of showing an empty scope. Null for any other scope.
 */
export function useShellLensNotShared(): ScopeGroup | null {
  const lens = useShellScopeStore((state) => state.published?.lens ?? null);
  const { groups } = useProjectGroups();
  const groupId = lens?.kind === "group" ? lens.groupId : null;
  return useMemo(() => {
    const group = groupId ? groups?.find((candidate) => candidate.id === groupId) : undefined;
    return group && groupNotSharedWithViewer(group) ? group : null;
  }, [groupId, groups]);
}

/**
 * The projects the scope on screen shows together, as their marks read them
 * (Layout/ProjectMark.tsx ProjectMarkScope: two letters where initials
 * collide, no colour twice): the lens's projects (also while zoomed into one
 * of them), the several chosen, or every project under All; null for one
 * project alone. The nav, the breadcrumb and the console page all read it, so
 * a project wears the same mark in each.
 */
export function useScopeMarkPeers(): MarkPeer[] | null {
  const published = useShellScopeStore((state) => state.published);
  const { groups } = useProjectGroups();
  const { catalog } = useSelectorCatalog(undefined);
  return useMemo(() => {
    if (!published || !catalog) return null;
    const projects = catalog.rows.filter((row): row is ProjectCatalogRow => row.kind === "project");
    const ids = published.lens
      ? resolveLens(published.lens, groups, scopeProjectsOf(catalog)).ids
      : published.scope.mode === "many"
        ? published.scope.projectIds
        : published.scope.mode === "all"
          ? projects.map((row) => row.project.id)
          : [];
    if (ids.length < 2) return null;
    const byId = new Map(projects.map((row) => [row.project.id, row]));
    return ids.flatMap((id) => {
      const row = byId.get(id);
      return row ? [{ key: row.key, name: row.name }] : [];
    });
  }, [published, groups, catalog]);
}
