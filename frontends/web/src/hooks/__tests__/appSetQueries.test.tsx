// Copyright (c) 2026 Reliant Labs

/**
 * Reads over a set of apps (hooks/appSetQueries.ts): which members the answer
 * is missing (reliant#4623 review, finding 8), and the one-app read of no app
 * (finding 11).
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider, type QueryKey, type UseQueryOptions } from "@tanstack/react-query";
import { act, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";

import { useOneOrSet, useSetQuery, type MemberResult } from "../appSetQueries";

function wrapper() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>;
}

const never = () => new Promise<never>(() => {});
const merge = (results: MemberResult<string[]>[]) => results.flatMap((result) => result.data);

describe("useSetQuery says which members its answer is missing", () => {
  it("a failed, a denied and a pending member: named apart, the others' items merged", async () => {
    let billingFails = true;
    const calls: string[] = [];
    const optionsFor = (app: string): UseQueryOptions<string[], Error, string[], QueryKey> => ({
      queryKey: ["set-test", app],
      queryFn: async () => {
        calls.push(app);
        if (app === "billing" && billingFails) throw new ConnectError("down", Code.Unavailable);
        if (app === "search") throw new ConnectError("no", Code.PermissionDenied);
        if (app === "ledger") return never();
        return [`${app}-item`];
      },
    });
    const apps = ["shop", "billing", "search", "ledger"];
    const { result } = renderHook(() => useSetQuery(apps, optionsFor, merge), { wrapper: wrapper() });
    await waitFor(() => expect(result.current.failedApps).toEqual(["billing", "search"]));
    expect(result.current.deniedApps).toEqual(["search"]);
    expect(result.current.pendingApps).toEqual(["ledger"]);
    expect(result.current.data).toEqual(["shop-item"]);
    expect(result.current.isError).toBe(false);

    // Retry reads the failed members again, and only them.
    billingFails = false;
    calls.length = 0;
    await act(() => result.current.refetchFailed());
    expect([...calls].sort()).toEqual(["billing", "search"]);
    await waitFor(() => expect(result.current.failedApps).toEqual(["search"]));
    expect(result.current.data).toEqual(["shop-item", "billing-item"]);
  });

  it("an answer that is a failure (failureOf) names its member, and still reaches merge", async () => {
    type View = { ok: boolean; app: string };
    const optionsFor = (app: string): UseQueryOptions<View, Error, View, QueryKey> => ({ queryKey: ["set-test-failure-of", app], queryFn: async () => ({ ok: app !== "billing", app }) });
    const mergeViews = (results: MemberResult<View>[]) => results.map((result) => result.app);
    const failureOf = (view: View) => (view.ok ? null : ("denied" as const));
    const { result } = renderHook(() => useSetQuery(["shop", "billing"], optionsFor, mergeViews, { failureOf }), { wrapper: wrapper() });
    await waitFor(() => expect(result.current.data).toEqual(["shop", "billing"]));
    expect(result.current.failedApps).toEqual(["billing"]);
    expect(result.current.deniedApps).toEqual(["billing"]);
    expect(result.current.pendingApps).toEqual([]);
  });
});

describe("useOneOrSet", () => {
  it("of no app builds no request: never the one-app options of an empty name", () => {
    const optionsFor = vi.fn((app: string): UseQueryOptions<string[], Error, string[], QueryKey> => ({ queryKey: ["one-or-set", app], queryFn: async () => [app] }));
    const { result } = renderHook(() => useOneOrSet([], optionsFor, merge), { wrapper: wrapper() });
    expect(optionsFor).not.toHaveBeenCalledWith("");
    expect(result.current.fetchStatus).toBe("idle");
    expect(result.current.data).toBeUndefined();
  });

  it("of one app is that app's own query", async () => {
    const optionsFor = vi.fn((app: string): UseQueryOptions<string[], Error, string[], QueryKey> => ({ queryKey: ["one-or-set", app], queryFn: async () => [app] }));
    const { result } = renderHook(() => useOneOrSet(["shop"], optionsFor, merge), { wrapper: wrapper() });
    await waitFor(() => expect(result.current.data).toEqual(["shop"]));
    expect(optionsFor.mock.calls.every(([app]) => app === "shop")).toBe(true);
  });
});
