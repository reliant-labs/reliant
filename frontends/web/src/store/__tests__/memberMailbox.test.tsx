/**
 * A chat member's own unread messages in the transcript (store/memberMailbox.ts;
 * control-plane docs/design/chat-collaboration.md §6.3): pending while queued,
 * "Not delivered" once nothing will read them, and never dropped on a guess.
 *
 * Real store actions and message cache; only the RPCs are faked.
 */

import { act, renderHook, waitFor } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { emptyChatPullReads } from "@/test/chatPullReads";
import { ChatActivity, ContentBlockType, MessageRole, StreamingState, WorkflowState } from "../../gen/reliant/v1/chat_pb";
import { chatKeys } from "../../hooks/chat-queries";
import { useMemberMailbox } from "../../hooks/member-mailbox";
import { clearAllMessagesCache, messageKeys, type MessageListResult } from "../../hooks/message-queries";
import { initEventBus } from "../../lib/events";
import { queryClient } from "../../lib/query-client";
import type { ActiveThreadUpdate, ChatUpdate } from "../../types/streaming";
import { useActivityStore } from "../activityStore";
import { useChatStore } from "../chatStore";
import { useGlobalUpdatesStore } from "../globalUpdatesStore";
import { resetMemberMailbox, routeOfResend, syncMemberMailbox } from "../memberMailbox";
import { triggerRefetch } from "../refetchStore";
import { useThreadActivityStore } from "../threadActivityStore";

const CHAT = "chat-mailbox";
const MAIN = "thread-main";
const SIDE = "thread-side";
const DANA = "user-dana";

const list = vi.fn();
const cancel = vi.fn();
const send = vi.fn();

const row = (id: string, body = id, threadId = MAIN) => ({
  id,
  body,
  createdAt: "2026-01-01T00:00:03.000Z",
  senderKind: 5,
  authorUserId: DANA,
  authorName: "Dana",
  threadId,
});
const queuedId = (id: string) => `optimistic-member-${id}`;
const undeliveredId = (id: string) => `optimistic-undelivered-${id}`;

const transcript = () =>
  (queryClient.getQueryData<MessageListResult>(messageKeys.list(CHAT))?.messages ?? [])
    .filter((m) => m.role === MessageRole.USER)
    .map((m) => m.id);
const answers = (messages: unknown[], undelivered: unknown[] = []) => list.mockReturnValue({ messages, undelivered });
const read = () => act(async () => syncMemberMailbox(CHAT));
const say = (clientMessageId: string, text = "hello") =>
  act(async () => {
    await useChatStore.getState().sendAsMember(CHAT, text, { clientMessageId, authorUserId: DANA });
  });

function echo(id: string, text: string): ChatUpdate {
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
      seq: 5n,
      thread: MAIN,
      sequenceNumber: 0n,
      attachments: [],
      authorUserId: DANA,
    },
  } as unknown as ChatUpdate;
}
const drained = (...rowIds: string[]) => ({ update_type: "agent_messages_drained", thread: MAIN, message_ids: rowIds }) as unknown as ChatUpdate;
const stream = (...updates: ChatUpdate[]) => act(() => useChatStore.getState().processChatStreamUpdates(CHAT, updates, false));
const thread = (id: string, status: string) => ({ update_type: "thread", thread: id, status }) as unknown as ActiveThreadUpdate;

beforeEach(() => {
  initEventBus();
  for (const fake of [list, cancel, send]) fake.mockReset();
  answers([]);
  cancel.mockReturnValue({ success: true });
  resetMemberMailbox();
  clearAllMessagesCache();
  queryClient.setQueryData<MessageListResult>(messageKeys.list(CHAT), { messages: [], total: 0, hasMore: false, oldestSeq: 0 });
  queryClient.setQueryData(chatKeys.detail(CHAT), { id: CHAT, workflowId: MAIN, workflowState: WorkflowState.STOPPED, viewerAccess: true });
  useThreadActivityStore.getState().clearThreads(CHAT);
  useActivityStore.getState().setActivity(CHAT, ChatActivity.IDLE);
  setTransport(
    mockTransport({
      ...emptyChatPullReads(),
      "ChatService.ListQueuedAgentMessages": (req: unknown) => list(req),
      "ChatService.CancelQueuedAgentMessage": (req: unknown) => cancel(req),
      "ChatService.SendMessage": (req: unknown) => send(req),
    }),
  );
});
afterEach(() => setTransport(null));

