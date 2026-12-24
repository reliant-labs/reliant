/**
 * A chat list the server could not answer comes back by itself
 * (lib/chatListRecovery), through the app's own query client: whichever hook
 * reads it, once however many read it, less often as an outage goes on, and
 * not while the page is hidden or after a refusal.
 */
import { Code, ConnectError } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { focusManager, QueryClientProvider, useQuery } from "@tanstack/react-query";
import { act, cleanup, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { buildInterceptors } from "@/api/transport";
import { chatListFailed, isUnavailable } from "@/lib/chatListRecovery";
import { setTransport } from "@/lib/connect";
import { queryClient } from "@/lib/query-client";
import { mockTransport } from "@/lib/test-utils";

import { chatKeys, patchChatCaches, useArchivedChats, useChatList, useChatListWithWorkspaces } from "../chat-queries";

function wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
}

/** One attempt: the first request and the app's two quick retries (lib/queryRetry). */
const ATTEMPT = 3;
/** Long enough for an attempt to end, and far less than the shortest wait. */
const ATTEMPT_MS = 5_000;

let failure: ConnectError | null;
let requests: number;
const answer = () => {
  requests++;
  if (failure) throw failure;
  return { chats: [{ id: "c1", title: "One", projectId: "p1" }], mainWorktrees: [] };
};
const pass = (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms)));
/** The seconds each new attempt began at, over `ms`. */
async function attemptsOver(ms: number): Promise<number[]> {
  const at: number[] = [];
  let seen = requests;
  for (let s = 1; s <= ms / 1000; s++) {
    await pass(1000);
    if (requests > seen && s - (at.at(-1) ?? -10) > ATTEMPT_MS / 1000) at.push(s);
    seen = requests;
  }
  return at;
}

beforeEach(() => {
  vi.useFakeTimers();
  // The middle of the spread: waits of exactly 15, 30 and 60 seconds.
  vi.spyOn(Math, "random").mockReturnValue(0.5);
  failure = new ConnectError("the organization could not be checked", Code.Unavailable);
  requests = 0;
  setTransport(mockTransport({ "ChatService.ListChats": answer, "ChatService.ListArchivedChats": answer }));
});

afterEach(() => {
  cleanup();
  queryClient.clear();
  focusManager.setFocused(undefined);
  setTransport(null);
  vi.restoreAllMocks();
  vi.useRealTimers();
});

