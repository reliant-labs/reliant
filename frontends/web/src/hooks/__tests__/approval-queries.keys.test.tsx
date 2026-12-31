/**
 * ApprovalService reads and writes share the generated key scope, so a
 * mounted approval list is never left stale by a write:
 *
 *  - every approve/deny (single, batch, the keyboard shortcut) flips the
 *    status at once, then refetches what the server recorded;
 *  - a failed write rolls the optimistic flip back, then refetches too: the
 *    server may have recorded it all the same;
 *  - usePendingApprovals reads the same entry as useApprovals, so one patch
 *    or refetch updates both.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";

import { ApprovalStatus } from "@/gen/reliant/v1/approval_pb";
import { setTransport } from "@/lib/connect";
import { queryClient } from "@/lib/query-client";
import { mockTransport } from "@/lib/test-utils";
import {
  approveAllPendingApprovals,
  useApprovals,
  useApproveToolRequest,
  useBatchDenyInChat,
  useInboxApprovalActions,
  usePendingApprovals,
} from "../approval-queries";
import { approvalServiceKeys } from "../approval-service-hooks_gen";

const toastInfo = vi.hoisted(() => vi.fn());
vi.mock("sonner", () => ({ toast: { info: toastInfo, error: vi.fn(), success: vi.fn() } }));

function wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
}

type Row = { id: string; chatId: string; status: ApprovalStatus; title: string };
let server: Row[];
let listCalls: number;
let failWrites: boolean;
let notPending: boolean;
let writes: Array<[string, { requestId: string }]>;

const expiredMessage = "This request expired: No one answered before the request's time limit; nothing was approved.";

function resolveOnServer(ids: string[], status: ApprovalStatus) {
  if (failWrites) throw new ConnectError("nope", Code.FailedPrecondition);
  if (notPending) {
    throw new ConnectError(expiredMessage, Code.FailedPrecondition, { "x-forge-error-reason": "approval_not_pending" });
  }
  server = server.map((a) => (ids.includes(a.id) ? { ...a, status } : a));
}

beforeEach(() => {
  server = [
    { id: "a1", chatId: "c1", status: ApprovalStatus.PENDING, title: "Deploy?" },
    { id: "a2", chatId: "c1", status: ApprovalStatus.PENDING, title: "Migrate?" },
  ];
  listCalls = 0;
  writes = [];
  toastInfo.mockClear();
  failWrites = false;
  notPending = false;
  setTransport(
    mockTransport({
      "ApprovalService.ListApprovalsByChat": () => {
        listCalls++;
        return { approvals: server, total: server.length };
      },
      "ApprovalService.Approve": (req) => {
        writes.push(["Approve", { requestId: (req as { requestId: string }).requestId }]);
        resolveOnServer([(req as { requestId: string }).requestId], ApprovalStatus.APPROVED);
        return { success: true };
      },
      "ApprovalService.BatchApprove": (req) => {
        resolveOnServer((req as { requestIds: string[] }).requestIds, ApprovalStatus.APPROVED);
        return { success: true };
      },
      "ApprovalService.BatchDeny": (req) => {
        resolveOnServer((req as { requestIds: string[] }).requestIds, ApprovalStatus.DENIED);
        return { success: true };
      },
    }),
  );
});

afterEach(() => {
  cleanup();
  queryClient.clear();
  setTransport(null);
});

const statuses = (data: { approvals: { id: string; status: ApprovalStatus }[] } | undefined) =>
  data?.approvals.map((a) => [a.id, a.status]);

describe("ApprovalService keys", () => {
  it("approving refetches every mounted read of the chat's list", async () => {
    const all = renderHook(() => useApprovals("c1"), { wrapper });
    const pending = renderHook(() => usePendingApprovals("c1"), { wrapper });
    await waitFor(() => expect(pending.result.current.data?.approvals).toHaveLength(2));
    expect(listCalls).toBe(1); // one cache entry, shared

    const approve = renderHook(() => useApproveToolRequest("c1"), { wrapper });
    await act(() => approve.result.current.mutateAsync({ requestId: "a1" }));

    await waitFor(() => expect(listCalls).toBe(2));
    await waitFor(() => expect(pending.result.current.data?.approvals.map((a) => a.id)).toEqual(["a2"]));
    expect(statuses(all.result.current.data)).toEqual([
      ["a1", ApprovalStatus.APPROVED],
      ["a2", ApprovalStatus.PENDING],
    ]);
  });

  it("a batch deny that fails rolls the optimistic flip back", async () => {
    const all = renderHook(() => useApprovals("c1"), { wrapper });
    await waitFor(() => expect(all.result.current.isSuccess).toBe(true));

    failWrites = true;
    const deny = renderHook(() => useBatchDenyInChat("c1"), { wrapper });
    await act(async () => {
      await deny.result.current.mutateAsync({ requestIds: ["a1", "a2"] }).catch(() => undefined);
    });

    expect(statuses(all.result.current.data)).toEqual([
      ["a1", ApprovalStatus.PENDING],
      ["a2", ApprovalStatus.PENDING],
    ]);
    await waitFor(() => expect(listCalls).toBe(2));
  });

  it("a write that lost to the approval's own end drops it instead of rolling back", async () => {
    const pending = renderHook(() => usePendingApprovals("c1"), { wrapper });
    await waitFor(() => expect(pending.result.current.data?.approvals).toHaveLength(2));

    // a1 expired on the server while its Approve button was on screen.
    server = server.map((a) => (a.id === "a1" ? { ...a, status: ApprovalStatus.EXPIRED } : a));
    notPending = true;
    const approve = renderHook(() => useApproveToolRequest("c1"), { wrapper });
    await act(async () => {
      await approve.result.current.mutateAsync({ requestId: "a1" }).catch(() => undefined);
    });

    await waitFor(() => expect(pending.result.current.data?.approvals.map((a) => a.id)).toEqual(["a2"]));
    // ...and the server's list, re-read, agrees.
    await waitFor(() => expect(listCalls).toBe(2));
    expect(pending.result.current.data?.approvals.map((a) => a.id)).toEqual(["a2"]);
  });

  it("approve-all that finds nothing still pending drops the stale approvals", async () => {
    const pending = renderHook(() => usePendingApprovals("c1"), { wrapper });
    await waitFor(() => expect(pending.result.current.data?.approvals).toHaveLength(2));

    server = server.map((a) => ({ ...a, status: ApprovalStatus.CANCELLED }));
    notPending = true;
    await approveAllPendingApprovals("c1", ["a1", "a2"]); // resolves: not an error to surface raw

    await waitFor(() => expect(pending.result.current.data?.approvals).toEqual([]));
  });

  it("the keyboard shortcut's approve-all refetches too", async () => {
    const pending = renderHook(() => usePendingApprovals("c1"), { wrapper });
    await waitFor(() => expect(pending.result.current.data?.approvals).toHaveLength(2));

    await approveAllPendingApprovals("c1", ["a1", "a2"]);

    await waitFor(() => expect(listCalls).toBe(2));
    expect(pending.result.current.data?.approvals).toEqual([]);
  });

  it("the keyboard shortcut approves only what its confirmation showed", async () => {
    const pending = renderHook(() => usePendingApprovals("c1"), { wrapper });
    await waitFor(() => expect(pending.result.current.data?.approvals).toHaveLength(2));

    // a2 arrived after the confirmation opened on a1: it was never shown.
    await approveAllPendingApprovals("c1", ["a1"]);

    await waitFor(() => expect(listCalls).toBe(2));
    expect(pending.result.current.data?.approvals.map((a) => a.id)).toEqual(["a2"]);
  });

  it("approvalServiceKeys.all reaches the chat's list", async () => {
    renderHook(() => useApprovals("c1"), { wrapper });
    await waitFor(() => expect(listCalls).toBe(1));

    await queryClient.invalidateQueries({ queryKey: approvalServiceKeys.all });
    await waitFor(() => expect(listCalls).toBe(2));
  });

  it("an inbox row and a chat card decide through one implementation", async () => {
    const all = renderHook(() => useApprovals("c1"), { wrapper });
    await waitFor(() => expect(all.result.current.data?.approvals).toHaveLength(2));
    expect(listCalls).toBe(1);

    // The inbox holds approvals of every chat, so its row decides with no chat in hand ...
    const row = renderHook(() => useInboxApprovalActions(), { wrapper });
    await act(() => row.result.current.approve("a1"));

    // ... and the chat's mounted list still reads what the server recorded.
    await waitFor(() => expect(listCalls).toBe(2));
    await waitFor(() =>
      expect(statuses(all.result.current.data)).toEqual([
        ["a1", ApprovalStatus.APPROVED],
        ["a2", ApprovalStatus.PENDING],
      ]),
    );

    // The card on the same approval sends the same request.
    const card = renderHook(() => useApproveToolRequest("c1"), { wrapper });
    await act(() => card.result.current.mutateAsync({ requestId: "a2" }));
    expect(writes).toEqual([
      ["Approve", { requestId: "a1" }],
      ["Approve", { requestId: "a2" }],
    ]);
  });

  it("a card's decision that loses to the approval's end tells the person and does not throw", async () => {
    const pending = renderHook(() => usePendingApprovals("c1"), { wrapper });
    await waitFor(() => expect(pending.result.current.data?.approvals).toHaveLength(2));
    // a1 expired on the server while its Approve button was on screen.
    server = server.map((a) => (a.id === "a1" ? { ...a, status: ApprovalStatus.EXPIRED } : a));
    notPending = true;
    const approve = renderHook(() => useApproveToolRequest("c1"), { wrapper });
    act(() => approve.result.current.mutate({ requestId: "a1" }));
    await waitFor(() => expect(pending.result.current.data?.approvals.map((a) => a.id)).toEqual(["a2"]));
    expect(toastInfo).toHaveBeenCalledWith(expiredMessage);
  });
});
