import { beforeEach, expect, jest, test } from "@jest/globals";
import { create } from "@bufbuild/protobuf";
import {
  ChatAccessLevel,
  ChatActivity,
  ChatSchema,
  WorkflowState,
  WorkflowStopReason,
} from "../src/gen/reliant/v1/chat_pb";
import { ResourceVisibility } from "../src/gen/reliant/v1/common_pb";
import { readRunDetail } from "../src/lib/run-detail";
import { chats } from "../src/lib/chats";
import { setSessionToken } from "../src/lib/auth/session-token";

jest.mock("../src/lib/chats", () => ({ chats: { getChat: jest.fn() } }));

const getChat = jest.mocked(chats.getChat);
const chat = () => create(ChatSchema, { id: "chat", orgId: "org", title: "Run" });
const signal = () => new AbortController().signal;
beforeEach(() => {
  getChat.mockReset();
});

test("reads only by chat ID and preserves server-shaped shared status", async () => {
  const shared = create(ChatSchema, {
    id: "chat",
    orgId: "org",
    title: "Shared",
    userId: "owner",
    viewerAccess: true,
    accessLevel: ChatAccessLevel.REPLY,
    visibility: ResourceVisibility.ORG,
    workflowState: WorkflowState.ACTIVE,
    workflowStopReason: WorkflowStopReason.UNSPECIFIED,
    activity: ChatActivity.RUNNING,
    workingThreads: 2,
    sharedAt: "today",
    workflowId: "execution-not-route-id",
  });
  getChat.mockResolvedValue({ chat: shared } as never);
  const abort = signal();
  expect(await readRunDetail("chat", "org", abort)).toEqual({
    id: "chat",
    orgId: "org",
    title: "Shared",
    userId: "owner",
    workflowName: undefined,
    workflowState: shared.workflowState,
    workflowStopReason: shared.workflowStopReason,
    activity: shared.activity,
    workingThreads: 2,
    visibility: shared.visibility,
    viewerAccess: true,
    accessLevel: shared.accessLevel,
    sharedAt: "today",
  });
  expect(getChat).toHaveBeenCalledWith({ chatId: "chat" }, { signal: abort });
});

test.each([
  ["different chat", { id: "other", orgId: "org" }],
  ["different org", { id: "chat", orgId: "other" }],
  ["legacy unscoped chat", { id: "chat" }],
])("rejects %s", async (_name, fields) => {
  getChat.mockResolvedValue({ chat: create(ChatSchema, fields) } as never);
  expect(await readRunDetail("chat", "org", signal())).toBeUndefined();
});

test("does not issue a read without a verified active org", async () => {
  expect(await readRunDetail("chat", undefined, signal())).toBeUndefined();
  expect(getChat).not.toHaveBeenCalled();
});

test("propagates server denial without projecting a chat", async () => {
  const denial = new Error("permission denied");
  getChat.mockRejectedValue(denial);
  await expect(readRunDetail("chat", "org", signal())).rejects.toBe(denial);
});

test("discards a result after cancellation, including transports that ignore abort", async () => {
  const controller = new AbortController();
  let finish!: (value: never) => void;
  getChat.mockImplementation(
    () =>
      new Promise((resolve) => {
        finish = resolve;
      }),
  );
  const result = readRunDetail("chat", "org", controller.signal);
  controller.abort();
  finish({ chat: chat() } as never);
  expect(await result).toBeUndefined();
});

test("discards a response after an identity change even without abort", async () => {
  setSessionToken("first");
  let finish!: (value: never) => void;
  getChat.mockImplementation(
    () =>
      new Promise((resolve) => {
        finish = resolve;
      }),
  );
  const result = readRunDetail("chat", "org", signal());
  setSessionToken("second");
  finish({ chat: chat() } as never);
  expect(await result).toBeUndefined();
  setSessionToken(null);
});

test("does not read when already canceled and suppresses canceled errors", async () => {
  const controller = new AbortController();
  controller.abort();
  expect(await readRunDetail("chat", "org", controller.signal)).toBeUndefined();
  expect(getChat).not.toHaveBeenCalled();
  const next = new AbortController();
  getChat.mockImplementation(async () => {
    next.abort();
    throw new Error("aborted");
  });
  expect(await readRunDetail("chat", "org", next.signal)).toBeUndefined();
});
