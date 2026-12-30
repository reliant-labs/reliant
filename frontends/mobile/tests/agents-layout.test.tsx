import { beforeEach, expect, it, jest } from "@jest/globals";
import { Stack } from "expo-router";
import { act, create } from "react-test-renderer";
import HomeScreen from "../app/index";
import { KeyboardAvoidingView, StyleSheet, TextInput } from "react-native";
import { ChatSearch } from "../src/components/chat-search";

let mockWidth = 466;
let mockSideInset = 0;
let mockReadOnly = false;
let mockTop = 0;
let mockBottom = 0;
let mockOrgId = "org-a";
const mockLoad = jest.fn<(...args: string[]) => Promise<string>>(() => Promise.resolve("chat-1"));
const mockChat = { id: "chat-1", title: "Review the launch" };
const mockOpen = jest.fn();
const mockInbox = jest.fn();
const mockQueries = jest.fn<(key: string[], enabled?: boolean) => void>();

jest.mock("expo-router/react-navigation", () => ({ useHeaderHeight: () => 0 }));
jest.mock("expo-router", () => {
  const { Pressable } = jest.requireActual<typeof import("react-native")>("react-native");
  const Toolbar = Object.assign(({ children }: { children: React.ReactNode }) => children, {
    Button: (props: { accessibilityLabel: string; onPress: () => void }) => (
      <Pressable {...props} />
    ),
  });
  return { Stack: { Screen: () => null, Toolbar } };
});

jest.mock("react-native/Libraries/Utilities/useWindowDimensions", () => ({
  default: () => ({ width: mockWidth }),
}));
jest.mock("react-native-safe-area-context", () => ({
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
  useSafeAreaInsets: () => ({
    left: mockSideInset,
    right: mockSideInset,
    top: mockTop,
    bottom: mockBottom,
  }),
}));
jest.mock("../src/lib/auth/use-auth", () => ({
  useAuth: () => ({
    isAuthenticated: true,
    identity: { subject: "user", readOnly: mockReadOnly, orgId: mockOrgId },
    logout: jest.fn(),
  }),
}));
jest.mock("../src/lib/chats", () => ({
  chats: { getChat: () => Promise.resolve({ chat: mockChat }) },
}));
jest.mock("../src/lib/last-conversation", () => ({
  loadLastConversation: (...args: string[]) => mockLoad(...args),
  saveLastConversation: jest.fn(),
}));
jest.mock("../src/lib/notification-routing", () => ({
  subscribeNotificationTarget: () => jest.fn(),
}));
jest.mock("@tanstack/react-query", () => ({
  useQuery: (options: { queryKey: string[]; enabled?: boolean }) => {
    mockQueries(options.queryKey, options.enabled);
    return {
      data: options.queryKey[0] === "chat-detail" ? mockChat : { chats: [mockChat], projects: [] },
    };
  },
  useQueryClient: () => ({}),
}));
jest.mock("../src/components/inbox", () => ({
  useChatInbox: (enabled: boolean) => {
    mockInbox(enabled);
    return {};
  },
  ChatInbox: () => null,
}));
jest.mock("../src/components/new-chat", () => ({ NewChat: () => null }));
jest.mock("../src/components/read-only-landing", () => ({ ReadOnlyLanding: () => null }));
jest.mock("../src/components/native-icon", () => ({
  NativeIcon: () => null,
  NativeIconButton: ({
    label,
    onPress,
    expanded,
  }: {
    label: string;
    onPress: () => void;
    expanded?: boolean;
  }) => {
    const { Pressable } = jest.requireActual<typeof import("react-native")>("react-native");
    return (
      <Pressable accessibilityLabel={label} accessibilityState={{ expanded }} onPress={onPress} />
    );
  },
}));
jest.mock("../src/components/conversation", () => {
  const { TextInput } = jest.requireActual<typeof import("react-native")>("react-native");
  const { useEffect, useState } = jest.requireActual<typeof import("react")>("react");
  function Conversation({ chat }: { chat: { id: string } }) {
    const [draft, setDraft] = useState("");
    useEffect(() => {
      mockOpen(chat.id);
    }, [chat.id]);
    return <TextInput accessibilityLabel="Agent draft" value={draft} onChangeText={setDraft} />;
  }
  return { Conversation };
});

beforeEach(() => {
  mockWidth = 466;
  mockSideInset = 0;
  mockOpen.mockClear();
  mockLoad.mockClear();
  mockQueries.mockClear();
  mockReadOnly = false;
  mockTop = 0;
  mockBottom = 0;
  mockOrgId = "org-a";
});

