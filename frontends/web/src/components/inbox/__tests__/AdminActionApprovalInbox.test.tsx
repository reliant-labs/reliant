// Copyright (c) 2026 Reliant Labs

/**
 * The Inbox's admin action approval: the row's text, the decision card drawn
 * from the item and filled in from the run (on R1's in-memory
 * AdminActionsService, on the wire), a decision that leaves the Inbox, and
 * the ADMIN_ACTIONS_UI gate over what the Inbox read.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { AdminActionRunStatus } from "@/gen/controlplane/services/admin_actions/v1/admin_actions_pb";
import { InboxAdminActionApprovalSchema, InboxItemKind, InboxItemSchema, ListInboxResponseSchema } from "@/gen/reliant/v1/inbox_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { setRuntimeConfig } from "@/test/runtimeConfig";
import { adminActionsFake, fakeAction, type FakeRun } from "@/components/Forge/Actions/__tests__/adminActionsFake";
import { withoutHiddenKinds } from "@/hooks/inbox-queries";

import { AdminActionApprovalInbox, adminApprovalDetail, adminApprovalSubject, inboxPendingApproval } from "../AdminActionApprovalInbox";

const api = vi.hoisted(() => ({ remove: vi.fn() }));
vi.mock("@/hooks/inbox-queries", async (original) => ({ ...(await original<object>()), removeInboxItems: api.remove }));

// Relative to the real clock: the card checks expiry against Date.now(), so a fixed date expires in CI.
const now = Date.now();
const RUN_ID = "11111111-1111-4111-8111-111111111111";
const ITEM_ID = "admin_action_approval:org-acme:ap-1";

const approval = (over: Record<string, unknown> = {}) =>
  create(InboxAdminActionApprovalSchema, {
    orgId: "org-acme",
    approvalId: "ap-1",
    runId: RUN_ID,
    environmentId: "env-prod",
    environmentName: "prod",
    procedure: "/orders.v1.OrderService/RefundOrder",
    label: "Refund order",
    requesterKind: "user",
    requesterId: "u-ana",
    requesterName: "ana@acme.test",
    reasonPresent: true,
    approvalsReceived: 1,
    approvalsRequired: 2,
    expiresAt: new Date(now + 3 * 3600_000).toISOString(),
    batchId: "batch-7",
    runCount: 3,
    via: "console",
    ...over,
  });

const waitingRun = (): FakeRun => ({
  id: RUN_ID,
  procedure: "/orders.v1.OrderService/RefundOrder",
  label: "Refund order",
  status: AdminActionRunStatus.PENDING_APPROVAL,
  reason: "Refunds for the outage's double charges (INC-231)",
  actor: "ana@acme.test",
  actorId: "u-ana",
  batchId: "batch-7",
  approval: { required: 2, approvals: 1, expiresAtMs: now + 3 * 3600_000 },
});

/** batch-7 as the control plane holds it: the waiting run, one more waiting, and one already run (the decision covers all three). */
const batch7 = (): FakeRun[] => [
  waitingRun(),
  { ...waitingRun(), id: "11111111-1111-4111-8111-111111111112" },
  { ...waitingRun(), id: "11111111-1111-4111-8111-111111111113", status: AdminActionRunStatus.SUCCEEDED, approval: undefined },
];

afterEach(() => cleanup());
beforeEach(() => api.remove.mockReset());

function mount(fake: ReturnType<typeof adminActionsFake>, a = approval()) {
  setTransport(mockTransport(fake.handlers));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={client}>
      <AdminActionApprovalInbox itemId={ITEM_ID} approval={a} waitingSince={new Date(now - 30 * 60_000).toISOString()} />
    </QueryClientProvider>
  );
}

describe("the row's text", () => {
  it("names the action and, for a batch, its runs; then the environment, who asked, the approvals and the expiry", () => {
    expect(adminApprovalSubject(approval())).toBe("Refund order: 3 rows waiting");
    expect(adminApprovalSubject(approval({ runCount: 1, batchId: "" }))).toBe("Refund order");
    expect(adminApprovalDetail(approval(), now)).toBe("prod · asked by ana@acme.test · 1 of 2 approvals · expires in 3 hours");
    expect(adminApprovalDetail(approval({ dryRun: true, expiresAt: "" }), now)).toBe("prod · asked by ana@acme.test · 1 of 2 approvals · dry run");
  });

  it("keys a batch by its batch id and keeps the item's count over a run read without the decisions", () => {
    const item = inboxPendingApproval(approval(), null);
    expect(item).toMatchObject({ key: "batch-7", runs: 3, run: { id: RUN_ID, status: "pending_approval", actor: { id: "u-ana", name: "ana@acme.test" } } });
    expect(item.run.approval).toMatchObject({ required: 2, received: 1, requesterCounts: false });
  });
});

