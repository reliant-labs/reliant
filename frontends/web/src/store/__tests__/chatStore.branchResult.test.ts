import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { useChatStore } from "../chatStore";
import { useProjectStore } from "../projectStore";
import { ChatActivity, useActivityStore } from "../activityStore";

const branch = vi.fn();
let startError: string | undefined;

beforeEach(() => {
  branch.mockReset();
  startError = undefined;
  useProjectStore.setState({
    currentProject: { id: "project-branch-result", name: "Project", path: "/project" },
  } as never);
  setTransport(mockTransport({
    "ChatService.BranchChat": async (request: unknown) => ({ chat: await branch(request), startError }),
  }));
});
afterEach(() => setTransport(null));

describe("branch completion results", () => {
  it.each(["same-workspace", "other-workspace", "without-machine"])(
    "returns the created chat for route-owned navigation: %s",
    async (variant) => {
      branch.mockResolvedValue({
        id: `branch-${variant}`,
        projectId: "project-branch-result",
        title: "Branched conversation",
      });
      const store = useChatStore.getState();
      const result = variant === "same-workspace"
        ? await store.branchChat("source", "original-message")
        : variant === "other-workspace"
          ? await store.branchChatToWorktree("source", "original-message", "workspace")
          : (await store.branchChatWithoutMachine("source", "original-message")).chat;

      expect(result?.id).toBe(`branch-${variant}`);
      expect(useChatStore.getState().activeChatId).toBe(result?.id);
      expect(branch).toHaveBeenCalledOnce();
      expect(branch.mock.calls[0][0]).toMatchObject({
        chatId: "source", messageId: "original-message",
      });
    },
  );

  it("goes to a branch the server started, and stays put when it could not start", async () => {
    branch.mockResolvedValue({ id: "branch-running", activity: ChatActivity.RUNNING });
    await useChatStore.getState().branchChatWithoutMachine("source", "original-message");
    expect(useActivityStore.getState().activities.get("branch-running")).toBe(ChatActivity.RUNNING);

    startError = "failed to start workflow";
    branch.mockResolvedValue({ id: "branch-stopped" });
    const result = await useChatStore.getState().branchChatWithoutMachine("source", "original-message");
    expect(result.startError).toBe("failed to start workflow");
    expect(useChatStore.getState().activeChatId).toBe("branch-running");
  });

  it("does not report a successful result when creation fails", async () => {
    const failure = new Error("Branch could not be created");
    branch.mockRejectedValue(failure);
    await expect(useChatStore.getState().branchChat("source", "original-message"))
      .rejects.toBe(failure);
  });
});
