import { create as createMessage } from "@bufbuild/protobuf";
import { afterEach, beforeEach, expect, it, jest } from "@jest/globals";
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import { ActionSheetIOS, Alert, Text, TextInput, type AlertButton } from "react-native";
import { act, create, type ReactTestInstance, type ReactTestRenderer } from "react-test-renderer";

import { Action } from "../src/components/action";
import { ChatHeader } from "../src/components/chat-header";
import { ChatNoticeBar } from "../src/components/chat-notice-bar";
import { ChatRenameForm } from "../src/components/chat-rename-form";
import { ChatSearch } from "../src/components/chat-search";
import { ChatSheet } from "../src/components/chat-sheet";
import { Conversation } from "../src/components/conversation";
import { ChatRow, WorkspaceSidebar } from "../src/components/workspace-sidebar";
import { ChatSchema, ChatState, type Chat } from "../src/gen/reliant/v1/chat_pb";
import { createQueryClient } from "../src/lib/query-client";
import { ShellContext, type Shell } from "../src/shell/context";
import HomeScreen from "../src/workspace-screen";

// Only platform and remote boundaries are replaced; the screen, its notice bar
// and its chat commands run unchanged. The transcript is not under test here.
const chatNamed = (id: string, title: string, init: Record<string, unknown> = {}) =>
  createMessage(ChatSchema, { id, title, ...init });
let mockChats: Chat[] = [];
type Rpc = (request: any) => Promise<any>;
const mockGet = jest.fn<Rpc>();
const mockUpdateState = jest.fn<Rpc>();
const mockDelete = jest.fn<Rpc>();
const mockMarkUnread = jest.fn<Rpc>();
const mockBranch = jest.fn<Rpc>();
const mockRename = jest.fn<Rpc>();
const mockForget = jest.fn<(subject: string, id: string) => Promise<void>>();
const mockSave = jest.fn<(subject: string, id: string) => Promise<void>>();
let mockIdentity: { subject: string; readOnly?: boolean } = { subject: "user" };
let mockWidth = 466;
// Organizations exist only for a signed-in person.
let mockPersonMode = false;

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
  default: () => ({ width: mockWidth, height: 950 }),
}));
jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
  useSafeAreaInsets: () => ({ left: 0, right: 0, top: 0, bottom: 0 }),
}));
jest.mock("../src/lib/auth/person", () => ({
  get PERSON_MODE() {
    return mockPersonMode;
  },
}));
jest.mock("../src/lib/organizations", () => ({
  ...jest.requireActual<object>("../src/lib/organizations"),
  listMyOrganizations: async () => ({
    organizations: [
      { id: "one", name: "Acme", isDefault: true },
      { id: "two", name: "Beta", isDefault: false },
    ],
    defaultOrgId: "one",
  }),
}));
jest.mock("../src/lib/organization-preference", () => ({
  loadOrganizationPreference: async () => null,
  saveOrganizationPreference: () => {},
}));
jest.mock("../src/lib/auth/use-auth", () => ({
  useAuth: () => ({ isAuthenticated: true, identity: mockIdentity, logout: jest.fn() }),
}));
jest.mock("../src/lib/last-conversation", () => ({
  loadLastConversation: async () => null,
  saveLastConversation: (subject: string, id: string) => mockSave(subject, id),
  forgetLastConversation: (subject: string, id: string) => mockForget(subject, id),
}));
jest.mock("../src/lib/notification-routing", () => ({
  subscribeNotificationTarget: () => () => {},
}));
jest.mock("../src/lib/chats", () => ({
  chats: {
    listChats: async () => ({ chats: mockChats.filter((chat) => chat.state !== 3) }),
    listArchivedChats: async () => ({ chats: [] }),
    searchChats: async () => ({ chats: [] }),
    getChat: (request: unknown) => mockGet(request),
    updateChatState: (request: unknown) => mockUpdateState(request),
    deleteChat: (request: unknown) => mockDelete(request),
    markUnreadChat: (request: unknown) => mockMarkUnread(request),
    branchChat: (request: unknown) => mockBranch(request),
    updateChat: (request: unknown) => mockRename(request),
  },
  // No git checkout, so a branch is made in place without asking where.
  projects: { listProjects: async () => ({ projects: [{ id: "", name: "", isGitRepo: false }] }) },
  projectGroups: { listProjectGroups: async () => ({ groups: [] }) },
  settings: { getSetting: async () => ({}) },
  inbox: { listInbox: async () => ({ items: [] }) },
}));
jest.mock("../src/components/new-chat", () => ({ NewChat: () => null }));
jest.mock("../src/components/conversation", () => ({ Conversation: () => null }));
jest.mock("../src/components/native-icon", () => ({
  NativeIcon: () => null,
  NativeIconButton: ({ label, onPress }: { label: string; onPress: () => void }) => {
    const { Pressable } = jest.requireActual<typeof import("react-native")>("react-native");
    return <Pressable accessibilityLabel={label} onPress={onPress} />;
  },
}));

