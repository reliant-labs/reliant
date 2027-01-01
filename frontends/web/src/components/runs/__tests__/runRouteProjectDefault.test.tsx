/**
 * A run's page opened cold: the page loads the run (and selects its project)
 * while the Workflows area picks a default project for a tab that has none.
 * The default must never cancel the run's open, whichever finishes first, and
 * a person's own choice still wins.
 *
 * The real route hooks, stores and openers run; only the server reads are
 * stubbed, each held until the test releases it.
 */

import { act, cleanup, render, waitFor } from "@testing-library/react";
import {
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { Chat } from "@/api/client";
import type { Project } from "@/store/projectStore";

const server = vi.hoisted(() => ({
  projects: ["last", "runs", "other"].map((id) => ({ id, name: id, path: `/${id}` })),
  fetchProjects: vi.fn(),
  getChat: vi.fn(),
}));
vi.mock("@/hooks/project-queries", async (original) => ({
  ...(await original<typeof import("@/hooks/project-queries")>()),
  getCachedProjects: () => [],
  fetchProjects: () => server.fetchProjects(),
  touchProject: vi.fn(),
}));
vi.mock("@/hooks/worktree-queries", async (original) => ({
  ...(await original<typeof import("@/hooks/worktree-queries")>()),
  resolveWorktree: async (id: string) => ({ id, project_id: id.replace("branch-", "") }),
  resolveMainWorktree: async (id: string) => ({ id: `main-${id}`, project_id: id }),
}));
vi.mock("@/hooks/chat-actions", async (original) => ({
  ...(await original<typeof import("@/hooks/chat-actions")>()),
  getChat: (id: string) => server.getChat(id),
}));
vi.mock("@/lib/analytics", () => ({ trackEvent: vi.fn() }));

import { useRunRoute, type RunLoadState } from "@/components/runs/RunRouteLoader";
import { useRouteProjectResolution } from "@/hooks/useRouteProjectResolution";
import { queryClient } from "@/lib/query-client";
import { useChatStore } from "@/store/chatStore";
import { useGlobalUpdatesStore } from "@/store/globalUpdatesStore";
import { openNewChat } from "@/store/openChat";
import { useProjectStore } from "@/store/projectStore";
import { useWorkspaceStateStore } from "@/store/workspaceStateStore";
import { useWorktreeStore } from "@/store/worktreeStore";

function held<T>(value: T) {
  let release!: () => void;
  const promise = new Promise<T>((resolve) => { release = () => resolve(value); });
  return { promise, release };
}

const run = { id: "run-1", projectId: "runs", worktreeId: "branch-runs", title: "run" } as Chat;
const project = (id: string) => server.projects.find((p) => p.id === id) as Project;

let route: RunLoadState;

/** The Workflows area around a run's page, as routes.tsx nests them. */
async function open(url: string) {
  const root = createRootRoute({
    component: function Area() {
      useRouteProjectResolution({ reflectInUrl: true });
      return <Outlet />;
    },
  });
  const page = createRoute({
    getParentRoute: () => root,
    path: "/workflows/runs/$runId",
    component: function RunPage() {
      route = useRunRoute("run-1");
      return null;
    },
  });
  const router = createRouter({
    routeTree: root.addChildren([page]),
    history: createMemoryHistory({ initialEntries: [url] }),
  });
  await router.load();
  render(<RouterProvider router={router} />);
  return router;
}

const context = () => useProjectStore.getState().currentProject?.id;
const param = (router: Awaited<ReturnType<typeof open>>) =>
  new URLSearchParams(router.history.location.search).get("project");

let projectList: ReturnType<typeof held<typeof server.projects>>;
let lookup: ReturnType<typeof held<Chat>>;

beforeEach(() => {
  vi.clearAllMocks();
  queryClient.clear();
  projectList = held(server.projects);
  lookup = held(run);
  // One shared read, as the query cache gives concurrent callers.
  server.fetchProjects.mockImplementation(() => projectList.promise);
  server.getChat.mockImplementation(() => lookup.promise);
  useProjectStore.setState({ currentProject: null });
  useWorktreeStore.getState().reset();
  useChatStore.setState({ activeChatId: null });
  useWorkspaceStateStore.setState({ projects: {}, projectFilterId: null, lastProjectId: "last" });
  vi.spyOn(useGlobalUpdatesStore.getState(), "subscribeToChatDetails").mockImplementation(() => {});
  vi.spyOn(useGlobalUpdatesStore.getState(), "connect").mockImplementation(() => {});
  vi.spyOn(useChatStore.getState(), "loadChats").mockResolvedValue();
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe("a run's page opened with no project selected", () => {
  it.each([
    ["the bare URL, the run in the remembered project", "", "runs"],
    ["the bare URL, the run in another project", "", "last"],
    ["a ?project= naming another project", "?project=other", "last"],
    ["a ?project= naming the remembered project", "?project=last", "last"],
  ])("loads the run in its own project: %s", async (_name, search, remembered) => {
    for (const first of ["project list", "run lookup"]) {
      useProjectStore.setState({ currentProject: null });
      useWorkspaceStateStore.setState({ lastProjectId: remembered });
      projectList = held(server.projects);
      lookup = held(run);
      const router = await open(`/workflows/runs/run-1${search}`);
      await waitFor(() => expect(server.getChat).toHaveBeenCalled());

      await act(async () => (first === "project list" ? projectList : lookup).release());
      await act(async () => (first === "project list" ? lookup : projectList).release());

      await waitFor(() => expect(route.status).toBe("ready"));
      await waitFor(() => expect(param(router)).toBe("runs"));
      expect(context()).toBe("runs");
      expect(useChatStore.getState().activeChatId).toBe("run-1");
      expect(useWorktreeStore.getState().currentWorktreeId).toBe("branch-runs");
      cleanup();
    }
  });

  it.each(["", "?project=other"])("gives way to a project the person picks while it loads (%s)", async (search) => {
    const router = await open(`/workflows/runs/run-1${search}`);

    await act(async () => { void useProjectStore.getState().selectProject(project("other")); });
    await act(async () => { projectList.release(); lookup.release(); });

    await waitFor(() => expect(param(router)).toBe("other"));
    expect(context()).toBe("other");
  });

  // The card's button, pressed while the project list is still on its way.
  it.each(["", "?project=other"])("loads on Try again before the project list arrives (%s)", async (search) => {
    server.getChat.mockRejectedValueOnce(new Error("offline"));
    const router = await open(`/workflows/runs/run-1${search}`);
    await waitFor(() => expect(route.status).toBe("error"));

    await act(async () => { if (route.status === "error") route.retry(); });
    await waitFor(() => expect(server.getChat).toHaveBeenCalledTimes(2));
    await act(async () => lookup.release());
    await act(async () => projectList.release());

    await waitFor(() => expect(route.status).toBe("ready"));
    expect(context()).toBe("runs");
    await waitFor(() => expect(param(router)).toBe("runs"));
  });

  it("still gets a default project when the run cannot be loaded", async () => {
    server.getChat.mockRejectedValue(new Error("gone"));
    const router = await open("/workflows/runs/run-1");

    await act(async () => projectList.release());

    await waitFor(() => expect(param(router)).toBe("last"));
    expect(context()).toBe("last");
    expect(route.status).toBe("error");
  });
});

describe("the default project beside a new chat being opened", () => {
  it("leaves the project the new chat is started in", async () => {
    const opening = openNewChat({ projectId: "runs" });
    const restoring = useProjectStore.getState().restoreLastProject();

    projectList.release();
    await act(async () => { await opening; await restoring; });

    expect(context()).toBe("runs");
    expect(useWorktreeStore.getState().currentWorktreeId).toBe("main-runs");
  });
});

describe("a ?project= with nothing being opened", () => {
  it("selects that project and remembers it", async () => {
    projectList.release();

    await expect(useProjectStore.getState().restoreLastProject({ projectId: "other" })).resolves.toBe(true);

    expect(context()).toBe("other");
    expect(useWorkspaceStateStore.getState().lastProjectId).toBe("other");
  });
});
