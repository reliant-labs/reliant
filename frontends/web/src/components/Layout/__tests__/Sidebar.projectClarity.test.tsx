// Copyright (c) 2025 Reliant Labs

/**
 * Which project each chat is in, at a glance (owner, 2026-10-31: "we need to
 * do a better job about showing which chat is in which project").
 *
 * All projects, grouped: each project is a section whose header is the
 * strongest thing in the list — a project mark and its name, pinned while
 * its chats scroll — and a project whose only workspace is main lists its
 * chats straight under that header, with no "MAIN" heading that outweighed
 * the project's. Branch workspaces stay, as quiet labels under the project.
 * Flat and archived lists, which have no project headers, name the project on
 * the row; the archive groups by project across projects instead of merging
 * every project's "main" into one group.
 */

import { act, cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { setTransport } from "../../../lib/connect";
import { mockTransport } from "../../../lib/test-utils";
import { ChatActivity, ChatState } from "../../../gen/reliant/v1/chat_pb";
import { WorktreeStatus } from "../../../gen/reliant/v1/worktree_pb";
import { useChatStore } from "../../../store/chatStore";
import { useWorktreeStore } from "../../../store/worktreeStore";
import { useProjectStore } from "../../../store/projectStore";
import { useActivityStore } from "../../../store/activityStore";
import { useChatListPreferencesStore } from "../../../store/chatListPreferencesStore";
import { useWorkspaceStateStore } from "../../../store/workspaceStateStore";

// A person whose chats can run (onboarded, with a machine): the chat list, not the Set up chats card.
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
  // No chats, used just now so they are listed: one whose main checkout the
  // list carries, and one whose main checkout it does not.
  { id: "p-idle", name: "idle", path: "/p/idle", last_active: new Date().toISOString(), is_git_repo: true, is_forge: false },
  { id: "p-bare", name: "bare", path: "/p/bare", last_active: new Date().toISOString(), is_git_repo: true, is_forge: false },
]);
vi.mock("../../../hooks/project-queries", async (original) => ({
  ...(await original<typeof import("../../../hooks/project-queries")>()),
  useProjects: () => ({ projects }),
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
const feature = {
  id: "w-web-feature",
  name: "feature",
  branch: "feature/login",
  path: "/p/web-feature",
  isMain: false,
  projectId: "p-web",
  status: WorktreeStatus.ACTIVE,
};
const MAIN_WORKTREES = [mainOf("p-api"), mainOf("p-web"), mainOf("p-idle")];

const chat = (id: string, projectId: string, worktree?: typeof feature) => ({
  id,
  title: `Chat ${id}`,
  projectId,
  worktree,
  worktreeId: worktree?.id ?? "",
  createdAt: "2024-01-01T00:00:00.000Z",
  updatedAt: "2024-01-01T00:00:00.000Z",
  lastMessageAt: "2024-01-01T00:00:00.000Z",
  unread: false,
  activity: ChatActivity.IDLE,
  workingThreads: 0,
  state: ChatState.IDLE,
});
// api: two chats on main only. web: one on main, one on a branch workspace.
const CHATS = [chat("api-1", "p-api"), chat("api-2", "p-api"), chat("web-main", "p-web"), chat("web-branch", "p-web", feature)];
// What the list answers; a test that empties it sets `listed.chats`.
const listed = vi.hoisted(() => ({ chats: undefined as unknown[] | undefined }));
const ARCHIVED = [
  { ...chat("api-old", "p-api"), state: ChatState.ARCHIVED, worktreeName: "main" },
  { ...chat("web-old", "p-web"), state: ChatState.ARCHIVED, worktreeName: "main" },
];

vi.mock("../../Phone/PhoneNavItem", () => ({ PhoneNavItem: () => null }));
vi.mock("../../../hooks/phone-queries", () => ({ usePhoneNeedsYou: () => 0 }));
vi.mock("../../../hooks/chat-queries", () => ({
  useGroupChatList: () => ({ data: undefined }),
  useChatListWithWorkspaces: () => ({
    data: { chats: listed.chats ?? CHATS, lastUserUpdateSequence: 0, mainWorktrees: MAIN_WORKTREES },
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

import { Sidebar } from "../Sidebar";
import { beforeEach as shellBeforeEach } from "vitest";
import { ALL_PROJECTS_PICK, useShellLastPick } from "../sidebar/shellProject";

// The project shell (U6b): these tests read the list across every project, as "All projects" shows it, on the chat home where Chats are open.
shellBeforeEach(() => useShellLastPick.setState({ key: ALL_PROJECTS_PICK }));

function renderSidebar() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={queryClient}>
      <Sidebar pathname="/" />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  listed.chats = undefined;
  Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value: vi.fn() });
  useChatStore.setState({ activeChatId: "web-branch", selectChat: vi.fn() } as Partial<
    ReturnType<typeof useChatStore.getState>
  >);
  useWorktreeStore.setState({
    currentWorktreeId: null,
    currentWorktreeProjectId: null,
    switchWorktreeContext: vi.fn(async () => undefined),
  } as Partial<ReturnType<typeof useWorktreeStore.getState>>);
  useProjectStore.setState({ currentProject: null } as Partial<ReturnType<typeof useProjectStore.getState>>);
  useWorkspaceStateStore.setState({ projectFilterId: null });
  useChatListPreferencesStore.setState({ viewMode: "grouped", sortOrder: "alphabetical_asc" });
  useActivityStore.setState({ entries: new Map(), activities: new Map(), workingThreads: new Map(), maxSeenSeq: 0 });
});

const section = (name: string) => screen.getByRole("region", { name });
const chatIn = (region: HTMLElement) =>
  Array.from(region.querySelectorAll("[data-chat-id]")).map((row) => row.getAttribute("data-chat-id"));

describe("Sidebar: which project a chat is in", () => {
  it("shows general chats as ungrouped history without a backing project", () => {
    listed.chats = [...CHATS, { ...chat("general", "system"), generalChat: true }];
    renderSidebar();
    const row = screen.getByText("Chat general").closest("[data-chat-id]");
    expect(row).toBeInTheDocument();
    expect(row?.closest('[data-testid^="sidebar-project-header"]')).toBeNull();
    expect(screen.queryByRole("region", { name: "system" })).not.toBeInTheDocument();
  });

  describe("the Chats heading folds the chats in no project", () => {
    const general = (id: string) => ({ ...chat(id, "system"), generalChat: true });
    const toggle = () => screen.getByTestId("sidebar-chats-toggle");

    it("hides and shows them, and leaves the projects' chats alone", async () => {
      listed.chats = [...CHATS, general("general")];
      renderSidebar();
      expect(toggle()).toHaveAttribute("aria-expanded", "true");

      await userEvent.click(toggle());
      expect(toggle()).toHaveAttribute("aria-expanded", "false");
      expect(screen.queryByText("Chat general")).toBeNull();
      expect(chatIn(section("api"))).toEqual(["api-1", "api-2"]);

      await userEvent.click(toggle());
      expect(screen.getByText("Chat general")).toBeInTheDocument();
    });

    it("folds the open chat too, moving the list's tab stop to a row that is there", async () => {
      listed.chats = [...CHATS, general("general")];
      useChatStore.setState({ activeChatId: "general" });
      renderSidebar();
      await userEvent.click(toggle());
      expect(screen.queryByText("Chat general")).toBeNull();
      expect(document.querySelectorAll('[data-chat-row][tabindex="0"]')).toHaveLength(1);
    });

    it("opens again when one of them is opened from elsewhere", async () => {
      listed.chats = [...CHATS, general("general")];
      renderSidebar();
      await userEvent.click(toggle());
      act(() => useChatStore.setState({ activeChatId: "general" }));
      expect(await screen.findByText("Chat general")).toBeInTheDocument();
      expect(toggle()).toHaveAttribute("aria-expanded", "true");
    });

    it("shows a needs-you dot while folded, when no row can", async () => {
      listed.chats = [...CHATS, general("general")];
      useActivityStore.setState({ activities: new Map([["general", ChatActivity.AWAITING_INPUT]]) });
      renderSidebar();
      expect(screen.queryByTestId("sidebar-chats-needs-you")).toBeNull();
      await userEvent.click(toggle());
      expect(screen.getByTestId("sidebar-chats-needs-you")).toHaveAccessibleName("A chat needs you");
    });

    it("is a plain label with none of them, or in the flat list", () => {
      renderSidebar();
      expect(screen.queryByTestId("sidebar-chats-toggle")).toBeNull();
      cleanup();
      listed.chats = [...CHATS, general("general")];
      useChatListPreferencesStore.setState({ viewMode: "flat" });
      renderSidebar();
      expect(screen.queryByTestId("sidebar-chats-toggle")).toBeNull();
      expect(screen.getByText("Chat general")).toBeInTheDocument();
    });
  });

  it("heads every project's chats with \"project · branch\", and marks the open chat on its row, not its project", () => {
    renderSidebar();
    const api = section("api");
    const web = section("web");
    expect(chatIn(api)).toEqual(["api-1", "api-2"]);
    expect(chatIn(web).sort()).toEqual(["web-branch", "web-main"]);

    // One small heading per workspace (U6d): the project, then the branch.
    const apiHeading = screen.getByTestId("sidebar-project-header-p-api-heading");
    expect(apiHeading).toHaveTextContent(/api\s*·\s*main/);
    expect(within(apiHeading).getByRole("button", { expanded: true })).toBeInTheDocument();
    // Pinned while its chats scroll under it.
    expect(apiHeading).toHaveClass("sticky");
    const open = within(section("web")).getAllByRole("button").find((b) => b.getAttribute("aria-current") === "true");
    expect(open?.closest("[data-chat-id]")).not.toBeNull();
  });

  it("lists every chat at the list's one left edge, under its heading (no deep indent)", () => {
    renderSidebar();
    const api = section("api");
    expect(within(api).getByText("main")).toBeInTheDocument();
    for (const row of api.querySelectorAll("[data-chat-row]")) expect(row.className).toContain("pl-2");
  });

  it("keeps branch workspaces as labels under the project when it has them", () => {
    renderSidebar();
    const web = section("web");
    expect(within(web).getByText("feature/login")).toBeInTheDocument();
    expect(within(web).getByText("main")).toBeInTheDocument();
    // A quiet label, not an uppercase heading competing with the project's.
    expect(within(web).getByText("feature/login")).not.toHaveClass("uppercase");
  });

  // Owner, 2026-11-25: "reliant-labs · main" showed `+ + …`, the main
  // workspace's New chat and the project's. One `+` per heading: the main
  // checkout's is the project's, a branch keeps its own, and the project's
  // menu stays on its first heading.
  it("gives every heading one New chat: the main checkout's is the project's", () => {
    renderSidebar();
    for (const name of ["api", "web"]) {
      for (const heading of section(name).querySelectorAll<HTMLElement>(".group\\/ws")) {
        expect(heading.querySelectorAll(".lucide-plus")).toHaveLength(1);
      }
    }
    // api: main only, so its one heading carries the project's New chat and menu.
    const apiHeading = screen.getByTestId("sidebar-project-header-p-api-heading");
    expect(within(apiHeading).getByRole("button", { name: "New chat in api" })).toBeInTheDocument();
    expect(within(apiHeading).getByTestId("sidebar-project-actions-p-api")).toBeInTheDocument();
    // web: the branch heads the section (its chat sorts first) with its own
    // New chat and the project's menu; main's heading is the project's New chat.
    const webHeading = screen.getByTestId("sidebar-project-header-p-web-heading");
    expect(webHeading).toHaveTextContent(/web\s*·\s*feature\/login/);
    expect(within(webHeading).getByRole("button", { name: "New chat in feature/login" })).toBeInTheDocument();
    expect(within(webHeading).getByTestId("sidebar-project-actions-p-web")).toBeInTheDocument();
    expect(within(section("web")).getAllByRole("button", { name: "New chat in web" })).toHaveLength(1);
    expect(within(webHeading).queryByRole("button", { name: "New chat in web" })).toBeNull();
  });

  // Owner, 2026-11-30: "forge · main" showed "No chats" and then "No chats
  // yet · start one" several times — its own second line, and one headless
  // line for each empty project whose main checkout the list does not carry.
  it("gives a project with no chats one heading and one empty line", () => {
    renderSidebar();
    const idle = section("idle");
    expect(screen.getByTestId("sidebar-project-header-p-idle-heading")).toHaveTextContent(/idle\s*·\s*main/);
    expect(within(idle).getAllByText(/^No chats/)).toHaveLength(1);
    expect(within(idle).getByRole("button", { name: "No chats yet · start one" })).toBeInTheDocument();

    // No workspace known: the project names its own heading, still one line.
    const bare = section("bare");
    const bareHeading = screen.getByTestId("sidebar-project-header-p-bare-heading");
    expect(bareHeading).toHaveTextContent(/^bare$/);
    expect(within(bareHeading).getByRole("button", { name: "New chat in bare" })).toBeInTheDocument();
    expect(within(bare).getAllByText(/^No chats/)).toHaveLength(1);

    // Every empty line in the list sits under a project's heading.
    expect(screen.getAllByText(/^No chats/)).toHaveLength(2);
  });

  it("has one project filter, the nav's switcher: the Chats heading has none of its own", () => {
    renderSidebar();
    const heading = screen.getByTestId("sidebar-chats-heading");
    expect(heading).toHaveTextContent(/^Chats/);
    expect(screen.queryByTestId("chat-project-filter-trigger")).toBeNull();
    expect(screen.queryByTestId("project-filter-label")).toBeNull();
    expect(screen.queryByTestId("project-filter-clear")).toBeNull();
  });

  it("names no project on rows when the list is one project's", () => {
    useChatListPreferencesStore.setState({ viewMode: "flat" });
    useWorkspaceStateStore.setState({ projectFilterId: "p-web" });
    renderSidebar();
    expect(screen.queryByTestId("chat-project-web-main")).toBeNull();
  });

  it("puts a needs-you dot on the project of a chat that waits on the user", () => {
    useActivityStore.setState({ activities: new Map([["api-2", ChatActivity.AWAITING_INPUT]]) });
    renderSidebar();
    expect(screen.getByTestId("sidebar-project-needs-you-p-api")).toHaveAccessibleName("A chat needs you");
    expect(screen.queryByTestId("sidebar-project-needs-you-p-web")).toBeNull();
  });

  it("groups archived chats by project across projects, instead of one merged \"main\"", async () => {
    renderSidebar();
    await userEvent.click(screen.getByTestId("project-filter-trigger"));
    await userEvent.click(await screen.findByRole("menuitemcheckbox", { name: "Archived chats" }));
    expect(await screen.findByText("api")).toBeInTheDocument();
    expect(screen.getByText("web")).toBeInTheDocument();
    expect(screen.queryByText("main")).toBeNull();
  });

  it("says a project in view has no chats once, under its heading, and adds no line of its own below", () => {
    listed.chats = [];
    // Used just now, so neither is folded under "More projects".
    const was = projects.map((p) => p.last_active);
    projects.forEach((p) => (p.last_active = new Date().toISOString()));
    try {
      renderSidebar();
      for (const name of ["api", "web"]) {
        expect(within(section(name)).getAllByText(/^No chats/)).toHaveLength(1);
        expect(within(section(name)).getByRole("button", { name: "No chats yet · start one" })).toBeInTheDocument();
      }
      expect(screen.queryByTestId("sidebar-chats-empty")).toBeNull();
    } finally {
      projects.forEach((p, i) => (p.last_active = was[i]));
    }
  });
});
