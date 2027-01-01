import { beforeEach, expect, it, jest } from "@jest/globals";
import { Stack } from "expo-router";
import { act, create } from "react-test-renderer";
import HomeScreen from "../src/workspace-screen";
import { KeyboardAvoidingView, Platform, StyleSheet, TextInput } from "react-native";
import { ChatSearch } from "../src/components/chat-search";
import { ChatInbox } from "../src/components/inbox";
import { NewChat, type NewChatHandle } from "../src/components/new-chat";
import { ShellContext, type Shell } from "../src/shell/context";
import { saveOrganizationPreference } from "../src/lib/organization-preference";
import { TranscriptJumpControls } from "../src/components/transcript-jump-controls";
import { ProjectPicker } from "../src/components/workspace-panels";
import { WorkspaceSidebar } from "../src/components/workspace-sidebar";
import { Conversation, type TranscriptNavigation } from "../src/components/conversation";

let mockModelId = "iPhone18,3";
let mockWidth = 466;
let mockHeight = 950;
let mockRightInset: number | undefined;
let mockSideInset = 0;
let mockReadOnly = false;
let mockPersonMode = false;
let mockMemberships:
  | { organizations: { id: string; name: string; isDefault: boolean }[]; defaultOrgId: string }
  | undefined;
let mockTop = 0;
let mockBottom = 0;
let mockOrgId = "org-a";
const mockLoad = jest.fn<(...args: string[]) => Promise<string>>(() => Promise.resolve("chat-1"));
const mockChat = { id: "chat-1", title: "Review the launch" };
const mockOpen = jest.fn();
const mockInbox = jest.fn();
const mockQueries = jest.fn<(key: string[], enabled?: boolean) => void>();
const mockInvalidate = jest.fn();
const mockRegisterToolbar = jest.fn();
let mockProjects: { id: string; name: string; systemGeneralChat?: boolean }[] = [];
let mockFilterAll = false;
let mockRecentChats: object[] | undefined;
let mockSidebarProjects: string | undefined;
let mockGroups: { id: string; name: string; memberProjectIds: string[] }[] | undefined;
let mockSearch: { data?: { chats: object[] }; isPending: boolean; isError: boolean } | undefined;

jest.mock("../src/lib/recent-machine-filter", () => ({
  useRecentMachineFilter: ({ chats }: { chats: unknown[] }) => ({
    chats: mockFilterAll ? [] : chats,
    menu: undefined,
  }),
}));

jest.mock("expo-device", () => ({
  isDevice: true,
  get modelId() {
    return mockModelId;
  },
}));
jest.mock("expo-router/react-navigation", () => ({ useHeaderHeight: () => 60 }));
jest.mock("expo-router", () => {
  const { Pressable } = jest.requireActual<typeof import("react-native")>("react-native");
  const { useLayoutEffect } = jest.requireActual<typeof import("react")>("react");
  const Toolbar = Object.assign(
    ({ children }: { children: React.ReactNode }) => {
      // Expo Router re-registers the stack options when toolbar children change.
      useLayoutEffect(() => {
        mockRegisterToolbar(children);
      }, [children]);
      return children;
    },
    {
      Button: (props: { accessibilityLabel: string; onPress: () => void }) => (
        <Pressable {...props} />
      ),
    },
  );
  return { Stack: { Screen: () => null, Toolbar } };
});