describe("syncMemberMailbox", () => {
  it("shows the queued and undelivered messages a reload lost, the undelivered first", async () => {
    answers([row("q-1")], [row("u-1"), row("u-2")]);
    await read();
    expect(transcript()).toEqual([undeliveredId("u-1"), undeliveredId("u-2"), queuedId("q-1")]);
    await read();
    expect(transcript()).toHaveLength(3);
  });

  it("drops a queued message whose drain the client missed", async () => {
    send.mockReturnValue({ chatId: CHAT, messageId: "q-1", queued: true });
    await say("c-1");
    expect(transcript()).toEqual([queuedId("q-1")]);
    await read();
    expect(transcript()).toEqual([]);
  });

  it("turns a queued message into an undelivered one, and drops one dismissed elsewhere", async () => {
    answers([row("q-1")]);
    await read();
    answers([], [row("q-1")]);
    await read();
    expect(transcript()).toEqual([undeliveredId("q-1")]);
    answers([]);
    await read();
    expect(transcript()).toEqual([]);
  });

  it.each([
    ["an older server", Code.NotFound],
    ["an outage", Code.Unavailable],
    ["a server error", Code.Internal],
  ])("changes nothing when the read fails: %s", async (_name, code) => {
    answers([row("q-1")], [row("u-1")]);
    await read();
    const before = transcript();
    list.mockImplementation(() => {
      throw new ConnectError("no", code);
    });
    await read();
    expect(transcript()).toEqual(before);
    // And the next good read still applies.
    answers([], [row("u-1")]);
    await read();
    expect(transcript()).toEqual([undeliveredId("u-1")]);
  });

  it("keeps a message saved straight to the transcript until its echo", async () => {
    send.mockReturnValue({ chatId: CHAT, messageId: "saved-1", queued: false });
    await say("c-1");
    await read();
    expect(transcript()).toEqual([queuedId("saved-1")]);
    stream(echo("saved-1", "hello"));
    expect(transcript()).toEqual(["saved-1"]);
  });

  it("discards a read a send overlapped, and reads again", async () => {
    // Asked before the send, answered after it: the answer lacks the message.
    let answer!: (v: unknown) => void;
    list.mockReturnValueOnce(new Promise((r) => (answer = r)));
    let reading!: Promise<void>;
    act(() => {
      reading = syncMemberMailbox(CHAT);
    });
    await waitFor(() => expect(list).toHaveBeenCalledTimes(1));
    send.mockReturnValue({ chatId: CHAT, messageId: "q-1", queued: true });
    await say("c-1");
    answers([row("q-1")]);
    await act(async () => {
      answer({ messages: [], undelivered: [] });
      await reading;
    });
    await waitFor(() => expect(list).toHaveBeenCalledTimes(2));
    expect(transcript()).toEqual([queuedId("q-1")]);
  });

  it("does not bring back a message drained while the read ran", async () => {
    let answer!: (v: unknown) => void;
    list.mockReturnValueOnce(new Promise((r) => (answer = r)));
    let reading!: Promise<void>;
    act(() => {
      reading = syncMemberMailbox(CHAT);
    });
    await waitFor(() => expect(list).toHaveBeenCalledTimes(1));
    stream(echo("saved-1", "hello"), drained("q-1"));
    await act(async () => {
      answer({ messages: [row("q-1")], undelivered: [] });
      await reading;
    });
    expect(transcript()).toEqual(["saved-1"]);
  });
});

describe("sending an undelivered message again", () => {
  const show = async (r = row("u-1", "please look")) => {
    answers([], [r]);
    await read();
  };
  const resend = () => useChatStore.getState().resendUndelivered(CHAT, "u-1");

  it("sends the same words named for the old row, and the one message takes its place", async () => {
    await show();
    send.mockReturnValue({ chatId: CHAT, messageId: "q-2", queued: true });
    answers([row("q-2", "please look")]);
    await act(resend);
    const req = send.mock.calls[0][0];
    expect(req.clientMessageId).toBe("u-1");
    expect(req.messages[0].content).toBe("please look");
    expect(req.targetThread).toBeUndefined();
    await waitFor(() => expect(transcript()).toEqual([queuedId("q-2")]));
  });

  it("keeps the message when the server refuses", async () => {
    await show();
    send.mockImplementation(() => {
      throw new ConnectError("full", Code.ResourceExhausted);
    });
    await act(async () => {
      await expect(resend()).rejects.toThrow();
    });
    expect(transcript()).toEqual([undeliveredId("u-1")]);
  });

  it("goes back to its sub-agent while that runs, and else to the main conversation", async () => {
    await show(row("u-1", "please look", SIDE));
    expect(routeOfResend(CHAT, "u-1", [thread(SIDE, "running")])).toEqual({ thread: SIDE, redirected: false });
    expect(routeOfResend(CHAT, "u-1", [thread(SIDE, "completed")])).toEqual({ redirected: true });
    expect(routeOfResend(CHAT, "u-1", [])).toEqual({ redirected: true });

    useThreadActivityStore.getState().setThreads(CHAT, [thread(SIDE, "running")]);
    send.mockReturnValue({ chatId: CHAT, messageId: "q-2", queued: true });
    answers([row("q-2", "please look", SIDE)]);
    await act(resend);
    expect(send.mock.calls[0][0].targetThread).toBe(SIDE);
  });

  it("never calls the main conversation's own message redirected", async () => {
    await show();
    expect(routeOfResend(CHAT, "u-1", [])).toEqual({ redirected: false });
  });
});