let tree: ReactTestRenderer;
let outer: QueryClient;
let sheet: jest.SpiedFunction<typeof ActionSheetIOS.showActionSheetWithOptions>;
let alert: jest.SpiedFunction<typeof Alert.alert>;
const navigate = jest.fn<(path: string) => void>();
const replace = jest.fn<(path: "/") => void>();
let selectTab: (tab: Shell["selected"]) => void;

function Harness({ pathname }: { pathname?: string }) {
  const [selected, setSelected] = useState<Shell["selected"]>("agents");
  useEffect(() => {
    selectTab = setSelected;
  }, []);
  return (
    <ShellContext.Provider
      value={{
        selected,
        agentsVisible: selected === "agents",
        trailingInset: 0,
        leadingInset: 0,
        session: null,
        publish: () => {},
        revealAgents: () => setSelected("agents"),
      }}
    >
      <QueryClientProvider client={outer}>
        <HomeScreen pathname={pathname} navigate={navigate} replace={replace} />
      </QueryClientProvider>
    </ShellContext.Provider>
  );
}

const flush = () =>
  act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
const page = (pathname?: string) => <Harness pathname={pathname} />;
async function open(pathname?: string) {
  await act(async () => {
    tree = create(page(pathname));
  });
  await flush();
}
const press = async (label: string) => {
  await act(async () => tree.root.findByProps({ accessibilityLabel: label }).props.onPress());
  await flush();
};
const buttons = (node: ReactTestInstance) =>
  node.findAll(
    (item) => item.props.accessibilityRole === "button" && typeof item.props.onPress === "function",
  );
const row = (id: string) =>
  buttons(tree.root.findAllByType(ChatRow).find((node) => node.props.chat.id === id)!)[0];
const hold = async (id: string) => {
  await act(async () => row(id).props.onLongPress());
  return sheet.mock.calls.at(-1)![0];
};
const pick = async (label: string) => {
  const [options, choose] = sheet.mock.calls.at(-1)!;
  const index = options.options.indexOf(label);
  expect(index).toBeGreaterThanOrEqual(0);
  await act(async () => choose(index));
  await flush();
};
const manage = async (label: string) => {
  const header = tree.root.findByType(ChatHeader).props;
  await act(async () =>
    header.manage!.find((item: { label: string }) => item.label === label)!.onPress(),
  );
};
const conversations = () => tree.root.findAllByType(Conversation);
const bars = () => tree.root.findAllByType(ChatNoticeBar);
const inside = (testID: string) =>
  tree.root.findByProps({ testID }).findAllByType(ChatNoticeBar).length;
const noticeAction = async () => {
  const label = bars()[0].props.notice.action!.label;
  await act(async () =>
    buttons(bars()[0])
      .find((node) => node.findByType(Text).props.children === label)!
      .props.onPress(),
  );
  await flush();
};
function deferred() {
  let resolve!: (value?: unknown) => void;
  const promise = new Promise<unknown>((done) => {
    resolve = done;
  });
  return { promise, resolve };
}

