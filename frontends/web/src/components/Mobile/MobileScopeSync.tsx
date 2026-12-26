// Copyright (c) 2026 Reliant Labs

/**
 * The phone's URL → store bridge, mounted once by MobileShell: its
 * ProjectFilterRouteSync (owner, 2026-11-24: the URL is the only source of
 * view state; the stores follow it, and a pick only navigates).
 *
 * - **Fills an empty URL**, with a replace (not a step Back retraces): a bare
 *   chat list or search gets the scope this surface last showed, else this
 *   tab's as the page loaded (seededScope; a group or a tag, `?projects=`,
 *   else `all`),
 *   as the desktop's first bare home does (fillScope), and a bare
 *   `/m/new` names the project it opens on (`?project=`; not when it starts
 *   on a project group), so Back after a
 *   pick returns to it.
 * - **Publishes the URL's scope**, with the group or tag it came from, as the
 *   shell's (shellScopeStore): the chat
 *   store's list load, a new chat's and search's readers outside React take
 *   it, and it becomes this tab's default for an empty URL.
 * - **Reloads the chat store's list** when the scope changes.
 * - **Moves the context project** (`projectStore.currentProject`, what the
 *   drawer names and the workspaces follow) to the project the URL names:
 *   `/m/new`'s, else the scope's one. Never on a chat's own page, whose chat
 *   decides (MobileChatScreen).
 */

import { useEffect, useMemo, useRef } from "react";
import { useNavigate, useRouter, useRouterState } from "@tanstack/react-router";

import { useProjectGroups } from "@/hooks/project-group-queries";
import { useProjects } from "@/hooks/project-queries";
import { logger } from "@/lib/logger";
import { isGeneralChatIntent, mobileChatRouteOf } from "@/lib/chatRoute";
import { orgFreePath } from "@/lib/paths/org";
import { mobileChatsPath, mobileNewChatPath, mobileSearchPath } from "@/lib/paths";
import type { SearchRecord } from "@/lib/urlState/searchParams";
import { lensKey, lensOfKey, lensOfSearch, projectsParam, scopeOfSearch, type ScopeLens, type ShellScope } from "@/lib/urlState/shellScope";
import { chatScopeOf, fillScope, oneProjectOf, publishShellScope, seededScope } from "@/lib/urlState/shellScopeStore";
import { useChatStore } from "@/store/chatStore";
import { useProjectStore } from "@/store/projectStore";
import { lensScopeSearch, shellScopeSearch } from "../Layout/shellScopeNav";

import { newChatGroupOf, newChatProjectOf, newChatProjectParam, useMobileViewOf } from "./mobileScope";

/** The screens whose content is the scope's: a bare URL of one is filled. */
const SCOPED_SCREENS = new Set([mobileChatsPath(), mobileSearchPath()]);

