/**
 * The sidebar's list query and the store's first loadChats need the same
 * ListChats a moment apart. They share one request, and only then: a later
 * load, another scope or org, or a failed read asks the server itself.
 */
import { QueryClientProvider } from "@tanstack/react-query";
import { cleanup, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { resetSessionOwnerForTests, setSessionOwner } from "@/lib/auth/sessionOwner";
import { setTransport } from "@/lib/connect";
import { queryClient } from "@/lib/query-client";
import { mockTransport } from "@/lib/test-utils";
import { useChatListWithWorkspaces } from "@/hooks/chat-queries";
import { useChatStore } from "../chatStore";
import { useGlobalUpdatesStore } from "../globalUpdatesStore";

const listChats = vi.fn();
const wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
);
const showSidebar = (scope: string | null = null) =>
  renderHook(() => useChatListWithWorkspaces(scope), { wrapper });
const loadChats = () => useChatStore.getState().loadChats();

describe("the app's first chat list", () => {
  beforeEach(() => {
    queryClient.clear();
    resetSessionOwnerForTests();
    setSessionOwner("alice");
    useChatStore.setState({ hasLoaded: false, error: null });
    useGlobalUpdatesStore.setState({ lastSequence: 0 });
    listChats.mockReset();
    listChats.mockImplementation(() => ({ chats: [{ id: "chat-1", title: "One" }], total: 1, lastUserUpdateSequence: 41n }));
    setTransport(mockTransport({ "ChatService.ListChats": (input: unknown) => listChats(input) }));
  });
  afterEach(cleanup);

  it("is read once for the sidebar and the store, and starts the stream where it ends", async () => {
    const { result } = showSidebar();
    await waitFor(() => expect(listChats).toHaveBeenCalledTimes(1));
    await loadChats();
    await waitFor(() => expect(result.current.data?.chats).toHaveLength(1));
    expect(listChats).toHaveBeenCalledTimes(1);
    expect(useChatStore.getState().hasLoaded).toBe(true);
    expect(useGlobalUpdatesStore.getState().lastSequence).toBe(41);
  });

  it("is read again by every later load: a reconnect needs a read that starts after it", async () => {
    showSidebar();
    await waitFor(() => expect(listChats).toHaveBeenCalledTimes(1));
    await loadChats();
    await loadChats();
    expect(listChats).toHaveBeenCalledTimes(2);
  });

  it("is not shared with a list of another scope", async () => {
    showSidebar("project-1");
    await waitFor(() => expect(listChats).toHaveBeenCalledTimes(1));
    await loadChats();
    expect(listChats).toHaveBeenCalledTimes(2);
    expect(listChats.mock.calls[1]![0].projectId).toBe("");
  });

  it("is not shared with another account", async () => {
    showSidebar();
    await waitFor(() => expect(listChats).toHaveBeenCalledTimes(1));
    setSessionOwner("bob");
    await loadChats();
    expect(listChats).toHaveBeenCalledTimes(2);
  });

  it("is read by the store itself when the sidebar's read is cancelled", async () => {
    let answer!: () => void;
    listChats.mockImplementationOnce(() => new Promise((_, reject) => { answer = () => reject(new Error("cancelled")); }));
    showSidebar();
    await waitFor(() => expect(listChats).toHaveBeenCalledTimes(1));
    const loading = loadChats();
    answer();
    await loading;
    expect(useChatStore.getState().error).toBeNull();
    expect(useGlobalUpdatesStore.getState().lastSequence).toBe(41);
  });
});