beforeEach(() => {
  mockChats = [chatNamed("a", "Alpha"), chatNamed("b", "Beta")];
  mockIdentity = { subject: "user" };
  mockWidth = 466;
  mockPersonMode = false;
  mockGet.mockImplementation(async ({ chatId }) => ({
    chat: mockChats.find((chat) => chat.id === chatId) ?? chatNamed(chatId, "Branch of Alpha"),
  }));
  mockUpdateState.mockResolvedValue({});
  mockDelete.mockResolvedValue({});
  mockMarkUnread.mockResolvedValue({});
  mockBranch.mockResolvedValue({ chat: chatNamed("branch", "Branch of Alpha") });
  mockForget.mockResolvedValue();
  mockSave.mockResolvedValue();
  sheet = jest.spyOn(ActionSheetIOS, "showActionSheetWithOptions").mockImplementation(() => {});
  alert = jest.spyOn(Alert, "alert").mockImplementation(() => {});
  outer = createQueryClient();
});

afterEach(async () => {
  await act(async () => tree.unmount());
  outer.clear();
  jest.restoreAllMocks();
  // Not resetAllMocks: that would also blank the preset's native mocks.
  for (const mock of [mockGet, mockUpdateState, mockDelete, mockMarkUnread, mockBranch])
    mock.mockReset();
  mockRename.mockReset();
  for (const mock of [mockForget, mockSave, navigate, replace]) mock.mockReset();
});

it("offers the owner's actions from a held row, and a tap still opens the chat", async () => {
  await open();
  await press("Open sidebar");
  const options = await hold("a");
  expect(options.title).toBe("Alpha");
  expect(options.options).toEqual(
    expect.arrayContaining(["Rename chat", "Mark unread", "Archive chat", "Cancel"]),
  );
  expect(options.options[options.cancelButtonIndex!]).toBe("Cancel");
  expect(conversations()).toHaveLength(0);
  await act(async () => row("a").props.onPress());
  await flush();
  expect(conversations()[0].props.chat.id).toBe("a");
});

it("offers an archived chat restore and delete, and neither rename nor share", async () => {
  mockChats = [chatNamed("a", "Alpha", { state: ChatState.ARCHIVED })];
  await open("/c/a");
  await press("Open sidebar");
  await act(async () =>
    tree.root.findByType(WorkspaceSidebar).props.onMenu!(mockChats[0], undefined),
  );
  const [options] = sheet.mock.calls.at(-1)!;
  expect(options.options).toEqual(["Restore chat", "Delete permanently", "Cancel"]);
  expect(options.destructiveButtonIndex).toBe(1);
});

it("offers a read-only session no owner actions anywhere", async () => {
  mockIdentity = { subject: "user", readOnly: true };
  await open("/c/a");
  expect(conversations()[0].props.onBranch).toBeUndefined();
  expect(tree.root.findByType(ChatHeader).props.manage).toBeUndefined();
  await press("Open sidebar");
  expect(tree.root.findByType(WorkspaceSidebar).props.onMenu).toBeUndefined();
  expect(row("a").props.onLongPress).toBeUndefined();
  expect(row("a").props.accessibilityActions).toBeUndefined();
  await press("Search chats");
  expect(tree.root.findByType(ChatSearch).props.onMenu).toBeUndefined();
});

it("offers a shared chat no owner actions in the header", async () => {
  mockChats = [chatNamed("a", "Alpha", { viewerAccess: true })];
  await open("/c/a");
  expect(tree.root.findByType(ChatHeader).props.manage).toBeUndefined();
});

it("renames from the held menu in its own sheet, which closes with Cancel", async () => {
  await open();
  await press("Open sidebar");
  await hold("b");
  await pick("Rename chat");
  expect(tree.root.findByType(ChatRenameForm).props.chat.id).toBe("b");
  const renameSheet = () =>
    tree.root.findAllByType(ChatSheet).find((node) => node.props.title === "Rename chat")!;
  expect(renameSheet().props.closeLabel).toBe("Cancel");
  await act(async () => renameSheet().props.onClose());
  expect(tree.root.findAllByType(ChatRenameForm)).toHaveLength(0);
});

