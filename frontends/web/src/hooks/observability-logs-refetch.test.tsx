import type { ReactNode } from "react";
import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, expect, it, vi } from "vitest";

const { searchLogs, listTraces } = vi.hoisted(() => ({ searchLogs: vi.fn(), listTraces: vi.fn() }));

vi.mock("@reliantlabs/forge-web-runtime/transport-scope", () => ({
  scopedClient: () => () => ({ searchLogs, listTraces }),
}));
vi.mock("@/lib/connect", () => ({ connectClient: () => ({}) }));
vi.mock("@/services/controlPlane/observability/obsInterceptors", () => ({ obsCall: () => ({}) }));
vi.mock("@/services/controlPlane/observability/ObsQuotaContext", () => ({
  useObsQuota: () => ({ polls: { subscribe: () => () => {} } }),
}));

import { invalidateObsScope, useListTraces, useSearchLogs } from "./observability-queries";
import { effectiveWindowOf } from "@/services/controlPlane/observability/api";
import { observabilityServiceKeys } from "./controlplane/observability-service-hooks_gen";

it.each(["logs", "traces"] as const)("starts %s at a fresh first page on stale remount", async (kind) => {
  const initialNow = 1_800_000_000_000;
  const clock = vi.spyOn(Date, "now").mockReturnValue(initialNow);
  const rpc = kind === "logs" ? searchLogs : listTraces;
  const response = { logs: [], traces: [], redGroups: [], nextPageToken: "cursor" };
  rpc.mockResolvedValue(response);
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  const scope = { orgId: "org", envIds: [], filters: [] };
  const usePages = kind === "logs"
    ? () => useSearchLogs(scope, { range: "1h", query: "", services: [], severities: [] }, false)
    : () => useListTraces(scope, { range: "1h", rootSpanName: "", services: [], errorsOnly: false, minDurationMs: 0 });
  const first = renderHook(() => ({ ...usePages() }), { wrapper });
  await waitFor(() => expect(first.result.current.isSuccess).toBe(true));
  await act(async () => { await first.result.current.fetchNextPage(); });
  await waitFor(() => expect(first.result.current.data?.pages).toHaveLength(2));
  first.unmount();

  const remountNow = initialNow + 60_000;
  clock.mockReturnValue(remountNow);
  let resolve!: (value: typeof response) => void;
  rpc.mockImplementationOnce(() => new Promise<typeof response>((done) => { resolve = done; }));
  const remount = renderHook(() => ({ ...usePages() }), { wrapper });
  try {
    // Old pages must not masquerade as the newly activated relative interval,
    // even while the new first-page request is still in flight.
    expect(remount.result.current.data).toBeUndefined();
    expect(remount.result.current.isPending).toBe(true);
    await waitFor(() => expect(rpc).toHaveBeenCalledTimes(3));
    const request = rpc.mock.calls[2][0];
    expect(request.pageToken).toBe("");
    expect(effectiveWindowOf({ effectiveTimeRange: request.scope.timeRange })).toEqual({
      startMs: remountNow - 3_600_000, endMs: remountNow,
    });
    await act(async () => { resolve(response); });
    await waitFor(() => expect(remount.result.current.data?.pages).toHaveLength(1));
    // The appended activation generation still lives under the service root.
    clock.mockReturnValue(remountNow + 60_000);
    await act(async () => { await client.invalidateQueries({ queryKey: observabilityServiceKeys.all }); });
    expect(rpc).toHaveBeenCalledTimes(4);
    expect(effectiveWindowOf({ effectiveTimeRange: rpc.mock.calls[3][0].scope.timeRange })?.endMs).toBe(remountNow + 60_000);
  } finally {
    remount.unmount();
    client.clear();
  }
});

afterEach(() => {
  vi.restoreAllMocks();
  searchLogs.mockReset();
  listTraces.mockReset();
});

it.each(["logs", "traces"] as const)("paginates %s over the first wire interval without a server echo", async (kind) => {
  const clientNow = 1_800_000_000_000;
  const serverNow = clientNow + 30_000;
  const clock = vi.spyOn(Date, "now").mockReturnValue(clientNow);
  const intervals: Array<{ startMs: number; endMs: number }> = [];
  const rpc = kind === "logs" ? searchLogs : listTraces;
  rpc.mockImplementation(async (request) => {
    // A server with a different clock resolves relative requests differently
    // and does not return effectiveTimeRange. Record what it actually reads.
    const interval = effectiveWindowOf({ effectiveTimeRange: request.scope.timeRange })
      ?? { startMs: serverNow - 3_600_000, endMs: serverNow };
    intervals.push(interval);
    return { logs: [], traces: [], redGroups: [], nextPageToken: request.pageToken ? "" : "cursor" };
  });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  const scope = { orgId: "org", envIds: [], filters: [] };
  const usePages = kind === "logs"
    ? () => useSearchLogs(scope, { range: "1h", query: "", services: [], severities: [] }, false)
    : () => useListTraces(scope, { range: "1h", rootSpanName: "", services: [], errorsOnly: false, minDurationMs: 0 });
  const hook = renderHook(() => {
    const query = usePages();
    return { isSuccess: query.isSuccess, fetchNextPage: () => query.fetchNextPage() };
  }, { wrapper });
  try {
    await waitFor(() => expect(hook.result.current.isSuccess).toBe(true));
    expect(intervals[0]).toEqual({ startMs: clientNow - 3_600_000, endMs: clientNow });
    expect(rpc.mock.calls[0][0].scope.timeRange.relative).toBeUndefined();
    clock.mockReturnValue(clientNow + 60_000);
    await act(async () => { await hook.result.current.fetchNextPage(); });
    expect(intervals).toEqual([intervals[0], intervals[0]]);
    expect(rpc.mock.calls[1][0].pageToken).toBe("cursor");
  } finally {
    hook.unmount();
    client.clear();
  }
});

