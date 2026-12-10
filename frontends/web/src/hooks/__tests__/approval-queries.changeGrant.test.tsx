/**
 * A Forge Change card (an agent's prod launch, ramp up or roll-out) is
 * approved on every surface only with the control plane's grant for it, asked
 * for first with the person's own session:
 *
 *  - the chat card and the permissions panel (useApproveToolRequest), the
 *    panel's Approve all (useBatchApproveInChat), the keyboard shortcut
 *    (approveAllPendingApprovals) and an Inbox row (useInboxApprovalActions)
 *    each ask GrantChangeApproval, then send its grant id with the approval;
 *  - a control plane without the rpc (Unimplemented): approved without one;
 *  - any other refusal: nothing is approved, and the person is told why;
 *  - an approval that is no such card is approved exactly as before.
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
  useBatchApproveInChat,
  useInboxApprovalActions,
} from "../approval-queries";

const toast = vi.hoisted(() => ({ info: vi.fn(), error: vi.fn(), success: vi.fn() }));
vi.mock("sonner", () => ({ toast }));
// The app has a control plane (cloud): the grant is asked of it.
vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://cp.test", hasControlPlane: true }));

function wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
}

const prodLaunch = { changeId: "chg-1", action: "launch", expectedRevision: 7n, percentBp: 2500, environment: "prod" };

let server: Record<string, unknown>[];
let calls: string[];
let grantRequests: Record<string, unknown>[];
let approveRequests: Record<string, unknown>[];
let batchRequests: Record<string, unknown>[];
let grantAnswer: () => unknown;

beforeEach(() => {
  server = [
    { id: "card", chatId: "c1", status: ApprovalStatus.PENDING, title: "Launch experiment new-checkout in prod to 25% of users?", changeApproval: prodLaunch },
    { id: "plain", chatId: "c1", status: ApprovalStatus.PENDING, title: "Deploy?" },
  ];
  calls = [];
  grantRequests = [];
  approveRequests = [];
  batchRequests = [];
  grantAnswer = () => ({ grantId: `grant-${grantRequests.length}` });
  for (const fn of Object.values(toast)) fn.mockClear();
  setTransport(
    mockTransport({
      "ApprovalService.ListApprovalsByChat": () => {
        calls.push("list");
        return { approvals: server, total: server.length };
      },
      "ChangesService.GrantChangeApproval": (req) => {
        calls.push("grant");
        grantRequests.push(req as Record<string, unknown>);
        return grantAnswer();
      },
      "ApprovalService.Approve": (req) => {
        calls.push("approve");
        approveRequests.push(req as Record<string, unknown>);
        return { success: true };
      },
      "ApprovalService.BatchApprove": (req) => {
        calls.push("batchApprove");
        batchRequests.push(req as Record<string, unknown>);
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

/** A chat whose approvals are on screen (cached), as the card and the panel see them. */
async function openChat() {
  const list = renderHook(() => useApprovals("c1"), { wrapper });
  await waitFor(() => expect(list.result.current.data?.approvals).toHaveLength(2));
  calls = [];
}

