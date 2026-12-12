import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Project } from "../projectStore";

const rpc = vi.hoisted(() => ({
  deleteProject: vi.fn<(id: string) => Promise<void>>(),
  fetchProjects: vi.fn<() => Promise<Project[]>>(),
}));
vi.mock("../../hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../hooks/project-queries")>()),
  ...rpc,
  touchProject: vi.fn(),
}));
vi.mock("../../hooks/worktree-actions", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../hooks/worktree-actions")>()),
  restoreLastWorktree: vi.fn(async () => true),
}));

const { useProjectStore } = await import("../projectStore");

const a: Project = {
  id: "a", name: "A", path: "/a", is_git_repo: false, is_forge: false,
  last_active: "2026-12-11T00:00:00Z", created_at: "", updated_at: "",
};
const b: Project = { ...a, id: "b", name: "B", path: "/b", last_active: "2026-12-10T00:00:00Z" };
const c: Project = { ...a, id: "c", name: "C", path: "/c", last_active: "2026-12-09T00:00:00Z" };

beforeEach(() => {
  vi.clearAllMocks();
  useProjectStore.setState({ currentProject: a });
  // Even a stale list must never offer a batch target as the replacement.
  rpc.fetchProjects.mockResolvedValue([a, b, c]);
});

describe("batch project deletion", () => {
  it.each(["a", "b"])("selects surviving C only after both deletions settle (%s first)", async (first) => {
    const releases: Record<string, () => void> = {};
    rpc.deleteProject.mockImplementation((id) => new Promise<void>((resolve) => { releases[id] = resolve; }));
    const store = useProjectStore.getState();
    const finish = store.beginProjectDeletionBatch([a.id, b.id]);
    const deletingA = store.deleteProject(a.id, { quiet: true, deferReplacement: true });
    const deletingB = store.deleteProject(b.id, { quiet: true, deferReplacement: true });

    releases[first]();
    await (first === "a" ? deletingA : deletingB);
    expect(useProjectStore.getState().currentProject?.id).toBe(first === "a" ? undefined : "a");
    expect(rpc.fetchProjects).not.toHaveBeenCalled();
    releases[first === "a" ? "b" : "a"]();
    await Promise.all([deletingA, deletingB]);
    expect(useProjectStore.getState().currentProject).toBeNull();
    await finish();
    expect(useProjectStore.getState().currentProject?.id).toBe("c");
    expect(rpc.fetchProjects).toHaveBeenCalledTimes(1);
  });

  it("keeps the current project if its deletion failed", async () => {
    rpc.deleteProject.mockRejectedValue(new Error("refused"));
    const store = useProjectStore.getState();
    const finish = store.beginProjectDeletionBatch([a.id, b.id]);
    await expect(store.deleteProject(a.id, { deferReplacement: true })).rejects.toThrow("refused");
    await finish();
    expect(useProjectStore.getState().currentProject?.id).toBe("a");
    expect(rpc.fetchProjects).not.toHaveBeenCalled();
  });

  it("does not replace a newer workspace choice", async () => {
    rpc.deleteProject.mockResolvedValue(undefined);
    const store = useProjectStore.getState();
    const finish = store.beginProjectDeletionBatch([a.id, b.id]);
    await store.deleteProject(a.id, { deferReplacement: true });
    await store.selectProject(c, { restoreWorkspace: false });
    await finish();
    expect(useProjectStore.getState().currentProject?.id).toBe("c");
    expect(rpc.fetchProjects).not.toHaveBeenCalled();
  });
});
