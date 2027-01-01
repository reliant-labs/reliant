import { logger } from "../lib/logger";
import { isWorkflowSurfacePath } from "../lib/workflowsArea";
import { create } from "zustand";

import {
  createProject as createProjectRpc,
  deleteProject as deleteProjectRpc,
  fetchProjects,
  getCachedProjects,
  refreshProject,
  sameProject,
  subscribeToProjectRows,
  touchProject,
  updateProject as updateProjectRpc,
  type DeleteProjectOptions,
  type Project,
} from "../hooks/project-queries";
import { useWorktreeStore } from "./worktreeStore";
import { useChatStore } from "./chatStore";
import { getChatFromCache } from "../hooks/chat-queries";
import type { Chat } from "../api/client";
import { lastProjectOfTab, useWorkspaceStateStore } from "./workspaceStateStore";
import { useViewerStore } from "./viewerStore";
import { useChatNavigationStore } from "./chatNavigationStore";
import { trackEvent } from "../lib/analytics";
import { restoreLastWorktree } from "../hooks/worktree-actions";
import { openChatInWorkspace, beginWorkspaceOpen, observeWorkspaceOpen, pendingWorkspaceOpens } from "../lib/openChatInWorkspace";
import { homePath, projectChatsPath } from "@/lib/paths";
import { chatShellRouteOf, latestPathname, pathOwnsChat, routeOwnsChat } from "@/lib/chatRoute";
import { orgFreePath } from "@/lib/paths/org";

// Lazy router accessor — importing from ../routes at module-init time creates
// a cycle (routes.tsx → App → ModernApp → projectStore → routes.tsx), which
// reordered the module-init graph and broke an unrelated TDZ in chatStore.
// By the time syncProjectUrl() runs (in response to a user action), routes.tsx
// has long since finished loading; we read window.__RELIANT_ROUTER set by
// routes.tsx during its own module init, or fall back to a dynamic import.
//
// The static-import-of-router pattern was the wrong answer; this accessor
// + the registration on the router-side (see routes.tsx) is the right one.
type RouterLike = {
  state: { location: { pathname: string } };
  navigate: (opts: { to: string; params?: unknown; search?: unknown }) => unknown;
};

// Carry the existing search params across a pathname-only navigation.
//
// tanstack-router REPLACES search when `search` is omitted, so a bare
// `navigate({ to, params })` silently drops every param on the URL. This
// function only decides which *path* the user should be on; the params
// belong to whoever put them there.
//
// The param that made this bite: the post-onboarding tour lives entirely in
// `?tour=<step-id>` (see useTourNavigation). Onboarding hands off to
// `/?tour=<first-step>`, then workspace restore selects the project it just
// created, and this sync moved / → /project/$id and erased the param — so
// OnboardingWizard read no step and rendered nothing. The tour appeared to
// "sometimes not trigger", with no error anywhere, purely on whether the
// restore landed after the handoff.
// A filter of several projects (`?projects=`, hooks/useChatProjectFilter)
// ends wherever this one is set: one project, or all of them. Set to
// undefined, not left out: the chat shell's routes keep a `projects` the
// navigation does not name (retainSearchParams, routes.tsx).
const preserveSearch = (prev: Record<string, unknown>) => ({ ...prev, projects: undefined });
function getRouter(): RouterLike | null {
  const r = (globalThis as { __RELIANT_ROUTER?: RouterLike }).__RELIANT_ROUTER;
  return r ?? null;
}

