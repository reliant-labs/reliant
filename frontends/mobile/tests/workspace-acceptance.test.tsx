import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, expect, it, jest } from "@jest/globals";
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { act, create } from "react-test-renderer";
import { useState } from "react";
import { ShellContext, type Shell } from "../src/shell/context";
import HomeScreen from "../src/workspace-screen";
import { createQueryClient } from "../src/lib/query-client";
import { WorkspaceSidebar } from "../src/components/workspace-sidebar";
import { ChatInbox } from "../src/components/inbox";
import { Action } from "../src/components/action";
import { Conversation } from "../src/components/conversation";
import { ProjectPicker, RunsPanel } from "../src/components/workspace-panels";
import { CreateWorkspace } from "../src/components/create-workspace";
import type { NewChatHandle } from "../src/components/new-chat";
import type { Project } from "../src/gen/reliant/v1/project_pb";
import { Text } from "react-native";
import { ChatActivity, WorkflowState } from "../src/gen/reliant/v1/chat_pb";

// Only platform and remote boundaries are replaced; HomeScreen, its scoped
// QueryClients and the Inbox hook run unchanged. The deferred response ignores
// abort deliberately, as a late server/transport response can do so too.
let mockNotify:
  | ((target: { kind: "chat"; chatId: string } | { kind: "inbox"; orgSegment?: string }) => void)
  | undefined;
let mockResolveA!: (value: { chats: { id: string; title: string }[] }) => void;
const mockList = jest.fn((request: { orgId?: string }, _options: { signal: AbortSignal }) => {
  if (request.orgId === "a")
    return new Promise<{ chats: { id: string; title: string }[] }>((resolve) => {
      mockResolveA = resolve;
    });
  return Promise.resolve({ chats: [{ id: "b-chat", title: "Beta chat" }] });
});
type MockRunChat = {
  id: string;
  title: string;
  orgId: string;
  userId: string;
  activity?: ChatActivity;
  workflowState?: WorkflowState;
};
const mockGet = jest.fn(
  async (
    _request: { chatId: string },
    _options?: { signal?: AbortSignal },
  ): Promise<{ chat: MockRunChat }> => ({
    chat: { id: "moved", title: "Moved", orgId: "b", userId: "user" },
  }),
);
let mockIdentity: { subject: string; readOnly?: boolean } = { subject: "user" };
let mockScopedClient: QueryClient | undefined;
let mockHasDefaultOrg = true;
let mockProjects: Partial<Project>[] = [];
afterEach(() => {
  mockIdentity = { subject: "user" };
  mockScopedClient = undefined;
  mockHasDefaultOrg = true;
  mockProjects = [];
});
const mockRuns = jest.fn(async (_request: { orgId?: string }) => ({
  runs: [
    { id: "execution-id", sessionId: "session-id", title: "Listed run", projectId: "" },
    { id: "legacy-execution", sessionId: "", title: "Legacy run", projectId: "" },
  ],
}));
const mockInbox = jest.fn(
  async (request: { orgId?: string }, _options: { signal: AbortSignal }) => ({
    items: [
      {
        itemId: `${request.orgId}-item`,
        chatId: `${request.orgId}-inbox`,
        payload: { case: undefined },
      },
    ],
  }),
);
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
  useSafeAreaInsets: () => ({ left: 0, right: 0, top: 0, bottom: 0 }),
}));
jest.mock("../src/lib/auth/person", () => ({ PERSON_MODE: true }));
jest.mock("../src/lib/auth/use-auth", () => ({
  useAuth: () => ({ isAuthenticated: true, identity: mockIdentity, logout: jest.fn() }),
}));
jest.mock("../src/lib/organizations", () => {
  const actual = jest.requireActual<typeof import("../src/lib/organizations")>(
    "../src/lib/organizations",
  );
  return {
    ...actual,
    listMyOrganizations: async () => ({
      organizations: [
        { id: "a", name: "Acme", isDefault: mockHasDefaultOrg },
        { id: "b", name: "Beta", slug: "beta-team", isDefault: false },
      ],
      defaultOrgId: mockHasDefaultOrg ? "a" : "",
    }),
  };
});
jest.mock("../src/lib/organization-preference", () => ({
  loadOrganizationPreference: async () => null,
  saveOrganizationPreference: jest.fn(),
}));
jest.mock("../src/lib/last-conversation", () => ({
  loadLastConversation: async () => null,
  saveLastConversation: jest.fn(),
}));
jest.mock("../src/lib/notification-routing", () => ({
  subscribeNotificationTarget: (fn: typeof mockNotify) => {
    mockNotify = fn;
    return () => {
      mockNotify = undefined;
    };
  },
}));
jest.mock("../src/lib/chats", () => ({
  chats: {
    listChats: (...args: Parameters<typeof mockList>) => mockList(...args),
    getChat: (...args: Parameters<typeof mockGet>) => mockGet(...args),
  },
  projects: { listProjects: async () => ({ projects: mockProjects }) },
  runs: { listRuns: (...args: Parameters<typeof mockRuns>) => mockRuns(...args) },
  inbox: { listInbox: (...args: Parameters<typeof mockInbox>) => mockInbox(...args) },
}));
jest.mock("../src/components/new-chat", () => ({
  NewChat: function MockNewChat({ ref }: { ref: React.Ref<NewChatHandle> }) {
    const { useImperativeHandle } = jest.requireActual<typeof import("react")>("react");
    useImperativeHandle(ref, () => ({
      changeProject: (_id, accept) => accept?.(),
      changeGroup: (_id, accept) => accept?.(),
    }));
    const { useQueryClient } =
      jest.requireActual<typeof import("@tanstack/react-query")>("@tanstack/react-query");
    mockScopedClient = useQueryClient();
    return null;
  },
}));
jest.mock("../src/components/conversation", () => ({ Conversation: () => null }));
jest.mock("../src/components/native-icon", () => ({
  NativeIcon: () => null,
  NativeIconButton: ({ label, onPress }: { label: string; onPress: () => void }) => {
    const { Pressable } = jest.requireActual<typeof import("react-native")>("react-native");
    return <Pressable accessibilityLabel={label} onPress={onPress} />;
  },
}));

