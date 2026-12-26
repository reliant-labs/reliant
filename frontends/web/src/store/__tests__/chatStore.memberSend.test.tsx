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
 *   - A message the run queues is a queued row under that derived id; the
 *     drain saves it under a NEW id and names the row in
 *     agent_messages_drained. The bubble stays until that announcement —
 *     through other people's messages, the member's own next send and a
 *     snapshot — and goes with it, whether it comes before or after the answer.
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

function echo(id: string, text = TEXT, author = "user-dana", seq = 5n): ChatUpdate {
  return {
    update_type: "message",
    message: {
      id,
      chatId: CHAT,
      role: MessageRole.USER,
      contentBlocks: [{ id: `${id}-b0`, type: ContentBlockType.TEXT, index: 0, content: text }],
      createdAt: "2026-01-01T00:00:02.000Z",
      updatedAt: "2026-01-01T00:00:02.000Z",
      streamingState: StreamingState.COMPLETE,
      seq,
      thread: THREAD,
      sequenceNumber: 0n,
      attachments: [],
      authorUserId: author,
      authorName: author === "user-dana" ? "Dana" : "Alex",
    },
  } as unknown as ChatUpdate;
}

const drained = (...rowIds: string[]): ChatUpdate =>
  ({ update_type: "agent_messages_drained", thread: THREAD, message_ids: rowIds }) as unknown as ChatUpdate;

const answer = (queued = false, messageId = DERIVED) => ({ chatId: CHAT, workflowId: THREAD, runId: "r", messageId, queued });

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
    expect(transcript()).toEqual([{ id: `optimistic-member-${DERIVED}`, authorUserId: "user-dana" }]);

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

  it("keeps a queued message pending in the transcript until the drain delivers it", async () => {
    sendMessageMock.mockResolvedValueOnce(answer(true));
    await act(async () => {
      await useChatStore.getState().sendAsMember(CHAT, TEXT, { clientMessageId: "c-4", authorUserId: "user-dana" });
    });
    expect(transcript().map((m) => m.id)).toEqual([`optimistic-member-${DERIVED}`]);

    // The drain saves it under a new id, and names the queued row.
    act(() => useChatStore.getState().processChatStreamUpdates(CHAT, [echo("saved-uuid-1"), drained(DERIVED)], false));
    expect(transcript().map((m) => m.id)).toEqual(["saved-uuid-1"]);
  });

  it("keeps the first of two queued messages pending when another person's message, and its own next one, arrive", async () => {
    sendMessageMock.mockResolvedValueOnce(answer(true, "row-1")).mockResolvedValueOnce(answer(true, "row-2"));
    await act(async () => {
      await useChatStore.getState().sendAsMember(CHAT, "first", { clientMessageId: "c-6", authorUserId: "user-dana" });
      await useChatStore.getState().sendAsMember(CHAT, "second", { clientMessageId: "c-7", authorUserId: "user-dana" });
    });
    act(() => useChatStore.getState().processChatStreamUpdates(CHAT, [echo("m-alex", "meanwhile", "user-alex", 4n)], false));
    expect(transcript().map((m) => m.id)).toEqual(["m-alex", "optimistic-member-row-1", "optimistic-member-row-2"]);

    // The first is delivered; the second is still queued.
    act(() => useChatStore.getState().processChatStreamUpdates(CHAT, [echo("saved-1", "first"), drained("row-1")], false));
    expect(transcript().map((m) => m.id).sort()).toEqual(["m-alex", "optimistic-member-row-2", "saved-1"]);
  });

  it("keeps a queued message pending through a snapshot taken before the drain", async () => {
    queryClient.setQueryData<MessageListResult>(messageKeys.list(CHAT), {
      messages: [],
      total: 0,
      hasMore: false,
      oldestSeq: 0,
    });
    sendMessageMock.mockResolvedValueOnce(answer(true, "row-8"));
    await act(async () => {
      await useChatStore.getState().sendAsMember(CHAT, TEXT, { clientMessageId: "c-8", authorUserId: "user-dana" });
    });
    act(() => useChatStore.getState().processChatStreamUpdates(CHAT, [echo("m-alex", "meanwhile", "user-alex", 4n)], true));
    expect(transcript().map((m) => m.id)).toEqual(["m-alex", "optimistic-member-row-8"]);

    act(() => useChatStore.getState().processChatStreamUpdates(CHAT, [echo("saved-uuid-2"), drained("row-8")], false));
    expect(transcript().map((m) => m.id)).toEqual(["m-alex", "saved-uuid-2"]);
  });

  it("keeps a queued short message pending when another message with the same words arrives", async () => {
    sendMessageMock.mockResolvedValueOnce(answer(true, "row-10"));
    await act(async () => {
      await useChatStore.getState().sendAsMember(CHAT, "ok", { clientMessageId: "c-10", authorUserId: "user-dana" });
    });
    // The member's own earlier "ok" (another device, or history this client
    // never loaded), by snapshot and live: neither is this send.
    act(() => useChatStore.getState().processChatStreamUpdates(CHAT, [echo("m-older-ok", "ok", "user-dana", 3n)], true));
    act(() => useChatStore.getState().processChatStreamUpdates(CHAT, [echo("m-other-ok", "ok", "user-dana", 4n)], false));
    expect(transcript().map((m) => m.id)).toEqual(["m-older-ok", "m-other-ok", "optimistic-member-row-10"]);
  });

  it("drops a queued message's bubble when the drain beats the answer", async () => {
    let resolve!: (value: ReturnType<typeof answer>) => void;
    sendMessageMock.mockReturnValueOnce(new Promise((r) => (resolve = r)));
    let sent!: Promise<unknown>;
    act(() => {
      sent = useChatStore.getState().sendAsMember(CHAT, TEXT, { clientMessageId: "c-9", authorUserId: "user-dana" });
    });
    await act(async () => {
      await Promise.resolve();
    });
    act(() => useChatStore.getState().processChatStreamUpdates(CHAT, [echo("saved-uuid-3"), drained("row-9")], false));
    await act(async () => {
      resolve(answer(true, "row-9"));
      await sent;
    });
    expect(transcript().map((m) => m.id)).toEqual(["saved-uuid-3"]);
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
