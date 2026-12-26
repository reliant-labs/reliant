import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ChatState } from "../../gen/reliant/v1/chat_pb";
import { UserUpdateType, EntityType } from "../../gen/reliant/v1/streaming_pb";
import type { Chat } from "../../api/client";
import type { UserUpdate } from "../../types/streaming";

vi.mock("../../api/streaming-grpc", () => ({
  UserStreamingService: vi.fn().mockImplementation(() => ({
    isConnected: () => false,
    disconnect: vi.fn(),
  })),
}));

vi.mock("../../lib/notifications", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../lib/notifications")>();
  return {
    ...actual,
    showWorkflowCompletionNotification: vi.fn(),
    showApprovalRequiredNotification: vi.fn(),
    getNotificationPermission: () => "denied" as const,
  };
});

const follow = vi.hoisted(() => vi.fn(async (_chatId: string, _worktreeId: string) => {}));
vi.mock("../../lib/openChatInWorkspace", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../lib/openChatInWorkspace")>();
  return { ...actual, followOpenChatWorkspace: follow };
});

import { chatKeys } from "../../hooks/chat-queries";
import { queryClient } from "../../lib/query-client";
import { useChatStore } from "../chatStore";
import { useGlobalUpdatesStore } from "../globalUpdatesStore";
import { useProjectStore } from "../projectStore";

const now = "2026-01-01T00:00:00.000Z";

function seed() {
  useProjectStore.setState({ currentProject: { id: "p1", name: "Project One", path: "/tmp/p1" } as never });
  const chat = {
    id: "c1",
    userId: "user-1",
    title: "Group chat",
    projectId: "p1",
    state: ChatState.IDLE,
    createdAt: now,
    updatedAt: now,
    lastActive: now,
    selectedPresets: {},
    needsRecovery: false,
    activity: 0,
    unread: false,
  } as unknown as Chat;
  queryClient.setQueryData(chatKeys.list("p1"), { chats: [chat], total: 1, lastUserUpdateSequence: 7 });
  queryClient.setQueryData(chatKeys.detail("c1"), chat);
}

function rebound(data: Record<string, unknown>): UserUpdate {
  return {
    id: "update-1",
    user_id: "user-1",
    sequence_number: 1,
    chat_id: "c1",
    project_id: "p1",
    update_type: UserUpdateType.CHAT_CONFIG_CHANGED,
    entity_type: EntityType.CHAT,
    entity_id: "c1",
    data,
    created_at: now,
  };
}

beforeEach(() => {
  queryClient.clear();
  follow.mockClear();
  seed();
});

afterEach(() => {
  queryClient.clear();
  useChatStore.setState({ activeChatId: null });
  useProjectStore.setState({ currentProject: null });
});

// A group chat's primary got its branch workspace mid-run: the server
// announces the chat's new worktree, and the open chat follows it.
describe("globalUpdatesStore: a chat bound to a new workspace in place", () => {
  it("patches its workspace, refetches its lists, and moves the open chat's workspace views with it", async () => {
    useChatStore.setState({ activeChatId: "c1" });
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    useGlobalUpdatesStore.getState().handleUpdate([rebound({ chat_id: "c1", worktree_id: "wt-branch" })]);

    const detail = queryClient.getQueryData<Chat>(chatKeys.detail("c1"))!;
    expect(detail.worktreeId).toBe("wt-branch");
    expect(detail.projectId).toBe("p1");
    expect(follow).toHaveBeenCalledWith("c1", "wt-branch");
    await vi.waitFor(() =>
      expect(invalidate.mock.calls.some(([f]) => JSON.stringify(f?.queryKey) === JSON.stringify(chatKeys.lists()))).toBe(true),
    );
    invalidate.mockRestore();
  });

  it("does not move the workspace views when another chat is open", () => {
    useChatStore.setState({ activeChatId: "c2" });
    useGlobalUpdatesStore.getState().handleUpdate([rebound({ chat_id: "c1", worktree_id: "wt-branch" })]);
    expect(queryClient.getQueryData<Chat>(chatKeys.detail("c1"))!.worktreeId).toBe("wt-branch");
    expect(follow).not.toHaveBeenCalled();
  });

  it("leaves a move to another project to its own handling", () => {
    useChatStore.setState({ activeChatId: "c1" });
    useGlobalUpdatesStore.getState().handleUpdate([
      rebound({ chat_id: "c1", project_id: "p2", previous_project_id: "p1", worktree_id: "wt-p2-main" }),
    ]);
    expect(follow).not.toHaveBeenCalled();
  });
});