async function flush() {
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
}

it("offers workspace creation only for a selected writable checkout in the current org", async () => {
  mockProjects = [
    { id: "legacy", isGitRepo: true },
    { id: "local", isGitRepo: true, orgId: "a" },
    { id: "no-checkout", isGitRepo: true, noCheckout: true },
    { id: "viewer", isGitRepo: true, viewerAccess: true },
    { id: "wrong-org", isGitRepo: true, orgId: "b" },
  ];
  const outer = createQueryClient();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <QueryClientProvider client={outer}>
        <HomeScreen />
      </QueryClientProvider>,
    );
  });
  await flush();
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
  );
  const sidebar = () => tree.root.findByType(WorkspaceSidebar).props;
  const selectProject = async (id?: string) => {
    await act(async () => sidebar().onProjects());
    await act(async () => tree.root.findByType(ProjectPicker).props.onPick(id));
  };
  expect(sidebar().onNewWorkspace).toBeUndefined();
  for (const id of ["no-checkout", "viewer", "wrong-org"]) {
    await selectProject(id);
    expect(sidebar().onNewWorkspace).toBeUndefined();
  }
  await selectProject("legacy");
  expect(sidebar().onNewWorkspace).toBeDefined();
  await act(async () => sidebar().onNewWorkspace());
  expect(tree.root.findByType(CreateWorkspace).props.projectId).toBe("legacy");
  await selectProject("local");
  expect(tree.root.findAllByType(CreateWorkspace)).toHaveLength(0);
  expect(sidebar().onNewWorkspace).toBeDefined();
  await selectProject();
  expect(sidebar().onNewWorkspace).toBeUndefined();
  act(() => tree.unmount());
  outer.clear();
});

