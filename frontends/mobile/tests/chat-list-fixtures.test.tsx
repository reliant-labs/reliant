import { create as createMessage } from "@bufbuild/protobuf";
import { describe, expect, it, jest } from "@jest/globals";
import { sortChats } from "@reliantlabs/app-core";
import { groupWorkspaceChats } from "@reliantlabs/app-core/chat-grouping";
import { chatSearchResults, MOBILE_CHAT_SEARCH_POLICY } from "@reliantlabs/app-core/chat-search";
import { notifyManager, QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Text } from "react-native";
import { act, create, type ReactTestRenderer } from "react-test-renderer";

import {
  fixtureChats,
  fixtureMachineFilters,
  fixtureMachines,
  fixtureOrders,
  fixtureProjects,
  fixtureWorkspaces,
  type FixtureSection,
} from "../../../packages/app-core/test/chat-list-fixtures";
import { ChatSearch } from "../src/components/chat-search";
import { WorkspaceSidebar } from "../src/components/workspace-sidebar";
import { ChatActivity, ChatSchema } from "../src/gen/reliant/v1/chat_pb";
import { DaemonStatus } from "../src/gen/reliant/v1/daemon_registry_pb";
import { WorktreeSummarySchema } from "../src/gen/reliant/v1/worktree_pb";
import { useRecentMachineFilter } from "../src/lib/recent-machine-filter";

jest.mock("../src/lib/recent-machine-filter-preference", () => ({
  recentMachinePreferenceKey: () => "key",
  loadRecentMachinePreference: () => Promise.resolve(null),
  saveRecentMachinePreference: jest.fn(),
}));
const mockDaemons = () => ({
  daemons: fixtureMachines.map((daemonId, index) => ({
    daemonId,
    status: DaemonStatus.ACTIVE,
    isDefault: index === 0,
  })),
});
jest.mock("../src/lib/connect", () => ({
  connectClient: () => ({ listDaemons: () => Promise.resolve(mockDaemons()) }),
  transportForIdentity: jest.fn(),
}));
jest.mock("../src/lib/control-plane-read", () => ({ listMachineOrganizations: jest.fn() }));
notifyManager.setScheduler((callback) => callback());

const workspaces = fixtureWorkspaces.map((workspace) =>
  createMessage(WorktreeSummarySchema, {
    id: workspace.id,
    projectId: workspace.projectId,
    name: workspace.name,
    branch: workspace.name,
    isMain: workspace.isMain,
  }),
);
const mainWorktrees = workspaces.filter((workspace) => workspace.isMain);
const chats = fixtureChats.map(({ awaitingInput, ...chat }) =>
  createMessage(ChatSchema, {
    ...chat,
    title: chat.id,
    worktree: workspaces.find((workspace) => workspace.id === chat.worktreeId),
    activity: awaitingInput ? ChatActivity.AWAITING_INPUT : ChatActivity.IDLE,
  }),
);
const needsYou = new Set(
  fixtureChats.filter((chat) => chat.unread || chat.awaitingInput).map((chat) => chat.id),
);

type Menu = ReturnType<typeof useRecentMachineFilter>["menu"];

/** The Recent list as the workspace screen mounts it: the machine filter, then the sidebar. */
function RecentList({ report }: { report: (menu: Menu) => void }) {
  const recent = useRecentMachineFilter({
    enabled: true,
    subject: "person",
    activeOrgId: "org",
    multiOrg: false,
    chats,
  });
  report(recent.menu);
  return (
    <WorkspaceSidebar
      chats={recent.chats}
      machineMenu={recent.menu}
      mainWorktrees={mainWorktrees}
      projectNames={new Map(fixtureProjects.map((project) => [project.id, project.name]))}
      open={() => {}}
    />
  );
}

const names = new Set<unknown>([
  ...fixtureProjects.map((project) => project.name),
  ...fixtureWorkspaces.map((workspace) => workspace.name),
  ...fixtureChats.map((chat) => chat.id),
]);
const drawn = (tree: ReactTestRenderer) =>
  tree.root
    .findAllByType(Text)
    .map((node) => node.props.children)
    .filter((value) => names.has(value));

/** What the sidebar draws for a fixture list: general chats, then each header and its rows. */
const outline = (projects: FixtureSection[], filtered = false) => [
  ...fixtureOrders.needs_attention_first.general,
  ...projects.flatMap(([projectId, sections]) => [
    fixtureProjects.find((project) => project.id === projectId)!.name,
    // A main workspace with nothing to show still heads its project.
    ...(filtered && !sections.some(([id]) => id === `${projectId}-main`)
      ? [`${projectId} main`]
      : []),
    ...sections.flatMap(([id, ids]) => [
      fixtureWorkspaces.find((workspace) => workspace.id === id)!.name,
      ...ids,
    ]),
  ]),
];

describe("shared chat list fixtures", () => {
  it("draws the Recent list in order and grouped, and narrows it by machine", async () => {
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    // The branch workspace's machine comes from the composer's worktree read.
    client.setQueryData(["chat-worktrees", "app"], {
      worktrees: fixtureWorkspaces.map(({ id, isMain, daemonId }) => ({ id, isMain, daemonId })),
    });
    let tree!: ReactTestRenderer;
    let menu: Menu;
    await act(async () => {
      tree = create(
        <QueryClientProvider client={client}>
          <RecentList report={(next) => (menu = next)} />
        </QueryClientProvider>,
      );
    });
    try {
      // The unread chat and the blocked one lead their lists.
      expect(drawn(tree)).toEqual(outline(fixtureOrders.needs_attention_first.projects));

      for (const { filter, projects, attentionFirst } of fixtureMachineFilters) {
        await act(async () => menu!.setFilter(filter));
        expect(drawn(tree)).toEqual(outline(attentionFirst ?? projects, true));
      }
    } finally {
      await act(async () => tree.unmount());
      client.clear();
    }
  });

  it("draws search history as the server listed it, and matches titles in that order", async () => {
    // As the workspace screen builds it for a reader with no server search.
    const screen = (term: string) => (
      <ChatSearch
        query={term}
        onChange={() => {}}
        open={() => {}}
        chats={chatSearchResults({
          term,
          chats,
          hits: undefined,
          serverSearch: false,
          policy: MOBILE_CHAT_SEARCH_POLICY,
        })}
      />
    );
    let tree!: ReactTestRenderer;
    await act(async () => {
      tree = create(screen(""));
    });
    expect(drawn(tree)).toEqual(fixtureChats.map((chat) => chat.id));
    await act(async () => tree.update(screen("FEATURE")));
    expect(drawn(tree)).toEqual(["feature-old", "feature-new"]);
    await act(async () => tree.unmount());
  });

  it.each(Object.entries(fixtureOrders))("orders and groups by %s", (sortOrder, expected) => {
    const order = sortOrder as keyof typeof fixtureOrders;
    const needsAttention = (chat: { id: string }) => needsYou.has(chat.id);
    const general = sortChats(
      chats.filter((chat) => chat.generalChat),
      order,
      needsAttention,
    );
    expect(general.map((chat) => chat.id)).toEqual(expected.general);
    for (const [projectId, sections] of expected.projects) {
      const main = mainWorktrees.find((workspace) => workspace.projectId === projectId)!;
      const grouped = groupWorkspaceChats(
        projectId,
        chats.filter((chat) => chat.projectId === projectId && !chat.generalChat),
        (chat) => chat.worktree ?? main,
        main,
        false,
        order,
        needsAttention,
      );
      expect(grouped.map((g) => [g.worktreeId, g.chats.map((chat) => chat.id)])).toEqual(sections);
    }
  });
});
