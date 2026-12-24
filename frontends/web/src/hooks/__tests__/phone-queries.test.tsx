// Copyright (c) 2026 Reliant Labs

/** The phone chats' list: read whole, page by page, and kept by the updates every chat list takes. */

import { QueryClientProvider } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ChatKindFilter, ChatSchema, ListChatsResponseSchema, type ListChatsRequest } from "../../gen/reliant/v1/chat_pb";

const listChats = vi.hoisted(() => vi.fn());
vi.mock("../../lib/connect", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../lib/connect")>()),
  connectClient: () => ({ listChats }),
}));
vi.mock("../../lib/orgScope", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../lib/orgScope")>()),
  useOrgScope: () => ({ orgId: "o1", ready: true, error: null }),
}));

const { listChats: listTextChats, listChatsOfGroup, listChatsOfProjects, listPhoneChats } = await import("../chat-actions");
const { chatKeys, patchChatCaches, removeChatFromListCache, upsertChatInListCache } = await import("../chat-queries");
const { usePhoneChats, usePhoneNeedsYou } = await import("../phone-queries");
const { queryClient } = await import("../../lib/query-client");
const { ChatActivity, useActivityStore } = await import("../../store/activityStore");

const phone = (id: string, minute: number, extra = {}) =>
  create(ChatSchema, { id, title: id, phoneChat: true, projectId: "p1", orgId: "o1", lastActive: new Date(Date.UTC(2026, 10, 20, 9, minute)).toISOString(), ...extra });
const page = (chats: ReturnType<typeof phone>[], nextPageToken = "") => create(ListChatsResponseSchema, { chats, nextPageToken, lastUserUpdateSequence: 5n });
const wrapper = ({ children }: { children: React.ReactNode }) => <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;

beforeEach(() => {
  listChats.mockReset();
  queryClient.clear();
  for (const id of [...useActivityStore.getState().activities.keys()]) useActivityStore.getState().removeActivity(id);
});

describe("listPhoneChats", () => {
  it("reads to the last page, past short and empty ones; a chat that comes twice counts as it came last", async () => {
    listChats
      .mockResolvedValueOnce(page([phone("a", 30), phone("b", 20)], "t1"))
      .mockResolvedValueOnce(page([], "t2"))
      .mockResolvedValueOnce(page([phone("c", 10)], "t3"))
      .mockResolvedValueOnce(page([phone("b", 45, { title: "renamed" })]));
    const { chats, known, complete } = await listPhoneChats({ orgId: "o1" });
    expect([known, complete]).toEqual([true, true]);
    expect(chats.map((c) => [c.id, c.title])).toEqual([["b", "renamed"], ["a", "a"], ["c", "c"]]);
    const asked = listChats.mock.calls.map(([req]) => req as ListChatsRequest);
    expect(asked.map((r) => r.pageToken)).toEqual([undefined, "t1", "t2", "t3"]);
    expect(asked.every((r) => r.kind === ChatKindFilter.PHONE && r.orgId === "o1")).toBe(true);
  });

  it("an older server answers with every kind of chat: not known, rather than none or all of them", async () => {
    listChats.mockResolvedValueOnce(page([phone("a", 30), phone("b", 20, { phoneChat: false })]));
    expect(await listPhoneChats()).toMatchObject({ known: false, chats: [] });
  });

  it("more pages than are read: not asked forever, and not taken for all of them", async () => {
    listChats.mockImplementation(async () => page([phone("a", 30)], "again"));
    expect(await listPhoneChats()).toMatchObject({ known: true, complete: false, chats: [{ id: "a" }] });
    expect(listChats.mock.calls.length).toBeLessThanOrEqual(50);
  });
});

it("every other list asks for the chats that are not phone chats", async () => {
  listChats.mockImplementation(async () => page([]));
  await listTextChats("p1");
  await listTextChats();
  await listChatsOfProjects(["p1", "p2"]);
  await listChatsOfGroup("g1");
  expect(listChats.mock.calls.map(([req]) => (req as ListChatsRequest).kind)).toEqual(Array(4).fill(ChatKindFilter.TEXT));
});

describe("the open list", () => {
  it("takes a new title, a deletion and a refetch without a reload", async () => {
    listChats.mockResolvedValue(page([phone("a", 30, { title: "Voice call · Nov 20, 9:30 AM" }), phone("b", 20)]));
    const { result } = renderHook(() => usePhoneChats(), { wrapper });
    await waitFor(() => expect(result.current.data?.chats).toHaveLength(2));
    // As the update stream does it (store/globalUpdatesStore).
    act(() => patchChatCaches(undefined, "a", { title: "Stripe fees" }));
    await waitFor(() => expect(result.current.data?.chats[0].title).toBe("Stripe fees"));
    act(() => removeChatFromListCache(undefined, "b"));
    await waitFor(() => expect(result.current.data?.chats.map((c) => c.id)).toEqual(["a"]));
    listChats.mockResolvedValue(page([phone("new", 50), phone("a", 30)]));
    await act(() => queryClient.invalidateQueries({ queryKey: chatKeys.lists() }));
    await waitFor(() => expect(result.current.data?.chats.map((c) => c.id)).toEqual(["new", "a"]));
  });

  it("opened again right after a call, the page reads it again", async () => {
    listChats.mockResolvedValue(page([phone("a", 30)]));
    const nav = renderHook(() => usePhoneChats(), { wrapper });
    await waitFor(() => expect(nav.result.current.data?.chats).toHaveLength(1));
    listChats.mockResolvedValue(page([phone("new", 50), phone("a", 30)]));
    renderHook(() => usePhoneChats({ fresh: true }), { wrapper });
    await waitFor(() => expect(nav.result.current.data?.chats).toHaveLength(2));
  });

  it("counts the phone chats that need the person", async () => {
    listChats.mockResolvedValue(page([phone("a", 30, { activity: ChatActivity.AWAITING_INPUT }), phone("b", 20, { unread: true }), phone("c", 10)]));
    const { result } = renderHook(() => usePhoneNeedsYou(), { wrapper });
    await waitFor(() => expect(result.current).toBe(2));
  });

  it("a phone chat made here is not put into a project's list", async () => {
    listChats.mockResolvedValue(page([phone("a", 30)]));
    const { chats } = await listPhoneChats();
    queryClient.setQueryData(chatKeys.list(null, "o1"), { chats: [], mainWorktrees: [], lastUserUpdateSequence: 0 });
    upsertChatInListCache("p1", chats[0], "o1");
    expect(queryClient.getQueryData(chatKeys.list(null, "o1"))).toMatchObject({ chats: [] });
    expect(queryClient.getQueryData(chatKeys.list("p1", "o1"))).toBeUndefined();
  });
});
