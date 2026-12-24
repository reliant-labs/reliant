/**
 * Sandbox setup belongs to the project-chat route, not the nav. The chat
 * history and the New chat entry stay available regardless of setup state.
 */
import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { ChatSetup } from "../../OnboardingFlow/onboardingGatePolicy";

const state = vi.hoisted(() => ({ setup: "ready" as string, openNewChat: vi.fn() }));

vi.mock("../../OnboardingFlow/useChatSetup", () => ({ useChatSetup: () => state.setup }));
vi.mock("../../../store/openChat", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../../store/openChat")>()),
  openNewChat: state.openNewChat,
}));
vi.mock("../../../hooks/useOnboardingQueries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../../hooks/useOnboardingQueries")>()),
  useDaemonList: () => NO_MACHINES,
}));
const NO_MACHINES = { data: [] };
vi.mock("../../forge-ui/tooltip", () => ({
  default: ({ children }: { children: ReactNode }) => <>{children}</>,
}));
vi.mock("../../forge-ui/context_menu", () => ({ default: () => null }));
vi.mock("../../../hooks/useDebounce", () => ({ useDebounce: <T,>(value: T) => value }));

const NO_MAIN_WORKTREES: never[] = [];
const CHATS = [
  {
    id: "chat-1",
    title: "Discuss the release notes",
    generalChat: true,
    createdAt: "2024-01-01T00:00:00.000Z",
    updatedAt: "2024-01-01T00:00:00.000Z",
    lastMessageAt: "2024-01-01T00:00:00.000Z",
    unread: false,
    worktreeId: "w-1",
    projectId: "project-1",
  },
];
vi.mock("../../Phone/PhoneNavItem", () => ({ PhoneNavItem: () => null }));
vi.mock("../../../hooks/phone-queries", () => ({ usePhoneNeedsYou: () => 0 }));
vi.mock("../../../hooks/chat-queries", () => ({
  useGroupChatList: () => ({ data: undefined }),
  useChatListWithWorkspaces: () => ({
    data: { chats: CHATS, lastUserUpdateSequence: 0, mainWorktrees: NO_MAIN_WORKTREES },
    isLoading: false,
  }),
  useArchivedChats: () => ({ data: [], isFetched: true }),
  usePermanentlyDeleteChat: () => ({ mutateAsync: vi.fn() }),
  useArchiveChat: () => ({ mutateAsync: vi.fn(), mutate: vi.fn() }),
  useRenameChat: () => ({ mutateAsync: vi.fn() }),
  useUnarchiveChat: () => ({ mutateAsync: vi.fn() }),
  useChat: () => ({ data: undefined }),
}));
vi.mock("../../../hooks/inbox-queries", () => ({
  useInboxCounts: () => ({ data: { blockingCount: 0, hasInformational: false }, isError: false }),
  useInboxProjectId: () => undefined,
}));
vi.mock("../../../hooks/run-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../../hooks/run-queries")>()),
  useLiveRuns: () => ({ data: undefined }),
}));
vi.mock("../../../hooks/message-queries", () => ({ useMarkUnread: () => ({ mutateAsync: vi.fn() }) }));

import { Sidebar } from "../Sidebar";
import { beforeEach as shellBeforeEach } from "vitest";
import { ALL_PROJECTS_PICK, useShellLastPick } from "../sidebar/shellProject";

// The project shell (U6b): these tests read the list across every project, as "All projects" shows it, on the chat home where Chats are open.
shellBeforeEach(() => useShellLastPick.setState({ key: ALL_PROJECTS_PICK }));

function renderSidebar() {
  const onNavigate = vi.fn();
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <Sidebar pathname="/" onNavigate={onNavigate} />
    </QueryClientProvider>,
  );
  return onNavigate;
}

beforeEach(() => {
  state.setup = "ready";
  state.openNewChat.mockReset();
  state.openNewChat.mockResolvedValue(undefined);
});

describe("the nav's Chats section across sandbox setup states", () => {
  it.each(["onboard", "connect-machine", "ready", "checking", "unknown"] as const)("preserves regular history and opens the project-chat route for %s", (setup: ChatSetup) => {
    state.setup = setup;
    const onNavigate = renderSidebar();

    expect(screen.queryByTestId("connect-sandbox-cta")).toBeNull();
    expect(screen.getByTestId("sidebar-scroller")).toBeInTheDocument();
    expect(screen.getByText("Discuss the release notes")).toBeInTheDocument();
    const newChat = screen.getByRole("link", { name: "New chat" });
    // A link to U5's new-chat view; a plain click runs openNewChat.
    expect(newChat).toHaveAttribute("href", "/new");
    fireEvent.click(newChat);
    expect(state.openNewChat).toHaveBeenCalledTimes(1);
    expect(onNavigate).not.toHaveBeenCalled();
  });
});
