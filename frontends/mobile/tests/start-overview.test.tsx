import { create as createMessage } from "@bufbuild/protobuf";
import { afterEach, describe, expect, it, jest } from "@jest/globals";
import type { ReactNode } from "react";
import { ScrollView, Text } from "react-native";
import { act, create, type ReactTestRenderer } from "react-test-renderer";

import { useStartOverview } from "../src/components/start-overview";
import { ChatActivity, ChatSchema, type Chat } from "../src/gen/reliant/v1/chat_pb";
import { InboxItemSchema, type InboxItem } from "../src/gen/reliant/v1/inbox_pb";

jest.mock("../src/lib/chats", () => ({ inbox: {} }));
jest.mock("expo-notifications", () => ({}));

const chat = (id: string, minute: number, init: Record<string, unknown> = {}) =>
  createMessage(ChatSchema, {
    id,
    title: id,
    projectId: "p",
    createdAt: `2027-01-01T00:0${minute}:00Z`,
    lastMessageAt: `2027-01-01T00:0${minute}:00Z`,
    ...init,
  });
const question = (chatId: string, prompt: string) =>
  createMessage(InboxItemSchema, {
    itemId: `${chatId}:${prompt}`,
    chatId,
    chatTitle: `Chat ${chatId}`,
    payload: { case: "question", value: { questionId: prompt, prompt } },
  });

type Input = Parameters<typeof useStartOverview>[0];
const openChat = jest.fn<(chat: Chat) => void>();
const openInboxItem = jest.fn();
const openInbox = jest.fn();
const openChats = jest.fn();
const refetchInbox = jest.fn(async () => ({}) as never);
const refetchRecent = jest.fn();

const inbox = (items?: InboxItem[], isError = false) =>
  ({
    data: items && { items },
    isError,
    refetch: refetchInbox,
  }) as unknown as Input["inbox"];
const recent = (loaded = true, isError = false) => ({
  data: loaded ? {} : undefined,
  isError,
  refetch: refetchRecent,
});

let tree: ReactTestRenderer | undefined;
let overview: ReactNode;
const report = (next: ReactNode) => (overview = next);
function Screen(props: Partial<Input>) {
  report(
    useStartOverview({
      inbox: inbox([]),
      recent: recent(),
      chats: [],
      projectNames: new Map([["p", "Project P"]]),
      sidebarVisible: false,
      openChat,
      openInboxItem,
      openInbox,
      openChats,
      ...props,
    }),
  );
  return <>{overview}</>;
}
async function render(props: Partial<Input> = {}) {
  await act(async () => {
    tree = create(<Screen {...props} />);
  });
  return tree!;
}
afterEach(async () => {
  await act(async () => tree?.unmount());
  tree = undefined;
  jest.clearAllMocks();
});

const text = (node: ReactTestRenderer) =>
  node.root
    .findAllByType(Text)
    .map((item) => item.props.children)
    .filter((value) => typeof value === "string");
/** Presses a row or button, by what a screen reader is told or what it says. */
const press = (node: ReactTestRenderer, label: string) => {
  const target = node.root.findAll(
    (item) =>
      typeof item.props.onPress === "function" &&
      (item.props.accessibilityLabel === label ||
        item.findAllByType(Text).some((child) => child.props.children === label)),
  )[0];
  act(() => target.props.onPress());
};

