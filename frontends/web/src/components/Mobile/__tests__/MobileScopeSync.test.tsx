/**
 * The phone's URL → store bridge (MobileScopeSync): the URL is the only view
 * state, and the stores follow it.
 *
 *   - a bare chat list is filled from the scope the phone last showed, else
 *     the tab's as the page loaded (never a desktop frame's before the
 *     hand-off), else every project, with a replace (no step Back retraces);
 *   - a bare `/m/new` names the project it opens on, so Back after a pick
 *     returns to it;
 *   - the context project follows `/m/new?project=`, else the scope's one
 *     project, but never on a chat's own page;
 *   - the URL's scope is published, and the chat store's list reloads on a
 *     change of it.
 */
import { cleanup, render, waitFor } from "@testing-library/react";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
  retainSearchParams,
  useNavigate,
  type AnyRouter,
} from "@tanstack/react-router";
import { useEffect } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const PROJECTS = [
  { id: "p1", name: "shopfront", path: "/p1" },
  { id: "p2", name: "docs-site", path: "/p2" },
  { id: "p3", name: "landing", path: "/p3" },
];
vi.mock("@/hooks/project-queries", async (original) => ({
  ...(await original<typeof import("@/hooks/project-queries")>()),
  useProjects: () => ({ projects: PROJECTS, isLoading: false, error: null, refetch: () => {} }),
}));
const groupOf = (id: string, memberIds: string[]): ScopeGroup => ({
  id, name: id, orgId: "org", createdBy: "me", visibility: "org", membership: "explicit", tagRule: [], memberIds, canEdit: true,
});
const seen = vi.hoisted(() => ({ groups: undefined as ScopeGroup[] | undefined, reads: 0 }));
vi.mock("@/hooks/project-group-queries", async (original) => ({
  ...(await original<typeof import("@/hooks/project-group-queries")>()),
  useProjectGroups: () => {
    seen.reads += 1;
    return { groups: seen.groups, available: true };
  },
}));

import type { ScopeGroup } from "@/lib/projectGroups";
import { mobileNewChatSearchSchema, PROJECTS_CARRIED } from "@/routeSchemas";
import { lensDefault, scopeDefault, type ShellScope } from "@/lib/urlState/shellScope";
import { chatScopeOf, publishShellScope, resetShellScopeForTests, shellScopeNow, useShellScopeStore } from "@/lib/urlState/shellScopeStore";
import { useActiveOrgStore } from "@/store/activeOrgStore";
import { useChatStore } from "@/store/chatStore";
import { useProjectStore } from "@/store/projectStore";

import { MobileScopeSync } from "../MobileScopeSync";
import { mobileViewOf } from "../mobileScope";

let router: AnyRouter;
const selectProject = vi.fn();
const loadChats = vi.fn();

async function phoneAt(url: string) {
  // The root carries the shell scope, as routes.tsx declares it (its search has no schema).
  const root = createRootRoute({ search: { middlewares: [retainSearchParams([...PROJECTS_CARRIED]) as never] } });
  const shell = createRoute({
    getParentRoute: () => root,
    id: "_mobile",
    component: () => (
      <>
        <MobileScopeSync />
        <Outlet />
      </>
    ),
  });
  const chats = createRoute({ getParentRoute: () => shell, path: "/m/chats" });
  const chat = createRoute({ getParentRoute: () => shell, path: "/m/chats/$chatId" });
  const draft = createRoute({ getParentRoute: () => shell, path: "/m/new", validateSearch: mobileNewChatSearchSchema });
  const projects = createRoute({ getParentRoute: () => shell, path: "/m/projects" });
  router = createRouter({
    routeTree: root.addChildren([shell.addChildren([chats, chat, draft, projects])]),
    history: createMemoryHistory({ initialEntries: [url] }),
  }) as unknown as AnyRouter;
  await router.load();
  render(<RouterProvider router={router} />);
}

const at = () => `${router.history.location.pathname}${router.history.location.search}`;
const entries = () => router.history.length;

