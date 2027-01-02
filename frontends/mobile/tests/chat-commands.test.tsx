import { create as createMessage } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, jest } from "@jest/globals";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { AccessibilityInfo, Alert, Platform, type AlertButton } from "react-native";
import { act, create, type ReactTestRenderer } from "react-test-renderer";

import {
  ChatActivity,
  ChatSchema,
  ChatState,
  WorkflowState,
  WorkflowStopReason,
  type Chat,
} from "../src/gen/reliant/v1/chat_pb";
import { useChatCommands } from "../src/lib/use-chat-commands";

type Rpc = (request: unknown) => Promise<unknown>;
const mockUpdateState = jest.fn<Rpc>();
const mockDelete = jest.fn<Rpc>();
const mockMarkUnread = jest.fn<Rpc>();
const mockBranch = jest.fn<Rpc>();
jest.mock("../src/lib/chats", () => ({
  chats: {
    updateChatState: (request: unknown) => mockUpdateState(request),
    deleteChat: (request: unknown) => mockDelete(request),
    markUnreadChat: (request: unknown) => mockMarkUnread(request),
    branchChat: (request: unknown) => mockBranch(request),
  },
}));

const chat = (init: Record<string, unknown> = {}) =>
  createMessage(ChatSchema, { id: "one", title: "A chat", ...init });
const other = chat({ id: "two", title: "Another" });

const isOpen = jest.fn<(chatId: string) => boolean>();
const place = jest.fn<() => string>();
const leave = jest.fn<(chatId: string, gone: boolean) => void>();
const show = jest.fn<(next: Chat) => void>();
let commands: ReturnType<typeof useChatCommands>;
const report = (next: ReturnType<typeof useChatCommands>) => (commands = next);
function Host() {
  report(useChatCommands({ isOpen, place, leave, show }));
  return null;
}

let client: QueryClient;
let tree: ReactTestRenderer;
let alert: jest.SpiedFunction<typeof Alert.alert>;
let announce: jest.SpiedFunction<typeof AccessibilityInfo.announceForAccessibility>;
const element = () => (
  <QueryClientProvider client={client}>
    <Host />
  </QueryClientProvider>
);
const recent = () =>
  client.getQueryData<{ chats: Chat[] }>(["recent-chats", ""])!.chats.map((item) => ({
    id: item.id,
    unread: item.unread,
  }));

function deferred() {
  let resolve!: (value?: unknown) => void;
  let reject!: (error: unknown) => void;
  const promise = new Promise<unknown>((done, fail) => {
    resolve = done;
    reject = fail;
  });
  return { promise, resolve, reject };
}

const labels = (of: Chat) => commands.manageItems(of).map((item) => item.label);
const choose = (of: Chat, label: string) =>
  act(async () =>
    commands
      .manageItems(of)
      .find((item) => item.label === label)!
      .onPress(),
  );
// Not awaited by act: the answer may be held back.
// Its project has no git checkout, so it branches in place without asking where.
const branch = () => act(async () => void commands.branch(chat({ projectId: "plain" }), "message"));
const asked = () => alert.mock.calls.at(-1)![2] as AlertButton[];
const answer = (text: string) =>
  act(async () =>
    asked()
      .find((button) => button.text === text)!
      .onPress?.(),
  );

beforeEach(async () => {
  mockUpdateState.mockResolvedValue({});
  mockDelete.mockResolvedValue({});
  mockMarkUnread.mockResolvedValue({});
  mockBranch.mockResolvedValue({ chat: chat({ id: "branch" }) });
  isOpen.mockReturnValue(false);
  place.mockReturnValue("new");
  alert = jest.spyOn(Alert, "alert").mockImplementation(() => {});
  announce = jest.spyOn(AccessibilityInfo, "announceForAccessibility").mockImplementation(() => {});
  client = new QueryClient();
  client.setQueryData(["recent-chats", ""], { chats: [chat(), other] });
  client.setQueryData(["projects"], { projects: [{ id: "plain", isGitRepo: false }] });
  await act(async () => {
    tree = create(element());
  });
});