describe("a chat list the server could not answer", () => {
  it("is asked for again until it answers, then no more", async () => {
    const { result } = renderHook(() => useChatListWithWorkspaces("p1"), { wrapper });
    await pass(ATTEMPT_MS);
    expect(requests).toBe(ATTEMPT);
    expect(chatListFailed(result.current)).toBe(true);

    failure = null;
    await pass(15_000);
    expect(result.current.data?.chats.map((c) => c.id)).toEqual(["c1"]);
    expect(chatListFailed(result.current)).toBe(false);
    expect(requests).toBe(ATTEMPT + 1);

    await pass(10 * 60_000);
    expect(requests).toBe(ATTEMPT + 1);
  });

  it("is asked for less often as the outage goes on", async () => {
    renderHook(() => useChatListWithWorkspaces("p1"), { wrapper });
    await pass(ATTEMPT_MS);
    const at = await attemptsOver(5 * 60_000);
    const gaps = at.slice(1).map((s, i) => s - at[i]);
    // Each wait counts from the end of the attempt before it, 3s after its start.
    expect(gaps).toEqual([33, 63, 63, 63, 63]);
  });

  it("starts from the short wait again in a new outage", async () => {
    const { result } = renderHook(() => useChatListWithWorkspaces("p1"), { wrapper });
    await pass(3 * 60_000);
    failure = null;
    await pass(70_000);
    expect(result.current.data).toBeDefined();

    failure = new ConnectError("down", Code.Unavailable);
    await act(async () => void result.current.refetch());
    await pass(ATTEMPT_MS);
    failure = null;
    const before = requests;
    await pass(15_000);
    expect(requests).toBe(before + 1);
  });

  it("is one request for all of its readers, whenever they came", async () => {
    renderHook(() => useChatListWithWorkspaces("p1"), { wrapper });
    renderHook(() => useChatList("p1"), { wrapper });
    await pass(ATTEMPT_MS + 4_000);
    // This one mounts, reads the failed list at once, and joins the same wait.
    renderHook(() => useChatListWithWorkspaces("p1"), { wrapper });
    await pass(ATTEMPT_MS);
    const before = requests;
    failure = null;
    await pass(60_000);
    expect(requests).toBe(before + 1);
  });

  it("sends nothing while the page is hidden, and asks at once when it is back", async () => {
    const { result } = renderHook(() => useChatListWithWorkspaces("p1"), { wrapper });
    await pass(ATTEMPT_MS);
    act(() => focusManager.setFocused(false));
    await pass(10 * 60_000);
    expect(requests).toBe(ATTEMPT);

    failure = null;
    act(() => focusManager.setFocused(true));
    await pass(10);
    expect(result.current.data).toBeDefined();
  });

  it("keeps the list on screen when a refresh fails, and refreshes it later", async () => {
    const down = failure;
    failure = null;
    const { result } = renderHook(() => useChatListWithWorkspaces("p1"), { wrapper });
    await pass(10);
    failure = down;
    await act(async () => void result.current.refetch());
    await pass(ATTEMPT_MS);
    expect(result.current.data?.chats).toHaveLength(1);
    expect(chatListFailed(result.current)).toBe(false);

    // A live update clears the list's error; the list is still an old one.
    act(() => patchChatCaches("p1", "c1", { title: "Renamed" }));
    expect(result.current.isError).toBe(false);
    failure = null;
    const before = requests;
    await pass(15_000);
    expect(requests).toBe(before + 1);
  });

  it("goes on saying it failed while it is asked for again", async () => {
    const { result } = renderHook(
      () => {
        const list = useChatListWithWorkspaces("p1");
        // Read while rendering, as a screen does: a hook re-renders for what it read.
        const { isFetching, isError, refetch } = list;
        return { isFetching, isError, refetch, failed: chatListFailed(list) };
      },
      { wrapper },
    );
    await pass(ATTEMPT_MS);
    expect(result.current).toMatchObject({ isFetching: false, isError: true, failed: true });
    act(() => void result.current.refetch());
    await pass(10);
    expect(result.current).toMatchObject({ isFetching: true, isError: false, failed: true });
  });

  // Through the app's own interceptors, which make their own error of it.
  it("comes back when the network does", async () => {
    let online = false;
    const fetch = vi.fn(async () => {
      if (!online) throw new TypeError("Failed to fetch");
      return Response.json({ chats: [{ id: "c1", title: "One", projectId: "p1" }] });
    });
    setTransport(createConnectTransport({ baseUrl: "https://api.test", fetch, interceptors: buildInterceptors({ withAuth: false }) }));
    const { result } = renderHook(() => useChatListWithWorkspaces("p1"), { wrapper });
    await pass(ATTEMPT_MS);
    expect(fetch).toHaveBeenCalledTimes(ATTEMPT);
    expect(chatListFailed(result.current)).toBe(true);
    online = true;
    await pass(15_000);
    expect(result.current.data?.chats.map((c) => c.id)).toEqual(["c1"]);
  });

  it("is not asked for again when the server refused it", async () => {
    failure = new ConnectError("you are not a member", Code.PermissionDenied);
    renderHook(() => useChatListWithWorkspaces("p1"), { wrapper });
    await pass(10 * 60_000);
    expect(requests).toBe(1);
  });

  it("comes back whatever hook reads it, by its key", async () => {
    const queryFn = vi.fn(async () => answer());
    const { result } = renderHook(() => useQuery({ queryKey: chatKeys.list("a-list-of-its-own"), queryFn }), { wrapper });
    await pass(ATTEMPT_MS);
    failure = null;
    await pass(15_000);
    expect(result.current.data).toBeDefined();
  });

  it("comes back when it is the archived list, whose key is another", async () => {
    const { result } = renderHook(() => useArchivedChats(), { wrapper });
    await pass(ATTEMPT_MS);
    expect(chatListFailed(result.current)).toBe(true);
    failure = null;
    await pass(15_000);
    expect(result.current.data).toBeDefined();
    expect(requests).toBe(ATTEMPT + 1);
  });
});

describe("isUnavailable", () => {
  it.each([
    ["the server says so", new ConnectError("down", Code.Unavailable), true],
    ["the request never arrived", ConnectError.from(new TypeError("Failed to fetch")), true],
    ["the same, wrapped once more", new ConnectError("x", Code.Unknown, undefined, undefined, ConnectError.from(new TypeError("Failed to fetch"))), true],
    ["the server failed without saying how", new ConnectError("x", Code.Unknown, undefined, undefined, new ConnectError("x", Code.Unknown)), false],
    ["a refusal, wrapped", new ConnectError("x", Code.Unknown, undefined, undefined, new ConnectError("no", Code.PermissionDenied)), false],
    ["the server was too slow", new ConnectError("late", Code.DeadlineExceeded), false],
    ["the server broke", new ConnectError("bug", Code.Internal), false],
    ["a bug in the page", new TypeError("x is undefined"), false],
  ])("%s", (_name, error, want) => expect(isUnavailable(error)).toBe(want));
});
