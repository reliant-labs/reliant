// Copyright (c) 2025 Reliant Labs

/**
 * A chat row's ⋯ menu and sharing: its owner gets the chat header's share
 * dialog ("Share…", or "Stop sharing…" once shared). A chat with no org, or no
 * control plane to share through, offers neither. The app does not offer to
 * share a saved workflow, so a chat started from one offers nothing for it.
 */

import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { setTransport } from "../../../lib/connect";
import { mockTransport } from "../../../lib/test-utils";
import { ChatActivity, ChatState } from "../../../gen/reliant/v1/chat_pb";
import { ResourceVisibility } from "../../../gen/reliant/v1/common_pb";
import type { MenuGroup } from "../../forge-ui/dropdown_menu";
import { useChatStore } from "../../../store/chatStore";
import { useWorktreeStore } from "../../../store/worktreeStore";
import { useProjectStore } from "../../../store/projectStore";
import { useActivityStore } from "../../../store/activityStore";
import { useChatListPreferencesStore } from "../../../store/chatListPreferencesStore";
import { useWorkspaceStateStore } from "../../../store/workspaceStateStore";

const state = vi.hoisted(() => ({ controlPlane: true }));

vi.mock("../../../services/controlPlane/config", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../../services/controlPlane/config")>();
  return {
    ...actual,
    get hasControlPlane() {
      return state.controlPlane;
    },
  };
});
vi.mock("../../Sharing/ShareDialog", () => ({
  ShareDialog: ({ target }: { target: { chatId: string } }) => <div role="dialog" aria-label={`Share chat ${target.chatId}`} />,
}));
// The context menu as plain items, so a test can choose one.
vi.mock("../../forge-ui/context_menu", () => ({
  default: ({ groups, label }: { groups: MenuGroup[]; label: string }) => (
    <div role="menu" aria-label={label}>
      {groups.flatMap((g) => g.items).map((item) => (
        <button key={item.label} type="button" role="menuitem" onClick={item.onClick}>
          {item.label}
        </button>
      ))}
    </div>
  ),
}));
vi.mock("../../OnboardingFlow/useChatSetup", () => ({ useChatSetup: () => "ready" }));
vi.mock("../../forge-ui/tooltip", () => ({
  default: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("../../../hooks/useDebounce", () => ({ useDebounce: <T,>(value: T) => value }));
vi.mock("../../Sharing/SharedWithOrgSection", () => ({ SharedWithOrgSection: () => null }));

beforeEach(() =>
  setTransport(mockTransport({ "RunService.ListRuns": () => ({ runs: [], nextPageToken: "" }) })),
);
afterEach(() => setTransport(null));

const projects = vi.hoisted(() => [
  { id: "p-api", name: "api", path: "/p/api", last_active: "2024-01-02T00:00:00.000Z", is_git_repo: true, is_forge: false },
]);
vi.mock("../../../hooks/project-queries", async (original) => ({
  ...(await original<typeof import("../../../hooks/project-queries")>()),
  useProjects: () => ({ projects }),
}));

const chat = (id: string, over: Record<string, unknown> = {}) => ({
  id,
  title: `Chat ${id}`,
  projectId: "p-api",
  worktreeId: "",
  createdAt: "2024-01-01T00:00:00.000Z",
  updatedAt: "2024-01-01T00:00:00.000Z",
  lastMessageAt: "2024-01-01T00:00:00.000Z",
  unread: false,
  activity: ChatActivity.IDLE,
  workingThreads: 0,
  state: ChatState.IDLE,
  ...over,
});
const CHATS = vi.hoisted(() => [] as Array<Record<string, unknown>>);
const MAIN_WORKTREES = [{ id: "w-main", name: "main", branch: "main", path: "/p/api", isMain: true, projectId: "p-api" }];

vi.mock("../../Phone/PhoneNavItem", () => ({ PhoneNavItem: () => null }));
vi.mock("../../../hooks/phone-queries", () => ({ usePhoneNeedsYou: () => 0 }));
vi.mock("../../../hooks/chat-queries", () => ({
  useGroupChatList: () => ({ data: undefined }),
  useChatListWithWorkspaces: () => ({
    data: { chats: CHATS, lastUserUpdateSequence: 0, mainWorktrees: MAIN_WORKTREES },
    isLoading: false,
  }),
  useArchivedChats: () => ({ data: [], isFetched: true }),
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
import { ALL_PROJECTS_PICK, useShellLastPick } from "../sidebar/shellProject";

function renderSidebar() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(
    <QueryClientProvider client={queryClient}>
      <Sidebar pathname="/" />
    </QueryClientProvider>,
  );
}

async function openRowMenu(id: string) {
  await userEvent.click(screen.getByRole("button", { name: `More options for Chat ${id}` }));
  return screen.findByRole("menu", { name: "Chat actions" });
}

beforeEach(() => {
  useShellLastPick.setState({ key: ALL_PROJECTS_PICK });
  Object.defineProperty(HTMLElement.prototype, "scrollIntoView", { configurable: true, value: vi.fn() });
  useChatStore.setState({ activeChatId: null, selectChat: vi.fn() } as Partial<ReturnType<typeof useChatStore.getState>>);
  useWorktreeStore.setState({
    currentWorktreeId: null,
    currentWorktreeProjectId: null,
    switchWorktreeContext: vi.fn(async () => undefined),
  } as Partial<ReturnType<typeof useWorktreeStore.getState>>);
  useProjectStore.setState({ currentProject: null } as Partial<ReturnType<typeof useProjectStore.getState>>);
  useWorkspaceStateStore.setState({ projectFilterId: null });
  useChatListPreferencesStore.setState({ viewMode: "flat", sortOrder: "alphabetical_asc" });
  useActivityStore.setState({ entries: new Map(), activities: new Map(), workingThreads: new Map(), maxSeenSeq: 0 });
  state.controlPlane = true;
  CHATS.splice(
    0,
    CHATS.length,
    chat("mine", { orgId: "acme", visibility: ResourceVisibility.PRIVATE }),
    chat("shared", { orgId: "acme", visibility: ResourceVisibility.ORG }),
    chat("orgless"),
    chat("flow", { orgId: "acme", visibility: ResourceVisibility.PRIVATE, workflowName: "triage" }),
  );
});

describe("Sidebar: a chat row's ⋯ menu shares", () => {
  it("opens the chat header's share dialog from Share…", async () => {
    renderSidebar();
    const menu = await openRowMenu("mine");
    await userEvent.click(within(menu).getByRole("menuitem", { name: "Share…" }));
    expect(await screen.findByRole("dialog", { name: "Share chat mine" })).toBeInTheDocument();
  });

  it("offers Stop sharing… on a shared chat", async () => {
    renderSidebar();
    const menu = await openRowMenu("shared");
    expect(within(menu).getByRole("menuitem", { name: "Stop sharing…" })).toBeInTheDocument();
    expect(within(menu).queryByRole("menuitem", { name: "Share…" })).toBeNull();
  });

  it("offers no share on a chat with no org, or with no control plane", async () => {
    renderSidebar();
    let menu = await openRowMenu("orgless");
    expect(within(menu).queryByRole("menuitem", { name: /Share|sharing/ })).toBeNull();
    state.controlPlane = false;
    await userEvent.keyboard("{Escape}");
    menu = await openRowMenu("mine");
    expect(within(menu).queryByRole("menuitem", { name: /Share|sharing/ })).toBeNull();
  });

  it("offers nothing for the saved workflow a chat was started from", async () => {
    // The server still answers it as this owner's private saved workflow.
    const getWorkflow = vi.fn(() => ({
      source: "user",
      draftId: "d-triage",
      orgId: "acme",
      visibility: ResourceVisibility.PRIVATE,
      workflow: { name: "triage", title: "Triage" },
    }));
    setTransport(
      mockTransport({
        "RunService.ListRuns": () => ({ runs: [], nextPageToken: "" }),
        "WorkflowService.GetWorkflow": getWorkflow,
      }),
    );
    renderSidebar();
    const menu = await openRowMenu("flow");
    expect(within(menu).getByRole("menuitem", { name: "Share…" })).toBeInTheDocument();
    await expect(
      within(menu).findByRole("menuitem", { name: /workflow/i }, { timeout: 500 }),
    ).rejects.toThrow();
  });
});