afterEach(async () => {
  await act(async () => tree.unmount());
  client.clear();
  jest.useRealTimers();
  jest.restoreAllMocks();
  jest.resetAllMocks();
});

describe("the menu", () => {
  it("offers export, mark unread, move and archive for an active chat", () => {
    expect(labels(chat())).toEqual([
      "Export chat",
      "Mark unread",
      "Move to project…",
      "Archive chat",
    ]);
  });

  it("offers no mark unread on a chat already unread", () => {
    expect(labels(chat({ unread: true }))).toEqual([
      "Export chat",
      "Move to project…",
      "Archive chat",
    ]);
  });

  it("offers restore and delete for an archived chat, delete marked dangerous", () => {
    const items = commands.manageItems(chat({ state: ChatState.ARCHIVED, unread: false }));
    expect(items.map((item) => [item.label, !!item.danger])).toEqual([
      ["Restore chat", false],
      ["Delete permanently", true],
    ]);
  });
});

describe("archive", () => {
  it("says nothing and removes nothing until the server answers", async () => {
    const call = deferred();
    mockUpdateState.mockReturnValueOnce(call.promise);
    await choose(chat(), "Archive chat");
    expect(alert).not.toHaveBeenCalled();
    expect(mockUpdateState).toHaveBeenCalledWith({ chatId: "one", state: ChatState.ARCHIVED });
    expect(commands.notice).toBeUndefined();
    expect(leave).not.toHaveBeenCalled();
    expect(recent().map(({ id }) => id)).toEqual(["one", "two"]);
    const invalidate = jest.spyOn(client, "invalidateQueries");
    await act(async () => call.resolve({}));
    expect(leave).toHaveBeenCalledWith("one", true);
    expect(recent().map(({ id }) => id)).toEqual(["two"]);
    expect(commands.notice?.message).toBe("Chat archived");
    expect(commands.notice?.action?.label).toBe("Undo");
    expect(invalidate.mock.calls.map(([filters]) => filters!.queryKey)).toEqual(
      expect.arrayContaining([
        ["recent-chats"],
        ["archived-chats"],
        ["search-chats"],
        ["chat-inbox"],
        ["chat-detail", "one"],
      ]),
    );
  });

  it.each([true, false])("Undo reopens the chat only if it was open (%s)", async (open) => {
    isOpen.mockReturnValue(open);
    await choose(chat(), "Archive chat");
    // Leaving the chat changes what is on screen; Undo goes by how it was.
    isOpen.mockReturnValue(false);
    await act(async () => commands.notice!.action!.onPress());
    expect(mockUpdateState).toHaveBeenLastCalledWith({ chatId: "one", state: ChatState.IDLE });
    expect(commands.notice?.message).toBe("Chat restored");
    if (open)
      expect(show).toHaveBeenCalledWith(
        expect.objectContaining({ id: "one", state: ChatState.IDLE }),
      );
    else expect(show).not.toHaveBeenCalled();
  });

  it.each([true, false])(
    "Undo that answers after the person moved on replaces nothing (was open: %s)",
    async (open) => {
      isOpen.mockReturnValue(open);
      await choose(chat(), "Archive chat");
      const call = deferred();
      mockUpdateState.mockReturnValueOnce(call.promise);
      await act(async () => commands.notice!.action!.onPress());
      place.mockReturnValue("conversation:two");
      await act(async () => call.resolve({}));
      expect(show).not.toHaveBeenCalled();
      expect(commands.notice?.message).toBe("Chat restored");
      // Only a chat that was open is offered back.
      expect(commands.notice?.action?.label).toBe(open ? "Open" : undefined);
      if (!open) return;
      await act(async () => commands.notice!.action!.onPress());
      expect(show).toHaveBeenCalledWith(
        expect.objectContaining({ id: "one", state: ChatState.IDLE }),
      );
    },
  );

  it("goes by what is on screen when the server answers, not when asked", async () => {
    isOpen.mockReturnValue(true);
    const call = deferred();
    mockUpdateState.mockReturnValueOnce(call.promise);
    await choose(chat(), "Archive chat");
    isOpen.mockReturnValue(false);
    await act(async () => call.resolve({}));
    await act(async () => commands.notice!.action!.onPress());
    expect(show).not.toHaveBeenCalled();
  });

  it.each([
    ["working", { workflowState: WorkflowState.ACTIVE, activity: ChatActivity.RUNNING }],
    ["waiting", { workflowState: WorkflowState.ACTIVE, activity: ChatActivity.AWAITING_INPUT }],
    ["starting", { workflowState: WorkflowState.PENDING }],
    ["working, older server", { activity: ChatActivity.RUNNING }],
    ["waiting, older server", { activity: ChatActivity.AWAITING_INPUT }],
    ["waiting for its machine", { activity: ChatActivity.WAITING_FOR_DAEMON }],
    ["waiting for usage", { activity: ChatActivity.WAITING_FOR_USAGE_LIMIT }],
  ])("asks first when the agent is %s, and Cancel does nothing", async (_name, init) => {
    await choose(chat(init), "Archive chat");
    expect(alert).toHaveBeenCalledWith(
      "Stop the agent and archive?",
      expect.stringContaining("restoring the chat won’t start it again"),
      expect.anything(),
    );
    expect(mockUpdateState).not.toHaveBeenCalled();
    expect(asked().map((button) => [button.text, button.style])).toEqual([
      ["Cancel", "cancel"],
      ["Stop and archive", "destructive"],
    ]);
    await answer("Cancel");
    expect(mockUpdateState).not.toHaveBeenCalled();
    expect(leave).not.toHaveBeenCalled();
    expect(commands.notice).toBeUndefined();
    await answer("Stop and archive");
    expect(mockUpdateState).toHaveBeenCalledWith({ chatId: "one", state: ChatState.ARCHIVED });
  });

  it.each([
    [
      "finished",
      { workflowState: WorkflowState.STOPPED, workflowStopReason: WorkflowStopReason.COMPLETED },
    ],
    [
      "paused",
      { workflowState: WorkflowState.STOPPED, workflowStopReason: WorkflowStopReason.PAUSED },
    ],
    ["idle", { activity: ChatActivity.IDLE }],
  ])("asks nothing when the agent is %s", async (_name, init) => {
    await choose(chat(init), "Archive chat");
    expect(alert).not.toHaveBeenCalled();
    expect(mockUpdateState).toHaveBeenCalledTimes(1);
  });
});