// The form is gone with its sheet, but its request is still on the way.
it("does not close another chat's rename sheet when a cancelled rename answers", async () => {
  const call = deferred();
  mockRename.mockReturnValueOnce(call.promise);
  await open();
  await press("Open sidebar");
  await hold("a");
  await pick("Rename chat");
  const type = (value: string) =>
    act(async () => tree.root.findByType(TextInput).props.onChangeText(value));
  await type("Alpha renamed");
  await press("Save chat title");
  await press("Cancel");
  await hold("b");
  await pick("Rename chat");
  await type("Half typed");
  await act(async () => call.resolve({ chat: chatNamed("a", "Alpha renamed") }));
  await flush();
  expect(tree.root.findAllByType(ChatRenameForm).map((node) => node.props.chat.id)).toEqual(["b"]);
  expect(tree.root.findByType(TextInput).props.value).toBe("Half typed");
});

it("does not reopen the title sheet when a cancelled rename answers", async () => {
  const call = deferred();
  mockRename.mockReturnValueOnce(call.promise);
  await open("/c/a");
  await press("Chat details");
  await press("Rename chat");
  await act(async () => tree.root.findByType(TextInput).props.onChangeText("Alpha renamed"));
  await press("Save chat title");
  await press("Cancel");
  await act(async () => call.resolve({ chat: chatNamed("a", "Alpha renamed") }));
  await flush();
  expect(
    tree.root.findByProps({ accessibilityLabel: "Chat details" }).props.accessibilityState.expanded,
  ).toBe(false);
});

it("archiving the open chat shows the new-chat screen, forgets it, and Undo reopens it", async () => {
  await open("/c/a");
  await manage("Archive chat");
  await flush();
  expect(mockUpdateState).toHaveBeenCalledWith({ chatId: "a", state: ChatState.ARCHIVED });
  expect(conversations()).toHaveLength(0);
  expect(tree.root.findAllByType(ChatHeader)).toHaveLength(0);
  expect(navigate.mock.calls).toEqual([["/"]]);
  expect(mockForget).toHaveBeenCalledWith("user", "a");
  expect(bars()).toHaveLength(1);
  await noticeAction();
  expect(mockUpdateState).toHaveBeenLastCalledWith({ chatId: "a", state: ChatState.IDLE });
  expect(conversations()[0].props.chat).toMatchObject({ id: "a", state: ChatState.IDLE });
});

it("keeps the open chat when another chat is archived, and Undo does not open that one", async () => {
  await open("/c/a");
  await press("Open sidebar");
  await hold("b");
  await pick("Archive chat");
  expect(conversations()[0].props.chat.id).toBe("a");
  expect(navigate).not.toHaveBeenCalled();
  expect(tree.root.findByType(WorkspaceSidebar).props.selected).toBe("a");
  mockSave.mockClear();
  await noticeAction();
  expect(conversations()[0].props.chat.id).toBe("a");
  expect(mockSave).not.toHaveBeenCalled();
});

it("leaves the open chat before marking it unread, and keeps it remembered", async () => {
  const call = deferred();
  mockMarkUnread.mockReturnValueOnce(call.promise);
  await open("/c/a");
  expect(conversations()[0].props.active).toBe(true);
  await manage("Mark unread");
  await flush();
  expect(conversations()[0].props.active).toBe(false);
  expect(bars()).toHaveLength(0);
  await act(async () => call.resolve({}));
  await flush();
  expect(bars()[0].props.notice.message).toBe("Marked unread");
  expect(mockForget).not.toHaveBeenCalled();
});