it("isolates late list and inbox results across A → B → A, and opens a moved owner chat by ID", async () => {
  const outer = createQueryClient();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <QueryClientProvider client={outer}>
        <HomeScreen />
      </QueryClientProvider>,
    );
  });
  await flush();
  expect(mockList.mock.calls[0][0].orgId).toBe("a");
  expect(mockInbox.mock.calls[0][0].orgId).toBe("a");
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
  );
  await act(async () => tree.root.findByType(Action).props.onPress());
  await act(async () =>
    tree.root
      .findAllByType(Action)
      .find((n) => n.props.label === "Beta")!
      .props.onPress(),
  );
  await flush();
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
  );
  expect(
    tree.root.findByType(WorkspaceSidebar).props.chats.map((c: { id: string }) => c.id),
  ).toEqual(["b-chat"]);
  expect(mockInbox.mock.calls.at(-1)?.[0].orgId).toBe("b");
  await act(async () => {
    mockResolveA({ chats: [{ id: "stale-a", title: "Stale" }] });
  });
  expect(
    tree.root.findByType(WorkspaceSidebar).props.chats.map((c: { id: string }) => c.id),
  ).toEqual(["b-chat"]);
  await act(async () => tree.root.findByType(WorkspaceSidebar).props.onInbox());
  expect(tree.root.findByType(ChatInbox).props.query.data.items[0].chatId).toBe("b-inbox");
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
  );
  await act(async () =>
    tree.root
      .findAllByType(Action)
      .find((n) => n.props.label === "Beta")!
      .props.onPress(),
  );
  await act(async () =>
    tree.root
      .findAllByType(Action)
      .find((n) => n.props.label === "Acme")!
      .props.onPress(),
  );
  await flush();
  expect(tree.root.findByType(ChatInbox).props.query.data.items[0].chatId).toBe("a-inbox");
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
  );
  expect(tree.root.findByType(WorkspaceSidebar).props.chats).toEqual([]);
  await act(async () => mockNotify?.({ kind: "chat", chatId: "moved" }));
  await flush();
  expect(mockGet.mock.calls[0][0]).toEqual({ chatId: "moved" });
  expect(tree.root.findAllByType(Action).some((n) => n.props.label === "Switch to Beta")).toBe(
    true,
  );
  await act(async () =>
    tree.root
      .findAllByType(Action)
      .find((n) => n.props.label === "Switch to Beta")!
      .props.onPress(),
  );
  await flush();
  expect(mockList.mock.calls.at(-1)?.[0].orgId).toBe("b");
  act(() => tree.unmount());
  outer.clear();
});

it("aborts the old Inbox request and discards its late response on organization switch", async () => {
  mockInbox.mockClear();
  let resolveOld!: (value: Awaited<ReturnType<typeof mockInbox>>) => void;
  mockInbox.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        resolveOld = resolve;
      }),
  );
  const outer = createQueryClient();
  let tree!: ReturnType<typeof create>;
  try {
    await act(async () => {
      tree = create(
        <QueryClientProvider client={outer}>
          <HomeScreen />
        </QueryClientProvider>,
      );
    });
    await flush();
    const oldCall = mockInbox.mock.calls.find(([request]) => request.orgId === "a")!;
    expect(oldCall).toBeDefined();
    await act(async () =>
      tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
    );
    await act(async () => tree.root.findByType(Action).props.onPress());
    await act(async () =>
      tree.root
        .findAllByType(Action)
        .find((n) => n.props.label === "Beta")!
        .props.onPress(),
    );
    await flush();
    expect(oldCall[1].signal.aborted).toBe(true);
    await act(async () =>
      tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
    );
    await act(async () => tree.root.findByType(WorkspaceSidebar).props.onInbox());
    expect(tree.root.findByType(ChatInbox).props.query.data.items[0].chatId).toBe("b-inbox");
    await act(async () =>
      resolveOld({
        items: [{ itemId: "stale", chatId: "stale-a-inbox", payload: { case: undefined } }],
      }),
    );
    await flush();
    expect(
      tree.root
        .findByType(ChatInbox)
        .props.query.data.items.map((item: { chatId: string }) => item.chatId),
    ).toEqual(["b-inbox"]);
  } finally {
    if (tree) act(() => tree.unmount());
    outer.clear();
  }
});

