import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { UserUpdateType, EntityType } from "../../gen/reliant/v1/streaming_pb";
import type { UserUpdate } from "../../types/streaming";

// The Runs list shows chats the sidebar never lists (automation and
// agent-started runs), so the per-chat cache patches the sidebar relies on
// never reach it. The user-update stream has to mark the runs cache stale.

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

import { queryClient } from "../../lib/query-client";
import { runServiceKeys } from "../../hooks/run-service-hooks_gen";
import { resetStreamInvalidation, useGlobalUpdatesStore } from "../globalUpdatesStore";

function buildUpdate(update_type: UserUpdateType, data: Record<string, unknown>): UserUpdate {
  return {
    id: `u-${update_type}`,
    user_id: "user-1",
    sequence_number: 1,
    chat_id: "c-automation",
    project_id: "p1",
    update_type,
    entity_type: EntityType.CHAT,
    entity_id: "c-automation",
    data,
    created_at: new Date().toISOString(),
  };
}

// One key per kind of run read: a filtered Runs page, the children strip's
// page, and the Library's last-run column. The stream invalidates
// runServiceKeys.all, which is a prefix of each.
const listKey = runServiceKeys.listRunsInfinite({ launchKind: ["schedule"] });
const childrenKey = runServiceKeys.listRuns({ parentChatId: "c-parent", limit: 6 });
const lastRunKey = runServiceKeys.lastRunPerWorkflow({ projectId: "p1" });
const runKeys = [listKey, childrenKey, lastRunKey];

beforeEach(() => {
  queryClient.clear();
  queryClient.setQueryData(listKey, { pages: [], pageParams: [] });
  queryClient.setQueryData(childrenKey, { runs: [{ id: "wf-automation", sessionId: "c-automation" }] });
  queryClient.setQueryData(lastRunKey, { runs: [] });
});

afterEach(() => {
  resetStreamInvalidation();
  queryClient.clear();
});

describe("globalUpdatesStore → Runs list", () => {
  it.each([
    [UserUpdateType.CHAT_STATE_CHANGE, { state: 1, previous_state: 1, reason: "workflow_completed" }],
    [UserUpdateType.CHAT_ACTIVITY_CHANGED, { chat_id: "c-automation", activity: 1 }],
    [UserUpdateType.CHAT_CREATED, { chat_id: "c-automation", title: "Nightly" }],
  ] as const)("update %s marks every run read stale", (type, data) => {
    for (const key of runKeys) expect(queryClient.getQueryState(key)?.isInvalidated).toBe(false);
    useGlobalUpdatesStore.getState().handleUpdate([buildUpdate(type, data)]);
    for (const key of runKeys) expect(queryClient.getQueryState(key)?.isInvalidated).toBe(true);
  });

  describe("another chat's child runs", () => {
    const childrenStale = () => queryClient.getQueryState(childrenKey)?.isInvalidated;
    const send = (type: UserUpdateType, data: Record<string, unknown>) =>
      useGlobalUpdatesStore.getState().handleUpdate([buildUpdate(type, data)]);

    beforeEach(() => {
      queryClient.setQueryData(childrenKey, { runs: [{ id: "wf-other", sessionId: "c-other" }] });
    });

    it("are left alone by the activity of a chat they do not list, unlike the other run reads", () => {
      send(UserUpdateType.CHAT_ACTIVITY_CHANGED, { activity: 1 });
      expect(childrenStale()).toBe(false);
      expect(queryClient.getQueryState(listKey)?.isInvalidated).toBe(true);
      expect(queryClient.getQueryState(lastRunKey)?.isInvalidated).toBe(true);
    });

    it("are left alone when a chat they do not list is archived, and read when one comes back", () => {
      send(UserUpdateType.CHAT_STATE_CHANGE, { state: 3, previous_state: 2, reason: "x" });
      expect(childrenStale()).toBe(false);
      send(UserUpdateType.CHAT_STATE_CHANGE, { state: 2, previous_state: 3, reason: "x" });
      expect(childrenStale()).toBe(true);
    });

    it("are read when any chat is created: it may be a child", () => {
      send(UserUpdateType.CHAT_CREATED, { title: "Nightly" });
      expect(childrenStale()).toBe(true);
    });

    it("are read for a new title of a run they list, and of no other", () => {
      send(UserUpdateType.CHAT_TITLE_CHANGED, { title: "Named" });
      expect(childrenStale()).toBe(false);
      queryClient.setQueryData(childrenKey, { runs: [{ id: "wf-automation", sessionId: "c-automation" }] });
      send(UserUpdateType.CHAT_TITLE_CHANGED, { title: "Named" });
      expect(childrenStale()).toBe(true);
      expect(queryClient.getQueryState(listKey)?.isInvalidated).toBe(false);
    });

    it("are read while nothing is loaded yet", () => {
      const loading = runServiceKeys.listRuns({ parentChatId: "c-new", limit: 6 });
      queryClient.getQueryCache().build(queryClient, { queryKey: loading });
      send(UserUpdateType.CHAT_ACTIVITY_CHANGED, { activity: 1 });
      expect(queryClient.getQueryState(loading)?.isInvalidated).toBe(true);
    });

    it("in the paged Runs list are read as before", () => {
      const paged = runServiceKeys.listRunsInfinite({ parentChatId: "c-parent" });
      queryClient.setQueryData(paged, { pages: [{ runs: [] }], pageParams: [""] });
      send(UserUpdateType.CHAT_ACTIVITY_CHANGED, { activity: 1 });
      expect(queryClient.getQueryState(paged)?.isInvalidated).toBe(true);
    });
  });

  it("a title change does not refetch the runs list", () => {
    useGlobalUpdatesStore
      .getState()
      .handleUpdate([buildUpdate(UserUpdateType.CHAT_TITLE_CHANGED, { title: "x" })]);
    expect(queryClient.getQueryState(listKey)?.isInvalidated).toBe(false);
  });
});
