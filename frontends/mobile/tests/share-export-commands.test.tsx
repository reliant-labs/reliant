import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, expect, it, jest } from "@jest/globals";
import { SHARED_CHAT_DOES_NOT_SEE, SHARED_CHAT_SEES } from "@reliantlabs/app-core/chat-sharing";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { useLayoutEffect } from "react";
import { Platform, Text } from "react-native";
import { act, create, type ReactTestRenderer } from "react-test-renderer";

import { Action } from "../src/components/action";
import { ShareChatSheet } from "../src/components/share-chat-sheet";
import { ChatState, type Chat } from "../src/gen/reliant/v1/chat_pb";
import { ResourceVisibility } from "../src/gen/reliant/v1/common_pb";
import { chats, sharing } from "../src/lib/chats";
import { shareChatExport, writeChatExport } from "../src/lib/export-chat";
import { useChatCommands } from "../src/lib/use-chat-commands";

let mockPersonMode = true;
jest.mock("../src/lib/auth/person", () => ({
  get PERSON_MODE() {
    return mockPersonMode;
  },
}));
jest.mock("../src/lib/chats", () => ({
  chats: { getChat: jest.fn(), compactChat: jest.fn() },
  sharing: { setChatVisibility: jest.fn() },
}));
jest.mock("../src/lib/export-chat", () => ({
  writeChatExport: jest.fn(),
  shareChatExport: jest.fn(),
}));
jest.mock("../src/components/native-icon", () => ({ NativeIcon: () => null }));
jest.mock("../src/components/chat-sheet", () => ({
  ChatSheet: ({
    visible,
    title,
    children,
  }: {
    visible: boolean;
    title: string;
    children: React.ReactNode;
  }) => {
    const { Text: MockText } = jest.requireActual<typeof import("react-native")>("react-native");
    return visible ? (
      <>
        <MockText>{title}</MockText>
        {children}
      </>
    ) : null;
  },
}));

const getChat = jest.mocked(chats.getChat);
const setVisibility = jest.mocked(sharing.setChatVisibility);
const write = jest.mocked(writeChatExport);
const { ORG, PRIVATE } = ResourceVisibility;
const chat = {
  id: "c1",
  title: "Totals",
  orgId: "acme",
  viewerAccess: false,
  state: ChatState.IDLE,
  unread: true,
  visibility: PRIVATE,
} as Chat;

let commands: ReturnType<typeof useChatCommands>;
let tree: ReactTestRenderer;
let client: QueryClient;
function Harness({ orgName }: { orgName?: string }) {
  const current = useChatCommands({
    isOpen: () => true,
    place: () => "",
    leave: () => {},
    show: () => {},
  });
  useLayoutEffect(() => {
    commands = current;
  });
  return (
    <ShareChatSheet
      chat={current.sharingChat}
      orgName={orgName}
      onClose={current.closeSharing}
      onConfirm={current.setShared}
    />
  );
}
const flush = () => act(async () => void (await new Promise((done) => setTimeout(done, 0))));
const texts = () =>
  tree.root.findAllByType(Text).map((node) => [node.props.children].flat().join(""));
const labels = (item: Chat = chat) => commands.manageItems(item).map(({ label }) => label);
const choose = async (label: string, item: Chat = chat) => {
  await act(async () =>
    commands
      .manageItems(item)
      .find((row) => row.label === label)!
      .onPress(),
  );
  await flush();
};
const confirm = async (label: string) => {
  await act(async () =>
    tree.root
      .findAllByType(Action)
      .find((node) => node.props.label === label)!
      .props.onPress(),
  );
  await flush();
};
function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (error: unknown) => void;
  const promise = new Promise<T>((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
}

const os = Platform.OS;
beforeEach(async () => {
  jest.resetAllMocks();
  getChat.mockResolvedValue({ chat } as never);
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () => {
    tree = create(
      <QueryClientProvider client={client}>
        <Harness orgName="Acme" />
      </QueryClientProvider>,
    );
  });
});
afterEach(() => {
  act(() => tree.unmount());
  client.clear();
  Platform.OS = os;
  mockPersonMode = true;
});

it("offers sharing only for the owner's chat in an organization, and not once archived", () => {
  expect(labels()).toContain("Share with organization");
  expect(labels({ ...chat, visibility: ORG })).toContain("Stop sharing");
  for (const other of [
    { ...chat, orgId: "" },
    { ...chat, viewerAccess: true },
    { ...chat, state: ChatState.ARCHIVED },
  ])
    expect(labels(other)).not.toContain("Share with organization");
  mockPersonMode = false;
  expect(labels()).not.toContain("Share with organization");
});

it("discloses what members can and cannot see, and shares only once the server says so", async () => {
  const answer = deferred<never>();
  setVisibility.mockReturnValue(answer.promise);
  await choose("Share with organization");
  expect(texts()).toEqual(
    expect.arrayContaining([
      "Members can see",
      ...SHARED_CHAT_SEES,
      "Members cannot see",
      ...SHARED_CHAT_DOES_NOT_SEE,
    ]),
  );
  expect(setVisibility).not.toHaveBeenCalled();
  client.setQueryData(["recent-chats", "x"], { chats: [chat] });
  const listed = () =>
    client.getQueryData<{ chats: Chat[] }>(["recent-chats", "x"])!.chats[0].visibility;
  await confirm("Share with Acme");
  expect(setVisibility).toHaveBeenCalledWith({ chatId: "c1", visibility: ORG });
  expect(commands.notice).toMatchObject({ message: "Sharing with Acme…", pending: true });
  expect(listed()).toBe(PRIVATE);
  await act(async () => answer.resolve({ chat: { ...chat, visibility: ORG } } as never));
  expect(commands.notice).toEqual({ message: "Shared with Acme" });
  expect(listed()).toBe(ORG);
});

