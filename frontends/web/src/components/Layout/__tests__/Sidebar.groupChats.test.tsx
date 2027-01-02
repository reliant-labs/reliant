// Copyright (c) 2026 Reliant Labs

/**
 * A group chat lives under its group (owner, 2026-12-16): a chat started on
 * a project group is listed in that group's own section, named for the group,
 * never under its primary project (Chat.project_id, kept for v1 clients).
 *
 *   All projects   a section per group, above the project sections;
 *   a group lens   the group's section first, its chats read by group
 *                  (ListChats' project_group_id) whatever their primary;
 *   one project    group chats are not listed at all.
 *
 * A group the viewer does not see (deleted, not shared) leaves its chats
 * under their project, as before groups had sections.
 */

import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { setTransport } from "../../../lib/connect";
import { mockTransport } from "../../../lib/test-utils";
import { ChatActivity, ChatState } from "../../../gen/reliant/v1/chat_pb";
import { WorktreeStatus } from "../../../gen/reliant/v1/worktree_pb";
import type { ScopeGroup } from "../../../lib/projectGroups";
import { useChatStore } from "../../../store/chatStore";
import { useProjectStore } from "../../../store/projectStore";
import { useActivityStore } from "../../../store/activityStore";
import { useChatListPreferencesStore } from "../../../store/chatListPreferencesStore";
import { useWorkspaceStateStore } from "../../../store/workspaceStateStore";

