/**
 * useChatWaits against a server that does not implement ListWaits, through the
 * real interceptor chain: asked once, never reported, and read again by the
 * next page load (reliant-web 974daf96, 538c6a04).
 */

import type { ReactNode } from "react";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClientProvider, focusManager, onlineManager } from "@tanstack/react-query";
import { Code, ConnectError, createRouterTransport } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const reporting = vi.hoisted(() => ({ reportError: vi.fn(), reportFailure: vi.fn(), reportTypedFailure: vi.fn() }));
vi.mock("@/lib/errorReporting", async (original) => ({ ...(await original<object>()), ...reporting }));

import { buildInterceptors } from "@/api/transport";
import { WaitService } from "@/gen/reliant/v1/wait_pb";
import { setTransport } from "@/lib/connect";
import { queryClient } from "@/lib/query-client";
import { triggerRefetch } from "@/store/refetchStore";

import { useChatWaits } from "../wait-queries";
import { useGetWait } from "../wait-service-hooks_gen";

const CHAT_ID = "chat-1";
const listWaits = vi.fn();
const wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
);
const readWaits = () => renderHook(() => useChatWaits(CHAT_ID), { wrapper });
const settled = () => waitFor(() => expect(queryClient.isFetching()).toBe(0));

/** Every trigger that refetches a failed query: remount, focus, reconnect, the stream's `waits`. */
async function disturb(view: ReturnType<typeof readWaits>) {
  view.unmount();
  readWaits();
  await settled();
  for (const manager of [
    (on: boolean) => focusManager.setFocused(on),
    (on: boolean) => onlineManager.setOnline(on),
  ]) {
    act(() => {
      manager(false);
      manager(true);
    });
    await settled();
  }
  act(() => triggerRefetch("waits", CHAT_ID));
  // refetchStore debounces its events.
  await act(() => new Promise((resolve) => setTimeout(resolve, 600)));
  await settled();
}

beforeEach(() => {
  vi.clearAllMocks();
  queryClient.clear();
  listWaits.mockImplementation(() => {
    throw new ConnectError("ListWaits is not available yet", Code.Unimplemented);
  });
  setTransport(
    createRouterTransport(({ service }) => service(WaitService, { listWaits }), {
      transport: { interceptors: buildInterceptors({ withAuth: false }) },
    }),
  );
});
afterEach(() => {
  focusManager.setFocused(undefined);
  onlineManager.setOnline(true);
  queryClient.clear();
});

describe("useChatWaits on a server without ListWaits", () => {
  it("reports nothing and asks once, whatever would refetch it", async () => {
    const view = readWaits();
    await waitFor(() => expect(listWaits).toHaveBeenCalledTimes(1));
    await settled();
    await disturb(view);

    expect(listWaits).toHaveBeenCalledTimes(1);
    expect(reporting.reportError).not.toHaveBeenCalled();
    expect(view.result.current).toEqual({ waits: [], available: false });
  });

  it("reads the waits on the next page load once the server serves them, and then stays live", async () => {
    const before = readWaits();
    await waitFor(() => expect(listWaits).toHaveBeenCalledTimes(1));
    await settled();
    before.unmount();

    queryClient.clear(); // what a page load starts with
    listWaits.mockReset().mockResolvedValue({ waits: [{ id: "w_1", chatId: CHAT_ID }] });
    const { result } = readWaits();
    await waitFor(() => expect(result.current.available).toBe(true));
    expect(result.current.waits).toHaveLength(1);

    act(() => triggerRefetch("waits", CHAT_ID));
    await waitFor(() => expect(listWaits).toHaveBeenCalledTimes(2), { timeout: 3_000 });
  });

  it("still reports the same refusal from a read nobody marked optional", async () => {
    const { result } = renderHook(() => useGetWait({ waitId: "w_1" }, { retry: false }), { wrapper });
    await waitFor(() => expect(result.current.isError).toBe(true));
    expect(reporting.reportError).toHaveBeenCalledTimes(1);
  });
});