// The URL of the sidebar's project filter: `/project/$projectId` while it
// shows one project, `/` for "All projects". Only a person's pick
// (chooseProject) and the route bridge's first-load default
// (ProjectFilterRouteSync) call it: a store action never navigates. We
// compare the current pathname before navigating so we don't loop when the
// route-param effect sets the filter in response to a URL change.
export function syncProjectFilterUrl(projectId: string | null) {
  try {
    const router = getRouter();
    if (!router) return; // routes.tsx hasn't registered yet — startup window
    // Both org-less: an org page is matched as its org-less twin.
    const currentPath = orgFreePath(router.state.location.pathname);
    if (projectId) {
      const targetPrefix = orgFreePath(projectChatsPath(projectId));
      if (currentPath === targetPrefix || currentPath.startsWith(`${targetPrefix}/`)) {
        return;
      }
      // Skip navigating away from settings/workflow/auth routes — the user is
      // doing something else and the project is just background context.
      if (
        currentPath.startsWith("/settings") ||
        // The Workflows area and the builder. The area spans projects and
        // selects a chat's project as background context (loadRunContext,
        // RunRouteLoader — a run's page selects the run's project so its
        // transcript can read it); the user stays where they are.
        isWorkflowSurfacePath(currentPath) ||
        // The Inbox and Phone span projects the same way.
        currentPath === "/inbox" ||
        currentPath === "/phone" ||
        // Forge owns its own project scope: the `project` search param, kept
        // in sync by ForgeLayout. Its header switcher selects a project to
        // CHANGE that scope, and navigating to /project/$id here threw the
        // user out of Forge into the chat view on every switch.
        currentPath === "/forge" ||
        currentPath.startsWith("/forge/") ||
        // The Apps list spans projects, like the Inbox.
        currentPath === "/apps" ||
        currentPath.startsWith("/auth") ||
        currentPath.startsWith("/reset-password") ||
        currentPath.startsWith("/verify-email") ||
        currentPath.startsWith("/design-sandbox") ||
        // Onboarding creates and selects a project mid-flow (ensureProject),
        // which would otherwise yank the user off /onboarding and into the
        // app before the flow had finished. OnboardingRoute owns when to
        // leave; the selection is background context until then.
        currentPath.startsWith("/onboarding") ||
        // A chat's URL (or the new-chat view's) names the open chat:
        // chooseProject leaves it itself, and nothing else moves it.
        pathOwnsChat(currentPath) ||
        // The mobile surface has its own project handling (MobileShell picks a
        // fallback project itself). Without this, MobileShell's own
        // selectProject call navigated the user out of /m/* and into the
        // desktop shell — which also made every /m/* URL unbookmarkable and
        // unopenable from a notification.
        currentPath === "/m" ||
        currentPath.startsWith("/m/")
      ) {
        return;
      }
      router.navigate({
        to: projectChatsPath(projectId),
        search: preserveSearch,
      });
    } else {
      // Only the chat shell's own URL carries the filter; every other route
      // keeps its path.
      if (currentPath === "/project" || currentPath.startsWith("/project/")) {
        router.navigate({ to: homePath(), search: preserveSearch });
      }
    }
  } catch (err) {
    logger.warn("[ProjectStore] Failed to sync project URL", err);
  }
}

/**
 * The chat the URL names (`/c/<id>`, either form), once the route knows it
 * (its loader seeds the chat cache: lib/chatRouteResolve.ts), when it is one
 * of the person's own. Null on any other page, before the chat is known, and
 * for another member's shared chat: its project is not the person's, so it
 * names no context.
 */
function ownChatOfUrl(): Chat | null {
  const route = chatShellRouteOf(latestPathname());
  if (route?.kind !== "chat") return null;
  const chat = getChatFromCache(route.chatId);
  return chat && chat.projectId && !chat.viewerAccess ? chat : null;
}

/**
 * A person chose to work in `projectId` (null: every project) — the project
 * selector, the sidebar's project filter, the cycle shortcut, opening a
 * folder. Store actions never navigate, so the URL moves here: from a chat
 * shell page to the project's chats (`/project/<id>`, or `/`), a push, so
 * Back returns to the page left; elsewhere (Settings, Workflows, Forge) the
 * page stays. Then the sidebar filters to it and it becomes the context.
 *
 * Every step carries the operation's fence (`isCurrent`, else a new one): a
 * navigation that is rejected, blocked or lands elsewhere, or a newer
 * workspace action meanwhile, leaves the page and its context as they are.
 * Resolves whether the choice took effect.
 */