vi.mock("../../OnboardingFlow/useChatSetup", () => ({ useChatSetup: () => "ready" }));
vi.mock("../../forge-ui/tooltip", () => ({
  default: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("../../forge-ui/context_menu", () => ({ default: () => null }));
vi.mock("../../../hooks/useDebounce", () => ({ useDebounce: <T,>(value: T) => value }));

beforeEach(() =>
  setTransport(mockTransport({ "RunService.ListRuns": () => ({ runs: [], nextPageToken: "" }) })),
);
afterEach(() => setTransport(null));

const projects = vi.hoisted(() => [
  { id: "p-api", name: "api", path: "/p/api", last_active: "2024-01-02T00:00:00.000Z", is_git_repo: true, is_forge: false },
  { id: "p-web", name: "web", path: "/p/web", last_active: "2024-01-01T00:00:00.000Z", is_git_repo: true, is_forge: false },
]);
vi.mock("../../../hooks/project-queries", async (original) => ({
  ...(await original<typeof import("../../../hooks/project-queries")>()),
  useProjects: () => ({ projects }),
}));

const seen = vi.hoisted(() => ({ groups: [] as ScopeGroup[] }));
vi.mock("../../../hooks/project-group-queries", async (original) => ({
  ...(await original<typeof import("../../../hooks/project-group-queries")>()),
  useProjectGroups: () => ({ groups: seen.groups, available: true }),
}));

const mainOf = (projectId: string) => ({
  id: `w-main-${projectId}`,
  name: "main",
  branch: "main",
  path: `/p/${projectId}`,
  isMain: true,
  projectId,
  status: WorktreeStatus.ACTIVE,
});

const chat = (id: string, projectId: string, projectGroupId?: string) => ({
  id,
  title: `Chat ${id}`,
  projectId,
  projectGroupId,
  worktreeId: "",
  createdAt: "2024-01-01T00:00:00.000Z",
  updatedAt: "2024-01-01T00:00:00.000Z",
  lastMessageAt: "2024-01-01T00:00:00.000Z",
  unread: false,
  activity: ChatActivity.IDLE,
  workingThreads: 0,
  state: ChatState.IDLE,
});
// api: one chat of its own and one started on the Platform group (api its primary).
const CHATS = [chat("api-1", "p-api"), chat("group-on-api", "p-api", "g-platform"), chat("web-1", "p-web")];
// The group's own list: a chat whose primary is no longer a member too.
const GROUP_CHATS = [chat("group-on-api", "p-api", "g-platform"), chat("group-on-other", "p-other", "g-platform")];
// The archive: one of api's own, one started on the group (api its primary).
const archived = (id: string, projectId: string, projectGroupId?: string) => ({
  ...chat(id, projectId, projectGroupId),
  state: ChatState.ARCHIVED,
  worktreeName: "main",
});
const ARCHIVED = [archived("api-old", "p-api"), archived("group-old", "p-api", "g-platform")];

vi.mock("../../Phone/PhoneNavItem", () => ({ PhoneNavItem: () => null }));
vi.mock("../../../hooks/phone-queries", () => ({ usePhoneNeedsYou: () => 0 }));
vi.mock("../../../hooks/chat-queries", () => ({
  useGroupChatList: (groupId: string | null) => ({
    data: groupId === "g-platform" ? { chats: GROUP_CHATS, lastUserUpdateSequence: 0, mainWorktrees: [] } : undefined,
  }),
  useChatListWithWorkspaces: () => ({
    data: { chats: CHATS, lastUserUpdateSequence: 0, mainWorktrees: [mainOf("p-api"), mainOf("p-web")] },
    isLoading: false,
  }),
  useArchivedChats: () => ({ data: ARCHIVED, isFetched: true }),
  usePermanentlyDeleteChat: () => ({ mutateAsync: vi.fn() }),
  useArchiveChat: () => ({ mutateAsync: vi.fn(), mutate: vi.fn() }),
  useRenameChat: () => ({ mutateAsync: vi.fn() }),
  useUnarchiveChat: () => ({ mutateAsync: vi.fn() }),
  useChat: () => ({ data: undefined }),
}));
vi.mock("../../../hooks/inbox-queries", async () => {
  const actual = await vi.importActual<typeof import("../../../hooks/inbox-queries")>("../../../hooks/inbox-queries");
  return {
    ...actual,
    useInboxCounts: () => ({ data: { blockingCount: 0, hasInformational: false }, isError: false }),
    useInboxProjectId: () => undefined,
  };
});
vi.mock("../../../hooks/message-queries", () => ({ useMarkUnread: () => ({ mutateAsync: vi.fn() }) }));
const openNewGroupChat = vi.hoisted(() => vi.fn(async () => undefined));
vi.mock("../../../store/openChat", async (original) => ({
  ...(await original<typeof import("../../../store/openChat")>()),
  openNewGroupChat,
}));

import { Sidebar } from "../Sidebar";
import { ALL_PROJECTS_PICK, useShellLastPick } from "../sidebar/shellProject";

const platform: ScopeGroup = {
  id: "g-platform",
  name: "Platform",
  orgId: "org",
  createdBy: "me",
  visibility: "org",
  membership: "explicit",
  tagRule: [],
  memberIds: ["p-api", "p-web"],
  canEdit: true,
};

function renderSidebar(search: Record<string, unknown> = {}) {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={queryClient}>
      <Sidebar pathname="/" search={search} />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  seen.groups = [platform];
  Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value: vi.fn() });
  useShellLastPick.setState({ key: ALL_PROJECTS_PICK });
  useChatStore.setState({ activeChatId: null, selectChat: vi.fn() } as Partial<ReturnType<typeof useChatStore.getState>>);
  useProjectStore.setState({ currentProject: null } as Partial<ReturnType<typeof useProjectStore.getState>>);
  useWorkspaceStateStore.setState({ projectFilterId: null, machineFilterIds: null });
  useChatListPreferencesStore.setState({ viewMode: "grouped", sortOrder: "alphabetical_asc" });
  useActivityStore.setState({ entries: new Map(), activities: new Map(), workingThreads: new Map(), maxSeenSeq: 0 });
});

const section = (name: string) => screen.getByRole("region", { name });
const chatsIn = (region: HTMLElement) =>
  Array.from(region.querySelectorAll("[data-chat-id]")).map((row) => row.getAttribute("data-chat-id"));
const allChats = () => Array.from(document.querySelectorAll("[data-chat-id]")).map((row) => row.getAttribute("data-chat-id"));