describe("restore and delete", () => {
  const archived = chat({ state: ChatState.ARCHIVED });

  it("restores without opening the chat", async () => {
    await choose(archived, "Restore chat");
    expect(mockUpdateState).toHaveBeenCalledWith({ chatId: "one", state: ChatState.IDLE });
    expect(show).not.toHaveBeenCalled();
    expect(commands.notice).toEqual({ message: "Chat restored" });
  });

  it("deletes only after confirming", async () => {
    await choose(archived, "Delete permanently");
    expect(alert.mock.calls[0][0]).toBe("Delete “A chat” permanently?");
    expect(mockDelete).not.toHaveBeenCalled();
    await answer("Cancel");
    expect(mockDelete).not.toHaveBeenCalled();
    expect(leave).not.toHaveBeenCalled();
    await answer("Delete permanently");
    expect(mockDelete).toHaveBeenCalledWith({ chatId: "one" });
    expect(leave).toHaveBeenCalledWith("one", true);
    expect(commands.notice).toEqual({ message: "Chat deleted" });
  });

  it("names an untitled chat in the question", async () => {
    await choose(chat({ state: ChatState.ARCHIVED, title: "" }), "Delete permanently");
    expect(alert.mock.calls[0][0]).toBe("Delete “Untitled chat” permanently?");
  });
});