beforeEach(() => {
  sessionStorage.clear();
  localStorage.clear();
  resetShellScopeForTests();
  seen.groups = [groupOf("g1", ["p1", "p2"]), groupOf("g-one", ["p3"])];
  seen.reads = 0;
  useActiveOrgStore.setState({ userId: "u1", effectiveId: "o1" } as never);
  useProjectStore.setState({ currentProject: PROJECTS[0] as never });
  selectProject.mockReset();
  selectProject.mockImplementation(async (project: (typeof PROJECTS)[number]) => {
    useProjectStore.setState({ currentProject: project as never });
  });
  useProjectStore.setState({ selectProject } as never);
  loadChats.mockReset();
  loadChats.mockResolvedValue(undefined);
  useChatStore.setState({ loadChats } as never);
});

afterEach(() => {
  cleanup();
});

describe("MobileScopeSync", () => {
  it("keeps multi-project list/search cache scopes distinct from all projects", async () => {
    const cacheScope = (scope: ShellScope) => chatScopeOf(mobileViewOf(scope, undefined, [], PROJECTS).scope);
    expect(cacheScope({ mode: "many", projectIds: ["p2", "p1"] })).toBe("projects:p1,p2");
    expect(cacheScope({ mode: "one", projectId: "p1" })).toBe("p1");
    expect(cacheScope({ mode: "all" })).toBeNull();
    await phoneAt("/m/chats?projects=p1,p2");
    await waitFor(() => expect(shellScopeNow()).toEqual({ mode: "many", projectIds: ["p1", "p2"] }));
    await router.navigate({ to: "/m/chats", search: { projects: "p2,p3" } as never });
    await waitFor(() => expect(loadChats).toHaveBeenCalledTimes(1));
    expect(selectProject).not.toHaveBeenCalled();
  });

  describe("a project group in the URL", () => {
    const published = () => useShellScopeStore.getState().published;

    it("is kept when picked from one project's list, and published with its projects", async () => {
      await phoneAt("/m/chats?projects=p3");
      await waitFor(() => expect(shellScopeNow()).toEqual({ mode: "one", projectId: "p3" }));
      await router.navigate({ to: "/m/chats", search: { projects: undefined, focus: undefined, group: "g1" } as never });
      await waitFor(() => expect(published()).toEqual({ scope: { mode: "many", projectIds: ["p1", "p2"] }, focus: null, lens: { kind: "group", groupId: "g1" } }));
      expect(at()).toBe("/m/chats?group=g1");
      expect(loadChats).toHaveBeenCalledTimes(1);
    });

    it("stays a group when it has one project", async () => {
      await phoneAt("/m/chats?group=g-one");
      await waitFor(() => expect(published()).toMatchObject({ scope: { mode: "many", projectIds: ["p3"] }, lens: { kind: "group", groupId: "g-one" } }));
      expect(at()).toBe("/m/chats?group=g-one");
    });

    it("waits for the groups to load before it publishes", async () => {
      seen.groups = undefined;
      const publications: unknown[] = [];
      const stop = useShellScopeStore.subscribe((state) => state.published && publications.push(state.published));
      await phoneAt("/m/chats?group=g1");
      await waitFor(() => expect(seen.reads).toBeGreaterThan(0));
      expect(at()).toBe("/m/chats?group=g1");

      // The groups arrive, and the next render reads them.
      seen.groups = [groupOf("g1", ["p1", "p2"])];
      await router.navigate({ to: "/m/chats/$chatId", params: { chatId: "c1" } } as never);
      await waitFor(() => expect(published()).not.toBeNull());
      stop();
      // Nothing was published before them: every publication has the group's projects.
      for (const publication of publications) {
        expect(publication).toEqual({ scope: { mode: "many", projectIds: ["p1", "p2"] }, focus: null, lens: { kind: "group", groupId: "g1" } });
      }
    });

    it("shows every project when the viewer does not see the group", async () => {
      await phoneAt("/m/chats?group=g-gone");
      await waitFor(() => expect(published()).toEqual({ scope: { mode: "all" }, focus: null, lens: null }));
    });

    it("fills a later bare chat list, and a reloaded tab's first", async () => {
      await phoneAt("/m/chats?group=g1");
      await waitFor(() => expect(published()?.lens).toEqual({ kind: "group", groupId: "g1" }));
      await router.navigate({ to: "/m/chats", search: { group: undefined } as never });
      await waitFor(() => expect(at()).toBe("/m/chats?group=g1"));
      cleanup();
      resetShellScopeForTests();
      expect(lensDefault.get()).toEqual({ kind: "group", groupId: "g1" });
      await phoneAt("/m/chats");
      await waitFor(() => expect(at()).toBe("/m/chats?group=g1"));
    });
  });

  it("fills a bare chat list from the tab's last scope, in place", async () => {
    scopeDefault.set({ mode: "one", projectId: "p2" });
    await phoneAt("/m/chats");
    await waitFor(() => expect(at()).toBe("/m/chats?projects=p2"));
    expect(entries()).toBe(1);
    await waitFor(() => expect(selectProject).toHaveBeenCalledWith(expect.objectContaining({ id: "p2" }), { restoreWorkspace: false }));
    expect(shellScopeNow()).toEqual({ mode: "one", projectId: "p2" });
  });

  it("does not undo a navigation that began as the list appeared (a voice call opening its chat)", async () => {
    const root = createRootRoute({ search: { middlewares: [retainSearchParams([...PROJECTS_CARRIED]) as never] } });
    function OpensItsChat() {
      const navigate = useNavigate();
      useEffect(() => void navigate({ to: "/m/chats/$chatId", params: { chatId: "c1" } } as never), [navigate]);
      return null;
    }
    const shell = createRoute({
      getParentRoute: () => root,
      id: "_mobile",
      component: () => (
        <>
          <OpensItsChat />
          <MobileScopeSync />
          <Outlet />
        </>
      ),
    });
    const chats = createRoute({ getParentRoute: () => shell, path: "/m/chats" });
    const chat = createRoute({ getParentRoute: () => shell, path: "/m/chats/$chatId", loader: () => new Promise((r) => setTimeout(r, 20)) });
    router = createRouter({ routeTree: root.addChildren([shell.addChildren([chats, chat])]), history: createMemoryHistory({ initialEntries: ["/m/chats"] }) }) as unknown as AnyRouter;
    await router.load();
    render(<RouterProvider router={router} />);
    await waitFor(() => expect(router.state.matches.at(-1)?.pathname).toBe("/m/chats/c1"));
    await new Promise((r) => setTimeout(r, 50));
    expect(router.history.location.pathname).toBe("/m/chats/c1");
  });

  it("fills a bare chat list with every project when the tab has no scope, or one since removed", async () => {
    scopeDefault.set({ mode: "one", projectId: "p-gone" });
    await phoneAt("/m/chats");
    await waitFor(() => expect(at()).toBe("/m/chats?projects=all"));
    expect(selectProject).not.toHaveBeenCalled();
  });

  it("fills the phone's first bare chat list from the tab, however long the desktop frame before it lasts", async () => {
    // A phone opens `/`: the desktop shell's nav renders first and publishes
    // the one project it falls back to, while the hand-off to `/m/chats`
    // waits on a startup read (a journey's settings, say). The slower that
    // read, the more surely the nav has published before the phone fills.
    let settingsLoaded!: () => void;
    const settingsRead = new Promise<void>((resolve) => (settingsLoaded = resolve));
    const root = createRootRoute({ search: { middlewares: [retainSearchParams([...PROJECTS_CARRIED]) as never] } });
    const desktopHome = createRoute({
      getParentRoute: () => root,
      path: "/",
      component: function DesktopHome() {
        const navigate = useNavigate();
        useEffect(() => {
          publishShellScope({ scope: { mode: "one", projectId: "p1" }, focus: null });
          void settingsRead.then(() => navigate({ to: "/m/chats", replace: true }));
          return () => publishShellScope(null);
        }, [navigate]);
        return null;
      },
    });
    const shell = createRoute({ getParentRoute: () => root, id: "_mobile", component: MobileScopeSync });
    const chats = createRoute({ getParentRoute: () => shell, path: "/m/chats" });
    router = createRouter({
      routeTree: root.addChildren([desktopHome, shell.addChildren([chats])]),
      history: createMemoryHistory({ initialEntries: ["/"] }),
    }) as unknown as AnyRouter;
    await router.load();
    render(<RouterProvider router={router} />);
    await waitFor(() => expect(shellScopeNow()).toEqual({ mode: "one", projectId: "p1" }));

    settingsLoaded();
    // The tab had no scope when the page loaded: every project, not the desktop frame's one.
    await waitFor(() => expect(at()).toBe("/m/chats?projects=all"));
    expect(selectProject).not.toHaveBeenCalled();
  });

  it("fills a later bare chat list from the scope the phone last showed", async () => {
    await phoneAt("/m/chats?projects=p2");
    await waitFor(() => expect(shellScopeNow()).toEqual({ mode: "one", projectId: "p2" }));
    await router.navigate({ to: "/m/chats", search: { projects: undefined } as never });
    await waitFor(() => expect(at()).toBe("/m/chats?projects=p2"));
  });

  it("moves the context to the URL scope's project, and reloads the list on a change", async () => {
    await phoneAt("/m/chats?projects=p2");
    await waitFor(() => expect(useProjectStore.getState().currentProject?.id).toBe("p2"));
    expect(loadChats).not.toHaveBeenCalled();
    await router.navigate({ to: "/m/chats", search: { projects: "p3" } as never });
    await waitFor(() => expect(useProjectStore.getState().currentProject?.id).toBe("p3"));
    expect(loadChats).toHaveBeenCalledTimes(1);
    // The pick is this tab's default for an empty URL.
    expect(scopeDefault.get()).toEqual({ mode: "one", projectId: "p3" });
  });

  it("leaves a chat's own page to its chat", async () => {
    await phoneAt("/m/chats/chat-1?projects=p2");
    // Publishing happens in the same commit's effects as project selection.
    await waitFor(() => expect(shellScopeNow()).toEqual({ mode: "one", projectId: "p2" }));
    expect(selectProject).not.toHaveBeenCalled();
    expect(at()).toBe("/m/chats/chat-1?projects=p2");
  });

  it("names a bare /m/new's project in place: the scope's, else the context's", async () => {
    await phoneAt("/m/new?projects=p2");
    await waitFor(() => expect(at()).toBe("/m/new?projects=p2&project=p2"));
    expect(entries()).toBe(1);
    cleanup();
    useProjectStore.setState({ currentProject: PROJECTS[2] as never });
    await phoneAt("/m/new?projects=all");
    await waitFor(() => expect(at()).toBe("/m/new?projects=all&project=p3"));
  });

  it("names no project on a bare /m/new that starts on the list's group", async () => {
    await phoneAt("/m/new?group=g1");
    await waitFor(() => expect(shellScopeNow()).toEqual({ mode: "many", projectIds: ["p1", "p2"] }));
    expect(at()).toBe("/m/new?group=g1");
  });

  it("moves the context to /m/new's project, over the scope, and back with Back", async () => {
    await phoneAt("/m/new?projects=p2&project=p2");
    await waitFor(() => expect(useProjectStore.getState().currentProject?.id).toBe("p2"));
    await router.navigate({ to: "/m/new", search: (prev: Record<string, unknown>) => ({ ...prev, project: "p3" }) } as never);
    await waitFor(() => expect(useProjectStore.getState().currentProject?.id).toBe("p3"));
    expect(at()).toBe("/m/new?projects=p2&project=p3");
    router.history.back();
    await waitFor(() => expect(at()).toBe("/m/new?projects=p2&project=p2"));
    await waitFor(() => expect(useProjectStore.getState().currentProject?.id).toBe("p2"));
  });
});