describe("Sidebar: a group chat lives under its group", () => {
  it("lists it in its group's section across all projects, not under its primary", () => {
    renderSidebar();
    expect(chatsIn(section("Platform"))).toEqual(["group-on-api"]);
    expect(chatsIn(section("api"))).toEqual(["api-1"]);
    // The groups' sections come first.
    expect(allChats()[0]).toBe("group-on-api");
  });

  it("in its group's lens lists every chat of the group first, whatever its primary", () => {
    renderSidebar({ group: "g-platform" });
    expect(chatsIn(section("Platform"))).toEqual(["group-on-api", "group-on-other"]);
    expect(chatsIn(section("api"))).toEqual(["api-1"]);
    expect(allChats().slice(0, 2)).toEqual(["group-on-api", "group-on-other"]);
  });

  it("starts a new chat on the group from its section's +, as a project's + does on the project", async () => {
    openNewGroupChat.mockClear();
    renderSidebar();
    const heading = screen.getByTestId("sidebar-group-header-g-platform");
    const plus = within(heading).getByRole("button", { name: "New chat in Platform" });
    // The project's + beside it is a peer: the same name pattern and control.
    expect(within(screen.getByTestId("sidebar-project-header-p-api-heading")).getByRole("button", { name: "New chat in api" }).className).toBe(
      plus.className,
    );
    await userEvent.click(plus);
    expect(openNewGroupChat).toHaveBeenCalledWith("g-platform");
    // Keyboard: it is a plain button in the tab order, so Enter starts it too.
    openNewGroupChat.mockClear();
    plus.focus();
    await userEvent.keyboard("{Enter}");
    expect(openNewGroupChat).toHaveBeenCalledWith("g-platform");
  });

  it("is not listed in one project's chats", () => {
    useShellLastPick.setState({ key: "p-api" });
    renderSidebar();
    expect(allChats()).toEqual(["api-1"]);
    expect(screen.queryByTestId("sidebar-group-g-platform")).toBeNull();
  });

  it("stays under its project when the viewer does not see its group", () => {
    seen.groups = [];
    renderSidebar();
    expect(screen.queryByTestId("sidebar-group-g-platform")).toBeNull();
    expect(chatsIn(section("api")).sort()).toEqual(["api-1", "group-on-api"]);
  });

  describe("archived", () => {
    async function openArchive() {
      await userEvent.click(screen.getByTestId("project-filter-trigger"));
      await userEvent.click(await screen.findByRole("menuitemcheckbox", { name: "Archived chats" }));
    }

    it("lists an archived group chat under its group, first, not under its primary", async () => {
      renderSidebar();
      await openArchive();
      const group = await screen.findByTestId("sidebar-archived-group-g-platform");
      await userEvent.click(within(group).getByRole("button", { expanded: false }));
      expect(chatsIn(group)).toEqual(["group-old"]);
      expect(group).toHaveTextContent("Platform");
      // The groups first, then the projects (api's archive, still closed, holds only its own chat).
      const toggles = Array.from(screen.getByRole("region", { name: "Archived chats" }).querySelectorAll("[aria-expanded]"));
      expect(toggles).toHaveLength(2);
      expect(toggles[0]).toHaveTextContent(/^Platform$/);
      expect(toggles[1]).toHaveTextContent(/api$/);
      expect(allChats()).toEqual(["group-old"]);
    });

    it("leaves it out of one project's archive", async () => {
      useShellLastPick.setState({ key: "p-api" });
      useChatListPreferencesStore.setState({ viewMode: "flat" });
      renderSidebar();
      await openArchive();
      expect(await screen.findByText("Chat api-old")).toBeInTheDocument();
      expect(screen.queryByText("Chat group-old")).toBeNull();
    });

    it("keeps it under its project when the viewer does not see its group", async () => {
      seen.groups = [];
      useChatListPreferencesStore.setState({ viewMode: "flat" });
      renderSidebar();
      await openArchive();
      expect(screen.queryByTestId("sidebar-archived-group-g-platform")).toBeNull();
      expect(await screen.findByText("Chat group-old")).toBeInTheDocument();
    });
  });

  it("lists it in the flat view across all projects", () => {
    useChatListPreferencesStore.setState({ viewMode: "flat" });
    renderSidebar();
    expect(allChats().sort()).toEqual(["api-1", "group-on-api", "web-1"]);
  });
});