export async function chooseProject(
  projectId: string | null,
  options: Pick<SelectProjectOptions, "restoreWorkspace" | "isCurrent"> = {},
): Promise<boolean> {
  const isCurrent = options.isCurrent ?? beginWorkspaceOpen();
  const router = getRouter();
  if (router && routeOwnsChat()) {
    // A chat's page (or the new-chat view) names what is on screen: leave it.
    const destination = projectId ? projectChatsPath(projectId) : homePath();
    try {
      await router.navigate({ to: destination, search: preserveSearch });
    } catch (err) {
      logger.warn("[ProjectStore] Failed to leave the chat's page", err);
      return false;
    }
    if (router.state.location.pathname !== destination) return false;
  } else {
    syncProjectFilterUrl(projectId);
  }
  if (!isCurrent()) return false;
  await useProjectStore.getState().setProjectFilter(projectId, { restoreWorkspace: options.restoreWorkspace, isCurrent });
  return isCurrent();
}

export type { Project };

/** The most recently used project of a list (by last_active), if any. */
export function mostRecentProject(projects: readonly Project[]): Project | undefined {
  let best: Project | undefined;
  for (const project of projects) {
    if (!best || (project.last_active ?? "") > (best.last_active ?? "")) best = project;
  }
  return best;
}

/** Options of selectProject. */
export interface SelectProjectOptions {
  skipClear?: boolean;
  skipWorkspaceStateSave?: boolean;
  /**
   * Restore the desktop workspace for the project: its last worktree, its
   * viewers and chat queue, and its last ACTIVE CHAT, which is selected
   * (marked read, subscribed on the update stream, its plan loaded). Default
   * true.
   *
   * The mobile surface passes false. Its route names the chat on screen, so
   * the desktop's remembered chat is one the user is not looking at — and
   * restoring it cost several serial RPCs (worktree, main worktree, chat)
   * before the switch could finish, then dismissed that chat's unread state
   * and tore the update stream down to subscribe it.
   */
  restoreWorkspace?: boolean;
  /**
   * The caller opens a chat of its own in this project (openChatInWorkspace),
   * or the new-chat view (applyNewChat). Default false: the selection is
   * context (a restore, the console's project, the org follow), which a chat
   * URL (`/c/<id>`) overrides with the chat's own project.
   */
  opensChat?: boolean;
  /** Continue the caller's logical navigation rather than starting a new one. */
  isCurrent?: () => boolean;
}

interface ProjectStore {
  /**
   * The project the main pane works in — the open chat's project, or the one
   * a new chat will start in. Files, terminal, git and viewers follow it.
   * It is NOT the sidebar filter (workspaceStateStore.projectFilterId): the
   * sidebar can list every project while this is one of them. The row itself
   * is server state: it is reconciled from the project cache entries
   * (hooks/project-queries.ts) whenever one of them changes, so it never
   * drifts from what the list shows.
   */
  currentProject: Project | null;