it.each(["logs", "traces"] as const)("refreshes %s scope from page one with fresh bounds", async (kind) => {
  const initialNow = 1_800_000_000_000;
  const clock = vi.spyOn(Date, "now").mockReturnValue(initialNow);
  const rpc = kind === "logs" ? searchLogs : listTraces;
  rpc.mockImplementation(async (request) => ({
    logs: [], traces: [], redGroups: [],
    nextPageToken: request.pageToken ? "" : `cursor-${Date.now()}`,
  }));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  const scope = { orgId: "org", envIds: [], filters: [] };
  const usePages = kind === "logs"
    ? () => useSearchLogs(scope, { range: "1h", query: "", services: [], severities: [] }, false)
    : () => useListTraces(scope, { range: "1h", rootSpanName: "", services: [], errorsOnly: false, minDurationMs: 0 });
  const hook = renderHook(() => ({ ...usePages() }), { wrapper });
  try {
    await waitFor(() => expect(hook.result.current.isSuccess).toBe(true));
    await act(async () => { await hook.result.current.fetchNextPage(); });
    await waitFor(() => expect(hook.result.current.data?.pages).toHaveLength(2));
    // Model a retained history whose first page was evicted: its first param
    // is now a cursor with the old absolute interval, not initialPageParam.
    const history = client.getQueryCache().findAll({ queryKey: observabilityServiceKeys.all })[0];
    const data = hook.result.current.data!;
    act(() => {
      client.setQueryData(history.queryKey, { pages: data.pages.slice(1), pageParams: data.pageParams.slice(1) });
    });
    const refreshNow = initialNow + 60_000;
    clock.mockReturnValue(refreshNow);
    await act(async () => { await invalidateObsScope(client, scope); });
    await waitFor(() => expect(hook.result.current.data?.pages).toHaveLength(1));
    expect(rpc).toHaveBeenCalledTimes(3);
    const first = rpc.mock.calls[2][0];
    expect(first.pageToken).toBe("");
    expect(effectiveWindowOf({ effectiveTimeRange: first.scope.timeRange })).toEqual({
      startMs: refreshNow - 3_600_000, endMs: refreshNow,
    });
    clock.mockReturnValue(refreshNow + 30_000);
    await act(async () => { await hook.result.current.fetchNextPage(); });
    expect(rpc).toHaveBeenCalledTimes(4);
    expect(rpc.mock.calls[3][0].pageToken).toBe(`cursor-${refreshNow}`);
    expect(rpc.mock.calls[3][0].scope.timeRange).toEqual(first.scope.timeRange);
  } finally {
    hook.unmount();
    client.clear();
  }
});

it("refetches paged log history over a new consistent interval", async () => {
  const initialNow = 1_800_000_000_000;
  const clock = vi.spyOn(Date, "now").mockReturnValue(initialNow);
  // An older server does not echo effective_time_range. It must still receive
  // identical absolute bounds on both pages, even if time moves between them.
  searchLogs.mockImplementation(async (request) => ({
    logs: [],
    nextPageToken: request.pageToken ? "" : `cursor-${Date.now()}`,
  }));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
  const hook = renderHook(() => useSearchLogs(
    { orgId: "org", envIds: [], filters: [] },
    { range: "1h", query: "", services: [], severities: [] },
    false,
  ), { wrapper });
  try {
    await waitFor(() => expect(hook.result.current.isSuccess).toBe(true));
    expect(searchLogs).toHaveBeenCalledTimes(1);
    expect(hook.result.current.hasNextPage).toBe(true);
    clock.mockReturnValue(initialNow + 10_000);
    await act(async () => { await hook.result.current.fetchNextPage(); });
    await waitFor(() => expect(hook.result.current.data?.pages).toHaveLength(2));
    const first = searchLogs.mock.calls[0][0];
    const second = searchLogs.mock.calls[1][0];
    const originalWindow = effectiveWindowOf({ effectiveTimeRange: first.scope.timeRange });
    expect(originalWindow).toEqual({ startMs: initialNow - 3_600_000, endMs: initialNow });
    expect(second.scope.timeRange).toEqual(first.scope.timeRange);

    const refetchNow = initialNow + 60_000;
    clock.mockReturnValue(refetchNow);
    await act(async () => { await hook.result.current.refetch(); });
    expect(searchLogs).toHaveBeenCalledTimes(4);
    const refreshedFirst = searchLogs.mock.calls[2][0];
    const refreshedSecond = searchLogs.mock.calls[3][0];
    expect(refreshedFirst.pageToken).toBe("");
    expect(effectiveWindowOf({ effectiveTimeRange: refreshedFirst.scope.timeRange })).toEqual({
      startMs: refetchNow - 3_600_000,
      endMs: refetchNow,
    });
    expect(refreshedSecond.scope.timeRange).toEqual(refreshedFirst.scope.timeRange);
    expect(refreshedSecond.pageToken).toBe(`cursor-${refetchNow}`);
    expect(hook.result.current.data?.pages).toHaveLength(2);
  } finally {
    hook.unmount();
    client.clear();
  }
});
