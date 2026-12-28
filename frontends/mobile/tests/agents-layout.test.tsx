import { beforeEach, expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import HomeScreen from "../app/index";
import { KeyboardAvoidingView, TextInput } from "react-native";

let mockWidth = 466;
let mockSideInset = 0;
let mockReadOnly = false;
let mockOrgId = "org-a";
const mockLoad = jest.fn<(...args: string[]) => Promise<string>>(() => Promise.resolve("chat-1"));
const mockChat = { id: "chat-1", title: "Review the launch" };
const mockOpen = jest.fn();
const mockInbox = jest.fn();

jest.mock("react-native/Libraries/Utilities/useWindowDimensions", () => ({
  default: () => ({ width: mockWidth }),
}));
jest.mock("react-native-safe-area-context", () => ({
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
  useSafeAreaInsets: () => ({ left: mockSideInset, right: mockSideInset, top: 0, bottom: 0 }),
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
  useQuery: () => ({ data: { chats: [mockChat] } }),
  useQueryClient: () => ({}),
}));
jest.mock("../src/components/agent-history", () => ({ AgentHistory: () => null }));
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
  mockReadOnly = false;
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
  const rail = () => tree.root.findByType(KeyboardAvoidingView).props.children[0];
  expect(
    rail().props.style.some((style: object | false | null) => style && "display" in style),
  ).toBe(true);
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
      .props.children[0].props.style.some(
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
  expect(
    tree.root.findByProps({ accessibilityLabel: "Show sidebar" }).props.accessibilityState.expanded,
  ).toBe(false);

  mockWidth = 466;
  await act(async () => {
    tree.update(<HomeScreen />);
  });
  await tap("History and Inbox");
  expect(railHidden()).toBe(false);
  await tap("Back to conversation");
  expect(railHidden()).toBe(true);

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