it("opens checked run details from the canonical session without changing the row's chat action", async () => {
  mockGet.mockReset();
  mockRuns.mockClear();
  mockGet.mockImplementation(async ({ chatId }) => ({
    chat: { id: chatId, title: "Checked detail", orgId: "a", userId: "user" },
  }));
  const outer = createQueryClient();
  const navigate = jest.fn();
  const render = (pathname: string) => (
    <QueryClientProvider client={outer}>
      <HomeScreen pathname={pathname} navigate={navigate} />
    </QueryClientProvider>
  );
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(render("/workflows/runs"));
  });
  await flush();
  expect(mockRuns.mock.calls.at(-1)?.[0].orgId).toBe("a");
  expect(mockGet).not.toHaveBeenCalled();
  const actions = tree.root
    .findAllByType(Action)
    .filter((node) => node.props.label === "Run details");
  expect(actions).toHaveLength(1);
  await act(async () => actions[0].props.onPress());
  expect(navigate).toHaveBeenCalledWith("/workflows/runs/session-id");
  expect(mockGet).not.toHaveBeenCalled();
  await act(async () => tree.update(render("/workflows/runs/session-id")));
  await flush();
  expect(mockGet.mock.calls.map(([request]) => request.chatId)).toEqual(["session-id"]);
  expect(hasText(tree, "Checked detail")).toBe(true);
  await act(async () => tree.update(render("/workflows/runs")));
  await flush();
  mockGet.mockClear();
  const rowText = tree.root
    .findAllByType(Text)
    .find((node) => node.props.children === "Listed run")!;
  let row = rowText.parent;
  while (row && typeof row.props.onPress !== "function") row = row.parent;
  expect(row).not.toBeNull();
  await act(async () => row!.props.onPress());
  await flush();
  expect(mockGet).toHaveBeenCalled();
  expect(mockGet.mock.calls.every(([request]) => request.chatId === "session-id")).toBe(true);
  expect(navigate).toHaveBeenLastCalledWith("/c/session-id");
  act(() => tree.unmount());
  outer.clear();
});

it("does not offer run detail without an organization scope", async () => {
  mockGet.mockClear();
  const outer = createQueryClient();
  const openRunDetails = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <QueryClientProvider client={outer}>
        <RunsPanel projectNames={new Map()} openChat={jest.fn()} openRunDetails={openRunDetails} />
      </QueryClientProvider>,
    );
  });
  await flush();
  expect(
    tree.root.findAllByType(Action).filter((node) => node.props.label === "Run details"),
  ).toHaveLength(0);
  expect(openRunDetails).not.toHaveBeenCalled();
  expect(mockGet).not.toHaveBeenCalled();
  act(() => tree.unmount());
  outer.clear();
});

