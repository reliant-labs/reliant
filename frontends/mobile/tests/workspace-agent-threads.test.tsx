import { create as createMessage } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, expect, it, jest } from "@jest/globals";
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { BackHandler, StyleSheet, TextInput } from "react-native";
import { act, create, type ReactTestInstance, type ReactTestRenderer } from "react-test-renderer";

import { AgentThread } from "../src/components/agent-thread";
import { ChatHeader } from "../src/components/chat-header";
import { ChatNoticeBar } from "../src/components/chat-notice-bar";
import { Conversation } from "../src/components/conversation";
import { WorkspaceSidebar } from "../src/components/workspace-sidebar";
import { ChatSchema, type Chat } from "../src/gen/reliant/v1/chat_pb";
import { createQueryClient } from "../src/lib/query-client";
import HomeScreen from "../src/workspace-screen";

// The workspace's own part: what is shown over the chat, and every way back.
type Rpc = (request: any) => Promise<any>;
const chatNamed = (id: string) => createMessage(ChatSchema, { id, title: id });
const mockGet = jest.fn<Rpc>();
const mockBranch = jest.fn<Rpc>();
const mockMounted = jest.fn();
const mockClosed = jest.fn();
let mockEdgeSwipe: { enabled: boolean; run: () => void };
let mockChats: Chat[] = [];

jest.mock("expo-notifications", () => ({ getPermissionsAsync: async () => ({ granted: true }) }));
jest.mock("expo-device", () => ({ isDevice: true, modelId: "iPhone18,3" }));
jest.mock("expo-router/react-navigation", () => ({ useHeaderHeight: () => 60 }));
jest.mock("expo-router", () => {
  const { Pressable } = jest.requireActual<typeof import("react-native")>("react-native");
  const Toolbar = Object.assign(({ children }: { children: React.ReactNode }) => children, {
    Button: (props: object) => <Pressable {...props} />,
  });
  return { Stack: { Screen: () => null, Toolbar } };
});
jest.mock("react-native/Libraries/Utilities/useWindowDimensions", () => ({
  default: () => ({ width: 466, height: 950 }),
}));
jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
  useSafeAreaInsets: () => ({ left: 0, right: 0, top: 0, bottom: 83 }),
}));
jest.mock("../src/lib/auth/person", () => ({ PERSON_MODE: false }));
jest.mock("../src/lib/auth/use-auth", () => ({
  useAuth: () => ({ isAuthenticated: true, identity: { subject: "user" }, logout: jest.fn() }),
}));
jest.mock("../src/lib/last-conversation", () => ({
  loadLastConversation: async () => null,
  saveLastConversation: async () => {},
  forgetLastConversation: async () => {},
}));
jest.mock("../src/lib/notification-routing", () => ({
  subscribeNotificationTarget: () => () => {},
}));
jest.mock("../src/lib/sidebar-edge-swipe", () => ({
  useSidebarEdgeSwipe: (enabled: boolean, run: () => void) => {
    mockEdgeSwipe = { enabled, run };
    return {};
  },
}));
jest.mock("../src/lib/chats", () => ({
  chats: {
    listChats: async () => ({ chats: mockChats }),
    listArchivedChats: async () => ({ chats: [] }),
    searchChats: async () => ({ chats: [] }),
    getChat: (request: unknown) => mockGet(request),
    branchChat: (request: unknown) => mockBranch(request),
    getWorkflowExecutions: async () => ({ allRootWorkflows: [] }),
  },
  projects: { listProjects: async () => ({ projects: [{ id: "", name: "", isGitRepo: false }] }) },
  projectGroups: { listProjectGroups: async () => ({ groups: [] }) },
  settings: { getSetting: async () => ({}) },
  inbox: { listInbox: async () => ({ items: [] }) },
}));
jest.mock("../src/components/new-chat", () => ({ NewChat: () => null }));
// A chat that holds a draft and a session, as the real one does.
jest.mock("../src/components/conversation", () => ({
  Conversation: ({ chat, onSessionChange }: any) => {
    const { useEffect, useState } = jest.requireActual<typeof import("react")>("react");
    const { TextInput } = jest.requireActual<typeof import("react-native")>("react-native");
    const [draft, setDraft] = useState("");
    useEffect(() => {
      mockMounted(chat.id);
      onSessionChange(chat.id, { chatId: chat.id });
      return () => {
        mockClosed(chat.id);
        onSessionChange(chat.id, null);
      };
    }, [chat.id, onSessionChange]);
    return <TextInput value={draft} onChangeText={setDraft} />;
  },
}));
jest.mock("../src/components/agent-thread", () => ({ AgentThread: () => null }));
jest.mock("../src/components/native-icon", () => ({
  NativeIcon: () => null,
  NativeIconButton: () => null,
}));

