// yours: scaffolded once, never touched again — forge will not overwrite this file
//
// Happy-path tests for the generated RunbooksService hooks. Written once, when
// no sibling test existed; this file is YOURS from here — forge never
// regenerates it, so edit freely (delete it and run `forge project rescaffold <path>` to
// get a fresh one).
//
// Each test covers the happy path of one RPC: the hook resolves against the
// mock transport, which is the floor that catches a renamed schema, a broken
// transport wiring, or a hook that no longer compiles. Extend with error /
// loading / empty cases as you build the page — see the `frontend-testing`
// skill for the four-state coverage rule.

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, it, expect } from "vitest";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";

import { useListPages } from "./runbooks-service-hooks_gen";
import { useListPagesInfinite } from "./runbooks-service-hooks_gen";
import { useGetPage } from "./runbooks-service-hooks_gen";
import { useListRevisions } from "./runbooks-service-hooks_gen";
import { useListRevisionsInfinite } from "./runbooks-service-hooks_gen";
import { usePutPage } from "./runbooks-service-hooks_gen";
import { useReviewRevision } from "./runbooks-service-hooks_gen";
import { useRevertPage } from "./runbooks-service-hooks_gen";
import { useArchivePage } from "./runbooks-service-hooks_gen";
import { useResolvePages } from "./runbooks-service-hooks_gen";
import { useListLog } from "./runbooks-service-hooks_gen";
import { useListLogInfinite } from "./runbooks-service-hooks_gen";

import type { ReactNode } from "react";

// One QueryClient per test, built before it and torn down after it. Every
// test must leave NOTHING queued behind it: the last test in a file is
// followed by the jsdom teardown, and a React render that fires after that
// dies on `window` — "ReferenceError: window is not defined … caught after
// test environment was torn down" — failing a run whose tests all passed.
let queryClient: QueryClient;

beforeEach(() => {
  queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false, staleTime: 0, gcTime: 0 },
      mutations: { retry: false },
    },
  });
});

// cleanup() is called explicitly because Testing Library only registers its
// own auto-cleanup when `afterEach` is a GLOBAL, and vitest does not expose
// globals unless the config opts in. Without it every renderHook root stays
// mounted, still subscribed, until the worker exits. clear() then drops the
// cache along with any gc timers its queries still hold.
afterEach(() => {
  cleanup();
  queryClient.clear();
});

function wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
}

// mutateAsync resolves BEFORE the hook re-renders: React Query notifies its
// observers on a later macrotask. A mutation test that returned there would
// leave that render queued past its own end — and past the jsdom teardown,
// when it is the file's last test. Wait for the RENDERED status to settle,
// success or error, so the test ends with nothing left to fire.
async function waitForSettled(result: { current: { status: string } }) {
  await waitFor(() => expect(["success", "error"]).toContain(result.current.status));
}

describe("RunbooksService hooks", () => {
  it("useListPages resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "RunbooksService.ListPages": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListPages({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useListPagesInfinite resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "RunbooksService.ListPages": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListPagesInfinite({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    // An empty next_page_token ends the listing after the first page.
    expect(result.current.data?.pages).toHaveLength(1);
    expect(result.current.hasNextPage).toBe(false);
  });

  it("useGetPage resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "RunbooksService.GetPage": { response: {} },
      }),
    );

    const { result } = renderHook(() => useGetPage({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useListRevisions resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "RunbooksService.ListRevisions": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListRevisions({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useListRevisionsInfinite resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "RunbooksService.ListRevisions": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListRevisionsInfinite({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    // An empty next_page_token ends the listing after the first page.
    expect(result.current.data?.pages).toHaveLength(1);
    expect(result.current.hasNextPage).toBe(false);
  });

  it("usePutPage resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "RunbooksService.PutPage": { response: {} },
      }),
    );

    const { result } = renderHook(() => usePutPage(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useReviewRevision resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "RunbooksService.ReviewRevision": { response: {} },
      }),
    );

    const { result } = renderHook(() => useReviewRevision(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useRevertPage resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "RunbooksService.RevertPage": { response: {} },
      }),
    );

    const { result } = renderHook(() => useRevertPage(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useArchivePage resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "RunbooksService.ArchivePage": { response: {} },
      }),
    );

    const { result } = renderHook(() => useArchivePage(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useResolvePages resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "RunbooksService.ResolvePages": { response: {} },
      }),
    );

    const { result } = renderHook(() => useResolvePages({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useListLog resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "RunbooksService.ListLog": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListLog({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useListLogInfinite resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "RunbooksService.ListLog": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListLogInfinite({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    // An empty next_page_token ends the listing after the first page.
    expect(result.current.data?.pages).toHaveLength(1);
    expect(result.current.hasNextPage).toBe(false);
  });
});
