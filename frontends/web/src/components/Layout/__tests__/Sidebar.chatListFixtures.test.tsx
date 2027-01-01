// Copyright (c) 2025 Reliant Labs

/**
 * The chat list web and native share (packages/app-core/test/chat-list-fixtures),
 * drawn by the real sidebar: order under each sort, grouping by project and
 * workspace, and the machine filter.
 */

import { cleanup, render } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  chatIds,
  fixtureChats,
  fixtureMachineFilters,
  fixtureMachines,
  fixtureOrders,
  fixtureWorkspaces,
} from "../../../../../../packages/app-core/test/chat-list-fixtures";
import { setTransport } from "../../../lib/connect";
import { mockTransport } from "../../../lib/test-utils";
import { ChatActivity, ChatState } from "../../../gen/reliant/v1/chat_pb";
import { DaemonStatus } from "../../../gen/reliant/v1/daemon_registry_pb";
import { WorktreeStatus } from "../../../gen/reliant/v1/worktree_pb";
import { useChatStore } from "../../../store/chatStore";
import { useWorktreeStore } from "../../../store/worktreeStore";
import { useProjectStore } from "../../../store/projectStore";
import { useActivityStore } from "../../../store/activityStore";
import { useChatListPreferencesStore } from "../../../store/chatListPreferencesStore";
import { useWorkspaceStateStore } from "../../../store/workspaceStateStore";