it("isolates read-only organizations and hides new chat", async () => {
  mockReadOnly = true;
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen />);
  });
  expect(tree.root.findAllByProps({ accessibilityLabel: "New chat" })).toHaveLength(0);
  expect(tree.root.findAllByProps({ accessibilityLabel: "Inbox" })).toHaveLength(0);
  expect(mockInbox).toHaveBeenLastCalledWith(false);
  expect(mockLoad).toHaveBeenCalledWith(JSON.stringify(["user", "org-a"]));
  mockOrgId = "org-b";
  await act(async () => {
    tree.update(<HomeScreen />);
  });
  expect(mockLoad).toHaveBeenCalledWith(JSON.stringify(["user", "org-b"]));
  expect(mockOpen).toHaveBeenCalledTimes(2);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
  );
  expect(tree.root.findAllByProps({ accessibilityLabel: "Runs" })).toHaveLength(0);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Search chats" }).props.onPress(),
  );
  await act(async () => tree.root.findByType(ChatSearch).props.onChange("launch"));
  expect(tree.root.findByType(ChatSearch).props.chats).toEqual([mockChat]);
  expect(tree.root.findByType(ChatSearch).props.scopeLabel).toBe("Recent chats only");
  expect(
    mockQueries.mock.calls
      .filter(([key]) => key[0] === "search-chats")
      .every(([, enabled]) => !enabled),
  ).toBe(true);
  act(() => tree.unmount());
});

it("puts native navigation on the left and search and compose on the right at either width", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen />);
  });
  const toolbarActions = () =>
    tree.root
      .findAllByType(Stack.Toolbar)
      .map((toolbar) => [
        toolbar.props.placement,
        toolbar.findAllByType(Stack.Toolbar.Button).map((node) => node.props.accessibilityLabel),
      ]);
  const rightActions = ["right", ["Search chats", "New chat"]];
  expect(toolbarActions()).toEqual([["left", ["Open sidebar"]], rightActions]);
  mockWidth = 834;
  mockSideInset = 8;
  mockTop = 54;
  mockBottom = 30;
  await act(async () => tree.update(<HomeScreen />));
  expect(toolbarActions()).toEqual([["left", ["Hide sidebar"]], rightActions]);
  expect(tree.root.findByType(Stack.Screen).props.options.title).toBe("");
  const {
    style,
    children: [rail, pane],
  } = tree.root.findByType(KeyboardAvoidingView).props.children.props;
  expect(StyleSheet.flatten(style).paddingTop).toBeUndefined();
  expect(StyleSheet.flatten(rail.props.style)).toMatchObject({
    paddingTop: 54,
    paddingBottom: 30,
    paddingLeft: 8,
    backgroundColor: expect.any(String),
  });
  expect(StyleSheet.flatten(pane.props.style)).toMatchObject({
    paddingTop: 54,
    paddingLeft: 0,
    paddingRight: 8,
  });
  act(() => tree.unmount());
});

it("keeps the same mounted conversation and draft as Duo crosses the split breakpoint", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen />);
  });
  const draft = () =>
    tree.root
      .findAllByType(TextInput)
      .find((node) => node.props.accessibilityLabel === "Agent draft")!;
  const rail = () => tree.root.findByType(KeyboardAvoidingView).props.children.props.children[0];
  expect(rail()).toBeNull();
  await act(async () => {
    draft().props.onChangeText("Keep this draft");
  });
  mockWidth = 669;
  mockSideInset = 7;
  await act(async () => {
    tree.update(<HomeScreen />);
  });
  expect(rail().props.style.some((style: object | false | null) => style && "width" in style)).toBe(
    true,
  );
  expect(draft().props.value).toBe("Keep this draft");
  mockWidth = 466;
  mockSideInset = 0;
  await act(async () => {
    tree.update(<HomeScreen />);
  });
  expect(draft().props.value).toBe("Keep this draft");
  expect(mockOpen.mock.calls).toEqual([["chat-1"]]);
  act(() => tree.unmount());
});

it("toggles the wide sidebar without losing a draft, including after folding down", async () => {
  mockWidth = 834;
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen />);
  });
  const railHidden = () =>
    tree.root
      .findByType(KeyboardAvoidingView)
      .props.children.props.children[0].props.style.some(
        (style: { display?: string } | false | null) => style && style.display === "none",
      );
  const draft = () =>
    tree.root
      .findAllByType(TextInput)
      .find((node) => node.props.accessibilityLabel === "Agent draft")!;
  const tap = async (label: string) => {
    await act(async () => {
      tree.root.findByProps({ accessibilityLabel: label }).props.onPress();
    });
  };
  expect(railHidden()).toBe(false);
  await act(async () => {
    draft().props.onChangeText("A draft in full-screen chat");
  });
  await tap("Hide sidebar");
  expect(railHidden()).toBe(true);
  expect(tree.root.findByProps({ accessibilityLabel: "Show sidebar" }).props.onPress).toEqual(
    expect.any(Function),
  );

  mockWidth = 466;
  await act(async () => {
    tree.update(<HomeScreen />);
  });
  await tap("Open sidebar");
  expect(tree.root.findAllByProps({ testID: "workspace-drawer" }).length).toBeGreaterThan(0);
  expect(tree.root.findAllByProps({ accessibilityLabel: "Close sidebar" })).toHaveLength(0);
  await tap("Hide sidebar");
  expect(tree.root.findAllByProps({ testID: "workspace-drawer" })).toHaveLength(0);

  mockWidth = 669;
  await act(async () => {
    tree.update(<HomeScreen />);
  });
  expect(railHidden()).toBe(true);
  await tap("Show sidebar");
  expect(railHidden()).toBe(false);
  expect(draft().props.value).toBe("A draft in full-screen chat");
  expect(mockOpen.mock.calls).toEqual([["chat-1"]]);
  act(() => tree.unmount());
});