it("cancels scoped run detail on Back and never pushes or shows a late result", async () => {
  mockGet.mockClear();
  let resolveRun!: (value: {
    chat: { id: string; title: string; orgId: string; userId: string };
  }) => void;
  mockGet.mockImplementation(
    () =>
      new Promise((resolve) => {
        resolveRun = resolve;
      }),
  );
  const outer = createQueryClient();
  const navigate = jest.fn();
  let tree!: ReturnType<typeof create>;
  const render = (pathname: string) => (
    <QueryClientProvider client={outer}>
      <HomeScreen pathname={pathname} navigate={navigate} />
    </QueryClientProvider>
  );
  await act(async () => {
    tree = create(render("/workflows/runs/stale"));
  });
  await flush();
  expect(mockGet.mock.calls.at(-1)?.[0]).toEqual({ chatId: "stale" });
  await act(async () => tree.update(render("/")));
  await act(async () =>
    resolveRun({ chat: { id: "stale", title: "Secret stale run", orgId: "a", userId: "user" } }),
  );
  await flush();
  expect(tree.root.findAllByType(Text).some((n) => n.props.children === "Secret stale run")).toBe(
    false,
  );
  expect(navigate).not.toHaveBeenCalled();
  act(() => tree.unmount());
  outer.clear();
});

it("does not show a run from another organization or fall back to chat", async () => {
  mockGet.mockClear();
  mockGet.mockImplementation(async (request) => ({
    chat: { id: request.chatId, title: "Other organization", orgId: "b", userId: "user" },
  }));
  const outer = createQueryClient();
  const navigate = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <QueryClientProvider client={outer}>
        <HomeScreen pathname="/workflows/runs/canonical-chat" navigate={navigate} />
      </QueryClientProvider>,
    );
  });
  await flush();
  expect(mockGet.mock.calls.map(([request]) => request.chatId)).toEqual(["canonical-chat"]);
  expect(tree.root.findAllByType(Text).some((n) => n.props.children === "Other organization")).toBe(
    false,
  );
  expect(
    tree.root
      .findAllByType(Text)
      .some((n) => n.props.children === "Run unavailable in this organization."),
  ).toBe(true);
  expect(tree.root.findAllByType(Conversation)).toHaveLength(0);
  expect(navigate).not.toHaveBeenCalled();
  act(() => tree.unmount());
  outer.clear();
});

function hasText(tree: ReturnType<typeof create>, text: string) {
  return tree.root.findAllByType(Text).some((node) => node.props.children === text);
}

it("replaces a preview run deep link without reading it", async () => {
  mockIdentity = { subject: "user", readOnly: true };
  mockGet.mockClear();
  const outer = createQueryClient();
  const replace = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <QueryClientProvider client={outer}>
        <HomeScreen pathname="/workflows/runs/private-chat" replace={replace} />
      </QueryClientProvider>,
    );
  });
  await flush();
  expect(replace.mock.calls).toEqual([["/"]]);
  expect(mockGet).not.toHaveBeenCalled();
  act(() => tree.unmount());
  outer.clear();
});

it("keeps authorized status during a refresh, then hides it on denial", async () => {
  mockGet.mockClear();
  mockGet.mockImplementationOnce(async () => ({
    chat: {
      id: "machine-run",
      orgId: "a",
      userId: "user",
      title: "Machine run",
      activity: ChatActivity.WAITING_FOR_DAEMON,
      workflowState: WorkflowState.ACTIVE,
    },
  }));
  let deny!: (error: Error) => void;
  mockGet.mockImplementationOnce(
    () =>
      new Promise((_, reject) => {
        deny = reject;
      }),
  );
  const outer = createQueryClient();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <QueryClientProvider client={outer}>
        <HomeScreen pathname="/workflows/runs/machine-run" />
      </QueryClientProvider>,
    );
  });
  await flush();
  expect(hasText(tree, "Machine run")).toBe(true);
  expect(hasText(tree, "Waiting for machine")).toBe(true);
  await act(async () => {
    void mockScopedClient!.invalidateQueries({ queryKey: ["run-detail"] });
  });
  await flush();
  expect(mockGet).toHaveBeenCalledTimes(2);
  expect(hasText(tree, "Machine run")).toBe(true);
  expect(hasText(tree, "Loading run…")).toBe(false);
  await act(async () => deny(new ConnectError("denied", Code.PermissionDenied)));
  await flush();
  expect(hasText(tree, "Machine run")).toBe(false);
  expect(hasText(tree, "Run unavailable in this organization.")).toBe(true);
  expect(mockGet).toHaveBeenCalledTimes(2);
  act(() => tree.unmount());
  outer.clear();
});

