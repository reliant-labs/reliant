/**
 * An ordinary page load of the app shell (a bare `/`: no chat, project or run
 * in the URL) picks the project to work in: the last one used, else the most
 * recently used, and never over a choice the person makes meanwhile.
 *
 * The real restore hook and stores run; only the server reads are stubbed.
 */
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { createMemoryHistory, createRootRoute, createRoute, createRouter } from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { Project } from "@/store/projectStore";

const server = vi.hoisted(() => ({
  projects: [
    { id: "older", name: "older", path: "/older", last_active: "2026-01-01T00:00:00Z" },
    { id: "recent", name: "recent", path: "/recent", last_active: "2026-03-01T00:00:00Z" },
    { id: "picked", name: "picked", path: "/picked", last_active: "2026-02-01T00:00:00Z" },
  ],
  fetchProjects: vi.fn(),
}));
vi.mock("@/hooks/project-queries", async (original) => ({
  ...(await original<typeof import("@/hooks/project-queries")>()),
  getCachedProjects: () => server.projects,
  fetchProjects: () => server.fetchProjects(),
  touchProject: vi.fn(),
}));
vi.mock("@/hooks/worktree-queries", async (original) => ({
  ...(await original<typeof import("@/hooks/worktree-queries")>()),
  resolveWorktree: async (id: string) => ({ id, project_id: id.replace("main-", "") }),
  resolveMainWorktree: async (id: string) => ({ id: `main-${id}`, project_id: id }),
}));
vi.mock("@/lib/analytics", () => ({ trackEvent: vi.fn() }));

import { useWorkspaceRestore } from "@/hooks/useWorkspaceRestore";
import { useChatStore } from "@/store/chatStore";
import { useProjectStore } from "@/store/projectStore";
import { useWorkspaceStateStore } from "@/store/workspaceStateStore";
import { useWorktreeStore } from "@/store/worktreeStore";

const context = () => useProjectStore.getState().currentProject?.id;

async function load() {
  const root = createRootRoute();
  const home = createRoute({ getParentRoute: () => root, path: "/" });
  const router = createRouter({
    routeTree: root.addChildren([home]),
    history: createMemoryHistory({ initialEntries: ["/"] }),
  });
  await router.load();
  (globalThis as { __RELIANT_ROUTER?: unknown }).__RELIANT_ROUTER = router;
  return renderHook(() => useWorkspaceRestore());
}

beforeEach(() => {
  server.fetchProjects.mockImplementation(async () => server.projects);
  useProjectStore.setState({ currentProject: null });
  useWorktreeStore.getState().reset();
  useChatStore.setState({ activeChatId: null });
  useWorkspaceStateStore.setState({ projects: {}, projectFilterId: null, lastProjectId: null });
  vi.spyOn(useChatStore.getState(), "loadChats").mockResolvedValue();
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  delete (globalThis as { __RELIANT_ROUTER?: unknown }).__RELIANT_ROUTER;
});

describe("the project an ordinary page load works in", () => {
  it.each([
    ["the last one used", "older", "older"],
    ["the most recently used, with none remembered", null, "recent"],
    ["the most recently used, when the remembered one is gone", "deleted", "recent"],
  ])("is %s", async (_which, lastProjectId, expected) => {
    useWorkspaceStateStore.setState({ lastProjectId });

    const { result } = await load();

    await waitFor(() => expect(result.current.isComplete).toBe(true));
    expect(result.current.restoredProject?.id).toBe(expected);
    expect(context()).toBe(expected);
    expect(useWorktreeStore.getState().currentWorktreeId).toBe(`main-${expected}`);
  });

  it("is the one the person picks while it is being restored", async () => {
    useWorkspaceStateStore.setState({ lastProjectId: "older" });
    let listed!: () => void;
    server.fetchProjects.mockImplementation(
      () => new Promise((resolve) => { listed = () => resolve(server.projects); }),
    );
    const { result } = await load();
    await waitFor(() => expect(server.fetchProjects).toHaveBeenCalled());

    await act(async () => { await useProjectStore.getState().selectProject(server.projects[2] as Project); });
    await act(async () => listed());

    await waitFor(() => expect(result.current.isComplete).toBe(true));
    expect(context()).toBe("picked");
    expect(useWorkspaceStateStore.getState().lastProjectId).toBe("picked");
    expect(useWorktreeStore.getState().currentWorktreeId).toBe("main-picked");
  });
});