jest.mock("react-native/Libraries/Utilities/useWindowDimensions", () => ({
  default: () => ({ width: mockWidth, height: mockHeight }),
}));
jest.mock("react-native-safe-area-context", () => ({
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
  useSafeAreaInsets: () => ({
    left: mockSideInset,
    right: mockRightInset ?? mockSideInset,
    top: mockTop,
    bottom: mockBottom,
  }),
}));
jest.mock("../src/lib/auth/person", () => ({
  get PERSON_MODE() {
    return mockPersonMode;
  },
}));
jest.mock("../src/lib/organization-preference", () => ({
  loadOrganizationPreference: () => Promise.resolve(null),
  saveOrganizationPreference: jest.fn(),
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
jest.mock("../src/lib/query-client", () => ({
  createQueryClient: () => ({ cancelQueries: jest.fn(), clear: jest.fn() }),
}));
jest.mock("@tanstack/react-query", () => ({
  QueryClientProvider: ({ children }: { children: React.ReactNode }) => children,
  useQuery: (options: { queryKey: string[]; enabled?: boolean }) => {
    mockQueries(options.queryKey, options.enabled);
    if (options.queryKey[0] === "search-chats" && mockSearch) return mockSearch;
    if (options.queryKey[0] === "project-groups" && mockGroups)
      return { data: { groups: mockGroups } };
    if (options.queryKey[0] === "sidebar-projects")
      return { data: { setting: { value: mockSidebarProjects } } };
    if (options.queryKey[0] === "recent-chats" && mockRecentChats)
      return { data: { chats: mockRecentChats, projects: mockProjects } };
    return {
      isSuccess: options.queryKey[0] === "my-organizations" && !!mockMemberships,
      data:
        options.queryKey[0] === "my-organizations"
          ? mockMemberships
          : options.queryKey[0] === "chat-detail"
            ? mockChat
            : { chats: [mockChat], projects: mockProjects, runs: [] },
    };
  },
  useQueryClient: () => ({ invalidateQueries: mockInvalidate }),
}));
jest.mock("../src/components/inbox", () => ({
  useChatInbox: (enabled: boolean) => {
    mockInbox(enabled);
    return {};
  },
  ChatInbox: () => null,
}));
jest.mock("../src/components/new-chat", () => ({
  NewChat: ({ ref }: { ref: React.Ref<NewChatHandle> }) => {
    const { useImperativeHandle } = jest.requireActual<typeof import("react")>("react");
    useImperativeHandle(
      ref,
      () => ({
        changeProject: (_id, accept) => accept?.(),
        changeGroup: (_id, accept) => accept?.(),
      }),
      [],
    );
    return null;
  },
}));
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
  function Conversation({
    chat,
    transcriptJumpControls,
  }: {
    chat: { id: string };
    transcriptJumpControls?: React.ReactNode;
  }) {
    const [draft, setDraft] = useState("");
    useEffect(() => {
      mockOpen(chat.id);
    }, [chat.id]);
    return (
      <>
        {transcriptJumpControls}
        <TextInput accessibilityLabel="Agent draft" value={draft} onChangeText={setDraft} />
      </>
    );
  }
  return { Conversation };
});

beforeEach(() => {
  mockModelId = "iPhone18,3";
  mockWidth = 466;
  mockHeight = 950;
  mockRightInset = undefined;
  mockSideInset = 0;
  mockOpen.mockClear();
  mockLoad.mockClear();
  mockQueries.mockClear();
  mockReadOnly = false;
  mockRecentChats = undefined;
  mockSidebarProjects = undefined;
  mockGroups = undefined;
  mockSearch = undefined;
  mockPersonMode = false;
  mockMemberships = undefined;
  mockTop = 0;
  mockBottom = 0;
  mockOrgId = "org-a";
  mockProjects = [];
  mockFilterAll = false;
  mockInvalidate.mockClear();
});

it("does not re-register the native toolbar on an unrelated workspace render", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen />);
  });
  expect(mockOpen).toHaveBeenCalledWith("chat-1");
  mockRegisterToolbar.mockClear();

  mockFilterAll = true;
  await act(async () => tree.update(<HomeScreen />));
  expect(mockRegisterToolbar).not.toHaveBeenCalled();

  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
  );
  expect(mockRegisterToolbar).toHaveBeenCalled();
  act(() => tree.unmount());
});

it("retains the selected chat and draft through route history", async () => {
  const navigate = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen pathname="/" navigate={navigate} />);
  });
  expect(mockOpen).toHaveBeenCalledTimes(1);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Agent draft" }).props.onChangeText("unsent"),
  );
  await act(async () => tree.update(<HomeScreen pathname="/inbox" navigate={navigate} />));
  expect(tree.root.findAllByType(ChatInbox)).toHaveLength(1);
  await act(async () => tree.update(<HomeScreen pathname="/workflows/runs" navigate={navigate} />));
  await act(async () => tree.update(<HomeScreen pathname="/" navigate={navigate} />));
  expect(tree.root.findByProps({ accessibilityLabel: "Agent draft" }).props.value).toBe("unsent");
  expect(mockOpen).toHaveBeenCalledTimes(1);
  expect(navigate).not.toHaveBeenCalled();
  act(() => tree.unmount());
});

