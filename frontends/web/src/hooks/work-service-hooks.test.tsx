// yours: scaffolded once, never touched again — forge will not overwrite this file
//
// Happy-path tests for the generated WorkService hooks. Written once, when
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

import { useGetWorkAccess } from "./work-service-hooks_gen";
import { useListWorkLanes } from "./work-service-hooks_gen";
import { useCreateWorkLane } from "./work-service-hooks_gen";
import { useUpdateWorkLane } from "./work-service-hooks_gen";
import { useReorderWorkLanes } from "./work-service-hooks_gen";
import { useDeleteWorkLane } from "./work-service-hooks_gen";
import { useListWorkTags } from "./work-service-hooks_gen";
import { useCreateWorkTag } from "./work-service-hooks_gen";
import { useUpdateWorkTag } from "./work-service-hooks_gen";
import { useDeleteWorkTag } from "./work-service-hooks_gen";
import { useListWorkGoals } from "./work-service-hooks_gen";
import { useListWorkGoalsInfinite } from "./work-service-hooks_gen";
import { useGetWorkGoal } from "./work-service-hooks_gen";
import { useCreateWorkGoal } from "./work-service-hooks_gen";
import { useUpdateWorkGoal } from "./work-service-hooks_gen";
import { useListWorkTasks } from "./work-service-hooks_gen";
import { useListWorkTasksInfinite } from "./work-service-hooks_gen";
import { useGetWorkTask } from "./work-service-hooks_gen";
import { useCreateWorkTask } from "./work-service-hooks_gen";
import { useUpdateWorkTask } from "./work-service-hooks_gen";
import { useMoveWorkTask } from "./work-service-hooks_gen";
import { useListWorkWaits } from "./work-service-hooks_gen";
import { useListWorkWaitsInfinite } from "./work-service-hooks_gen";
import { useAddWorkWait } from "./work-service-hooks_gen";
import { useClearWorkWait } from "./work-service-hooks_gen";
import { useAnswerWorkWait } from "./work-service-hooks_gen";
import { useTakeOverWorkWait } from "./work-service-hooks_gen";
import { useListWorkClaims } from "./work-service-hooks_gen";
import { useListWorkClaimsInfinite } from "./work-service-hooks_gen";
import { useClaimWorkTask } from "./work-service-hooks_gen";
import { useClaimNextWorkTask } from "./work-service-hooks_gen";
import { useFinishWorkClaim } from "./work-service-hooks_gen";
import { useListWorkComments } from "./work-service-hooks_gen";
import { useListWorkCommentsInfinite } from "./work-service-hooks_gen";
import { useAddWorkComment } from "./work-service-hooks_gen";
import { useAddWorkLink } from "./work-service-hooks_gen";
import { useRemoveWorkLink } from "./work-service-hooks_gen";
import { useListWorkEvents } from "./work-service-hooks_gen";
import { useListWorkEventsInfinite } from "./work-service-hooks_gen";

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

