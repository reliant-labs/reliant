/**
 * A shared chat whose project the reader can't read names no project
 * (Chat.project_id is empty; so are app_name and project_group_id). Opening
 * it, following its run, and losing it all work by the chat id alone.
 */
import { create } from "@bufbuild/protobuf";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ChatActivity, ChatSchema } from "../../gen/reliant/v1/chat_pb";
import { EntityType, OrgUpdateSchema, OrgUpdateType, UserUpdateType } from "../../gen/reliant/v1/streaming_pb";
import type { UserUpdate } from "../../types/streaming";

vi.mock("../../api/streaming-grpc", () => ({
  UserStreamingService: vi.fn().mockImplementation(() => ({ isConnected: () => false, disconnect: vi.fn() })),
}));
vi.mock("../../lib/toast-manager", () => ({
  toast: { info: vi.fn(), error: vi.fn(), success: vi.fn(), warning: vi.fn() },
}));

import { chatKeys, getChatFromCache } from "../../hooks/chat-queries";
import { convertProtoChat } from "../../hooks/chat-model";
import { applyOrgUpdates } from "../../hooks/sharing-queries";
import { queryClient } from "../../lib/query-client";
import { toast } from "../../lib/toast-manager";
import { useActivityStore } from "../activityStore";
import { useChatStore } from "../chatStore";
import { resetStreamInvalidation, useGlobalUpdatesStore } from "../globalUpdatesStore";
import { openSharedChat } from "../openChat";

const theirs = convertProtoChat(
  create(ChatSchema, { id: "chat-theirs", userId: "owner", title: "Theirs", viewerAccess: true, followsProject: true }),
);
const selectChat = vi.fn();
const realSelectChat = useChatStore.getState().selectChat;

beforeEach(() => {
  vi.clearAllMocks();
  queryClient.clear();
  useChatStore.setState({ selectChat, activeChatId: null });
  useActivityStore.getState().removeActivity(theirs.id);
});

afterEach(() => {
  resetStreamInvalidation();
  queryClient.clear();
  useChatStore.setState({ selectChat: realSelectChat, activeChatId: null });
});

describe("a shared chat with no project", () => {
  it("opens, and streams by its id", () => {
    expect(theirs.projectId).toBe("");
    openSharedChat(theirs);
    expect(selectChat).toHaveBeenCalledWith(theirs, { deferPersist: true, retryRefused: true });
    expect(getChatFromCache(theirs.id)).toEqual(theirs);
  });

  it("follows its run's activity", () => {
    openSharedChat(theirs);
    useGlobalUpdatesStore.getState().handleChatStreamUserUpdates([
      {
        id: "", user_id: "", sequence_number: 0, chat_id: theirs.id, entity_id: theirs.id,
        update_type: UserUpdateType.CHAT_ACTIVITY_CHANGED, entity_type: EntityType.CHAT,
        data: { chat_id: theirs.id, activity: ChatActivity.RUNNING, working_threads: 1 }, created_at: "",
      } as UserUpdate,
    ]);
    expect(useActivityStore.getState().activities.get(theirs.id)).toBe(ChatActivity.RUNNING);
  });

  it("closes when the org's feed says it is no longer shared", () => {
    openSharedChat(theirs);
    useChatStore.setState({ activeChatId: theirs.id });
    applyOrgUpdates(queryClient, [
      create(OrgUpdateSchema, { resourceKind: "chat", resourceId: theirs.id, type: OrgUpdateType.UNSHARED }),
    ]);
    expect(useChatStore.getState().activeChatId).toBeNull();
    expect(toast.info).toHaveBeenCalledWith("This chat is no longer shared with you.");
    expect(queryClient.getQueryData(chatKeys.detail(theirs.id))).toBeUndefined();
  });
});