describe("dismissing an undelivered message", () => {
  it("removes it here and on the server", async () => {
    answers([], [row("u-1")]);
    await read();
    answers([]);
    await act(async () => useChatStore.getState().dismissUndelivered(CHAT, "u-1"));
    expect(cancel.mock.calls[0][0]).toMatchObject({ chatId: CHAT, messageId: "u-1" });
    expect(transcript()).toEqual([]);
  });

  it("keeps it when the server refuses and still lists it", async () => {
    answers([], [row("u-1")]);
    await read();
    cancel.mockImplementation(() => {
      throw new ConnectError("no", Code.Unavailable);
    });
    await act(async () => {
      await expect(useChatStore.getState().dismissUndelivered(CHAT, "u-1")).rejects.toThrow();
    });
    expect(transcript()).toEqual([undeliveredId("u-1")]);
  });
});

describe("useMemberMailbox", () => {
  // Past the refetch signal's debounce.
  const settle = () => act(() => new Promise<void>((r) => setTimeout(r, 350)));

  it("reads on open, when the server says the mailbox changed, and when the run stops", async () => {
    useActivityStore.getState().setActivity(CHAT, ChatActivity.RUNNING);
    renderHook(() => useMemberMailbox(CHAT, true));
    await waitFor(() => expect(list).toHaveBeenCalledTimes(1));
    act(() => triggerRefetch("agent_mailbox", "another-chat"));
    await settle();
    expect(list).toHaveBeenCalledTimes(1);
    act(() => triggerRefetch("agent_mailbox", CHAT));
    await waitFor(() => expect(list).toHaveBeenCalledTimes(2));
    act(() => useActivityStore.getState().setActivity(CHAT, ChatActivity.IDLE));
    await waitFor(() => expect(list).toHaveBeenCalledTimes(3));
  });

  it("reads once when the chat opens, and again when its stream reconnects", async () => {
    const stream = (chatConnectionStatus: "connecting" | "connected" | "disconnected") =>
      act(() => useGlobalUpdatesStore.setState({ subscribedChatId: CHAT, chatConnectionStatus }));
    const syncing = (on: boolean) => act(() => useChatStore.getState().setChatSyncPending(on ? CHAT : null));
    onTestFinished(() => {
      useGlobalUpdatesStore.setState({ subscribedChatId: null, chatConnectionStatus: "disconnected" });
      useChatStore.getState().setChatSyncPending(null);
    });
    stream("connecting");
    syncing(true);
    renderHook(() => useMemberMailbox(CHAT, true));
    stream("connected");
    await settle();
    expect(list).not.toHaveBeenCalled();
    syncing(false);
    await waitFor(() => expect(list).toHaveBeenCalledTimes(1));

    // A reconnect of a chat already in step is not a sync to wait for.
    stream("disconnected");
    await settle();
    expect(list).toHaveBeenCalledTimes(1);
    stream("connected");
    await waitFor(() => expect(list).toHaveBeenCalledTimes(2));
  });

  it("reads nothing for the owner or someone who may only look", async () => {
    const { rerender } = renderHook(({ on }) => useMemberMailbox(CHAT, on), { initialProps: { on: false } });
    act(() => triggerRefetch("agent_mailbox", CHAT));
    await settle();
    expect(list).not.toHaveBeenCalled();
    rerender({ on: true });
    await waitFor(() => expect(list).toHaveBeenCalledTimes(1));
  });
});