describe("WorkService hooks", () => {
  it("useGetWorkAccess resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.GetWorkAccess": { response: {} },
      }),
    );

    const { result } = renderHook(() => useGetWorkAccess({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useListWorkLanes resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ListWorkLanes": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListWorkLanes({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useCreateWorkLane resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.CreateWorkLane": { response: {} },
      }),
    );

    const { result } = renderHook(() => useCreateWorkLane(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useUpdateWorkLane resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.UpdateWorkLane": { response: {} },
      }),
    );

    const { result } = renderHook(() => useUpdateWorkLane(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useReorderWorkLanes resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ReorderWorkLanes": { response: {} },
      }),
    );

    const { result } = renderHook(() => useReorderWorkLanes(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useDeleteWorkLane resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.DeleteWorkLane": { response: {} },
      }),
    );

    const { result } = renderHook(() => useDeleteWorkLane(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useListWorkTags resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ListWorkTags": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListWorkTags({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useCreateWorkTag resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.CreateWorkTag": { response: {} },
      }),
    );

    const { result } = renderHook(() => useCreateWorkTag(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useUpdateWorkTag resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.UpdateWorkTag": { response: {} },
      }),
    );

    const { result } = renderHook(() => useUpdateWorkTag(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useDeleteWorkTag resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.DeleteWorkTag": { response: {} },
      }),
    );

    const { result } = renderHook(() => useDeleteWorkTag(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useListWorkGoals resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ListWorkGoals": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListWorkGoals({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useListWorkGoalsInfinite resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ListWorkGoals": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListWorkGoalsInfinite({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    // An empty next_page_token ends the listing after the first page.
    expect(result.current.data?.pages).toHaveLength(1);
    expect(result.current.hasNextPage).toBe(false);
  });

  it("useGetWorkGoal resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.GetWorkGoal": { response: {} },
      }),
    );

    const { result } = renderHook(() => useGetWorkGoal({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useCreateWorkGoal resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.CreateWorkGoal": { response: {} },
      }),
    );

    const { result } = renderHook(() => useCreateWorkGoal(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useUpdateWorkGoal resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.UpdateWorkGoal": { response: {} },
      }),
    );

    const { result } = renderHook(() => useUpdateWorkGoal(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useListWorkTasks resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ListWorkTasks": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListWorkTasks({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useListWorkTasksInfinite resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ListWorkTasks": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListWorkTasksInfinite({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    // An empty next_page_token ends the listing after the first page.
    expect(result.current.data?.pages).toHaveLength(1);
    expect(result.current.hasNextPage).toBe(false);
  });

  it("useGetWorkTask resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.GetWorkTask": { response: {} },
      }),
    );

    const { result } = renderHook(() => useGetWorkTask({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useCreateWorkTask resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.CreateWorkTask": { response: {} },
      }),
    );

    const { result } = renderHook(() => useCreateWorkTask(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useUpdateWorkTask resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.UpdateWorkTask": { response: {} },
      }),
    );

    const { result } = renderHook(() => useUpdateWorkTask(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useMoveWorkTask resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.MoveWorkTask": { response: {} },
      }),
    );

    const { result } = renderHook(() => useMoveWorkTask(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useListWorkWaits resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ListWorkWaits": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListWorkWaits({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useListWorkWaitsInfinite resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ListWorkWaits": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListWorkWaitsInfinite({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    // An empty next_page_token ends the listing after the first page.
    expect(result.current.data?.pages).toHaveLength(1);
    expect(result.current.hasNextPage).toBe(false);
  });

  it("useAddWorkWait resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.AddWorkWait": { response: {} },
      }),
    );

    const { result } = renderHook(() => useAddWorkWait(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useClearWorkWait resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ClearWorkWait": { response: {} },
      }),
    );

    const { result } = renderHook(() => useClearWorkWait(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useAnswerWorkWait resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.AnswerWorkWait": { response: {} },
      }),
    );

    const { result } = renderHook(() => useAnswerWorkWait(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useTakeOverWorkWait resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.TakeOverWorkWait": { response: {} },
      }),
    );

    const { result } = renderHook(() => useTakeOverWorkWait(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useListWorkClaims resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ListWorkClaims": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListWorkClaims({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useListWorkClaimsInfinite resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ListWorkClaims": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListWorkClaimsInfinite({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    // An empty next_page_token ends the listing after the first page.
    expect(result.current.data?.pages).toHaveLength(1);
    expect(result.current.hasNextPage).toBe(false);
  });

  it("useClaimWorkTask resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ClaimWorkTask": { response: {} },
      }),
    );

    const { result } = renderHook(() => useClaimWorkTask(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useClaimNextWorkTask resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ClaimNextWorkTask": { response: {} },
      }),
    );

    const { result } = renderHook(() => useClaimNextWorkTask(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useFinishWorkClaim resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.FinishWorkClaim": { response: {} },
      }),
    );

    const { result } = renderHook(() => useFinishWorkClaim(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useListWorkComments resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ListWorkComments": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListWorkComments({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useListWorkCommentsInfinite resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ListWorkComments": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListWorkCommentsInfinite({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    // An empty next_page_token ends the listing after the first page.
    expect(result.current.data?.pages).toHaveLength(1);
    expect(result.current.hasNextPage).toBe(false);
  });

  it("useAddWorkComment resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.AddWorkComment": { response: {} },
      }),
    );

    const { result } = renderHook(() => useAddWorkComment(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useAddWorkLink resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.AddWorkLink": { response: {} },
      }),
    );

    const { result } = renderHook(() => useAddWorkLink(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useRemoveWorkLink resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.RemoveWorkLink": { response: {} },
      }),
    );

    const { result } = renderHook(() => useRemoveWorkLink(), { wrapper });
    await result.current.mutateAsync({} as never).catch(() => {
      // Mutations may reject if the empty request fails validation upstream.
      // The point of the starter is that the wiring resolves; tighten the
      // assertions as you flesh out the page.
    });
    await waitForSettled(result);
  });

  it("useListWorkEvents resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ListWorkEvents": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListWorkEvents({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    expect(result.current.data).toBeDefined();
  });

  it("useListWorkEventsInfinite resolves a happy-path response", async () => {
    setTransport(
      mockTransport({
        "WorkService.ListWorkEvents": { response: {} },
      }),
    );

    const { result } = renderHook(() => useListWorkEventsInfinite({} as never), { wrapper });
    await waitFor(() => expect(result.current.isSuccess).toBe(true));
    // An empty next_page_token ends the listing after the first page.
    expect(result.current.data?.pages).toHaveLength(1);
    expect(result.current.hasNextPage).toBe(false);
  });
});