it("goes by the server's state, not the row's, and stops sharing", async () => {
  getChat.mockResolvedValue({ chat: { ...chat, visibility: ORG } } as never);
  setVisibility.mockResolvedValue({ chat } as never);
  await choose("Share with organization");
  expect(texts()).toContain("Stop sharing with Acme?");
  expect(texts()).not.toContain(SHARED_CHAT_SEES[0]);
  await confirm("Stop sharing");
  expect(setVisibility).toHaveBeenCalledWith({ chatId: "c1", visibility: PRIVATE });
  expect(commands.notice).toEqual({ message: "Stopped sharing" });
});

it("offers no change while the chat's sharing is unknown, and retries", async () => {
  const answer = deferred<never>();
  getChat.mockReturnValueOnce(answer.promise);
  await choose("Share with organization");
  expect(texts()).toContain("Checking who can read this chat…");
  expect(tree.root.findAllByType(Action)).toHaveLength(0);
  await act(async () => answer.reject(new Error("offline")));
  await flush();
  expect(texts()).toContain("Couldn’t check who can read this chat. Nothing was changed.");
  await confirm("Try again");
  expect(texts()).toContain(SHARED_CHAT_SEES[0]);
});

it("claims neither shared nor private when the answer is lost, and checks again", async () => {
  getChat.mockResolvedValue({ chat: { ...chat, visibility: ORG } } as never);
  setVisibility.mockRejectedValue(new ConnectError("gone", Code.Unavailable));
  await choose("Stop sharing", { ...chat, visibility: ORG });
  await confirm("Stop sharing");
  expect(commands.notice).toMatchObject({
    message: "Couldn’t confirm that sharing stopped. Members of Acme may still see this chat.",
    failed: true,
  });
  await act(async () => commands.notice!.action!.onPress());
  await flush();
  expect(texts()).toContain("Stop sharing with Acme?");
});

it("does not report a change the server's answer does not show", async () => {
  setVisibility.mockResolvedValue({ chat } as never);
  await choose("Share with organization");
  await confirm("Share with Acme");
  expect(commands.notice).toMatchObject({ failed: true });
});

it("shows the server's refusal to share", async () => {
  setVisibility.mockRejectedValue(
    new ConnectError("no one to share with", Code.FailedPrecondition),
  );
  await choose("Share with organization");
  await confirm("Share with Acme");
  expect(commands.notice).toEqual({ message: "no one to share with", failed: true });
});

it("compacts the main thread, and shows why the server refused", async () => {
  const compact = jest.mocked(chats.compactChat);
  compact.mockResolvedValueOnce({} as never);
  await act(async () => commands.compact("c1"));
  expect(compact).toHaveBeenCalledWith({ chatId: "c1", threadId: "" });
  expect(commands.notice).toEqual({ message: "Compacting conversation…" });
  compact.mockRejectedValueOnce(new ConnectError("busy", Code.FailedPrecondition));
  await act(async () => commands.compact("c1"));
  expect(commands.notice).toEqual({ message: "busy", failed: true });
  compact.mockRejectedValueOnce(new ConnectError("secret detail", Code.Internal));
  await act(async () => commands.compact("c1"));
  expect(commands.notice?.message).toBe("Couldn’t compact the conversation. Try again.");
});

it("exports behind a notice, then opens the share sheet", async () => {
  const exported = { uri: "file:///cache/totals.md" } as never;
  const file = deferred<never>();
  write.mockReturnValue(file.promise);
  await choose("Export chat");
  expect(commands.notice).toMatchObject({ pending: true, action: { label: "Cancel" } });
  await choose("Export chat");
  expect(write).toHaveBeenCalledTimes(1);
  await act(async () => file.resolve(exported));
  expect(shareChatExport).toHaveBeenCalledWith(exported);
  expect(commands.notice).toBeUndefined();
});

it("says nothing was exported when a part could not be read", async () => {
  write.mockRejectedValue(new Error("missing body"));
  await choose("Export chat");
  expect(commands.notice).toMatchObject({
    message: "Couldn’t export the whole conversation, so nothing was exported. Try again.",
    failed: true,
  });
  expect(shareChatExport).not.toHaveBeenCalled();
});

it("cancels an export without reporting a failure", async () => {
  const file = deferred<never>();
  write.mockReturnValue(file.promise);
  await choose("Export chat");
  const { action } = commands.notice!;
  // As the notice bar does it.
  await act(async () => {
    commands.dismissNotice();
    action!.onPress();
  });
  expect(write.mock.calls[0][1].aborted).toBe(true);
  await act(async () => file.reject(new Error("aborted")));
  expect(commands.notice).toBeUndefined();
  expect(shareChatExport).not.toHaveBeenCalled();
});

it("leaves export out on Android, which cannot share a file", () => {
  Platform.OS = "android";
  expect(labels()).not.toContain("Export chat");
});