  /**
   * Make `project` the context project. Switching never touches the sidebar:
   * the chat list, its activity and the update stream span every project.
   */
  selectProject: (project: Project, options?: SelectProjectOptions) => Promise<void>;
  /**
   * Set the sidebar's project filter (null: All projects). It never moves
   * the URL: a person's pick goes through chooseProject, which does, and the
   * `/project/<id>` route sets it through ProjectFilterRouteSync. Filtering
   * to a project other than the context one also moves the context there,
   * except over a chat's URL (`/c/<id>`), whose chat and project stay.
   */
  setProjectFilter: (projectId: string | null, options?: Pick<SelectProjectOptions, "restoreWorkspace" | "isCurrent">) => Promise<void>;
  /**
   * The remembered default for a tab with no context: the last project used
   * (else the most recent). Only a page whose URL names no project calls it
   * (a fresh tab on a bare `/`, Settings or Workflows opened with no project
   * yet); a URL that names a project or a chat is never overridden by it.
   * `projectId` is a page's `?project=`, taken over the remembered one when
   * it is listed.
   *
   * A default, not an intent: it never cancels an open, waits for one in
   * flight and leaves the project that open chose, and yields to a person's
   * choice made meanwhile. Resolves false when it yielded to a newer intent
   * or there is no project to use.
   */
  restoreLastProject: (options?: Pick<SelectProjectOptions, "restoreWorkspace"> & { projectId?: string }) => Promise<boolean>;
  /** Re-read the current project from the server (after a git init, a new workspace). */
  refreshCurrentProject: () => Promise<void>;
  /** Create a project and make it current, continuing an optional caller's navigation. */
  createProject: (data: Partial<Project>, options?: Pick<SelectProjectOptions, "isCurrent">) => Promise<Project>;
  updateProject: (id: string, data: Partial<Project>) => Promise<void>;
  /** Delete a project; deleting the current one moves to the most recent other one. */
  deleteProject: (id: string, options?: DeleteProjectOptions & { deferReplacement?: boolean }) => Promise<void>;
  /** Own current-project replacement until all batch deletions have settled. */
  beginProjectDeletionBatch: (ids: string[]) => () => Promise<void>;
  /**
   * The active org changed (components/Orgs/followActiveOrg.ts): a filter or
   * context project of another org is left for the new org's most recent
   * project, and the sidebar's list is re-read.
   */
  followActiveOrg: (orgId: string | null) => Promise<void>;
  reset: () => void;
}

