/**
 * A chat member's message to someone else's chat (chatStore.sendAsMember;
 * control-plane docs/design/chat-collaboration.md §5.2, §6.3).
 *
 *   - The request carries the text, the client id and the target thread,
 *     nothing else: no attachments, workflow, mode, parameters or presets,
 *     which the server refuses from a member.
 *   - The server stores a member's message under an id it derives from the
 *     member and the client id, so the echo never carries the client's id.
 *     The pending bubble is reconciled on the response's message_id, and the
 *     message is one bubble on screen whichever arrives first.
 *   - A refusal leaves nothing on screen (the composer keeps the text).
 *
 * Real store actions and message cache; only the RPC is faked.
 */

import { act } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ContentBlockType, MessageRole, StreamingState, WorkflowState } from "../../gen/reliant/v1/chat_pb";
import type { ChatUpdate } from "../../types/streaming";

const CHAT = "chat-member-send";
const THREAD = "thread-main";
const TEXT = "please also update the docs";
const DERIVED = "5d0c8a7e-derived-by-the-server";

const { sendMessageMock } = vi.hoisted(() => ({ sendMessageMock: vi.fn() }));

import { useChatStore } from "../chatStore";
import { clearAllMessagesCache, messageKeys, type MessageListResult } from "../../hooks/message-queries";
import { chatKeys } from "../../hooks/chat-queries";
import { queryClient } from "../../lib/query-client";
import { initEventBus } from "../../lib/events";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { emptyChatPullReads } from "@/test/chatPullReads";

beforeEach(() =>
  setTransport(
    mockTransport({
      ...emptyChatPullReads(),
      "ChatService.SendMessage": (req: unknown) => sendMessageMock(req),
    }),
  ),
);
afterEach(() => setTransport(null));

function transcript(): { id: string; authorUserId?: string }[] {
  return (queryClient.getQueryData<MessageListResult>(messageKeys.list(CHAT))?.messages ?? [])
    .filter((m) => m.role === MessageRole.USER)
    .map((m) => ({ id: m.id, authorUserId: m.authorUserId }));
}

function echo(id: string): ChatUpdate {
  return {
    update_type: "message",
    message: {
      id,
      chatId: CHAT,
      role: MessageRole.USER,
      contentBlocks: [{ id: "b0", type: ContentBlockType.TEXT, index: 0, content: TEXT }],
      createdAt: "2026-01-01T00:00:02.000Z",
      updatedAt: "2026-01-01T00:00:02.000Z",
      streamingState: StreamingState.COMPLETE,
      seq: 5n,
      thread: THREAD,
      sequenceNumber: 0n,
      attachments: [],
      authorUserId: "user-dana",
      authorName: "Dana",
    },
  } as unknown as ChatUpdate;
}

const answer = (queued = false) => ({ chatId: CHAT, workflowId: THREAD, runId: "r", messageId: DERIVED, queued });

beforeEach(() => {
  initEventBus();
  sendMessageMock.mockReset();
  clearAllMessagesCache();
  queryClient.setQueryData<MessageListResult>(messageKeys.list(CHAT), { messages: [], total: 0, hasMore: false, oldestSeq: 0 });
  queryClient.setQueryData(chatKeys.detail(CHAT), {
    id: CHAT,
    workflowId: THREAD,
    workflowState: WorkflowState.STOPPED,
    viewerAccess: true,
  });
});

describe("chatStore.sendAsMember", () => {
  it("sends the text, the client id and the thread, and nothing else", async () => {
    sendMessageMock.mockResolvedValueOnce(answer());
    await act(async () => {
      await useChatStore.getState().sendAsMember(CHAT, TEXT, { targetThread: "thread-side", clientMessageId: "c-1" });
    });
    const req = sendMessageMock.mock.calls[0][0];
    expect(req.chatId).toBe(CHAT);
    expect(req.clientMessageId).toBe("c-1");
    expect(req.targetThread).toBe("thread-side");
    expect(req.messages).toHaveLength(1);
    expect(req.messages[0]).toMatchObject({ role: MessageRole.USER, content: TEXT });
    expect(req.attachments ?? []).toEqual([]);
    expect(req.workflow ?? "").toBe("");
    expect(req.mode ?? "").toBe("");
    expect(req.temperature).toBeUndefined();
    expect(req.maxTokens).toBeUndefined();
    expect(Object.keys(req.workflowParams ?? {})).toEqual([]);
    expect(Object.keys(req.selectedPresets ?? {})).toEqual([]);
  });

  it("shows one bubble when the echo, under the server's own id, arrives after the answer", async () => {
    sendMessageMock.mockResolvedValueOnce(answer());
    await act(async () => {
      await useChatStore.getState().sendAsMember(CHAT, TEXT, { clientMessageId: "c-2", authorUserId: "user-dana" });
    });
    // Pending, and already the member's.
    expect(transcript()).toEqual([{ id: "optimistic-user-c-2", authorUserId: "user-dana" }]);

    act(() => useChatStore.getState().processChatStreamUpdates(CHAT, [echo(DERIVED)], false));
    expect(transcript()).toEqual([{ id: DERIVED, authorUserId: "user-dana" }]);
  });

  it("shows one bubble when the echo arrives before the answer", async () => {
    let resolve!: (value: ReturnType<typeof answer>) => void;
    sendMessageMock.mockReturnValueOnce(new Promise((r) => (resolve = r)));
    let sent!: Promise<unknown>;
    act(() => {
      sent = useChatStore.getState().sendAsMember(CHAT, TEXT, { clientMessageId: "c-3" });
    });
    await act(async () => {
      await Promise.resolve();
    });
    act(() => useChatStore.getState().processChatStreamUpdates(CHAT, [echo(DERIVED)], false));
    await act(async () => {
      resolve(answer());
      await sent;
    });
    expect(transcript().map((m) => m.id)).toEqual([DERIVED]);
  });

  it("keeps a queued message pending in the transcript until the drain saves it", async () => {
    sendMessageMock.mockResolvedValueOnce(answer(true));
    await act(async () => {
      await useChatStore.getState().sendAsMember(CHAT, TEXT, { clientMessageId: "c-4" });
    });
    expect(transcript().map((m) => m.id)).toEqual(["optimistic-user-c-4"]);

    act(() => useChatStore.getState().processChatStreamUpdates(CHAT, [echo(DERIVED)], false));
    expect(transcript().map((m) => m.id)).toEqual([DERIVED]);
  });

  it("leaves nothing on screen when the server refuses", async () => {
    sendMessageMock.mockRejectedValueOnce(
      new ConnectError("this chat runs on Alex's own AI account", Code.FailedPrecondition, new Headers({ "x-forge-error-reason": "chat_personally_funded" })),
    );
    await act(async () => {
      await expect(useChatStore.getState().sendAsMember(CHAT, TEXT, { clientMessageId: "c-5" })).rejects.toThrow();
    });
    expect(transcript()).toEqual([]);
  });
});
