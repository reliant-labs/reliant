import { create as createMessage } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { beforeEach, expect, it, jest } from "@jest/globals";
import type { ChatState } from "@reliantlabs/sdk/client";

import {
  ContentBlockType,
  MessageRole,
  MessageSchema,
  ToolBodyMode,
} from "../src/gen/reliant/v1/chat_pb";
import { createAgentThreadHistory } from "../src/lib/agent-thread-history";

const mockList = jest.fn<(request: any, options: { signal: AbortSignal }) => Promise<unknown>>();
jest.mock("../src/lib/chats", () => ({
  chats: {
    listMessages: (request: unknown, options: { signal: AbortSignal }) =>
      mockList(request, options),
  },
}));

const message = (seq: number, text = `${seq}`, thread = "agent") =>
  createMessage(MessageSchema, {
    id: `${thread}-${seq}`,
    chatId: "chat",
    thread,
    seq: BigInt(seq),
    role: MessageRole.ASSISTANT,
    createdAt: new Date(seq * 1000).toISOString(),
    contentBlocks: [{ type: ContentBlockType.TEXT, content: text }],
  });
const page = (messages: ReturnType<typeof message>[], hasMore = false) => ({
  messages,
  hasMore,
  oldestSeq: messages[0]?.seq ?? 0n,
});
const flush = () => new Promise((resolve) => setTimeout(resolve, 0));

let chat: ChatState;
const listeners = new Set<() => void>();
const session = {
  chatId: "chat",
  getState: () => chat,
  subscribe(listener: () => void) {
    listeners.add(listener);
    return () => listeners.delete(listener);
  },
} as unknown as Parameters<typeof createAgentThreadHistory>[0];
function stream(partial: Partial<ChatState>) {
  chat = { ...chat, ...partial };
  for (const listener of [...listeners]) listener();
}
const add = (...messages: ReturnType<typeof message>[]) =>
  stream({ messages: [...chat.messages, ...messages] as ChatState["messages"] });
const open = () => {
  const history = createAgentThreadHistory(session, "agent");
  return { history, stop: history.start() };
};
const ids = (history: ReturnType<typeof createAgentThreadHistory>) =>
  history.getState().messages.map(({ id }) => id);

beforeEach(() => {
  mockList.mockReset();
  listeners.clear();
  chat = { chatId: "chat", messages: [], syncPending: false } as unknown as ChatState;
});

it("reads only this thread, and only once it is opened", async () => {
  mockList.mockResolvedValue(page([message(1)]));
  const history = createAgentThreadHistory(session, "agent");
  expect(mockList).not.toHaveBeenCalled();
  history.start();
  expect(history.getState().status).toBe("loading");
  await flush();
  expect(mockList.mock.calls.map(([request]) => request)).toEqual([
    { chatId: "chat", threadId: "agent", toolBodies: ToolBodyMode.STUB, recent: 60 },
  ]);
  expect(history.getState().status).toBe("ready");
  expect(ids(history)).toEqual(["agent-1"]);
});

it("joins live messages by id, and never another thread's or chat's", async () => {
  mockList.mockResolvedValue(page([message(1), message(2, "draft")]));
  const { history } = open();
  await flush();
  const foreign = message(5);
  foreign.chatId = "other";
  add(message(2, "final"), message(3), message(4, "main", "chat"), foreign);
  expect(ids(history)).toEqual(["agent-1", "agent-2", "agent-3"]);
  expect(history.getState().messages[1].contentBlocks[0].content).toBe("final");
});

it("keeps what the stream brought while the first read was on its way", async () => {
  let answer!: (value: unknown) => void;
  mockList.mockReturnValue(new Promise((resolve) => (answer = resolve)));
  const { history } = open();
  add(message(3));
  answer(page([message(1), message(2)]));
  await flush();
  expect(ids(history)).toEqual(["agent-1", "agent-2", "agent-3"]);
});