export function MobileScopeSync() {
  const navigate = useNavigate();
  const router = useRouter();
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const search = useRouterState({ select: (s) => s.location.search }) as SearchRecord;
  const path = orgFreePath(pathname).replace(/\/+$/, "") || "/";
  const { projects, isLoading } = useProjects();
  const contextProjectId = useProjectStore((s) => s.currentProject?.id ?? null);

  const urlScope = scopeOfSearch(search);
  const scopeKey = urlScope ? (projectsParam.serialize(urlScope) ?? null) : null;
  const urlLens = lensOfSearch(search);
  const lensId = urlLens ? lensKey(urlLens) : null;
  const view = useMobileViewOf(search);
  const scopeProjectId = urlScope ? oneProjectOf(urlScope) : null;
  const projectParam = newChatProjectParam(search);
  const generalNewChat = path === mobileNewChatPath() && isGeneralChatIntent(search);
  const onNewChat = path === mobileNewChatPath() && !generalNewChat;
  const { groups } = useProjectGroups();
  const newChatOnGroup = onNewChat && newChatGroupOf(search, groups) !== null;
  const onChat = mobileChatRouteOf(path)?.kind === "chat";

  const listedKey = isLoading ? null : projects.map((p) => p.id).join(",");
  const listed = useMemo(() => (listedKey === null ? undefined : new Set(listedKey.split(",").filter(Boolean))), [listedKey]);

  // The scope this surface last showed: what a later empty URL is filled from.
  const shown = useRef<{ scope: ShellScope; lens: ScopeLens | null } | undefined>(undefined);

  // An empty URL is filled from what the page shows without it (a replace):
  // the scope this surface last showed, else the tab's default as it was when
  // the page loaded (seededScope), never the live default. A phone's first
  // frame can be the desktop shell's, whose nav publishes its one project
  // there before the hand-off to `/m/*`; how long that frame lasts depends
  // on the reads the hand-off waits for, so reading it raced them.
  // Only while this page is where the tab is going: a fill is a navigation
  // to this page, and would undo one to another that has already begun (a chat
  // tapped as the list appears, a voice call's chat opening).
  useEffect(() => {
    if (router.latestLocation.pathname !== pathname) return;
    if (SCOPED_SCREENS.has(path) && scopeKey === null && lensId === null) {
      const { scope: tabDefault, lens } = shown.current ?? seededScope();
      const filled = fillScope({ tabDefault, setting: [], listed, contextProjectId: null });
      if (filled === "wait") return;
      // A group's or a tag's projects come from it, so only one in view is named beside it.
      const zoom = tabDefault?.mode === "one" && filled ? oneProjectOf(filled) : null;
      const scope = lens ? lensScopeSearch(lens, zoom) : shellScopeSearch(filled ?? { mode: "all" });
      void navigate({ to: pathname, search: ((prev: SearchRecord) => ({ ...prev, ...scope })) as never, replace: true });
      return;
    }
    if (onNewChat && !newChatOnGroup && !projectParam && listed) {
      const project = newChatProjectOf({ project: undefined, scope: urlScope, contextProjectId, listed });
      if (!project) return;
      void navigate({ to: pathname, search: ((prev: SearchRecord) => ({ ...prev, project })) as never, replace: true });
    }
    // urlScope is rebuilt every render; scopeKey is what changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [path, pathname, scopeKey, lensId, onNewChat, newChatOnGroup, projectParam, listed, contextProjectId, navigate, router]);

  // The URL's scope is the shell's, and this tab's default for an empty URL.
  // A lens whose projects are still loading keeps what is published, as the
  // desktop nav does (usePublishShellScope).
  const named = scopeKey !== null || lensId !== null;
  // Not the URL's form: that reads a group of one project as the project.
  const viewKey = named ? JSON.stringify(view.scope) : null;
  const viewLens = view.lens ? lensKey(view.lens) : null;
  useEffect(() => {
    if (!view.ready) return;
    if (viewKey === null) return publishShellScope(null);
    const scope = JSON.parse(viewKey) as ShellScope;
    const lens = viewLens === null ? null : (lensOfKey(viewLens) ?? null);
    shown.current = { scope, lens };
    publishShellScope({ scope, focus: null, lens });
  }, [viewKey, viewLens, view.ready]);
  useEffect(() => () => publishShellScope(null), []);

  // The chat store's list follows the scope (the first load is MobileShell's).
  const chatScope = named ? chatScopeOf(view.scope) : null;
  const loadedScope = useRef<string | null | undefined>(undefined);
  useEffect(() => {
    if (!view.ready) return;
    const previous = loadedScope.current;
    loadedScope.current = chatScope;
    if (previous === undefined || previous === chatScope) return;
    void useChatStore.getState().loadChats();
  }, [chatScope, view.ready]);

  // The context project follows the project the URL names.
  const target = onChat || generalNewChat ? null : onNewChat ? (newChatProjectOf({ project: projectParam, scope: urlScope, contextProjectId: null, listed }) ?? null) : scopeProjectId;
  useEffect(() => {
    if (!target || target === contextProjectId) return;
    const project = projects.find((p) => p.id === target);
    if (!project) return;
    useProjectStore
      .getState()
      .selectProject(project, { restoreWorkspace: false })
      .catch((error: unknown) => logger.warn("[MobileScopeSync] Project switch failed", { projectId: target, error }));
  }, [target, contextProjectId, projects]);

  return null;
}