it("pushes only user-selected route changes, not Settings", async () => {
  const navigate = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen pathname="/" navigate={navigate} />);
  });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
  );
  await act(async () => tree.root.findByType(WorkspaceSidebar).props.onInbox());
  expect(navigate).toHaveBeenCalledTimes(1);
  expect(navigate).toHaveBeenCalledWith("/inbox");
  await act(async () => tree.update(<HomeScreen pathname="/inbox" navigate={navigate} />));
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
  );
  await act(async () => tree.root.findByType(WorkspaceSidebar).props.onRuns());
  expect(navigate).toHaveBeenCalledTimes(2);
  expect(navigate).toHaveBeenLastCalledWith("/workflows/runs");
  await act(async () => tree.update(<HomeScreen pathname="/workflows/runs" navigate={navigate} />));
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
  );
  await act(async () => tree.root.findByType(WorkspaceSidebar).props.onRuns());
  expect(navigate).toHaveBeenCalledTimes(2);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
  );
  await act(async () => tree.root.findByType(WorkspaceSidebar).props.onSettings());
  expect(navigate).toHaveBeenCalledTimes(2);
  await act(async () => tree.update(<HomeScreen pathname="/" navigate={navigate} />));
  expect(navigate).toHaveBeenCalledTimes(2);
  expect(tree.root.findByProps({ accessibilityLabel: "Agent draft" })).toBeTruthy();
  act(() => tree.unmount());
});

it("replaces read-only protected routes without fetching Inbox or Runs", async () => {
  mockReadOnly = true;
  const replace = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen pathname="/inbox" replace={replace} />);
  });
  expect(replace).toHaveBeenCalledTimes(1);
  expect(replace).toHaveBeenCalledWith("/");
  expect(tree.root.findAllByType(ChatInbox)).toHaveLength(0);
  expect(mockInbox).toHaveBeenLastCalledWith(false);
  act(() => tree.unmount());
});

it("does not restore a prior chat on an initial Inbox route", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen pathname="/inbox" />);
  });
  expect(mockLoad).not.toHaveBeenCalled();
  expect(tree.root.findAllByType(ChatInbox)).toHaveLength(1);
  act(() => tree.unmount());
});

it("switches organization without restoring the prior conversation", async () => {
  mockPersonMode = true;
  mockMemberships = {
    organizations: [
      { id: "a", name: "Acme", isDefault: true },
      { id: "b", name: "Beta", isDefault: false },
    ],
    defaultOrgId: "a",
  };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen />);
  });
  expect(mockOpen).toHaveBeenCalledWith("chat-1");
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
  );
  await act(async () => tree.root.findByProps({ label: "Acme" }).props.onPress());
  await act(async () => tree.root.findByProps({ label: "Beta" }).props.onPress());
  expect(tree.root.findAllByType(Conversation)).toHaveLength(0);
  expect(tree.root.findByType(NewChat).props.orgId).toBe("b");
  expect(mockOpen).toHaveBeenCalledTimes(1);
  act(() => tree.unmount());
});

it("keeps Inbox open and forgets a revoked org selection on membership refresh", async () => {
  mockPersonMode = true;
  const acme = { id: "a", name: "Acme", isDefault: true };
  const beta = { id: "b", name: "Beta", isDefault: false };
  mockMemberships = { organizations: [acme, beta], defaultOrgId: "a" };
  const save = jest.mocked(saveOrganizationPreference);
  save.mockClear();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen />);
  });
  const openSidebar = () =>
    act(async () => tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress());
  await openSidebar();
  await act(async () => tree.root.findByProps({ label: "Acme" }).props.onPress());
  await act(async () => tree.root.findByProps({ label: "Beta" }).props.onPress());
  expect(save).toHaveBeenLastCalledWith("user", "b");
  await openSidebar();
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Inbox" }).props.onPress());
  expect(tree.root.findAllByType(ChatInbox)).toHaveLength(1);

  mockMemberships = { organizations: [acme], defaultOrgId: "a" };
  await act(async () => tree.update(<HomeScreen />));
  expect(tree.root.findAllByType(ChatInbox)).toHaveLength(1);
  expect(save).toHaveBeenLastCalledWith("user", null);

  mockMemberships = { organizations: [acme, beta], defaultOrgId: "a" };
  await act(async () => tree.update(<HomeScreen />));
  expect(tree.root.findAllByType(ChatInbox)).toHaveLength(1);
  expect(mockOpen).toHaveBeenCalledTimes(1);
  await openSidebar();
  expect(tree.root.findByProps({ label: "Acme" })).toBeDefined();
  act(() => tree.unmount());
});