describe("the start screen's rows", () => {
  it.each([
    ["is loading", { inbox: inbox(), recent: recent(false) }],
    ["has nothing", {}],
    ["has only chats the sidebar beside it lists", { sidebarVisible: true, chats: [chat("a", 1)] }],
  ])("adds nothing while it %s", async (_, props) => {
    await render(props);
    expect(overview).toBeUndefined();
  });

  it("shows what is waiting, then recent chats in the sidebar's order", async () => {
    const node = await render({
      inbox: inbox([question("w1", "Ship it?")]),
      chats: [
        chat("newest", 5),
        chat("w1", 4, { activity: ChatActivity.AWAITING_INPUT }),
        chat("older", 1),
        chat("failed", 2, { activity: ChatActivity.ERROR }),
        chat("oldest", 0),
      ],
    });
    // The waiting chat is not listed twice, and only three recents show.
    expect(text(node)).toEqual([
      "Needs attention",
      "Question",
      "Ship it?",
      "Chat w1",
      "Open Inbox",
      "Recent chats",
      "failed",
      "Project P",
      "Run failed",
      "newest",
      "Project P",
      "older",
      "Project P",
      "See all chats",
    ]);
    expect(node.root.findByType(ScrollView).props).toMatchObject({
      keyboardShouldPersistTaps: "handled",
      keyboardDismissMode: "on-drag",
    });
  });

  it("shows one row for each waiting chat, three at most, and counts the rest", async () => {
    const node = await render({
      inbox: inbox([
        question("a", "first of a"),
        question("b", "first of b"),
        question("a", "second of a"),
        question("c", "first of c"),
        question("d", "first of d"),
        question("", "no chat to open"),
      ]),
    });
    expect(text(node).filter((value) => /first|second/.test(value))).toEqual([
      "first of a",
      "first of b",
      "first of c",
    ]);
    expect(text(node)).toContain("See all in Inbox (5)");
  });

  it("opens the question, the chat, and the full lists", async () => {
    const other = chat("other", 1);
    const node = await render({ inbox: inbox([question("w1", "Ship it?")]), chats: [other] });
    press(node, "Question, Ship it?, Chat w1");
    expect(openInboxItem).toHaveBeenCalledWith("w1", { kind: "question", id: "Ship it?" });
    press(node, "other");
    expect(openChat.mock.lastCall?.[0]).toBe(other);
    press(node, "Open Inbox");
    expect(openInbox).toHaveBeenCalledTimes(1);
    press(node, "See all chats");
    expect(openChats).toHaveBeenCalledTimes(1);
  });

  it("leaves recent chats to the sidebar when it is beside the screen", async () => {
    const node = await render({
      sidebarVisible: true,
      inbox: inbox([question("w1", "Ship it?")]),
      chats: [chat("other", 1)],
    });
    expect(text(node)).toContain("Ship it?");
    expect(text(node)).not.toContain("Recent chats");
  });

  it("keeps long titles to two lines and a general chat without a project", async () => {
    const node = await render({
      chats: [chat("A very long title that wraps", 1, { generalChat: true })],
    });
    const title = node.root
      .findAllByType(Text)
      .find((item) => item.props.children === "A very long title that wraps")!;
    expect(title.props.numberOfLines).toBe(2);
    expect(text(node)).not.toContain("Project P");
  });

  it("shows what has loaded while the other read is still pending", async () => {
    const node = await render({ inbox: inbox(), chats: [chat("other", 1)] });
    expect(text(node)).toContain("Recent chats");
    expect(text(node)).not.toContain("Needs attention");
  });

  it.each([
    ["the Inbox", { inbox: inbox(undefined, true) }, refetchInbox, refetchRecent],
    ["recent chats", { recent: recent(false, true) }, refetchRecent, refetchInbox],
  ])("says so when %s cannot load, and retries", async (_, props, retried, other) => {
    const node = await render(props);
    expect(text(node)).toContain("Some chats couldn’t load.");
    press(node, "Retry");
    expect(retried).toHaveBeenCalledTimes(1);
    expect(other).not.toHaveBeenCalled();
  });

  it("keeps the rows it had when a refresh fails", async () => {
    const node = await render({
      inbox: inbox([question("w1", "Ship it?")], true),
      recent: recent(true, true),
      chats: [chat("other", 1)],
    });
    expect(text(node)).toContain("Ship it?");
    expect(text(node)).not.toContain("Some chats couldn’t load.");
  });
});
