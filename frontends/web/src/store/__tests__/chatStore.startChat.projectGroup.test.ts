/**
 * A chat started on a project group names it (StartChatRequest.project_group_id)
 * and leaves the primary, and so the project, to the server unless the caller
 * names one. The UI never sends the deprecated attached_project_ids.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://cp.test", hasControlPlane: true }));

import type { StartChatRequest } from "@/gen/reliant/v1/chat_pb";
import { setTransport } from "@/lib/connect";
import { queryClient } from "@/lib/query-client";
import { mockTransport } from "@/lib/test-utils";
import { bindActiveOrgUser, setEffectiveOrg, useActiveOrgStore } from "../activeOrgStore";
import { useChatStore } from "../chatStore";
import { useProjectStore } from "../projectStore";

let requests: StartChatRequest[] = [];

beforeEach(() => {
  requests = [];
  queryClient.clear();
  useActiveOrgStore.setState({ userId: null, chosenId: null, effectiveId: null, resolved: false, failure: null });
  bindActiveOrgUser("alice");
  setEffectiveOrg("org-a");
  useProjectStore.setState({ currentProject: { id: "p1", name: "p", path: "/p" } } as never);
  setTransport(
    mockTransport({
      "ChatService.StartChat": (req) => {
        requests.push(req as StartChatRequest);
        return { chat: { id: `chat-${requests.length}`, projectId: "p1", orgId: "org-a", title: "hello" } };
      },
    }),
  );
});

afterEach(() => {
  setTransport(null);
  queryClient.clear();
  useActiveOrgStore.setState({ userId: null, chosenId: null, effectiveId: null, resolved: false, failure: null });
});

describe("startChat on a project group", () => {
  it("sends the group, no project and no attached projects", async () => {
    const chat = await useChatStore
      .getState()
      .startChat(undefined, "hello", undefined, undefined, undefined, undefined, { daemonId: "d1" }, { projectGroupId: "g-platform" });
    expect(requests).toHaveLength(1);
    expect(requests[0].projectGroupId).toBe("g-platform");
    expect(requests[0].projectId ?? "").toBe("");
    expect(requests[0].worktreeId ?? "").toBe("");
    expect(requests[0].daemonId).toBe("d1");
    expect(requests[0].attachedProjectIds).toEqual([]);
    // The chat is homed under the project the server chose.
    expect(chat.projectId).toBe("p1");
  });

  it("names the primary when the caller picked one", async () => {
    await useChatStore
      .getState()
      .startChat(undefined, "hello", undefined, undefined, undefined, undefined, undefined, { projectGroupId: "g-platform", projectId: "p2" });
    expect(requests[0].projectGroupId).toBe("g-platform");
    expect(requests[0].projectId).toBe("p2");
  });

  it("a start on one project sends no group and no attached projects", async () => {
    await useChatStore.getState().startChat("wt-1", "hello again");
    expect(requests[0].projectId).toBe("p1");
    expect(requests[0].projectGroupId).toBeUndefined();
    expect(requests[0].attachedProjectIds).toEqual([]);
  });

  it("a retry on another group is a different start", async () => {
    await useChatStore.getState().startChat(undefined, "same", undefined, undefined, undefined, undefined, undefined, { projectGroupId: "g-a" });
    await useChatStore.getState().startChat(undefined, "same", undefined, undefined, undefined, undefined, undefined, { projectGroupId: "g-b" });
    expect(requests[0].clientMessageId).not.toBe(requests[1].clientMessageId);
  });
});
