/**
 * MobileChatSearchTab — chat title search via the same server-side FTS
 * (ChatService.SearchChats, useChatSearch) desktop's `ChatSearch` history
 * mode uses.
 */

import { render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { SearchChatsRequest } from "@/gen/reliant/v1/chat_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";

/** The fake server: `search(projectId, query)` answers the matching chats. */
const search = vi.fn();
let routeSearch: Record<string, unknown> = { projects: "proj-1" };

const GROUPS = vi.hoisted(() => [
  { id: "g1", name: "Platform", orgId: "org", createdBy: "me", visibility: "org", membership: "explicit", tagRule: [], memberIds: ["proj-1"], canEdit: true },
]);
vi.mock("@/hooks/project-group-queries", async (original) => ({
  ...(await original<typeof import("@/hooks/project-group-queries")>()),
  useProjectGroups: () => ({ groups: GROUPS, available: true }),
}));
vi.mock("@/hooks/project-queries", async (original) => ({
  ...(await original<typeof import("@/hooks/project-queries")>()),
  useProjects: () => ({ projects: [{ id: "proj-1", name: "shop" }], isLoading: false, error: null }),
}));

// The real Link needs a mounted router; this test only cares about the
// resolved href, matching the pattern in MobileDaemonScreen.test.tsx.
vi.mock("@tanstack/react-router", () => ({
  // The chat list's scope, from the URL (`?projects=`): one project here.
  useSearch: () => routeSearch,
  Link: ({
    children,
    to,
    params,
    ...props
  }: {
    children?: React.ReactNode;
    to: string;
    params?: Record<string, string>;
  }) => {
    const href = params
      ? Object.entries(params).reduce(
          (path, [key, value]) => path.replace(`$${key}`, value),
          to,
        )
      : to;
    return (
      <a href={href} {...props}>
        {children}
      </a>
    );
  },
}));

const LISTED = {
  chats: [
    { id: "c1", projectId: "proj-1", title: "Fix login bug", updatedAt: "2024-01-01T00:00:00Z" },
    { id: "c2", title: "Add search screen", updatedAt: "2024-01-02T00:00:00Z" },
  ],
  mainWorktrees: [],
};
vi.mock("../../../hooks/chat-queries", () => ({
  useChatListWithWorkspaces: () => ({ data: LISTED }),
  useGroupChatList: () => ({ data: undefined }),
}));

const { MobileChatSearchTab } = await import("../MobileChatSearchTab");

function renderTab(query: string) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <MobileChatSearchTab query={query} />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  search.mockReset();
  routeSearch = { projects: "proj-1" };
  setTransport(
    mockTransport({
      "ChatService.SearchChats": async (request: unknown) => {
        const { projectId, projectGroupId, query, limit } = request as SearchChatsRequest;
        return { chats: (await search(projectId || projectGroupId, query, limit)) ?? [] };
      },
    }),
  );
});

afterEach(() => setTransport(null));

describe("MobileChatSearchTab", () => {
  it("shows recent chats when the query is empty", async () => {
    renderTab("");
    expect(await screen.findByText("Add search screen")).toBeInTheDocument();
    expect(screen.getByText("Fix login bug")).toBeInTheDocument();
  });

  it("calls the server-side search for a non-empty query, asking for some to spare for the group chats it drops", async () => {
    search.mockResolvedValue([
      { id: "c1", projectId: "proj-1", title: "Fix login bug", updatedAt: "2024-01-01T00:00:00Z" },
    ]);
    renderTab("login");
    await waitFor(() => expect(search).toHaveBeenCalledWith("proj-1", "login", 30));
    expect(await screen.findByText("Fix login bug")).toBeInTheDocument();
  });

  it("leaves a project group's chat out of one project's hits, and finds it in the group's", async () => {
    const own = { id: "c1", projectId: "proj-1", title: "Fix login bug", lastActive: "2024-01-01T00:00:00Z" };
    const ofGroup = { id: "c9", projectId: "proj-1", projectGroupId: "g1", title: "Group login work", lastActive: "2024-01-02T00:00:00Z" };
    search.mockImplementation((scope: string) => (scope === "g1" ? [ofGroup] : [own, ofGroup]));
    const view = renderTab("login");
    expect(await screen.findByText("Fix login bug")).toBeInTheDocument();
    expect(screen.queryByText("Group login work")).not.toBeInTheDocument();
    view.unmount();

    routeSearch = { group: "g1" };
    renderTab("login");
    expect(await screen.findByText("Group login work")).toBeInTheDocument();
    expect(search).toHaveBeenCalledWith("g1", "login", 30);
  });

  it("links each result to its chat", async () => {
    renderTab("");
    const link = await screen.findByText("Fix login bug");
    expect(link.closest("a")).toHaveAttribute("href", "/m/chats/c1");
  });

  it("shows a no-results message for an empty search", async () => {
    search.mockResolvedValue([]);
    renderTab("nonexistent");
    expect(await screen.findByText(/no chats found/i)).toBeInTheDocument();
  });

  it("does not call server hits title matches", async () => {
    search.mockResolvedValue([{ id: "c1", projectId: "proj-1", title: "Fix login bug", updatedAt: "2024-01-01T00:00:00Z" }]);
    renderTab("login");
    expect(await screen.findByText("Fix login bug")).toBeInTheDocument();
    expect(screen.queryByText(/title matches only/i)).not.toBeInTheDocument();
  });

  it("says the hits are title matches only when the server search fails", async () => {
    search.mockRejectedValue(new Error("deadline exceeded"));
    renderTab("LOGIN");
    expect(await screen.findByText(/showing title matches only/i)).toBeInTheDocument();
    expect(screen.getByText("Fix login bug")).toBeInTheDocument();
    expect(screen.queryByText("Add search screen")).not.toBeInTheDocument();
  });

  it("says so too when the title-only fallback finds nothing", async () => {
    search.mockRejectedValue(new Error("deadline exceeded"));
    renderTab("nonexistent");
    expect(await screen.findByText(/showing title matches only/i)).toBeInTheDocument();
    expect(screen.getByText(/no chats found/i)).toBeInTheDocument();
  });
});