describe("the card in the Inbox", () => {
  it("shows the environment and the batch's runs, reads the reason from the run, and approves with a reason", async () => {
    const user = userEvent.setup();
    const fake = adminActionsFake([fakeAction("RefundOrder")], { runs: batch7() });
    mount(fake);
    const card = await screen.findByTestId("admin-approval-batch-7");
    expect(within(card).getByRole("heading", { level: 4 })).toHaveTextContent("Refund order on 3 rowsprod");
    expect(card).toHaveTextContent("Asked by ana@acme.test via console");
    expect(within(card).getByTestId("admin-approval-progress")).toHaveTextContent("1 of 2 approvals");
    expect(await within(card).findByText("Refunds for the outage's double charges (INC-231)")).toBeInTheDocument();
    expect(fake.rpcCalls("GetAdminActionRun")[0]).toMatchObject({ runId: RUN_ID });
    expect(fake.rpcCalls("ListAdminActionRuns")[0]).toMatchObject({ environmentId: "env-prod", batchId: "batch-7" });

    await user.type(within(card).getByTestId("admin-approval-reason-input"), "Matches the incident list");
    await user.click(within(card).getByTestId("admin-approval-approve"));
    await waitFor(() => expect(fake.rpcCalls("DecideAdminActionRun")).toHaveLength(1));
    expect(fake.rpcCalls("DecideAdminActionRun")[0]).toMatchObject({ runId: RUN_ID, decision: 1, reason: "Matches the incident list" });
    expect(await screen.findByTestId("inbox-admin-approval-handled")).toHaveTextContent("Approved Refund order on 3 rows. It is running now.");
  });

  it("sizes a batch by every member, read across every cursor, not the item's waiting count", async () => {
    const members = Array.from({ length: 450 }, (_, i): FakeRun => ({ ...waitingRun(), id: `batch-7-run-${i}`, ...(i % 3 === 0 ? { status: AdminActionRunStatus.SUCCEEDED, approval: undefined } : {}) }));
    const fake = adminActionsFake([fakeAction("RefundOrder")], { runs: [waitingRun(), ...members] });
    mount(fake, approval({ runCount: 300 }));
    const card = await screen.findByTestId("admin-approval-batch-7");
    expect(within(card).getByRole("heading", { level: 4 })).toHaveTextContent("Refund order on 451 rows");
    const reads = fake.rpcCalls("ListAdminActionRuns").map((read) => read as { batchId?: string; cursor?: string });
    expect(reads.length).toBe(3);
    expect(reads.every((read) => read.batchId === "batch-7")).toBe(true);
  });

  it("offers no decision on a batch whose runs it could not read", async () => {
    const fake = adminActionsFake([fakeAction("RefundOrder")], { runs: batch7() });
    setTransport(
      mockTransport({
        ...fake.handlers,
        "AdminActionsService.ListAdminActionRuns": () => {
          throw new ConnectError("down", Code.Unavailable);
        },
      })
    );
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    render(
      <QueryClientProvider client={client}>
        <AdminActionApprovalInbox itemId={ITEM_ID} approval={approval()} waitingSince="" />
      </QueryClientProvider>
    );
    expect(screen.getByTestId("inbox-admin-approval-scope")).toHaveTextContent("Reading the batch's runs");
    // An outage is retried once before the card gives up on the scope.
    await waitFor(() => expect(screen.getByTestId("inbox-admin-approval-scope")).toHaveTextContent("Couldn't read this batch's runs"), { timeout: 5000 });
    expect(screen.queryByTestId("admin-approval-approve")).toBeNull();
    expect(fake.rpcCalls("DecideAdminActionRun")).toHaveLength(0);
  });

  it("leaves the Inbox shortly after it is decided", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime });
      const fake = adminActionsFake([fakeAction("RefundOrder")], { runs: batch7() });
      mount(fake);
      const card = await screen.findByTestId("admin-approval-batch-7");
      await user.type(within(card).getByTestId("admin-approval-reason-input"), "Already refunded");
      await user.click(within(card).getByTestId("admin-approval-decline"));
      expect(await screen.findByTestId("inbox-admin-approval-handled")).toHaveTextContent("Declined Refund order on 3 rows. It won't run.");
      expect(api.remove).not.toHaveBeenCalled();
      await act(() => vi.advanceTimersByTimeAsync(2100));
      expect(api.remove).toHaveBeenCalledWith([ITEM_ID]);
    } finally {
      vi.useRealTimers();
    }
  });

  it("draws from the item when the run can't be read, and says so when someone decided it first", async () => {
    const user = userEvent.setup();
    // The run is not in the fake: GetAdminActionRun is NotFound, and so is the decision.
    const fake = adminActionsFake([fakeAction("RefundOrder")]);
    mount(fake, approval({ batchId: "", runCount: 1 }));
    const card = await screen.findByTestId("admin-approval-ap-1");
    await waitFor(() => expect(within(card).getByTestId("admin-approval-reason")).toHaveTextContent("No reason given"));
    expect(within(card).getByTestId("admin-approval-progress")).toHaveTextContent("1 of 2 approvals");
    await user.type(within(card).getByTestId("admin-approval-reason-input"), "ok");
    await user.click(within(card).getByTestId("admin-approval-approve"));
    expect(await screen.findByTestId("inbox-admin-approval-handled")).toHaveTextContent("Refund order: It was already decided, withdrawn or expired.");
  });
});

describe("ADMIN_ACTIONS_UI", () => {
  const response = (truncated = false) =>
    create(ListInboxResponseSchema, {
      blockingCount: 1,
      hasInformational: true,
      truncated,
      items: [
        create(InboxItemSchema, { itemId: "approval:1", kind: InboxItemKind.APPROVAL }),
        create(InboxItemSchema, { itemId: ITEM_ID, kind: InboxItemKind.ADMIN_ACTION_APPROVAL, payload: { case: "adminActionApproval", value: approval() } }),
      ],
    });

  it("hides admin action approvals while off, and the badge's dot that only they made", () => {
    setRuntimeConfig({});
    const hidden = withoutHiddenKinds(response());
    expect(hidden.items.map((item) => item.itemId)).toEqual(["approval:1"]);
    expect(hidden.hasInformational).toBe(false);
    // A truncated list may hold other informational items it did not return: the server's dot stands.
    expect(withoutHiddenKinds(response(true)).hasInformational).toBe(true);
  });

  it("lists them while on", () => {
    setRuntimeConfig({ ADMIN_ACTIONS_UI: "true" });
    const shown = withoutHiddenKinds(response());
    expect(shown.items).toHaveLength(2);
    expect(shown.hasInformational).toBe(true);
  });
});