it("aborts and discards the previous identity's run request even for the same run and org", async () => {
  mockGet.mockClear();
  let resolveOld!: (value: { chat: MockRunChat }) => void;
  mockGet.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        resolveOld = resolve;
      }),
  );
  mockGet.mockImplementationOnce(async () => ({
    chat: { id: "same-chat", orgId: "a", userId: "new-user", title: "New status" },
  }));
  const outer = createQueryClient();
  const render = () => (
    <QueryClientProvider client={outer}>
      <HomeScreen pathname="/workflows/runs/same-chat" />
    </QueryClientProvider>
  );
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(render());
  });
  await flush();
  const retiredSignal = mockGet.mock.calls[0][1]?.signal;
  expect(retiredSignal?.aborted).toBe(false);
  mockIdentity = { subject: "new-user" };
  await act(async () => tree.update(render()));
  await flush();
  expect(retiredSignal?.aborted).toBe(true);
  expect(mockGet).toHaveBeenCalledTimes(2);
  expect(hasText(tree, "New status")).toBe(true);
  await act(async () =>
    resolveOld({
      chat: { id: "same-chat", orgId: "a", userId: "user", title: "Retired status" },
    }),
  );
  await flush();
  expect(hasText(tree, "New status")).toBe(true);
  expect(hasText(tree, "Retired status")).toBe(false);
  act(() => tree.unmount());
  outer.clear();
});

it("retires the old run read on organization switch, without opening a chat", async () => {
  mockGet.mockClear();
  let resolveAcme!: (value: { chat: MockRunChat }) => void;
  mockGet.mockImplementationOnce(
    () =>
      new Promise((resolve) => {
        resolveAcme = resolve;
      }),
  );
  const outer = createQueryClient();
  const navigate = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <QueryClientProvider client={outer}>
        <HomeScreen pathname="/workflows/runs/org-run" navigate={navigate} />
      </QueryClientProvider>,
    );
  });
  await flush();
  const retiredSignal = mockGet.mock.calls[0][1]?.signal;
  expect(retiredSignal?.aborted).toBe(false);
  await act(async () =>
    tree.root.findByProps({ accessibilityLabel: "Open sidebar" }).props.onPress(),
  );
  await act(async () =>
    tree.root
      .findAllByType(Action)
      .find((n) => n.props.label === "Acme")!
      .props.onPress(),
  );
  await act(async () =>
    tree.root
      .findAllByType(Action)
      .find((n) => n.props.label === "Beta")!
      .props.onPress(),
  );
  await flush();
  expect(retiredSignal?.aborted).toBe(true);
  expect(mockInbox.mock.calls.at(-1)?.[0].orgId).toBe("b");
  expect(mockGet).toHaveBeenCalledTimes(1);
  await act(async () =>
    resolveAcme({
      chat: { id: "org-run", orgId: "a", userId: "user", title: "Acme late status" },
    }),
  );
  await flush();
  expect(hasText(tree, "Acme status")).toBe(false);
  expect(hasText(tree, "Acme late status")).toBe(false);
  expect(hasText(tree, "Run unavailable in this organization.")).toBe(true);
  expect(tree.root.findAllByType(Conversation)).toHaveLength(0);
  expect(navigate).not.toHaveBeenCalled();
  act(() => tree.unmount());
  outer.clear();
});

