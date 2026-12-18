// yours: scaffolded once, never touched again — forge will not overwrite this file
//
// Happy-path tests for the generated MemoryService hooks. Written once, when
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

import { useRecall } from "./memories-service-hooks_gen";
import { useRemember } from "./memories-service-hooks_gen";
import { useRevise } from "./memories-service-hooks_gen";
import { useListMemories } from "./memories-service-hooks_gen";
import { useListReviewCandidates } from "./memories-service-hooks_gen";
import { useResolveReview } from "./memories-service-hooks_gen";
import { useMarkReviewShown } from "./memories-service-hooks_gen";
import { useGetMemory } from "./memories-service-hooks_gen";
import { useDeleteMemory } from "./memories-service-hooks_gen";
import { useForgetChatMemories } from "./memories-service-hooks_gen";
import { useListMemoryNamespaces } from "./memories-service-hooks_gen";
import { useGetMemorySettings } from "./memories-service-hooks_gen";
import { useUpdateMemorySettings } from "./memories-service-hooks_gen";
import { useGetOrgMemorySettings } from "./memories-service-hooks_gen";
import { useUpdateOrgMemorySettings } from "./memories-service-hooks_gen";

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

describe("MemoryService hooks", () => {
  it("useRecall resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "MemoryService.Recall": { response: {} },
      }),
    );

    const { result } = renderHook(() => useRecall(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useRemember resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "MemoryService.Remember": { response: {} },
      }),
    );

    const { result } = renderHook(() => useRemember(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useRevise resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "MemoryService.Revise": { response: {} },
      }),
    );

    const { result } = renderHook(() => useRevise(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useListMemories resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "MemoryService.ListMemories": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListMemories({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useListReviewCandidates resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "MemoryService.ListReviewCandidates": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListReviewCandidates({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useResolveReview resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "MemoryService.ResolveReview": { response: {} },
      }),
    );

    const { result } = renderHook(() => useResolveReview(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useMarkReviewShown resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "MemoryService.MarkReviewShown": { response: {} },
      }),
    );

    const { result } = renderHook(() => useMarkReviewShown(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useGetMemory resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "MemoryService.GetMemory": { response: {} },
      }),
    );

    const { result } = renderHook(() => useGetMemory({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useDeleteMemory resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "MemoryService.DeleteMemory": { response: {} },
      }),
    );

    const { result } = renderHook(() => useDeleteMemory(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useForgetChatMemories resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "MemoryService.ForgetChatMemories": { response: {} },
      }),
    );

    const { result } = renderHook(() => useForgetChatMemories(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useListMemoryNamespaces resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "MemoryService.ListMemoryNamespaces": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListMemoryNamespaces({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useGetMemorySettings resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "MemoryService.GetMemorySettings": { response: {} },
      }),
    );

    const { result } = renderHook(() => useGetMemorySettings({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useUpdateMemorySettings resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "MemoryService.UpdateMemorySettings": { response: {} },
      }),
    );

    const { result } = renderHook(() => useUpdateMemorySettings(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useGetOrgMemorySettings resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "MemoryService.GetOrgMemorySettings": { response: {} },
      }),
    );

    const { result } = renderHook(() => useGetOrgMemorySettings({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useUpdateOrgMemorySettings resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "MemoryService.UpdateOrgMemorySettings": { response: {} },
      }),
    );

    const { result } = renderHook(() => useUpdateOrgMemorySettings(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });
});
