// @vitest-environment node
import { beforeEach, describe, expect, it, vi } from "vitest";

const calls: string[] = [];

const state = vi.hoisted(() => ({
  activeChatId: "chat-1" as string | null,
  currentProjectId: "project-1" as string | undefined,
  currentWorktreeId: null as string | null,
  worktrees: new Map<string, { id: string; project_id?: string }>(),
  // Runs while the worktree resolves: a user's open in the meantime.
  duringResolve: () => {},
}));

vi.mock("../../store/chatStore", () => ({
  useChatStore: {
    getState: () => ({
      get activeChatId() {
        return state.activeChatId;
      },
      persistActiveChat: (chatId: string) => calls.push(`persistActiveChat:${chatId}`),
    }),
  },
}));

vi.mock("../../store/chatNavigationStore", () => ({
  useChatNavigationStore: { getState: () => ({ navigateToChat: () => {} }) },
}));

vi.mock("../../store/projectStore", () => ({
  useProjectStore: {
    getState: () => ({ currentProject: state.currentProjectId ? { id: state.currentProjectId } : null }),
  },
}));

vi.mock("../../hooks/worktree-queries", () => ({
  resolveWorktree: async (id: string) => {
    calls.push(`resolveWorktree:${id}`);
    state.duringResolve();
    return state.worktrees.get(id) ?? null;
  },
}));

vi.mock("../../store/worktreeStore", () => ({
  useWorktreeStore: {
    getState: () => ({
      get currentWorktreeId() {
        return state.currentWorktreeId;
      },
      switchWorktreeContext: async (projectId: string, worktree: { id: string } | null, options?: { isCurrent?: () => boolean }) => {
        if (options?.isCurrent && !options.isCurrent()) return;
        calls.push(`switchWorktreeContext:${projectId}:${worktree?.id ?? "main"}`);
        state.currentWorktreeId = worktree?.id ?? null;
      },
    }),
  },
}));

vi.mock("../../hooks/project-queries", () => ({
  getCachedProjects: () => [],
  fetchProjects: async () => [],
}));

import { beginWorkspaceOpen, followOpenChatWorkspace } from "../openChatInWorkspace";

beforeEach(() => {
  calls.length = 0;
  state.activeChatId = "chat-1";
  state.currentProjectId = "project-1";
  state.currentWorktreeId = null;
  state.worktrees = new Map([
    ["wt-branch", { id: "wt-branch", project_id: "project-1" }],
    ["wt-other", { id: "wt-other", project_id: "project-2" }],
  ]);
  state.duringResolve = () => {};
});

describe("followOpenChatWorkspace", () => {
  it("moves the workspace context to the open chat's new worktree and keeps the chat open there", async () => {
    await followOpenChatWorkspace("chat-1", "wt-branch");
    expect(calls).toEqual([
      "resolveWorktree:wt-branch",
      "switchWorktreeContext:project-1:wt-branch",
      "persistActiveChat:chat-1",
    ]);
  });

  it("does nothing when the context is that worktree already", async () => {
    state.currentWorktreeId = "wt-branch";
    await followOpenChatWorkspace("chat-1", "wt-branch");
    expect(calls).toEqual([]);
  });

  it("leaves another project's worktree alone", async () => {
    await followOpenChatWorkspace("chat-1", "wt-other");
    expect(calls).toEqual(["resolveWorktree:wt-other"]);
  });

  it("yields to a chat opened while the worktree resolved", async () => {
    state.duringResolve = () => {
      state.activeChatId = "chat-2";
    };
    await followOpenChatWorkspace("chat-1", "wt-branch");
    expect(calls).toEqual(["resolveWorktree:wt-branch"]);
  });

  it("yields to any open that began while the worktree resolved", async () => {
    state.duringResolve = () => {
      beginWorkspaceOpen();
    };
    await followOpenChatWorkspace("chat-1", "wt-branch");
    expect(calls).toEqual(["resolveWorktree:wt-branch"]);
  });

  it("does nothing for a chat that is not open", async () => {
    await followOpenChatWorkspace("chat-9", "wt-branch");
    expect(calls).toEqual([]);
  });
});