describe("mark unread", () => {
  it("leaves the chat before asking the server, and marks the row after", async () => {
    const call = deferred();
    mockMarkUnread.mockReturnValueOnce(call.promise);
    await choose(chat(), "Mark unread");
    expect(leave).toHaveBeenCalledWith("one", false);
    expect(leave.mock.invocationCallOrder[0]).toBeLessThan(
      mockMarkUnread.mock.invocationCallOrder[0],
    );
    expect(commands.notice).toBeUndefined();
    expect(recent()[0].unread).toBe(false);
    await act(async () => call.resolve({}));
    expect(mockMarkUnread).toHaveBeenCalledWith({ chatId: "one" });
    expect(recent()).toEqual([
      { id: "one", unread: true },
      { id: "two", unread: false },
    ]);
    expect(commands.notice).toEqual({ message: "Marked unread" });
  });
});

it("makes one change to a chat at a time, and leaves other chats free", async () => {
  const call = deferred();
  mockUpdateState.mockReturnValueOnce(call.promise);
  await choose(chat(), "Archive chat");
  await choose(chat(), "Archive chat");
  await choose(chat(), "Mark unread");
  await branch();
  expect(mockUpdateState).toHaveBeenCalledTimes(1);
  expect(mockMarkUnread).not.toHaveBeenCalled();
  expect(mockBranch).not.toHaveBeenCalled();
  // A refused second tap must not have navigated either.
  expect(leave).not.toHaveBeenCalled();
  await choose(other, "Mark unread");
  expect(mockMarkUnread).toHaveBeenCalledWith({ chatId: "two" });
  await act(async () => call.reject(new Error("lost")));
  await choose(chat(), "Archive chat");
  expect(mockUpdateState).toHaveBeenCalledTimes(2);
});

describe("failures", () => {
  const archived = chat({ state: ChatState.ARCHIVED });
  const cases: [string, typeof mockDelete, () => Promise<unknown>][] = [
    [
      "Couldn’t archive the chat. Try again.",
      mockUpdateState,
      () => choose(chat(), "Archive chat"),
    ],
    [
      "Couldn’t restore the chat. Try again.",
      mockUpdateState,
      () => choose(archived, "Restore chat"),
    ],
    [
      "Couldn’t delete the chat. Try again.",
      mockDelete,
      async () => {
        await choose(archived, "Delete permanently");
        await answer("Delete permanently");
      },
    ],
    [
      "Couldn’t mark the chat unread. Try again.",
      mockMarkUnread,
      () => choose(chat(), "Mark unread"),
    ],
    ["Couldn’t branch this chat. Try again.", mockBranch, branch],
  ];

  it.each(cases)("%s", async (fallback, rpc, run) => {
    rpc.mockRejectedValueOnce(new ConnectError("internal detail", Code.Internal));
    await run();
    expect(commands.notice).toEqual({ message: fallback, failed: true });
    expect(recent().map(({ id }) => id)).toEqual(["one", "two"]);
    expect(show).not.toHaveBeenCalled();
    // Mark unread has already left the chat; nothing else may take it away.
    expect(leave.mock.calls.filter(([, gone]) => gone)).toEqual([]);

    // The server's own words only where it says what to do first.
    rpc.mockRejectedValueOnce(new ConnectError("Archive it first", Code.FailedPrecondition));
    await run();
    expect(commands.notice).toEqual({ message: "Archive it first", failed: true });
    rpc.mockRejectedValueOnce(new ConnectError("", Code.FailedPrecondition));
    await run();
    expect(commands.notice).toEqual({ message: fallback, failed: true });
  });

  it("treats a branch answer without a chat as a failure", async () => {
    mockBranch.mockResolvedValueOnce({});
    await branch();
    expect(commands.notice).toEqual({
      message: "Couldn’t branch this chat. Try again.",
      failed: true,
    });
    expect(show).not.toHaveBeenCalled();
  });
});