it("shows one notice, on whatever is in front", async () => {
  mockUpdateState.mockRejectedValue(new Error("lost"));
  await open("/c/a");
  await manage("Archive chat");
  await flush();
  expect(bars()).toHaveLength(1);
  await press("Open sidebar");
  expect(bars()).toHaveLength(1);
  expect(inside("workspace-drawer")).toBe(1);
  await press("Search chats");
  expect(bars()).toHaveLength(1);
  expect(tree.root.findAllByProps({ testID: "workspace-drawer" })).toHaveLength(0);
  expect(tree.root.findByType(ChatSearch).parent!.findAllByType(ChatNoticeBar)).toHaveLength(1);
});

it("shows one notice beside a split view, not in the list too", async () => {
  mockWidth = 1000;
  mockUpdateState.mockRejectedValue(new Error("lost"));
  await open("/c/a");
  expect(tree.root.findAllByType(WorkspaceSidebar)).toHaveLength(1);
  await manage("Archive chat");
  await flush();
  expect(bars()).toHaveLength(1);
});

it("opens the branch when the person is still in the chat", async () => {
  await open("/c/a");
  await act(async () => conversations()[0].props.onBranch!("a", "message-1"));
  await flush();
  expect(mockBranch).toHaveBeenCalledWith({ chatId: "a", messageId: "message-1" });
  expect(conversations()[0].props.chat.id).toBe("branch");
  expect(navigate.mock.calls).toEqual([["/c/branch"]]);
});

it.each(["new", "other"])("only offers Open for a branch once on the %s screen", async (to) => {
  const call = deferred();
  mockBranch.mockReturnValueOnce(call.promise);
  await open("/c/a");
  await act(async () => void conversations()[0].props.onBranch!("a", "message-1"));
  if (to === "new") await press("New chat");
  else {
    await press("Open sidebar");
    await act(async () => row("b").props.onPress());
  }
  navigate.mockClear();
  await act(async () => call.resolve({ chat: chatNamed("branch", "Branch of Alpha") }));
  await flush();
  expect(navigate).not.toHaveBeenCalled();
  expect(bars()[0].props.notice.message).toBe("Branch created");
  await noticeAction();
  expect(conversations()[0].props.chat.id).toBe("branch");
});

// Another tab keeps the Agents screen mounted and its path held. Navigating
// then would pull the person back.
it.each(["observe", "more"] as const)(
  "only offers Open for a branch that answers while %s is showing",
  async (tab) => {
    const call = deferred();
    mockBranch.mockReturnValueOnce(call.promise);
    await open("/c/a");
    await act(async () => void conversations()[0].props.onBranch!("a", "message-1"));
    await act(async () => selectTab(tab));
    await act(async () => call.resolve({ chat: chatNamed("branch", "Branch of Alpha") }));
    await flush();
    expect(navigate).not.toHaveBeenCalled();
    expect(replace).not.toHaveBeenCalled();
    expect(conversations()[0].props.chat.id).toBe("a");
    expect(bars()[0].props.notice.action?.label).toBe("Open");
  },
);

it.each(["archive", "delete"] as const)(
  "does not navigate when %s answers while another tab shows, then lands on a new chat",
  async (kind) => {
    const call = deferred();
    if (kind === "delete") {
      mockChats = [chatNamed("a", "Alpha", { state: ChatState.ARCHIVED })];
      mockDelete.mockReturnValueOnce(call.promise);
    } else mockUpdateState.mockReturnValueOnce(call.promise);
    await open("/c/a");
    await manage(kind === "delete" ? "Delete permanently" : "Archive chat");
    if (kind === "delete")
      await act(async () =>
        (alert.mock.calls[0][2] as AlertButton[]).find((b) => b.style === "destructive")!
          .onPress!(),
      );
    await act(async () => selectTab("observe"));
    const reads = mockGet.mock.calls.length;
    await act(async () => call.resolve({}));
    await flush();
    expect(navigate).not.toHaveBeenCalled();
    expect(replace).not.toHaveBeenCalled();
    expect(conversations()).toHaveLength(0);
    expect(mockForget).toHaveBeenCalledWith("user", "a");

    // Back on Agents, with the router still holding the old chat's address.
    await act(async () => selectTab("agents"));
    await flush();
    expect(replace.mock.calls).toEqual([["/"]]);
    expect(navigate).not.toHaveBeenCalled();
    await act(async () => tree.update(page("/")));
    await flush();
    expect(conversations()).toHaveLength(0);
    expect(tree.root.findAllByType(ChatHeader)).toHaveLength(0);
    // Only the list refresh may have asked about it; nothing reopened it.
    expect(mockGet.mock.calls.length - reads).toBeLessThanOrEqual(1);
  },
);