it("opens a new general chat and returns recents to All projects", async () => {
  const project = { id: "project", name: "Project" };
  mockProjects = [project, { id: "backing", name: "General chats", systemGeneralChat: true }];
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen />);
  });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
  );
  await act(async () => tree.root.findByProps({ accessibilityLabel: "Projects" }).props.onPress());
  const picker = tree.root.findByType(ProjectPicker);
  expect(picker.props.projects).toEqual([project]);
  await act(async () => picker.props.onPick(project.id));
  expect(tree.root.findByType(NewChat).props.initialProjectId).toBe(project.id);
  await act(async () => {
    tree.root.findByType(NewChat).props.onStart({ id: "general", generalChat: true });
  });
  expect(mockOpen).toHaveBeenLastCalledWith("general");
  expect(tree.root.findByType(NewChat).props.initialProjectId).toBeUndefined();
  expect(mockInvalidate).toHaveBeenCalledWith({ queryKey: ["recent-chats"] });
  act(() => tree.unmount());
});

it("puts transcript jumps on Duo’s right rail in either posture without losing the chat", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen />);
  });
  const nav: TranscriptNavigation = {
    canJumpToBottom: true,
    jumpToBottom: jest.fn(),
  };
  const publish = (id: string) =>
    tree.root.findByType(Conversation).props.onTranscriptNavigationChange(id, nav);
  await act(async () => publish("other-chat"));
  expect(tree.root.findAllByType(TranscriptJumpControls)).toHaveLength(0);
  await act(async () => publish(mockChat.id));
  expect(tree.root.findAllByType(TranscriptJumpControls)).toHaveLength(1);
  expect(tree.root.findAllByProps({ testID: "duo-transcript-rail" })).toHaveLength(0);

  mockModelId = "iPhone19,4";
  mockHeight = 678;
  mockRightInset = 82;
  await act(async () => tree.update(<HomeScreen />));
  const rightToolbar = () =>
    tree.root.findAllByType(Stack.Toolbar).find((toolbar) => toolbar.props.placement === "right")!;
  const nativeButtons = () => rightToolbar().findAllByType(Stack.Toolbar.Button);
  expect(nativeButtons().map((button) => button.props.accessibilityLabel)).toEqual([
    "Search chats",
    "New chat",
    "Scroll to bottom",
  ]);
  const directChildren = rightToolbar().props.children.filter(Boolean);
  expect(directChildren.at(-1).type).toBe(Stack.Toolbar.Button);
  expect(tree.root.findAllByType(TranscriptJumpControls)).toHaveLength(0);
  await act(async () => nativeButtons()[2].props.onPress());
  expect(nav.jumpToBottom).toHaveBeenCalledTimes(1);
  await act(async () =>
    tree.root
      .findByType(Conversation)
      .props.onTranscriptNavigationChange(mockChat.id, { ...nav, canJumpToBottom: false }),
  );
  expect(nativeButtons()[2].props.disabled).toBe(true);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Search chats" }).props.onPress(),
  );
  expect(tree.root.findAllByProps({ accessibilityLabel: "Scroll to bottom" })).toHaveLength(0);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Cancel search" }).props.onPress(),
  );

  mockWidth = 951;
  mockHeight = 669;
  mockRightInset = 82;
  await act(async () => tree.update(<HomeScreen />));
  expect(tree.root.findAllByProps({ testID: "duo-transcript-rail" })).toHaveLength(0);
  expect(nativeButtons().at(-1)!.props.accessibilityLabel).toBe("Scroll to bottom");

  mockWidth = 669;
  mockHeight = 951;
  mockRightInset = 0;
  await act(async () => tree.update(<HomeScreen />));
  expect(tree.root.findAllByType(TranscriptJumpControls)).toHaveLength(1);
  expect(tree.root.findAllByProps({ testID: "duo-transcript-rail" })).not.toHaveLength(0);
  expect(nativeButtons()).toHaveLength(0);

  mockModelId = "iPad17,3";
  mockWidth = 834;
  mockHeight = 1194;
  mockRightInset = 0;
  await act(async () => tree.update(<HomeScreen />));
  expect(tree.root.findAllByType(TranscriptJumpControls)).toHaveLength(1);
  expect(tree.root.findAllByProps({ testID: "duo-transcript-rail" })).toHaveLength(0);
  expect(mockOpen.mock.calls).toEqual([[mockChat.id]]);
  act(() => tree.unmount());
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