let tree: ReactTestRenderer;
let outer: QueryClient;
let backHandlers: (() => boolean)[];
const flush = () =>
  act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
const run = async (action: () => void) => {
  // Not returned: some of these wait for an answer the test gives later.
  await act(async () => void action());
  await flush();
};
const press = (label: string) =>
  run(() => tree.root.findByProps({ accessibilityLabel: label }).props.onPress());
const conversation = () => tree.root.findByType(Conversation);
const threads = () => tree.root.findAllByType(AgentThread);
const shown = () => threads().filter((node) => !hidden(node));
const openAgent = (id: string, options?: { listed?: boolean }) =>
  run(() => conversation().props.onOpenThread!({ id, name: id }, options));
/** Beneath something else, or not on the screen at all. */
function hidden(node: ReactTestInstance) {
  for (let at = node.parent; at; at = at.parent)
    if (at.props.accessibilityElementsHidden || displayOf(at) === "none") return true;
  return false;
}
const displayOf = (node: ReactTestInstance) =>
  (StyleSheet.flatten(node.props.style) as { display?: string } | undefined)?.display;
/** Android asks the newest handler first. */
const hardwareBack = async () => {
  let handled = false;
  await run(() => {
    handled = [...backHandlers].reverse().some((handler) => handler());
  });
  return handled;
};

beforeEach(async () => {
  mockChats = [chatNamed("a"), chatNamed("b")];
  mockGet.mockImplementation(async ({ chatId }) => ({ chat: chatNamed(chatId) }));
  mockMounted.mockClear();
  mockClosed.mockClear();
  backHandlers = [];
  jest.spyOn(BackHandler, "addEventListener").mockImplementation((_, handler) => {
    backHandlers.push(handler as () => boolean);
    return {
      remove: () => {
        backHandlers = backHandlers.filter((item) => item !== (handler as () => boolean));
      },
    };
  });
  outer = createQueryClient();
  await act(async () => {
    tree = create(
      <QueryClientProvider client={outer}>
        <HomeScreen pathname="/c/a" navigate={jest.fn()} replace={jest.fn()} />
      </QueryClientProvider>,
    );
  });
  await flush();
});
afterEach(async () => {
  await act(async () => tree.unmount());
  outer.clear();
  jest.restoreAllMocks();
  mockGet.mockReset();
  mockBranch.mockReset();
});

it("covers the chat without closing it, and keeps its draft", async () => {
  await run(() => tree.root.findByType(TextInput).props.onChangeText("half a thought"));
  await openAgent("x");
  expect(shown().map((node) => node.props.agent.id)).toEqual(["x"]);
  expect(shown()[0].props.active).toBe(true);
  expect(hidden(conversation())).toBe(true);
  // Without its layout the list would lose its place.
  for (let at = conversation().parent; at; at = at.parent) expect(displayOf(at)).not.toBe("none");
  // A chat that is not in front must not mark itself read.
  expect(conversation().props.active).toBe(false);
  expect(tree.root.findAllByType(ChatHeader).length).toBe(0);
  await run(shown()[0].props.onBack);
  expect(threads().length).toBe(0);
  expect(hidden(conversation())).toBe(false);
  expect(conversation().props.active).toBe(true);
  expect(tree.root.findByType(TextInput).props.value).toBe("half a thought");
  expect(mockMounted).toHaveBeenCalledTimes(1);
  expect(mockClosed).not.toHaveBeenCalled();
});

it("goes back from a nested agent to the one that started it, left as it was", async () => {
  await openAgent("x");
  const outerThread = threads()[0];
  await run(() => outerThread.props.onOpenThread({ id: "y", name: "y" }));
  expect(threads().map((node) => [node.props.agent.id, node.props.active])).toEqual([
    ["x", false],
    ["y", true],
  ]);
  expect(shown()[0].props.parent).toMatchObject({ id: "x" });
  expect(await hardwareBack()).toBe(true);
  expect(shown().length).toBe(1);
  // The same mounted screen, so its place in the thread is kept.
  expect(shown()[0] === outerThread).toBe(true);
  expect(await hardwareBack()).toBe(true);
  expect(threads().length).toBe(0);
  expect(await hardwareBack()).toBe(false);
});