// The chat was not on screen when Archive was chosen, and was by the time the
// server answered.
it("leaves the address of a chat opened while its archive was on the way", async () => {
  const call = deferred();
  mockUpdateState.mockReturnValueOnce(call.promise);
  await open("/c/b");
  await press("Open sidebar");
  await hold("a");
  await pick("Archive chat");
  await act(async () => row("a").props.onPress());
  await act(async () => tree.update(page("/c/a")));
  await flush();
  expect(conversations()[0].props.chat.id).toBe("a");
  await act(async () => selectTab("observe"));
  await act(async () => call.resolve({}));
  await flush();
  await act(async () => selectTab("agents"));
  await flush();
  expect(conversations()).toHaveLength(0);
  expect(replace.mock.calls).toEqual([["/"]]);
});

// As for a branch: someone who has moved on while it was being done stays there.
it("does not take the person out of another chat when Undo answers late", async () => {
  await open("/c/a");
  await manage("Archive chat");
  await flush();
  await act(async () => tree.update(page("/")));
  const call = deferred();
  mockUpdateState.mockReturnValueOnce(call.promise);
  await noticeAction();
  await press("Open sidebar");
  await act(async () => row("b").props.onPress());
  await flush();
  await act(async () => call.resolve({}));
  await flush();
  expect(conversations()[0].props.chat.id).toBe("b");
  await noticeAction();
  expect(conversations()[0].props.chat.id).toBe("a");
});

it("does not pull the person back when Undo answers while another tab shows", async () => {
  await open("/c/a");
  await manage("Archive chat");
  await flush();
  await act(async () => tree.update(page("/")));
  const call = deferred();
  mockUpdateState.mockReturnValueOnce(call.promise);
  await noticeAction();
  await act(async () => selectTab("observe"));
  navigate.mockClear();
  await act(async () => call.resolve({}));
  await flush();
  expect(navigate).not.toHaveBeenCalled();
  expect(conversations()).toHaveLength(0);
  await act(async () => selectTab("agents"));
  expect(bars()[0].props.notice.action?.label).toBe("Open");
  await noticeAction();
  expect(conversations()[0].props.chat.id).toBe("a");
});

// Each organization has its own screen state. An answer that arrives for the
// one just left must not move the person in the one they are in.
it.each(["archive", "branch"] as const)(
  "does not navigate when %s answers after an organization switch",
  async (kind) => {
    mockPersonMode = true;
    const call = deferred();
    (kind === "archive" ? mockUpdateState : mockBranch).mockReturnValueOnce(call.promise);
    await open("/c/a");
    if (kind === "archive") await manage("Archive chat");
    else await act(async () => void conversations()[0].props.onBranch!("a", "message-1"));

    await press("Open sidebar");
    const action = (label: string) =>
      act(async () =>
        tree.root
          .findAllByType(Action)
          .find((node) => node.props.label === label)!
          .props.onPress(),
      );
    await action("Acme");
    await action("Beta");
    await act(async () => tree.update(page("/")));
    await flush();
    await press("Open sidebar");
    await act(async () => row("b").props.onPress());
    await act(async () => tree.update(page("/c/b")));
    await flush();
    navigate.mockClear();

    await act(async () => call.resolve({ chat: chatNamed("branch", "Branch of Alpha") }));
    await flush();
    expect(navigate).not.toHaveBeenCalled();
    expect(conversations()[0].props.chat.id).toBe("b");
    // The chat is still forgotten, under the organization it was archived in.
    if (kind === "archive")
      expect(mockForget).toHaveBeenCalledWith(JSON.stringify(["user", "one"]), "a");
  },
);