it("orders search by the shared rule through loading, errors, empty queries and org changes", async () => {
  jest.useFakeTimers();
  const recent = [
    { id: "untitled", title: "", lastActive: "2027-01-01T00:00:01Z" },
    { id: "launch", title: "Launch checks", lastActive: "2027-01-01T00:00:02Z" },
  ];
  const hits = [
    { id: "older", title: "launch", lastActive: "2027-01-01T00:00:03Z" },
    { id: "newer", title: "launch", lastActive: "2027-01-01T00:00:04Z" },
  ];
  mockRecentChats = recent;
  mockSearch = { isPending: true, isError: false };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen />);
  });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Search chats" }).props.onPress(),
  );
  const search = () => tree.root.findByType(ChatSearch).props;
  const ids = () => search().chats.map((chat: { id: string }) => chat.id);
  // Nothing typed: the recent chats, in the order the server listed them.
  expect(ids()).toEqual(["untitled", "launch"]);
  // Typed, not yet asked: no stale rows, and it says it is searching.
  await act(async () => search().onChange("launch"));
  expect([ids(), search().loading, search().failed]).toEqual([[], true, false]);
  mockSearch = { data: { chats: hits }, isPending: false, isError: false };
  await act(async () => jest.advanceTimersByTime(200));
  expect([ids(), search().loading, search().failed]).toEqual([["newer", "older"], false, false]);
  // A failed search offers a retry, not title matches.
  mockSearch = { isPending: false, isError: true };
  await act(async () => tree.update(<HomeScreen />));
  expect([ids(), search().failed]).toEqual([[], true]);
  await act(async () => search().onChange("  "));
  expect([ids(), search().failed]).toEqual([["untitled", "launch"], false]);
  // Switching to a read-only organization matches titles among its recents.
  mockReadOnly = true;
  mockOrgId = "org-b";
  await act(async () => tree.update(<HomeScreen />));
  if (!tree.root.findAllByType(ChatSearch).length) {
    await act(async () =>
      tree.root.findByProps({ accessibilityLabel: "Search chats" }).props.onPress(),
    );
  }
  await act(async () => search().onChange("UNTITLED"));
  expect([ids(), search().failed]).toEqual([["untitled"], false]);
  act(() => tree.unmount());
  jest.useRealTimers();
});

it("keeps search recents independent of the sidebar machine filter", async () => {
  mockFilterAll = true;
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen />);
  });
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
  );
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Search chats" }).props.onPress(),
  );
  expect(tree.root.findByType(ChatSearch).props.chats).toEqual([mockChat]);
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
    paddingTop: 60,
    paddingBottom: 30,
    paddingLeft: 8,
    backgroundColor: expect.any(String),
  });
  expect(StyleSheet.flatten(pane.props.style)).toMatchObject({
    paddingTop: 60,
    paddingLeft: 0,
    paddingRight: 8,
  });
  act(() => tree.unmount());
});

it("aligns the conversation beside the status bar and moves actions left on portrait Duo", async () => {
  mockModelId = "iPhone19,4";
  mockWidth = 669;
  mockHeight = 951;
  mockTop = 12;
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen />);
  });
  const leftActions = () =>
    tree.root
      .findAllByType(Stack.Toolbar)
      .find((node) => node.props.placement === "left")!
      .findAllByType(Stack.Toolbar.Button)
      .map((node) => node.props.accessibilityLabel);
  const content = () => tree.root.findByType(KeyboardAvoidingView).props.children;
  const chatTop = () => StyleSheet.flatten(content().props.children[1].props.style).paddingTop;
  expect(leftActions()).toEqual(["Hide sidebar", "Search chats", "New chat"]);
  expect(chatTop()).toBe(0);

  await act(async () => {
    tree.root.findByProps({ accessibilityLabel: "Hide sidebar" }).props.onPress();
  });
  expect(leftActions()).toEqual(["Show sidebar"]);
  expect(chatTop()).toBe(60);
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