export const useProjectStore = create<ProjectStore>((set, get) => ({
  currentProject: null,

  selectProject: async (project: Project, options?: SelectProjectOptions) => {
    const opensChat = options?.opensChat ?? false;

    // The URL names a chat of the person's (`/c/<id>`): it wins. Its project
    // is the context, so a selection made as context (the console's project,
    // a restore, the org follow) never moves the chat on screen. A caller
    // opening a chat of its own says so (opensChat: openChatInWorkspace); a
    // person choosing another project leaves the chat's page first
    // (chooseProject).
    const linkedChat = opensChat ? null : ownChatOfUrl();
    if (linkedChat) {
      if (get().currentProject?.id === linkedChat.projectId) return;
      // Its context is not in place yet (the route's open was superseded):
      // bring the chat's own project and workspace, not this one.
      await openChatInWorkspace(linkedChat, { isCurrent: options?.isCurrent, openEntry: "restore" });
      return;
    }

    const isLatest = options?.isCurrent ?? beginWorkspaceOpen();
    if (!isLatest()) return;
    const isCurrent = () => isLatest() && get().currentProject?.id === project.id;
    const prevProjectId = get().currentProject?.id ?? null;
    const isProjectSwitch = prevProjectId !== null && prevProjectId !== project.id;

    // The open chat belongs to the project being left: never show another
    // project's chat in this project's context. Never over a URL that names
    // the open chat (`/c/<id>`, `/new`; lib/chatRoute.ts): the URL's chat is
    // the one. A store action never navigates: the URL is the authority for
    // what is on screen, and the stores follow it.
    if (isProjectSwitch && !opensChat && !routeOwnsChat()) {
      useChatStore.getState().clearCurrentChat(null);
    }

    // Clear worktrees and chats FIRST to avoid showing stale data
    // Skip clearing if this is initial window setup with context
    if (!options?.skipClear) {
      useWorktreeStore.getState().reset();

      // Chats now live in the React Query cache, keyed by projectId — the
      // list query for the new project scopes naturally and loadChats seeds
      // its detail entries, so no manual clear is needed here.
    }

    set({ currentProject: project });

    // Clear viewers when switching between projects (replaces the old
    // setCurrentProject side-effect in viewerStore).
    if (isProjectSwitch) {
      useViewerStore.getState().clearViewersForProjectSwitch();
    }

    trackEvent("project_opened", {
      projectId: project.id,
      isGitRepo: project.is_git_repo,
    });

    // Notify electron of the project change for window state persistence
    if (window.electronAPI?.setWindowProject) {
      window.electronAPI.setWindowProject({
        projectPath: project.path,
        projectName: project.name,
        projectId: project.id,
      }).catch((err) => {
        logger.warn("[ProjectStore] Failed to update window project", err);
      });
    }
    
    // Save to workspace state store (unless restoring)
    if (!options?.skipWorkspaceStateSave) {
      useWorkspaceStateStore.getState().setLastProject(project.id);
      logger.info("[ProjectStore] Saved lastProjectId to workspace state", { projectId: project.id });
    }
    
    // Touch the project to update last active
    touchProject(project.id);
    
    // Workflows and presets need no nudge: their reads are keyed by project
    // (hooks/workflow-queries, hooks/preset-queries).

    // The chat list does not follow this: it spans every project (or the
    // sidebar filter's one) and is loaded once for that scope.

    // Only reload worktrees and restore workspace state when not skipping clear
    // (user-initiated project switch). The Electron/skipClear path handles
    // worktree loading separately via useWindowContext; the mobile surface
    // opts out with restoreWorkspace: false (see SelectProjectOptions).
    if (!options?.skipClear && options?.restoreWorkspace !== false) {
      // Restore last worktree for this project. Fetches only that workspace
      // (or main) — the sidebar groups from the chat list, so the project's
      // full worktree list is not loaded here.
      await restoreLastWorktree(project.id, undefined, { isCurrent });
      if (!isCurrent()) return;
      const currentWorktreeId = useWorktreeStore.getState().currentWorktreeId ?? null;
      
      // Restore viewer state (project context is now read from projectStore.currentProject)
      useViewerStore.getState().restoreFromWorkspaceState(project.id, currentWorktreeId);
      
      // Restore chat navigation state
      useChatNavigationStore.getState().restoreFromWorkspaceState(project.id, currentWorktreeId);

      // The chat the project last had open is not reopened: only a URL opens
      // a chat (`/c/<id>`), and the project's home shows none.
      logger.info("[ProjectStore] Restored workspace state for project", {
        projectId: project.id,
        worktreeId: currentWorktreeId,
      });
    }
  },

  setProjectFilter: async (projectId: string | null, options) => {
    // Even All projects supersedes a pending project/workspace restoration
    // (unless it continues the caller's own operation: chooseProject).
    const isCurrent = options?.isCurrent ?? beginWorkspaceOpen();
    const workspaceState = useWorkspaceStateStore.getState();
    const changed = workspaceState.projectFilterId !== projectId;
    workspaceState.setProjectFilterId(projectId);
    if (changed) {
      trackEvent("project_filter_changed", { scope: projectId ? "project" : "all" });
    }

    if (projectId && get().currentProject?.id !== projectId) {
      let projects = getCachedProjects();
      if (!projects.some((p) => p.id === projectId)) {
        try {
          projects = await fetchProjects();
        } catch (error) {
          logger.warn("[ProjectStore] Could not load projects to filter by one", { projectId, error });
          return;
        }
      }
      if (!isCurrent()) return;
      const project = projects.find((p) => p.id === projectId);
      if (!project) {
        // The filter names a project that is gone: show them all (the
        // route's bridge moves a `/project/<id>` page home: ProjectFilterRouteSync).
        workspaceState.setProjectFilterId(null);
        return;
      }
      await get().selectProject(project, { ...options, isCurrent });
    }
    if (!isCurrent()) return;

    // The list of the new scope seeds activity and the stream's resume point.
    await useChatStore.getState().loadChats();
  },

  restoreLastProject: async (options) => {
    // Taken before the first await, so a choice made during it wins.
    const isCurrent = observeWorkspaceOpen();
    const contextAtStart = get().currentProject?.id;
    let openedMeanwhile = pendingWorkspaceOpens().length > 0;
    // This tab's, never another tab's live choice (workspaceStateStore lastProjectOfTab).
    const lastProjectId = lastProjectOfTab();

    let projects: Project[];
    try {
      projects = await fetchProjects();
    } catch (error) {
      // Not knowing the list is not evidence the project is gone: keep the
      // reference for the next attempt.
      logger.warn("[ProjectStore] Could not load projects to restore the last one", { lastProjectId, error });
      return false;
    }
    // Nothing below may await before selectProject: an open starting then
    // would read a context about to be replaced.
    for (let opening = pendingWorkspaceOpens(); opening.length > 0; opening = pendingWorkspaceOpens()) {
      openedMeanwhile = true;
      await Promise.all(opening);
    }
    if (!isCurrent()) return false;
    const context = get().currentProject?.id;
    if (context && (openedMeanwhile || context !== contextAtStart)) return true;

    const named = options?.projectId ? projects.find((p) => p.id === options.projectId) : undefined;
    let project = named ?? (lastProjectId ? projects.find((p) => p.id === lastProjectId) : undefined);

    if (lastProjectId && !projects.some((p) => p.id === lastProjectId)) {
      logger.warn("[ProjectStore] Last project no longer exists", { lastProjectId });
      // Clear invalid reference
      useWorkspaceStateStore.getState().setLastProject(null);
    }
    // There is no project picker to land on: with no (valid) last project,
    // the window opens on the most recently used one.
    project ??= mostRecentProject(projects);
    if (!project) {
      logger.info("[ProjectStore] No project to restore");
      return false;
    }

    logger.info("[ProjectStore] Restoring last project", { projectId: project.id, name: project.name });

    // A restored project is already the remembered one; a URL's becomes it.
    await get().selectProject(project, {
      restoreWorkspace: options?.restoreWorkspace,
      skipWorkspaceStateSave: !named,
      isCurrent,
    });

    return isCurrent();
  },

  refreshCurrentProject: async () => {
    const current = get().currentProject;
    if (!current) return;
    try {
      // The answer lands in the cache; the subscription below reconciles
      // currentProject from it, and only when something changed.
      await refreshProject(current.id);
    } catch (error) {
      logger.error("[ProjectStore] Failed to refresh current project", error);
    }
  },

  createProject: async (data: Partial<Project>, options) => {
    const isCurrent = options?.isCurrent ?? beginWorkspaceOpen();
    const project = await createProjectRpc({
      name: data.name || "",
      path: data.path || "",
      description: data.description,
      default_branch: data.default_branch,
      no_checkout: data.no_checkout,
    });
    if (isCurrent()) await get().selectProject(project, { isCurrent });
    return project;
  },

  updateProject: async (id: string, data: Partial<Project>) => {
    // The returned row reaches currentProject through the cache.
    await updateProjectRpc(id, {
      name: data.name,
      description: data.description,
      default_branch: data.default_branch,
    });
  },

  beginProjectDeletionBatch: (ids) => {
    const targets = new Set(ids);
    const replacesCurrent = targets.has(get().currentProject?.id ?? "");
    const isCurrent = replacesCurrent ? beginWorkspaceOpen() : () => false;
    return async () => {
      // A failed delete keeps its current project. A newer workspace open
      // (the person's choice while this ran) also wins over the batch.
      if (get().currentProject || !isCurrent()) return;
      let remaining: Project[] = [];
      try {
        remaining = (await fetchProjects()).filter((p) => !targets.has(p.id));
      } catch (error) {
        logger.warn("[ProjectStore] Could not load projects after a delete", { error });
      }
      const next = mostRecentProject(remaining);
      if (next && isCurrent()) await get().selectProject(next, { isCurrent });
    };
  },

  deleteProject: async (id, options) => {
    const wasCurrent = get().currentProject?.id === id;
    const isCurrent = wasCurrent && !options?.deferReplacement ? beginWorkspaceOpen() : () => false;
    await deleteProjectRpc(id, options);

    // Clean up workspace state for deleted project (drops a filter on it too)
    useWorkspaceStateStore.getState().removeProjectState(id);

    if (get().currentProject?.id === id) {
      // The context moves to the most recently used project left; with none,
      // the shell shows its first-run state.
      // Clean departure explicitly before nulling identity. No replacement
      // (or a replacement with no saved chat) must retain the deleted pane.
      useChatStore.getState().clearCurrentChat(null);
      useViewerStore.getState().clearViewersForProjectSwitch();
      useWorktreeStore.getState().reset();
      // Departure hooks save their pane state; discard that final snapshot of
      // the deleted project too, rather than recreating its persisted entry.
      useWorkspaceStateStore.getState().removeProjectState(id);
      set({ currentProject: null });
      if (options?.deferReplacement) return;
      let remaining: Project[] = [];
      try {
        remaining = (await fetchProjects()).filter((p) => p.id !== id);
      } catch (error) {
        logger.warn("[ProjectStore] Could not load projects after a delete", { error });
      }
      const next = mostRecentProject(remaining);
      if (next && isCurrent()) await get().selectProject(next, { isCurrent });
    }
  },

  followActiveOrg: async (orgId: string | null) => {
    // A chat's URL names the chat on screen, and the route's open brings its
    // project (and so its org) along (hooks/useChatRoute.ts): the org change
    // is often that very chat's. Neither leave its project for the org's
    // most recent one, nor supersede the open in flight.
    const urlNamesChat = chatShellRouteOf(latestPathname())?.kind === "chat";
    const isCurrent = urlNamesChat ? observeWorkspaceOpen() : beginWorkspaceOpen();
    let projects: Project[];
    try {
      // The list the server answers for the org requests now name.
      projects = await fetchProjects({ fresh: true });
    } catch (error) {
      logger.warn("[ProjectStore] Could not load the new org's projects", { orgId, error });
      return;
    }
    if (!isCurrent()) return;
    const listed = (id: string) => projects.some((p) => p.id === id);
    // A row names its org; one not stamped yet belongs if the new list has it.
    const inOrg = (project: Project) =>
      orgId && project.org_id ? project.org_id === orgId : listed(project.id);

    const workspaceState = useWorkspaceStateStore.getState();
    if (workspaceState.projectFilterId && !listed(workspaceState.projectFilterId)) {
      workspaceState.setProjectFilterId(null);
    }

    const current = get().currentProject;
    const linkedChat = ownChatOfUrl();
    if (current && !inOrg(current) && linkedChat && listed(linkedChat.projectId)) {
      // The URL names a chat of the new org (the chat route moves a link
      // into the chat's own org): it stays open, and its project is the
      // context, not the new org's most recent one.
      await openChatInWorkspace(linkedChat, { isCurrent, openEntry: "restore" });
    } else if (current && !inOrg(current) && !urlNamesChat) {
      // Leave it as a delete leaves the current project, but keep its saved
      // workspace state: switching back restores it.
      useChatStore.getState().clearCurrentChat(null);
      useViewerStore.getState().clearViewersForProjectSwitch();
      useWorktreeStore.getState().reset();
      set({ currentProject: null });
      const next = mostRecentProject(projects);
      // Context, not the person's pick: it is not remembered as the last project.
      if (next && isCurrent()) await get().selectProject(next, { isCurrent, skipWorkspaceStateSave: true });
    }
    if (!isCurrent()) return;
    // The new org's chats seed activity and the stream's resume point.
    await useChatStore.getState().loadChats();
  },

  reset: () => {
    set({ currentProject: null });
  },
}));

/**
 * Keep the selected project's row in step with the cache: whenever a list or
 * GetProject entry is written (a refetch, an invalidation after a write, the
 * stream's refetch after a clone settles), take the current project's row
 * from it. A project missing from a list is left alone — the list is capped,
 * and only an explicit delete deselects.
 */
subscribeToProjectRows((rows) => {
  const current = useProjectStore.getState().currentProject;
  if (!current) return;
  const fresh = rows.find((row) => row.id === current.id);
  if (fresh && !sameProject(current, fresh)) {
    useProjectStore.setState({ currentProject: fresh });
  }
});