vi.mock("../../OnboardingFlow/useChatSetup", () => ({
  useChatSetup: () => "ready",
}));
vi.mock("../../forge-ui/tooltip", () => ({
  default: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("../../forge-ui/context_menu", () => ({ default: () => null }));
vi.mock("../../../hooks/useDebounce", () => ({
  useDebounce: <T,>(value: T) => value,
}));
vi.mock("../../Phone/PhoneNavItem", () => ({ PhoneNavItem: () => null }));
vi.mock("../../../hooks/phone-queries", () => ({ usePhoneNeedsYou: () => 0 }));

const projects = await vi.hoisted(async () => {
  const fixtures = await import(
    "../../../../../../packages/app-core/test/chat-list-fixtures"
  );
  return fixtures.fixtureProjects.map((project) => ({
    ...project,
    path: `/p/${project.id}`,
    last_active: "2027-01-01T00:00:00.000Z",
    is_git_repo: true,
    is_forge: false,
  }));
});
vi.mock("../../../hooks/project-queries", async (original) => ({
  ...(await original<typeof import("../../../hooks/project-queries")>()),
  useProjects: () => ({ projects }),
}));

const machines = fixtureMachines.map((daemonId, index) => ({
  daemonId,
  hostname: daemonId,
  name: daemonId,
  status: DaemonStatus.ACTIVE,
  daemonType: "self_hosted",
  isDefault: index === 0,
}));
vi.mock("../../../hooks/useOnboardingQueries", async (original) => ({
  ...(await original<typeof import("../../../hooks/useOnboardingQueries")>()),
  useDaemonList: () => ({ data: machines }),
}));

const workspaces = fixtureWorkspaces.map((workspace) => ({
  id: workspace.id,
  projectId: workspace.projectId,
  name: workspace.name,
  branch: workspace.name,
  path: `/p/${workspace.id}`,
  isMain: workspace.isMain,
  status: WorktreeStatus.ACTIVE,
}));
// The branch workspace's machine comes from worktree reads already cached.
const cached = fixtureWorkspaces.map(({ id, isMain, daemonId }) => ({
  id,
  is_main: isMain,
  daemon_id: daemonId,
}));
vi.mock("../../../hooks/worktree-queries", async (original) => ({
  ...(await original<typeof import("../../../hooks/worktree-queries")>()),
  useCachedWorktrees: () => cached,
}));

const chats = fixtureChats.map(({ awaitingInput: _, ...chat }) => ({
  ...chat,
  title: chat.id,
  worktreeId: chat.worktreeId ?? "",
  worktree: workspaces.find((workspace) => workspace.id === chat.worktreeId),
  updatedAt: chat.lastMessageAt,
  noMachine: chat.noMachine ?? false,
  unread: chat.unread ?? false,
  activity: ChatActivity.IDLE,
  workingThreads: 0,
  state: ChatState.IDLE,
}));
vi.mock("../../../hooks/chat-queries", () => ({
  useGroupChatList: () => ({ data: undefined }),
  useChatListWithWorkspaces: () => ({
    data: {
      chats,
      lastUserUpdateSequence: 0,
      mainWorktrees: workspaces.filter((workspace) => workspace.isMain),
    },
    isLoading: false,
  }),
  useArchivedChats: () => ({ data: [], isFetched: true }),
  usePermanentlyDeleteChat: () => ({ mutateAsync: vi.fn() }),
  useArchiveChat: () => ({ mutateAsync: vi.fn(), mutate: vi.fn() }),
  useRenameChat: () => ({ mutateAsync: vi.fn() }),
  useUnarchiveChat: () => ({ mutateAsync: vi.fn() }),
  useChat: () => ({ data: undefined }),
}));
vi.mock("../../../hooks/inbox-queries", async () => ({
  ...(await vi.importActual<typeof import("../../../hooks/inbox-queries")>(
    "../../../hooks/inbox-queries",
  )),
  useInboxCounts: () => ({
    data: { blockingCount: 0, hasInformational: false },
    isError: false,
  }),
  useInboxProjectId: () => undefined,
}));
vi.mock("../../../hooks/message-queries", () => ({
  useMarkUnread: () => ({ mutateAsync: vi.fn() }),
}));

import { Sidebar } from "../Sidebar";
import { ALL_PROJECTS_PICK, useShellLastPick } from "../sidebar/shellProject";

beforeEach(() => {
  setTransport(
    mockTransport({
      "RunService.ListRuns": () => ({ runs: [], nextPageToken: "" }),
    }),
  );
  Object.defineProperty(HTMLElement.prototype, "scrollIntoView", {
    configurable: true,
    value: vi.fn(),
  });
  useShellLastPick.setState({ key: ALL_PROJECTS_PICK });
  useChatStore.setState({ activeChatId: null, selectChat: vi.fn() } as Partial<
    ReturnType<typeof useChatStore.getState>
  >);
  useWorktreeStore.setState({
    currentWorktreeId: null,
    currentWorktreeProjectId: null,
    switchWorktreeContext: vi.fn(async () => undefined),
  } as Partial<ReturnType<typeof useWorktreeStore.getState>>);
  useProjectStore.setState({ currentProject: null } as Partial<
    ReturnType<typeof useProjectStore.getState>
  >);
  useWorkspaceStateStore.setState({
    projectFilterId: null,
    machineFilterIds: null,
  });
  useActivityStore.setState({
    entries: new Map(),
    activities: new Map(
      fixtureChats
        .filter((chat) => chat.awaitingInput)
        .map((chat) => [chat.id, ChatActivity.AWAITING_INPUT]),
    ),
    workingThreads: new Map(),
    maxSeenSeq: 0,
  });
});
afterEach(() => {
  cleanup();
  setTransport(null);
});

const general = new Set(
  fixtureChats.filter((chat) => chat.generalChat).map((chat) => chat.id),
);
const projectOf = new Map(
  fixtureChats.map((chat) => [chat.id, chat.projectId]),
);

/** The drawn rows: general chats, then each project's, in the order on screen. */
function drawn() {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  render(
    <QueryClientProvider client={queryClient}>
      <Sidebar pathname="/" />
    </QueryClientProvider>,
  );
  const ids = Array.from(
    document.querySelectorAll("[data-chat-id]"),
    (row) => row.getAttribute("data-chat-id")!,
  );
  const sections: Array<readonly [string, string[]]> = [];
  for (const id of ids.filter((id) => !general.has(id))) {
    const last = sections[sections.length - 1];
    if (last?.[0] === projectOf.get(id)) last[1].push(id);
    else sections.push([projectOf.get(id)!, [id]]);
  }
  return { general: ids.filter((id) => general.has(id)), projects: sections };
}

describe("Sidebar: the shared chat list fixtures", () => {
  it.each(Object.entries(fixtureOrders))(
    "orders and groups by %s",
    (sortOrder, expected) => {
      useChatListPreferencesStore.setState({
        viewMode: "grouped",
        sortOrder: sortOrder as keyof typeof fixtureOrders,
      });
      expect(drawn()).toEqual({
        general: expected.general,
        projects: chatIds(expected.projects),
      });
    },
  );

  it.each(fixtureMachineFilters)(
    "shows $name",
    ({ filter, projects: expected }) => {
      useChatListPreferencesStore.setState({
        viewMode: "grouped",
        sortOrder: "newest_first",
      });
      useWorkspaceStateStore.setState({ machineFilterIds: filter });
      expect(drawn()).toEqual({
        general: fixtureOrders.newest_first.general,
        projects: chatIds(expected),
      });
    },
  );
});