it("leaves Settings to the More tab when there is one", async () => {
  const settings = async (value: Shell | null) => {
    let tree!: ReturnType<typeof create>;
    await act(async () => {
      tree = create(
        <ShellContext.Provider value={value}>
          <HomeScreen />
        </ShellContext.Provider>,
      );
    });
    await act(async () =>
      tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
    );
    expect(tree.root.findAllByProps({ accessibilityLabel: "Runs" })).not.toHaveLength(0);
    const found = tree.root.findAllByProps({ accessibilityLabel: "Settings" }).length > 0;
    act(() => tree.unmount());
    return found;
  };
  expect(await settings(null)).toBe(true);
  expect(
    await settings({
      selected: "agents",
      agentsVisible: true,
      trailingInset: 0,
      leadingInset: 0,
      session: null,
      publish: () => {},
      revealAgents: () => {},
    }),
  ).toBe(false);
});

// Android draws edge to edge, so the window keeps its height under the keyboard
// and the composer has to move itself.
it("keeps the composer above the keyboard on Android", async () => {
  const os = jest.replaceProperty(Platform, "OS", "android");
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen />);
  });
  expect(tree.root.findByType(KeyboardAvoidingView).props.behavior).toBe("padding");
  act(() => tree.unmount());
  os.restore();
});

it("keeps closed workspaces and hidden projects out of the sidebar's list, not out of search", async () => {
  mockWidth = 950;
  mockRecentChats = [
    { id: "open", title: "Open", projectId: "app" },
    { id: "done", title: "Done", projectId: "app", worktree: { id: "w", status: 2 } },
    { id: "hidden", title: "Hidden", projectId: "hid" },
  ];
  mockSidebarProjects = JSON.stringify({ "": { hidden: ["hid"] } });
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen />);
  });
  const listed = tree.root.findByType(WorkspaceSidebar).props.chats as { id: string }[];
  expect(listed.map((chat) => chat.id)).toEqual(["open"]);
  act(() => tree.root.findByProps({ accessibilityLabel: "Search chats" }).props.onPress());
  const found = tree.root.findByType(ChatSearch).props.chats as { id: string }[];
  expect(found.map((chat) => chat.id)).toEqual(["open", "done", "hidden"]);
  act(() => tree.unmount());
});

it("searches the chats the sidebar's scope lists, so one project leaves a group's out", async () => {
  jest.useFakeTimers();
  mockWidth = 950;
  mockProjects = [{ id: "app", name: "App" }];
  mockGroups = [{ id: "both", name: "Both", memberProjectIds: ["app"] }];
  const own = { id: "own", title: "launch", projectId: "app", lastActive: "2027-01-01T00:00:02Z" };
  const grouped = {
    ...own,
    id: "grouped",
    projectGroupId: "both",
    lastActive: "2027-01-01T00:00:01Z",
  };
  // Its group is not the person's to see, so its project lists it.
  const unseen = {
    ...grouped,
    id: "unseen",
    projectGroupId: "gone",
    lastActive: "2027-01-01T00:00:00Z",
  };
  mockRecentChats = [own, grouped, unseen];
  mockSearch = {
    data: { chats: [own, grouped, unseen] },
    isPending: false,
    isError: false,
  };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<HomeScreen />);
  });
  const ids = () =>
    (tree.root.findByType(ChatSearch).props.chats as { id: string }[]).map((chat) => chat.id);
  // What search offers with nothing typed, then what it finds.
  const found = async () => {
    await act(async () =>
      tree.root.findByProps({ accessibilityLabel: "Search chats" }).props.onPress(),
    );
    const recent = ids();
    await act(async () => tree.root.findByType(ChatSearch).props.onChange("launch"));
    await act(async () => jest.advanceTimersByTime(200));
    const hits = ids();
    await act(async () => tree.root.findByType(ChatSearch).props.onChange(""));
    await act(async () =>
      tree.root.findByProps({ accessibilityLabel: "Cancel search" }).props.onPress(),
    );
    return [recent, hits];
  };
  const pick = async (choose: (picker: Record<string, (value: unknown) => void>) => void) => {
    await act(async () => tree.root.findByType(WorkspaceSidebar).props.onProjects());
    await act(async () => choose(tree.root.findByType(ProjectPicker).props));
  };
  const all = ["own", "grouped", "unseen"];
  expect(await found()).toEqual([all, all]);
  await pick(({ onPick }) => onPick("app"));
  expect(await found()).toEqual([
    ["own", "unseen"],
    ["own", "unseen"],
  ]);
  await pick(({ onPickGroup }) => onPickGroup(mockGroups![0]));
  expect(await found()).toEqual([all, all]);
  act(() => tree.unmount());
  jest.useRealTimers();
});
