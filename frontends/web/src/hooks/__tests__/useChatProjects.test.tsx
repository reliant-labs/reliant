/**
 * A chat's projects (hooks/useChatProjects), read-only: the primary first,
 * then the projects beside it (snapshotted from a group, or attached one by
 * one before groups); the group it started on; an older server
 * (Unimplemented) shows nothing beside the primary, with no toast; a viewer
 * of a shared chat and a chat with no machine read nothing.
 */
import { cleanup, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";

const toastError = vi.hoisted(() => vi.fn());
vi.mock("sonner", () => ({ toast: { error: toastError } }));

import { useChatProjects } from "../useChatProjects";

const chat = { id: "c1", projectId: "p-api", noMachine: false, viewerAccess: false, projectGroupId: undefined };
const primary = { projectId: "p-api", name: "api", primary: true, daemonId: "d-cicd", path: "/w/api", attachedAt: "" };
const web = { projectId: "p-web", name: "web", primary: false, daemonId: "d-cicd", path: "/w/web", attachedAt: "2026-11-24T00:00:00Z" };

let queryClient: QueryClient;

function wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
}

beforeEach(() => {
  queryClient = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
  toastError.mockClear();
});

afterEach(() => {
  cleanup();
  queryClient.clear();
  setTransport(null);
});

describe("useChatProjects", () => {
  it("lists the chat's projects, its own first", async () => {
    setTransport(mockTransport({ "ChatService.ListChatProjects": { response: { projects: [primary, web] } } }));
    const { result } = renderHook(() => useChatProjects(chat), { wrapper });
    await waitFor(() => expect(result.current.projects).toHaveLength(2));
    expect(result.current.projects).toEqual([
      { projectId: "p-api", name: "api", primary: true },
      { projectId: "p-web", name: "web", primary: false },
    ]);
    expect(result.current.groupId).toBeUndefined();
  });

  it("names the group a group chat was started on", async () => {
    setTransport(mockTransport({ "ChatService.ListChatProjects": { response: { projects: [primary, web] } } }));
    const { result } = renderHook(() => useChatProjects({ ...chat, projectGroupId: "g-platform" }), { wrapper });
    expect(result.current.groupId).toBe("g-platform");
    await waitFor(() => expect(result.current.projects).toHaveLength(2));
  });

  it("shows nothing beside the primary, with no toast, on a server older than the rpc", async () => {
    setTransport(
      mockTransport({ "ChatService.ListChatProjects": { error: new ConnectError("HTTP 404", Code.Unimplemented) } }),
    );
    const { result } = renderHook(() => useChatProjects(chat), { wrapper });
    await waitFor(() => expect(queryClient.getQueryCache().getAll()[0]?.state.status).toBe("error"));
    expect(result.current.projects).toEqual([]);
    expect(toastError).not.toHaveBeenCalled();
  });

  it("reads nothing for a viewer of a shared chat, or a chat with no machine", () => {
    const list = vi.fn(() => ({ projects: [primary] }));
    setTransport(mockTransport({ "ChatService.ListChatProjects": list }));
    const viewer = renderHook(() => useChatProjects({ ...chat, viewerAccess: true }), { wrapper });
    const noMachine = renderHook(() => useChatProjects({ ...chat, noMachine: true }), { wrapper });
    expect(viewer.result.current.projects).toEqual([]);
    expect(noMachine.result.current.projects).toEqual([]);
    expect(list).not.toHaveBeenCalled();
  });
});