describe("a Forge Change card is approved with the control plane's grant", () => {
  it("the card (and the panel's own Approve) asks for the grant, then approves with it", async () => {
    await openChat();
    const approve = renderHook(() => useApproveToolRequest("c1"), { wrapper });
    await act(() => approve.result.current.mutateAsync({ requestId: "card" }));

    expect(calls.slice(0, 2)).toEqual(["grant", "approve"]);
    expect(grantRequests[0]).toMatchObject({ changeId: "chg-1", action: "launch", expectedRevision: 7n, percentBp: 2500, variant: "", everyone: false });
    expect(approveRequests[0]).toMatchObject({ requestId: "card", changeApprovalGrantId: "grant-1" });
  });

  it("a card with no change on it is approved as before, with no grant asked", async () => {
    await openChat();
    const approve = renderHook(() => useApproveToolRequest("c1"), { wrapper });
    await act(() => approve.result.current.mutateAsync({ requestId: "plain" }));

    expect(calls).not.toContain("grant");
    expect(approveRequests[0]).toMatchObject({ requestId: "plain" });
    expect(approveRequests[0]?.changeApprovalGrantId).toBeUndefined();
  });

  it("a control plane without the rpc: approved anyway, with no grant", async () => {
    await openChat();
    grantAnswer = () => {
      throw new ConnectError("not implemented", Code.Unimplemented);
    };
    const approve = renderHook(() => useApproveToolRequest("c1"), { wrapper });
    await act(() => approve.result.current.mutateAsync({ requestId: "card" }));

    expect(calls.slice(0, 2)).toEqual(["grant", "approve"]);
    expect(approveRequests[0]?.changeApprovalGrantId).toBeUndefined();
    expect(toast.error).not.toHaveBeenCalled();
  });

  it("any other refusal approves nothing and says why", async () => {
    await openChat();
    grantAnswer = () => {
      throw new ConnectError("a person must approve from a browser session", Code.PermissionDenied);
    };
    const approve = renderHook(() => useApproveToolRequest("c1"), { wrapper });
    await act(async () => {
      await approve.result.current.mutateAsync({ requestId: "card" }).catch(() => undefined);
    });

    expect(calls).toEqual(["grant"]);
    expect(toast.error).toHaveBeenCalledWith("Not approved", {
      description: "The control plane did not grant the launch in prod, so the card was not approved: a person must approve from a browser session",
    });
    const list = renderHook(() => useApprovals("c1"), { wrapper });
    expect(list.result.current.data?.approvals.find((a) => a.id === "card")?.status).toBe(ApprovalStatus.PENDING);
  });

  it("Approve all asks a grant for each card and sends them with the batch", async () => {
    await openChat();
    const batch = renderHook(() => useBatchApproveInChat("c1"), { wrapper });
    await act(() => batch.result.current.mutateAsync({ requestIds: ["card", "plain"] }));

    expect(calls.slice(0, 2)).toEqual(["grant", "batchApprove"]);
    expect(batchRequests[0]).toMatchObject({ requestIds: ["card", "plain"], changeApprovalGrants: { card: "grant-1" } });
  });

  it("Approve all with a refused grant approves none of the batch", async () => {
    await openChat();
    grantAnswer = () => {
      throw new ConnectError("expired session", Code.Unauthenticated);
    };
    const batch = renderHook(() => useBatchApproveInChat("c1"), { wrapper });
    await act(async () => {
      await batch.result.current.mutateAsync({ requestIds: ["card", "plain"] }).catch(() => undefined);
    });
    expect(calls).toEqual(["grant"]);
    expect(toast.error).toHaveBeenCalledTimes(1);
  });

  it("the keyboard shortcut's approve-all grants first too", async () => {
    await openChat();
    await approveAllPendingApprovals("c1", ["card", "plain"]);

    expect(calls.slice(0, 2)).toEqual(["grant", "batchApprove"]);
    expect(batchRequests[0]).toMatchObject({ changeApprovalGrants: { card: "grant-1" } });
  });

  it("an Inbox row reads its chat's approvals, grants, then approves", async () => {
    // The chat is not open: its approvals are read for the row.
    const row = renderHook(() => useInboxApprovalActions(), { wrapper });
    await act(() => row.result.current.approve("card", { chatId: "c1" }));

    expect(calls.slice(0, 3)).toEqual(["list", "grant", "approve"]);
    expect(approveRequests[0]).toMatchObject({ requestId: "card", changeApprovalGrantId: "grant-1" });
  });

  it("an Inbox batch grants each card, and a refusal rejects for the row to say why", async () => {
    const row = renderHook(() => useInboxApprovalActions(), { wrapper });
    await act(() => row.result.current.approveMany(["card", "plain"], { chatId: "c1" }));
    expect(batchRequests[0]).toMatchObject({ requestIds: ["card", "plain"], changeApprovalGrants: { card: "grant-1" } });

    grantAnswer = () => {
      throw new ConnectError("no", Code.PermissionDenied);
    };
    calls = [];
    await expect(row.result.current.approve("card", { chatId: "c1" })).rejects.toThrow(/did not grant the launch in prod/);
    expect(calls).not.toContain("approve");
  });

  it("an Inbox approval that is no such card is approved as before", async () => {
    const row = renderHook(() => useInboxApprovalActions(), { wrapper });
    await act(() => row.result.current.approve("plain", { chatId: "c1" }));
    expect(calls).not.toContain("grant");
    expect(approveRequests[0]?.changeApprovalGrantId).toBeUndefined();
  });
});
