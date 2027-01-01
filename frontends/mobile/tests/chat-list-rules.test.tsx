import { create as createMessage } from "@bufbuild/protobuf";
import { afterEach, describe, expect, it, jest } from "@jest/globals";
import { CHAT_ACTIVITY, WORKSPACE_STATUS } from "@reliantlabs/app-core/chat-visibility";
import { notifyManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Text } from "react-native";
import { act, create, type ReactTestRenderer } from "react-test-renderer";

import { WorkspaceSidebar } from "../src/components/workspace-sidebar";
import { ChatActivity, ChatSchema, type Chat } from "../src/gen/reliant/v1/chat_pb";
import { WorktreeStatus, WorktreeSummarySchema } from "../src/gen/reliant/v1/worktree_pb";
import { useListedChats } from "../src/lib/chat-list";

const mockGetSetting = jest.fn<(request: { key: string }) => Promise<unknown>>();
jest.mock("../src/lib/chats", () => ({
  settings: { getSetting: (request: { key: string }) => mockGetSetting(request) },
}));
notifyManager.setScheduler((callback) => callback());

const workspace = (id: string, projectId: string, status: WorktreeStatus, isMain = false) =>
  createMessage(WorktreeSummarySchema, { id, projectId, name: id, status, isMain });
const done = workspace("done", "app", WorktreeStatus.COMPLETED);
const dropped = workspace("dropped", "app", WorktreeStatus.ABANDONED);
const mains = [
  workspace("app-main", "app", WorktreeStatus.ACTIVE, true),
  workspace("hid-main", "hid", WorktreeStatus.ACTIVE, true),
  // A closed main workspace closes the chats that run in it.
  workspace("old-main", "old", WorktreeStatus.COMPLETED, true),
];
const chat = (id: string, init: Record<string, unknown> = {}) =>
  createMessage(ChatSchema, { id, title: id, projectId: "app", ...init });
const chats = [
  chat("open"),
  chat("completed", { worktreeId: "done", worktree: done }),
  chat("abandoned", { worktreeId: "dropped", worktree: dropped }),
  chat("in-closed-main", { projectId: "old" }),
  chat("unknown-workspace", { worktreeId: "gone" }),
  chat("hidden", { projectId: "hid" }),
  chat("group", { projectId: "hid", projectGroupId: "group-1" }),
  // A general chat has no project or workspace of the person's.
  chat("general", { projectId: "hid", worktreeId: "done", worktree: done, generalChat: true }),
];
const active = ["open", "unknown-workspace", "hidden", "group", "general"];
const listed = ["open", "unknown-workspace", "group", "general"];

const stored = (entry: object, orgId = "org") => ({
  setting: { key: "sidebar.projects", value: JSON.stringify({ [orgId]: entry }) },
});

type Props = { projectId?: string; currentProjectId?: string; enabled?: boolean };
let ids: string[];
const report = (next: string[]) => (ids = next);
function Listed({ projectId, currentProjectId, enabled = true }: Props) {
  report(
    useListedChats({
      chats,
      mainWorktrees: mains,
      enabled,
      orgId: "org",
      projectId,
      currentProjectId,
    }).map((item) => item.id),
  );
  return null;
}

let client: QueryClient;
let tree: ReactTestRenderer;
async function render(props: Props = {}) {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  await act(async () => {
    tree = create(
      <QueryClientProvider client={client}>
        <Listed {...props} />
      </QueryClientProvider>,
    );
  });
  await act(async () => {});
}

afterEach(async () => {
  await act(async () => tree?.unmount());
  client?.clear();
  mockGetSetting.mockReset();
});

describe("useListedChats", () => {
  it("leaves out chats on closed workspaces and of hidden projects", async () => {
    mockGetSetting.mockResolvedValue(stored({ hidden: ["hid"] }));
    await render();
    expect(mockGetSetting).toHaveBeenCalledWith({ key: "sidebar.projects" });
    expect(ids).toEqual(listed);
  });

  it.each([
    ["the project list is narrowed to", { projectId: "hid" }, {}],
    ["of the open chat", { currentProjectId: "hid" }, {}],
    ["under show-all", {}, { show_all: true }],
  ])("keeps a hidden project %s", async (_, props, extra) => {
    mockGetSetting.mockResolvedValue(stored({ hidden: ["hid"], ...extra }));
    await render(props);
    expect(ids).toEqual(active);
  });

  it("reads the choices of the organization in view", async () => {
    mockGetSetting.mockResolvedValue(stored({ hidden: ["hid"] }, "another-org"));
    await render();
    expect(ids).toEqual(active);
  });

  it.each([
    ["is still loading", () => new Promise(() => {})],
    ["fails to load", () => Promise.reject(new Error("offline"))],
    ["is unreadable", () => Promise.resolve({ setting: { value: "not json" } })],
  ])("shows every project while the setting %s", async (_, read) => {
    mockGetSetting.mockImplementation(read);
    await render();
    expect(ids).toEqual(active);
  });

  it("does not read settings where it cannot", async () => {
    await render({ enabled: false });
    expect(mockGetSetting).not.toHaveBeenCalled();
    expect(ids).toEqual(active);
  });
});

describe("WorkspaceSidebar", () => {
  it("lists the newest first, as web does, or by the order the person chose", async () => {
    const at = (minute: number) => `2027-01-01T00:0${minute}:00Z`;
    const rows: Chat[] = [
      chat("newest", { createdAt: at(5), lastMessageAt: at(5) }),
      chat("unread", { createdAt: at(1), lastMessageAt: at(1), unread: true }),
      chat("failed", { createdAt: at(2), lastMessageAt: at(2), activity: ChatActivity.ERROR }),
      chat("asks", {
        createdAt: at(3),
        lastMessageAt: at(3),
        activity: ChatActivity.AWAITING_INPUT,
      }),
      // Latest to speak among those that want nothing.
      chat("spoke", { createdAt: at(0), lastMessageAt: at(6) }),
    ];
    await act(async () => {
      tree = create(<WorkspaceSidebar chats={rows} mainWorktrees={mains} open={() => {}} />);
    });
    const names = new Set<unknown>([...rows.map((row) => row.id), "Unread"]);
    const drawn = () =>
      tree.root
        .findAllByType(Text)
        .map((node) => node.props.children)
        .filter((value) => names.has(value));
    expect(drawn()).toEqual(["newest", "asks", "failed", "unread", "Unread", "spoke"]);
    await act(async () => {
      tree.update(
        <WorkspaceSidebar
          chats={rows}
          mainWorktrees={mains}
          open={() => {}}
          controls={{
            view: { show: "all", sort: "needs_attention_first", folded: [] },
            setShow: jest.fn(),
            setSort: jest.fn(),
            toggleFolded: jest.fn(),
          }}
        />,
      );
    });
    expect(drawn()).toEqual(["asks", "failed", "unread", "Unread", "spoke", "newest"]);
  });
});

it("names the shared rules' values as the protos do", () => {
  expect(WORKSPACE_STATUS).toEqual({
    COMPLETED: WorktreeStatus.COMPLETED,
    ABANDONED: WorktreeStatus.ABANDONED,
  });
  expect(CHAT_ACTIVITY).toEqual({
    IDLE: ChatActivity.IDLE,
    AWAITING_INPUT: ChatActivity.AWAITING_INPUT,
    ERROR: ChatActivity.ERROR,
    PAUSED: ChatActivity.PAUSED,
  });
});