it("waits for organization choice and reads only the latest run link", async () => {
  mockHasDefaultOrg = false;
  mockGet.mockClear();
  mockGet.mockImplementationOnce(async ({ chatId }) => ({
    chat: { id: chatId, orgId: "b", userId: "user", title: "Chosen organization run" },
  }));
  const outer = createQueryClient();
  const render = (runId: string) => (
    <QueryClientProvider client={outer}>
      <HomeScreen pathname={`/workflows/runs/${runId}`} />
    </QueryClientProvider>
  );
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(render("old-run"));
  });
  await flush();
  expect(hasText(tree, "Choose an organization")).toBe(true);
  expect(mockGet).not.toHaveBeenCalled();
  await act(async () => tree.update(render("new-run")));
  expect(mockGet).not.toHaveBeenCalled();
  await act(async () =>
    tree.root
      .findAllByType(Action)
      .find((n) => n.props.label === "Beta")!
      .props.onPress(),
  );
  await flush();
  expect(mockGet.mock.calls.map(([request]) => request.chatId)).toEqual(["new-run"]);
  expect(hasText(tree, "Chosen organization run")).toBe(true);
  act(() => tree.unmount());
  outer.clear();
});

it("moves a Runs route to a verified organization's Inbox once", async () => {
  const outer = createQueryClient();
  const navigate = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <QueryClientProvider client={outer}>
        <HomeScreen pathname="/workflows/runs" navigate={navigate} />
      </QueryClientProvider>,
    );
  });
  await flush();
  await act(async () => mockNotify?.({ kind: "inbox", orgSegment: "beta-team" }));
  await flush();
  expect(navigate).toHaveBeenCalledTimes(1);
  expect(navigate).toHaveBeenCalledWith("/inbox");
  expect(mockInbox.mock.calls.at(-1)?.[0].orgId).toBe("b");
  expect(tree.root.findByType(ChatInbox).props.query.data.items[0].chatId).toBe("b-inbox");
  await act(async () =>
    tree.update(
      <QueryClientProvider client={outer}>
        <HomeScreen pathname="/inbox" navigate={navigate} />
      </QueryClientProvider>,
    ),
  );
  expect(tree.root.findAllByType(ChatInbox)).toHaveLength(1);
  expect(navigate).toHaveBeenCalledTimes(1);
  act(() => tree.unmount());
  outer.clear();
});

it("resolves explicit chat routes by ID, cancels stale requests and never pushes on Back", async () => {
  mockGet.mockClear();
  let resolveStale!: (value: {
    chat: { id: string; title: string; orgId: string; userId: string };
  }) => void;
  mockGet.mockImplementation((request) => {
    if (request.chatId === "stale")
      return new Promise((resolve) => {
        resolveStale = resolve;
      });
    if (request.chatId === "denied") return Promise.reject(new Error("denied"));
    return Promise.resolve({
      chat: { id: request.chatId, title: "Moved", orgId: "b", userId: "user" },
    });
  });
  const outer = createQueryClient();
  const navigate = jest.fn();
  let tree!: ReturnType<typeof create>;
  const page = (pathname: string) => (
    <QueryClientProvider client={outer}>
      <HomeScreen pathname={pathname} navigate={navigate} />
    </QueryClientProvider>
  );
  await act(async () => {
    tree = create(page("/c/stale"));
  });
  await flush();
  expect(mockGet.mock.calls[0][0]).toEqual({ chatId: "stale" });
  await act(async () => tree.update(page("/c/moved")));
  await flush();
  expect(tree.root.findByType(Conversation).props.chat.id).toBe("moved");
  expect(tree.root.findAllByType(Action).some((n) => n.props.label === "Switch to Beta")).toBe(
    true,
  );
  await act(async () =>
    resolveStale({ chat: { id: "stale", title: "Stale", orgId: "a", userId: "user" } }),
  );
  expect(tree.root.findByType(Conversation).props.chat.id).toBe("moved");
  await act(async () => tree.update(page("/")));
  expect(navigate).not.toHaveBeenCalled();
  await act(async () => tree.update(page("/c/denied")));
  await flush();
  expect(tree.root.findAllByType(Action).some((n) => n.props.label === "Dismiss")).toBe(true);
  expect(navigate).not.toHaveBeenCalled();
  act(() => tree.unmount());
  outer.clear();
  mockGet.mockReset();
  mockGet.mockImplementation(async () => ({
    chat: { id: "moved", title: "Moved", orgId: "b", userId: "user" },
  }));
});

