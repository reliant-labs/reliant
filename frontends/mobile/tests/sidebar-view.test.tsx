import { create as createMessage } from "@bufbuild/protobuf";
import { afterEach, beforeEach, describe, expect, it, jest } from "@jest/globals";
import { notifyManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Text } from "react-native";
import { act, create, type ReactTestRenderer } from "react-test-renderer";

import { WorkspaceSidebar, type WorkspaceSidebarProps } from "../src/components/workspace-sidebar";
import { ChatActivity, ChatSchema, type Chat } from "../src/gen/reliant/v1/chat_pb";
import { WorktreeSummarySchema } from "../src/gen/reliant/v1/worktree_pb";
import { listScopeChats, searchScopeChats } from "../src/lib/project-groups";
import { parseSidebarView, useSidebarView } from "../src/lib/sidebar-view";

const mockStore = new Map<string, string>();
jest.mock("expo-secure-store", () => ({
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 1,
  getItemAsync: async (key: string) => mockStore.get(key) ?? null,
  setItemAsync: async (key: string, value: string) => void mockStore.set(key, value),
}));
type Read = (request: Record<string, unknown>) => Promise<unknown>;
const mockArchived = jest.fn<Read>();
const mockList = jest.fn<Read>();
const mockSearch = jest.fn<Read>();
jest.mock("../src/lib/chats", () => ({
  chats: {
    listArchivedChats: (request: Record<string, unknown>) => mockArchived(request),
    listChats: (request: Record<string, unknown>) => mockList(request),
    searchChats: (request: Record<string, unknown>) => mockSearch(request),
  },
}));
jest.mock("../src/components/chat-sheet", () => ({
  ChatSheet: ({ visible, children }: { visible: boolean; children: React.ReactNode }) =>
    visible ? children : null,
}));
notifyManager.setScheduler((callback) => callback());

const main = createMessage(WorktreeSummarySchema, {
  id: "main",
  projectId: "app",
  name: "main",
  isMain: true,
});
const branch = createMessage(WorktreeSummarySchema, { id: "wt", projectId: "app", name: "branch" });
const chat = (id: string, init: Record<string, unknown> = {}) =>
  createMessage(ChatSchema, { id, title: id, projectId: "app", ...init });
const rows = [
  chat("idle"),
  chat("running", { activity: ChatActivity.RUNNING }),
  chat("asks", { activity: ChatActivity.AWAITING_INPUT, worktreeId: "wt", worktree: branch }),
  chat("failed", { activity: ChatActivity.ERROR }),
  chat("unread", { unread: true }),
  chat("paused", { activity: ChatActivity.PAUSED }),
  chat("machine", { activity: ChatActivity.WAITING_FOR_DAEMON }),
  chat("loose", { projectId: "system", generalChat: true }),
  chat("grouped", { projectGroupId: "g" }),
];
const groups = [{ id: "g", name: "Shop" }];

function Sidebar(props: Partial<WorkspaceSidebarProps>) {
  const controls = useSidebarView("person", "org");
  return (
    <WorkspaceSidebar
      chats={rows}
      mainWorktrees={[main]}
      projectNames={new Map([["app", "App"]])}
      groups={groups}
      open={() => {}}
      controls={controls}
      orgId="org"
      {...props}
    />
  );
}

let client: QueryClient;
let tree: ReactTestRenderer;
const view = (props: Partial<WorkspaceSidebarProps> = {}) => (
  <QueryClientProvider client={client}>
    <Sidebar {...props} />
  </QueryClientProvider>
);
async function render(props?: Partial<WorkspaceSidebarProps>) {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () => {
    tree = create(view(props));
  });
}
const button = (label: string) =>
  tree.root.findAll(
    (node) =>
      typeof node.props.onPress === "function" &&
      String(node.props.accessibilityLabel).startsWith(label),
    { deep: false },
  )[0];
const press = (label: string) => act(async () => button(label).props.onPress());
const names = new Set<unknown>([...rows, { id: "old" }, { id: "elsewhere" }].map(({ id }) => id));
const listed = () =>
  tree.root
    .findAllByType(Text)
    .map((node) => node.props.children)
    .filter((value) => names.has(value))
    .sort();

beforeEach(() => mockStore.clear());
afterEach(async () => {
  await act(async () => tree?.unmount());
  client?.clear();
  for (const mock of [mockArchived, mockList, mockSearch]) mock.mockReset();
});

