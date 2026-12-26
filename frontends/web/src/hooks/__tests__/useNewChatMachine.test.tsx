/**
 * Where a new chat would run (hooks/useNewChatMachine): the server's answer,
 * and nothing from an older server or for a project on no machine, so the
 * picker falls back to its own.
 */
import { cleanup, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";

import { useNewChatMachine } from "../useNewChatMachine";

const machines = [
  { daemonId: "d-a", liveRuns: 3, cpus: 48, passedOver: "" },
  { daemonId: "d-b", liveRuns: 0, cpus: 16, passedOver: "" },
];
let queryClient: QueryClient;

function wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
}

beforeEach(() => {
  queryClient = new QueryClient({ defaultOptions: { queries: { gcTime: 0 } } });
});

afterEach(() => {
  cleanup();
  queryClient.clear();
  setTransport(null);
});

describe("useNewChatMachine", () => {
  it("answers with the server's machine", async () => {
    setTransport(mockTransport({ "ChatService.GetNewChatMachine": { response: { daemonId: "d-b", automatic: true, leastBusyDaemonId: "d-b", machines } } }));
    const { result } = renderHook(() => useNewChatMachine({ projectId: "p1" }), { wrapper });
    await waitFor(() => expect(result.current).toEqual({ daemonId: "d-b", automatic: true, leastBusyDaemonId: "d-b", machineCount: 2 }));
  });

  it("has no answer from an older server, and does not ask it again", async () => {
    const get = vi.fn(() => {
      throw new ConnectError("HTTP 404", Code.Unimplemented);
    });
    setTransport(mockTransport({ "ChatService.GetNewChatMachine": get }));
    const { result } = renderHook(() => useNewChatMachine({ projectId: "p1" }), { wrapper });
    await waitFor(() => expect(get).toHaveBeenCalled());
    await waitFor(() => expect(queryClient.isFetching()).toBe(0));
    expect(result.current).toBeUndefined();
    expect(get).toHaveBeenCalledTimes(1);
  });

  it("has no answer for a project on no machine", async () => {
    setTransport(mockTransport({ "ChatService.GetNewChatMachine": { response: { daemonId: "d-a", machines: [] } } }));
    const { result } = renderHook(() => useNewChatMachine({ projectId: "p1" }), { wrapper });
    await waitFor(() => expect(queryClient.isFetching()).toBe(0));
    expect(result.current).toBeUndefined();
  });

  it("asks nothing without a project, or when off", () => {
    const get = vi.fn();
    setTransport(mockTransport({ "ChatService.GetNewChatMachine": get }));
    renderHook(() => useNewChatMachine({ projectId: undefined }), { wrapper });
    renderHook(() => useNewChatMachine({ projectId: "p1", enabled: false }), { wrapper });
    expect(get).not.toHaveBeenCalled();
  });
});