it.each(["observe", "more"] as const)(
  "opens a cross-organization Inbox notification from %s instead of restoring the held chat",
  async (tab) => {
    mockGet.mockClear();
    mockInbox.mockClear();
    mockGet.mockImplementation(async () => ({
      chat: { id: "a-chat", title: "Acme chat", orgId: "a", userId: "user" },
    }));
    const outer = createQueryClient();
    const navigate = jest.fn();
    const replace = jest.fn();
    const publish = jest.fn();
    let selectTab!: (tab: Shell["selected"]) => void;
    let currentTab: Shell["selected"] = "agents";
    function Harness({ pathname }: { pathname: string }) {
      const [selected, setSelected] = useState<Shell["selected"]>("agents");
      selectTab = setSelected;
      currentTab = selected;
      return (
        <ShellContext.Provider
          value={{
            selected,
            agentsVisible: selected === "agents",
            trailingInset: 0,
            leadingInset: 0,
            session: null,
            publish,
            revealAgents: () => setSelected("agents"),
          }}
        >
          <QueryClientProvider client={outer}>
            <HomeScreen pathname={pathname} navigate={navigate} replace={replace} />
          </QueryClientProvider>
        </ShellContext.Provider>
      );
    }
    let tree!: ReturnType<typeof create>;
    await act(async () => {
      tree = create(<Harness pathname="/c/a-chat" />);
    });
    await flush();
    expect(tree.root.findByType(Conversation).props.chat.id).toBe("a-chat");
    await act(async () => selectTab(tab));
    expect(navigate).not.toHaveBeenCalled();
    const chatReads = mockGet.mock.calls.length;
    await act(async () => mockNotify?.({ kind: "inbox", orgSegment: "Beta-Team" }));
    await flush();
    expect(currentTab).toBe("agents");
    expect(navigate.mock.calls).toEqual([["/inbox"]]);
    expect(replace).not.toHaveBeenCalled();
    expect(mockInbox.mock.calls.at(-1)?.[0].orgId).toBe("b");
    expect(tree.root.findByType(ChatInbox).props.query.data.items[0].chatId).toBe("b-inbox");
    expect(tree.root.findAllByType(Conversation)).toHaveLength(0);
    expect(mockGet).toHaveBeenCalledTimes(chatReads);
    await act(async () => tree.update(<Harness pathname="/inbox" />));
    expect(tree.root.findByType(ChatInbox).props.query.data.items[0].chatId).toBe("b-inbox");
    act(() => tree.unmount());
    outer.clear();
    mockGet.mockImplementation(async () => ({
      chat: { id: "moved", title: "Moved", orgId: "b", userId: "user" },
    }));
  },
);

it("opens an organization-targeted Inbox notification in that organization", async () => {
  mockInbox.mockClear();
  const outer = createQueryClient();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <QueryClientProvider client={outer}>
        <HomeScreen />
      </QueryClientProvider>,
    );
  });
  await flush();
  expect(mockInbox.mock.calls.at(-1)?.[0].orgId).toBe("a");
  await act(async () => mockNotify?.({ kind: "inbox", orgSegment: "not-a-member" }));
  expect(mockInbox.mock.calls.at(-1)?.[0].orgId).toBe("a");
  expect(tree.root.findAllByType(ChatInbox)).toHaveLength(0);
  await act(async () => mockNotify?.({ kind: "inbox", orgSegment: "Beta-Team" }));
  await flush();
  expect(mockInbox.mock.calls.at(-1)?.[0].orgId).toBe("b");
  expect(tree.root.findByType(ChatInbox).props.query.data.items[0].chatId).toBe("b-inbox");
  act(() => tree.unmount());
  outer.clear();
});
