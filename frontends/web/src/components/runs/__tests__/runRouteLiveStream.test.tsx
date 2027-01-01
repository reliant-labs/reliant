/**
 * A run's page opened cold must be live: nothing else on the way to it reads
 * the chat list, which is where the user stream gets the sequence it resumes
 * from, so it never connected and the page did not know its run was working.
 *
 * The real route hook, stores and openers run; the server reads and the two
 * stream services are stubbed.
 */

import { act, cleanup, render, waitFor } from "@testing-library/react";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { Chat } from "@/api/client";
import { ChatActivity } from "@/gen/reliant/v1/chat_pb";

const server = vi.hoisted(() => ({
  projects: [{ id: "runs", name: "runs", path: "/runs" }],
  getChat: vi.fn(),
  listChats: vi.fn(),
  streams: [] as number[],
}));
vi.mock("@/api/streaming-grpc", () => ({
  UserStreamingService: class {
    isConnected = () => false;
    start = (sinceSeq: number) => server.streams.push(sinceSeq);
    stop = vi.fn();
  },
}));
vi.mock("@/api/chat-streaming-grpc", () => ({
  ChatStreamingService: class {
    chatId: string | undefined;
    isConnected = () => false;
    getChatId = () => this.chatId;
    subscribeToChat = (id: string) => { this.chatId = id; };
    unsubscribe = vi.fn();
    setProjectScope = vi.fn();
    forgetRefusal = vi.fn();
    stop = vi.fn();
  },
}));
vi.mock("@/hooks/project-queries", async (original) => ({
  ...(await original<typeof import("@/hooks/project-queries")>()),
  getCachedProjects: () => server.projects,
  fetchProjects: async () => server.projects,
  touchProject: vi.fn(),
}));
vi.mock("@/hooks/worktree-queries", async (original) => ({
  ...(await original<typeof import("@/hooks/worktree-queries")>()),
  resolveMainWorktree: async (id: string) => ({ id: `main-${id}`, project_id: id }),
}));
vi.mock("@/hooks/chat-actions", async (original) => ({
  ...(await original<typeof import("@/hooks/chat-actions")>()),
  getChat: (id: string) => server.getChat(id),
  listChats: () => server.listChats(),
}));
vi.mock("@/lib/orgScope", async (original) => {
  const org = { ready: true, orgId: "org-1", error: null, retry: () => {} };
  return { ...(await original<typeof import("@/lib/orgScope")>()), getOrgScope: () => org };
});
vi.mock("@/lib/analytics", () => ({ trackEvent: vi.fn() }));

import { useRunRoute, type RunLoadState } from "@/components/runs/RunRouteLoader";
import { queryClient } from "@/lib/query-client";
import { useActivityStore } from "@/store/activityStore";
import { useChatStore } from "@/store/chatStore";
import { useGlobalUpdatesStore } from "@/store/globalUpdatesStore";
import { useProjectStore } from "@/store/projectStore";

/** A run that isn't in the chat list, working. */
const run = { id: "run-1", projectId: "runs", title: "run", launchKind: "schedule", activity: ChatActivity.RUNNING } as Chat;
const list = { chats: [], mainWorktrees: [], total: 0, lastUserUpdateSequence: 41 };

let route: RunLoadState;

async function open() {
  const root = createRootRoute({
    component: function RunPage() {
      route = useRunRoute("run-1");
      return null;
    },
  });
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) });
  await router.load();
  render(<RouterProvider router={router} />);
}

beforeEach(() => {
  vi.clearAllMocks();
  queryClient.clear();
  server.streams.length = 0;
  server.getChat.mockResolvedValue(run);
  server.listChats.mockResolvedValue(list);
  useProjectStore.setState({ currentProject: null });
  useChatStore.setState({ activeChatId: null, hasLoaded: false, error: null });
  useGlobalUpdatesStore.getState().disconnect();
  useGlobalUpdatesStore.setState({ lastSequence: 0 });
  useActivityStore.getState().removeActivity("run-1");
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

describe("a run's page opened cold", () => {
  it("connects the user stream from the chat list's sequence and knows the run is working", async () => {
    await open();

    await waitFor(() => expect(server.streams).toEqual([41]));
    await waitFor(() => expect(useActivityStore.getState().activities.get("run-1")).toBe(ChatActivity.RUNNING));
    expect(route.status).toBe("ready");
  });

  it("asks again when the chat list can't be read, and holds the stream meanwhile", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    server.listChats.mockRejectedValueOnce(new Error("offline"));
    await open();

    await waitFor(() => expect(useChatStore.getState().error).toBeTruthy());
    // The failed read marked the list loaded; the transcript subscribing now
    // must not start the stream at zero.
    act(() => useGlobalUpdatesStore.getState().connect());
    expect(server.streams).toEqual([]);
    await act(() => vi.advanceTimersByTimeAsync(2_000));
    await waitFor(() => expect(server.streams).toEqual([41]));
    expect(useGlobalUpdatesStore.getState().awaitingResumePoint).toBe(false);
  });

  it("releases the held stream when the page is left", async () => {
    server.listChats.mockRejectedValue(new Error("offline"));
    await open();
    await waitFor(() => expect(useGlobalUpdatesStore.getState().awaitingResumePoint).toBe(true));

    cleanup();
    expect(useGlobalUpdatesStore.getState().awaitingResumePoint).toBe(false);
  });
});