it("pages back from the oldest it holds, one page at a time", async () => {
  mockList.mockResolvedValueOnce(page([message(10)], true));
  const { history } = open();
  await flush();
  mockList.mockResolvedValueOnce(page([message(5), message(6)], false));
  history.loadOlder();
  history.loadOlder();
  expect(history.getState().loadingOlder).toBe(true);
  await flush();
  expect(mockList).toHaveBeenCalledTimes(2);
  expect(mockList.mock.calls[1][0]).toMatchObject({ recent: 100, beforeSeq: 10n });
  expect(ids(history)).toEqual(["agent-5", "agent-6", "agent-10"]);
  expect(history.getState()).toMatchObject({ hasMore: false, loadingOlder: false });
  history.loadOlder();
  expect(mockList).toHaveBeenCalledTimes(2);
});

it("keeps what is shown when an older page fails, and can ask again", async () => {
  mockList.mockResolvedValueOnce(page([message(10)], true));
  const { history } = open();
  await flush();
  mockList.mockRejectedValueOnce(new Error("offline"));
  history.loadOlder();
  await flush();
  expect(history.getState()).toMatchObject({ olderFailed: true, hasMore: true, status: "ready" });
  mockList.mockResolvedValueOnce(page([message(9)]));
  history.loadOlder();
  await flush();
  expect(history.getState().olderFailed).toBe(false);
  expect(ids(history)).toEqual(["agent-9", "agent-10"]);
});

it("says the first read failed, and recovers on retry", async () => {
  mockList.mockRejectedValueOnce(new Error("offline"));
  const { history } = open();
  await flush();
  expect(history.getState().status).toBe("failed");
  mockList.mockResolvedValueOnce(page([message(1)]));
  history.retry();
  expect(history.getState().status).toBe("loading");
  await flush();
  expect(history.getState().status).toBe("ready");
});

it.each([Code.NotFound, Code.PermissionDenied])(
  "drops the messages once the server refuses the thread (%s)",
  async (code) => {
    mockList.mockResolvedValueOnce(page([message(1)]));
    const { history } = open();
    await flush();
    mockList.mockRejectedValueOnce(new ConnectError("no", code));
    history.retry();
    await flush();
    expect(history.getState()).toMatchObject({ status: "gone", messages: [] });
  },
);

it("reads again after a reconnect, and says so when that fails", async () => {
  mockList.mockResolvedValueOnce(page([message(1)]));
  const { history } = open();
  await flush();
  mockList.mockRejectedValueOnce(new Error("offline"));
  stream({ syncPending: true });
  stream({ syncPending: false });
  await flush();
  expect(mockList).toHaveBeenCalledTimes(2);
  expect(history.getState()).toMatchObject({ status: "ready", stale: true });
  expect(ids(history)).toEqual(["agent-1"]);
  mockList.mockResolvedValueOnce(page([message(1), message(2)]));
  history.retry();
  await flush();
  expect(history.getState().stale).toBe(false);
  expect(ids(history)).toEqual(["agent-1", "agent-2"]);
});

// Joining the two would read as if nothing had been said between them.
it("starts again from the newest page when more than a page was missed", async () => {
  mockList.mockResolvedValueOnce(page([message(1)]));
  const { history } = open();
  await flush();
  mockList.mockResolvedValueOnce(page([message(100)], true));
  history.retry();
  await flush();
  expect(ids(history)).toEqual(["agent-100"]);
  expect(history.getState().hasMore).toBe(true);
});

it("drops an answer that arrives after the thread is closed", async () => {
  let answer!: (value: unknown) => void;
  mockList.mockReturnValue(new Promise((resolve) => (answer = resolve)));
  const { history, stop } = open();
  stop();
  expect(mockList.mock.calls[0][1].signal.aborted).toBe(true);
  answer(page([message(1)]));
  await flush();
  expect(history.getState().messages).toEqual([]);
  expect(listeners.size).toBe(0);
});
