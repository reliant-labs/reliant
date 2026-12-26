import { create } from "@bufbuild/protobuf";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ChatActivity, ChatSchema } from "../../gen/reliant/v1/chat_pb";
import { EntityType, UserUpdateType } from "../../gen/reliant/v1/streaming_pb";
import type { UserUpdate } from "../../types/streaming";

// A member at reply or manage follows someone else's run through its chat
// stream (handlers/streaming member_activity.go): the frame moves that chat's
// activity and nothing of the reader's own (lists, Inbox, notifications); a
// stream that drops forgets it until the reopened one says it again.

vi.mock("../../api/streaming-grpc", () => ({
  UserStreamingService: vi.fn().mockImplementation(() => ({ isConnected: () => false, disconnect: vi.fn() })),
}));
vi.mock("../../lib/notifications", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../lib/notifications")>()),
  showWorkflowCompletionNotification: vi.fn(),
  showApprovalRequiredNotification: vi.fn(),
  getNotificationPermission: () => "denied" as const,
}));

import { chatKeys, seedChatDetail } from "../../hooks/chat-queries";
import { inboxServiceKeys } from "../../hooks/inbox-service-hooks_gen";
import { queryClient } from "../../lib/query-client";
import { useActivityStore } from "../activityStore";
import { resetStreamInvalidation, splitMemberActivity, useGlobalUpdatesStore } from "../globalUpdatesStore";

const THEIRS = "chat-theirs";
const MINE = "chat-mine";

/** A member's activity frame, as the server builds it: no id, user, sequence or project. */
function memberFrame(chatId: string, activity: ChatActivity, type = UserUpdateType.CHAT_ACTIVITY_CHANGED): UserUpdate {
  return {
    id: "", user_id: "", sequence_number: 0, chat_id: chatId, update_type: type, entity_type: EntityType.CHAT, entity_id: chatId,
    data: { chat_id: chatId, activity, working_threads: 1 }, created_at: "",
  } as UserUpdate;
}

beforeEach(() => {
  queryClient.clear();
  seedChatDetail(create(ChatSchema, { id: THEIRS, userId: "owner", viewerAccess: true }));
  seedChatDetail(create(ChatSchema, { id: MINE, userId: "me" }));
  queryClient.setQueryData(inboxServiceKeys.listInbox({}), { items: [] });
  useActivityStore.getState().removeActivity(THEIRS);
});

afterEach(() => {
  resetStreamInvalidation();
  queryClient.clear();
});

describe("globalUpdatesStore: a member following someone else's run", () => {
  it("moves that chat's activity, and only that", () => {
    useGlobalUpdatesStore.getState().handleChatStreamUserUpdates([memberFrame(THEIRS, ChatActivity.WAITING_FOR_USAGE_LIMIT)]);
    expect(useActivityStore.getState().activities.get(THEIRS)).toBe(ChatActivity.WAITING_FOR_USAGE_LIMIT);
    // Entering the wait re-reads the chat, which carries its reason code.
    expect(queryClient.getQueryState(chatKeys.detail(THEIRS))?.isInvalidated).toBe(true);
    // The reader's own Inbox is not theirs to move.
    expect(queryClient.getQueryState(inboxServiceKeys.listInbox({}))?.isInvalidated).toBe(false);
  });

  it("applies frames in the order they arrive, with no sequence of the owner's", () => {
    const store = useGlobalUpdatesStore.getState();
    store.handleChatStreamUserUpdates([memberFrame(THEIRS, ChatActivity.RUNNING)]);
    store.handleChatStreamUserUpdates([memberFrame(THEIRS, ChatActivity.WAITING_FOR_USAGE_LIMIT)]);
    store.handleChatStreamUserUpdates([memberFrame(THEIRS, ChatActivity.IDLE)]);
    expect(useActivityStore.getState().activities.get(THEIRS)).toBe(ChatActivity.IDLE);
  });

  it("drops anything else about someone else's chat, and keeps the reader's own updates as before", () => {
    const { own, memberActivity } = splitMemberActivity([
      memberFrame(THEIRS, ChatActivity.RUNNING, UserUpdateType.CHAT_STATE_CHANGE),
      memberFrame(THEIRS, ChatActivity.RUNNING),
      memberFrame(MINE, ChatActivity.RUNNING),
    ]);
    expect(memberActivity.map((u) => [u.chat_id, u.update_type])).toEqual([[THEIRS, UserUpdateType.CHAT_ACTIVITY_CHANGED]]);
    expect(own.map((u) => u.chat_id)).toEqual([MINE]);

    useGlobalUpdatesStore.getState().handleChatStreamUserUpdates([memberFrame(MINE, ChatActivity.RUNNING)]);
    expect(queryClient.getQueryState(inboxServiceKeys.listInbox({}))?.isInvalidated).toBe(true);
  });

  it("forgets the activity when the stream drops (access lowered or removed), until the reopened stream says it", () => {
    useGlobalUpdatesStore.getState().handleChatStreamUserUpdates([memberFrame(THEIRS, ChatActivity.WAITING_FOR_USAGE_LIMIT)]);
    useGlobalUpdatesStore.setState({ subscribedChatId: THEIRS });
    useGlobalUpdatesStore.getState().handleChatStreamStatusChange(THEIRS, "error");
    expect(useActivityStore.getState().activities.has(THEIRS)).toBe(false);
  });
});