describe("folding", () => {
  it("folds a workspace, a project, a group and the chats with no project, and remembers it", async () => {
    await render();
    expect(listed()).toHaveLength(rows.length);
    await press("branch");
    expect(listed()).not.toContain("asks");
    // A folded section still says that a chat in it is waiting.
    expect(button("branch").props.accessibilityLabel).toBe("branch, 1 chat, a chat needs you");
    expect(button("branch").props.accessibilityState).toEqual({ expanded: false });
    await press("No project");
    await press("Shop");
    expect(listed()).not.toContain("loose");
    expect(listed()).not.toContain("grouped");

    await act(async () => tree.unmount());
    await render();
    expect(listed()).toEqual(["failed", "idle", "machine", "paused", "running", "unread"]);
    await press("App");
    expect(listed()).toEqual([]);
    await press("App");
    await press("branch");
    expect(listed()).toContain("asks");
  });

  it("reads a damaged preference as the default", () => {
    const fallback = { show: "all", sort: "newest_first", folded: [] };
    for (const raw of [null, "not json", "3", '{"sort":"x","show":"archived","folded":[1]}'])
      expect(parseSidebarView(raw)).toEqual(fallback);
  });
});

describe("filters", () => {
  it("shows only active chats, keeping the open one once it is read", async () => {
    await render();
    await press("Filter and sort chats. Showing all chats");
    await press("Active chats");
    expect(listed()).toEqual(["asks", "failed", "machine", "running", "unread"]);
    expect(button("Filter and sort chats").props.accessibilityLabel).toContain("Active");
    const read = rows.map((row) => (row.id === "unread" ? chat("unread") : row)) as Chat[];
    await act(async () => tree.update(view({ chats: read, selected: "unread" })));
    expect(listed()).toContain("unread");
    await act(async () => tree.update(view({ chats: read })));
    expect(listed()).not.toContain("unread");
  });

  it("reads archived chats only when asked, a page at a time, for the list's project", async () => {
    mockArchived.mockResolvedValueOnce({
      chats: [{ chat: chat("old") }, { chat: chat("elsewhere", { projectId: "other" }) }],
      nextPageToken: "next",
    });
    await render({ scope: { mode: "one" }, scopeProjectIds: ["app"] });
    expect(mockArchived).not.toHaveBeenCalled();
    await press("Filter and sort chats");
    await press("Archived chats");
    expect(listed()).toEqual(["old"]);
    expect(mockArchived).toHaveBeenLastCalledWith({
      orgId: "org",
      pageSize: 50,
      pageToken: undefined,
    });
    mockArchived.mockResolvedValueOnce({ chats: [{ chat: chat("idle") }], nextPageToken: "" });
    const more = tree.root.findAll((node) => node.props.label === "Show more")[0];
    await act(async () => more.props.onPress());
    expect(mockArchived).toHaveBeenLastCalledWith(expect.objectContaining({ pageToken: "next" }));
    expect(listed()).toEqual(["idle", "old"]);
  });
});

describe("a project group's chats", () => {
  const signal = new AbortController().signal;
  const group = { id: "g", memberProjectIds: ["app", "lib"] };

  it("are those started on it and its projects' own, once each", async () => {
    mockList.mockImplementation(async ({ projectGroupId }) =>
      projectGroupId
        ? { chats: [chat("grouped")], mainWorktrees: [main] }
        : { chats: [chat("idle"), chat("grouped")], mainWorktrees: [main] },
    );
    const result = await listScopeChats({ orgId: "org", group, limit: 5 }, { signal });
    expect(result.chats.map(({ id }) => id)).toEqual(["grouped", "idle"]);
    expect(result.mainWorktrees).toHaveLength(1);
    // The server refuses the two scopes in one request.
    expect(mockList.mock.calls.map(([request]) => request)).toEqual([
      { orgId: "org", projectGroupId: "g", limit: 5 },
      { orgId: "org", projectIds: ["app", "lib"], limit: 5 },
    ]);
  });

  it("never widen to every project when the group has none the person can read", async () => {
    mockList.mockResolvedValue({ chats: [], mainWorktrees: [] });
    mockSearch.mockResolvedValue({ chats: [] });
    const empty = { id: "g", memberProjectIds: [] };
    await listScopeChats({ group: empty, limit: 5 }, { signal });
    await searchScopeChats({ group: empty, query: "x", limit: 5 }, { signal });
    expect(mockList).toHaveBeenCalledTimes(1);
    expect(mockSearch).toHaveBeenCalledTimes(1);
  });
});