describe("branch", () => {
  it("opens the new chat when the person is still there", async () => {
    isOpen.mockReturnValue(true);
    const call = deferred();
    mockBranch.mockReturnValueOnce(call.promise);
    await branch();
    expect(mockBranch).toHaveBeenCalledWith({ chatId: "one", messageId: "message" });
    expect(commands.notice).toEqual({ message: "Creating a branch…", pending: true });
    expect(show).not.toHaveBeenCalled();
    await act(async () => call.resolve({ chat: chat({ id: "branch" }) }));
    expect(show).toHaveBeenCalledWith(expect.objectContaining({ id: "branch" }));
    expect(commands.notice).toEqual({
      message: "You’re in a new branch. The original chat is unchanged.",
    });
  });

  it("only offers Open when the person has left", async () => {
    isOpen.mockReturnValue(true);
    const call = deferred();
    mockBranch.mockReturnValueOnce(call.promise);
    await branch();
    isOpen.mockReturnValue(false);
    await act(async () => call.resolve({ chat: chat({ id: "branch" }) }));
    expect(show).not.toHaveBeenCalled();
    expect(commands.notice?.message).toBe("Branch created");
    expect(commands.notice?.action?.label).toBe("Open");
    await act(async () => commands.notice!.action!.onPress());
    expect(show).toHaveBeenCalledWith(expect.objectContaining({ id: "branch" }));
  });
});

// Timed by the hook: the bar moves between the list and the chat and is
// mounted afresh each time.
describe("the notice", () => {
  const pass = (ms: number) => act(async () => void jest.advanceTimersByTime(ms));
  beforeEach(() => {
    jest.useFakeTimers();
  });

  it("goes after eight seconds when it reports a result", async () => {
    await choose(chat(), "Archive chat");
    await pass(7999);
    expect(commands.notice?.message).toBe("Chat archived");
    await pass(1);
    expect(commands.notice).toBeUndefined();
  });

  it("is not restarted by the screen rendering again", async () => {
    await choose(chat(), "Archive chat");
    await pass(5000);
    await act(async () => tree.update(element()));
    await pass(3000);
    expect(commands.notice).toBeUndefined();
    expect(announce).toHaveBeenCalledTimes(1);
  });

  it("starts over for a newer result", async () => {
    await choose(chat(), "Archive chat");
    await pass(5000);
    await choose(other, "Mark unread");
    await pass(5000);
    expect(commands.notice?.message).toBe("Marked unread");
    await pass(3000);
    expect(commands.notice).toBeUndefined();
  });

  it("stays while a change is in progress, and then times the result", async () => {
    isOpen.mockReturnValue(true);
    const call = deferred();
    mockBranch.mockReturnValueOnce(call.promise);
    await branch();
    await pass(60_000);
    expect(commands.notice?.pending).toBe(true);
    await act(async () => call.resolve({ chat: chat({ id: "branch" }) }));
    await pass(8000);
    expect(commands.notice).toBeUndefined();
  });

  it("keeps a failure until it is dismissed", async () => {
    mockUpdateState.mockRejectedValueOnce(new Error("lost"));
    await choose(chat(), "Archive chat");
    await pass(60_000);
    expect(commands.notice?.failed).toBe(true);
    await act(async () => commands.dismissNotice());
    expect(commands.notice).toBeUndefined();
  });

  it.each([
    ["ios", 1],
    ["android", 0],
  ] as const)("is announced by hand on %s only where nothing else does", async (os, times) => {
    jest.replaceProperty(Platform, "OS", os);
    await choose(chat(), "Archive chat");
    expect(announce).toHaveBeenCalledTimes(times);
  });
});