it("closes the sidebar first on Android Back, then the thread", async () => {
  await openAgent("x");
  await press("Open sidebar");
  expect(threads()[0].props.active).toBe(false);
  await hardwareBack();
  expect(tree.root.findAllByProps({ testID: "workspace-drawer" }).length).toBe(0);
  expect(threads().length).toBe(1);
  await hardwareBack();
  expect(threads().length).toBe(0);
});

it("swipes back from the edge over a thread, and opens the sidebar over the chat", async () => {
  await openAgent("x");
  expect(mockEdgeSwipe.enabled).toBe(true);
  await run(mockEdgeSwipe.run);
  expect(threads().length).toBe(0);
  expect(tree.root.findAllByProps({ testID: "workspace-drawer" }).length).toBe(0);
  await run(mockEdgeSwipe.run);
  expect(tree.root.findAllByProps({ testID: "workspace-drawer" }).length).toBeGreaterThan(0);
});

it("opens from the title sheet's list of agents", async () => {
  await run(() =>
    tree.root.findByType(ChatHeader).props.onOpenThread!({ id: "x", name: "x" }, { listed: true }),
  );
  expect(shown().map((node) => node.props.agent.id)).toEqual(["x"]);
});

it.each(["New chat", "another chat", "this chat"])(
  "closes the thread on going to %s, and does not bring it back",
  async (to) => {
    await openAgent("x");
    if (to === "New chat") await press(to);
    else {
      await press("Open sidebar");
      const target = mockChats[to === "another chat" ? 1 : 0];
      await run(() => tree.root.findByType(WorkspaceSidebar).props.open(target));
    }
    expect(threads().length).toBe(0);
    await press("Open sidebar");
    await run(() => tree.root.findByType(WorkspaceSidebar).props.open(mockChats[0]));
    expect(threads().length).toBe(0);
    expect(hidden(conversation())).toBe(false);
  },
);

it("does not pull the person out of a thread when a branch is ready", async () => {
  let answer!: (value: unknown) => void;
  mockBranch.mockReturnValue(new Promise((resolve) => (answer = resolve)));
  await run(() => conversation().props.onBranch!("a", "message"));
  await openAgent("x");
  await run(() => answer({ chat: chatNamed("branch") }));
  expect(shown().map((node) => node.props.agent.id)).toEqual(["x"]);
  expect(conversation().props.chat.id).toBe("a");
  expect(tree.root.findByType(ChatNoticeBar).props.notice).toMatchObject({
    message: "Branch created",
    action: { label: "Open" },
  });
});

it("jumps to the bottom of what is in front, and back in the chat, of the chat", async () => {
  const inChat = jest.fn();
  const inThread = jest.fn();
  const publish = (id: string, jumpToBottom: () => void) =>
    run(() =>
      conversation().props.onTranscriptNavigationChange!(id, {
        canJumpToBottom: true,
        jumpToBottom,
      }),
    );
  const jump = (node: ReactTestInstance) =>
    run(() => node.props.transcriptJumpControls.props.onJumpToBottom());
  await publish("a", inChat);
  await openAgent("x");
  expect(shown()[0].props.transcriptJumpControls).toBeUndefined();
  await publish("x", inThread);
  expect(conversation().props.transcriptJumpControls).toBeUndefined();
  await jump(shown()[0]);
  expect([inChat, inThread].map((mock) => mock.mock.calls.length)).toEqual([0, 1]);
  await run(shown()[0].props.onBack);
  await jump(conversation());
  expect([inChat, inThread].map((mock) => mock.mock.calls.length)).toEqual([1, 1]);
});

it("tells the thread when its chat is no longer available", async () => {
  await openAgent("x");
  // The pane runs to the edge of the screen, so the thread clears the tab bar itself.
  expect(shown()[0].props.bottomInset).toBe(83);
  expect(shown()[0].props.unavailable).toBe(false);
  mockGet.mockRejectedValue(new ConnectError("gone", Code.NotFound));
  const inner = tree.root
    .findAllByType(QueryClientProvider)
    .map((node) => node.props.client as QueryClient)
    .find((client) => client !== outer)!;
  await run(() => void inner.invalidateQueries({ queryKey: ["chat-detail", "a"] }));
  await flush();
  expect(shown()[0].props.unavailable).toBe(true);
});
