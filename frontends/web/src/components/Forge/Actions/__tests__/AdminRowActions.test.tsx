// Copyright (c) 2026 Reliant Labs

/**
 * Admin actions from the data browser and the approvals card, against the
 * data fixture (AppDatabaseService) and the in-memory AdminActionsService
 * (adminActionsFake.ts), both on the wire in one TransportScope: a row's
 * menu opens its action prefilled from the row, a saved view runs an action
 * over its rows as a batch (the cap refused before anything is sent, a dry
 * run first when the action has one), and a waiting run is approved or
 * declined with a reason, never by the person who asked for it.
 */

import { useState, type ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient } from "@tanstack/react-query";
import type { Transport } from "@connectrpc/connect";

import { AdminActionReason, AdminActionRunStatus } from "@/gen/controlplane/services/admin_actions/v1/admin_actions_pb";
import { mockTransport } from "@/lib/test-utils";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";
import { setRuntimeConfig } from "@/test/runtimeConfig";

import { setReaderPrincipal } from "../../AuditedAccess/readerSession";
import { withSearch } from "../../Console/paths";
import { dataFixtureTransport } from "../../Data/__fixtures__/dataFixtureTransport";
import { createDataFixtureApi, FIXTURE_TABLES, fixtureUserId, type DataFixtureApi } from "../../Data/__fixtures__/fixtureDataApi";
import { DataBrowser } from "../../Data/DataBrowser";
import { encodeFilter, type DataSearch } from "../../Data/dataUrl-model";
import { AdminApprovalsSection } from "../AdminApprovalsSection";
import { BulkActionDialog } from "../BulkActionDialog";
import { mapAction } from "@/services/controlPlane/adminActions/adminActionsApi";
import { adminActionsFake, ENV, fakeAction, VIEWER, type FakeAction, type FakeRun } from "./adminActionsFake";

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => vi.fn(),
}));

beforeEach(() => {
  setReaderPrincipal("fixture-reader", true);
  setRuntimeConfig({ ADMIN_ACTIONS_UI: "true" });
});
afterEach(() => cleanup());

const REFUND_SCHEMA = {
  type: "object",
  properties: {
    order_id: { type: "string", description: "The order to refund." },
    amount_cents: { type: "integer", description: "How much to refund, in cents.", minimum: 1 },
  },
  required: ["order_id", "amount_cents"],
};

/** Refunds an order: its id from the row (hidden), the amount typed. */
const rowRefund = (over: Partial<FakeAction> = {}) =>
  fakeAction("RefundOrder", {
    label: "Refund order",
    subject: "orders",
    fromRow: { order_id: "id" },
    hiddenFields: ["order_id"],
    requestSchemaJson: JSON.stringify(REFUND_SCHEMA),
    ...over,
  });

/** Credits the order's customer: from a column the narrowed grid does not read. */
const creditUser = () =>
  fakeAction("CreditUser", {
    label: "Credit customer",
    subject: "orders",
    fromRow: { user_id: "user_id" },
    hiddenFields: ["user_id"],
    reason: AdminActionReason.OPTIONAL,
    requestSchemaJson: JSON.stringify({ type: "object", properties: { user_id: { type: "string" } }, required: ["user_id"] }),
  });

/** One transport for both services: admin actions to the fake, everything else to the data fixture. */
function bothServices(admin: Transport, data: Transport): Transport {
  const pick = (typeName: string) => (typeName === "controlplane.v1.AdminActionsService" ? admin : data);
  return {
    unary: (method, ...rest) => pick(method.parent.typeName).unary(method, ...rest),
    stream: (method, ...rest) => pick(method.parent.typeName).stream(method, ...rest),
  };
}

function wrapperFor(fake: ReturnType<typeof adminActionsFake>, api: DataFixtureApi) {
  const scope = createTransportScope({
    id: "admin-row-actions",
    transport: bothServices(mockTransport(fake.handlers), dataFixtureTransport(api)),
    queryClient: new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } }),
  });
  return ({ children }: { children: ReactNode }) => <TransportScopeProvider scope={scope}>{children}</TransportScopeProvider>;
}

function renderBrowser(fake: ReturnType<typeof adminActionsFake>, api: DataFixtureApi, initial: DataSearch) {
  function Harness() {
    const [search, setSearch] = useState<DataSearch>(initial);
    return <DataBrowser env={ENV} search={search} onNavigate={(next) => setSearch(next)} href={(next) => withSearch("/data", next as Record<string, unknown>)} />;
  }
  return render(<Harness />, { wrapper: wrapperFor(fake, api) });
}

/** The fixture's prod is audited; these tests are about actions, so its reads are open. */
const openApi = () => createDataFixtureApi({ policy: { [ENV.id]: "open" } });

const ORDERS = FIXTURE_TABLES.find((t) => t.schema === "public" && t.name === "orders")!;
const gridReady = () => waitFor(() => expect(screen.getByTestId("data-grid")).toHaveAttribute("data-state", "ready"));

async function confirm(user: ReturnType<typeof userEvent.setup>, reason?: string) {
  const dialog = await screen.findByTestId("admin-action-confirm-dialog");
  if (reason !== undefined) {
    const box = within(dialog).getByTestId("admin-action-confirm-reason");
    await user.clear(box);
    await user.type(box, reason);
  }
  await user.click(screen.getByTestId("admin-action-confirm-run"));
}

describe("a row's actions", () => {
  it("opens the action prefilled from the row: its hidden field shown as the row's, sent with the typed ones", async () => {
    const user = userEvent.setup();
    const fake = adminActionsFake([rowRefund(), fakeAction("ResendReceipt", { subject: "invoices" })]);
    renderBrowser(fake, openApi(), { db: "shop", table: "public.orders" });
    await gridReady();
    const first = screen.getAllByTestId("data-row")[0]!;
    await user.click(await within(first).findByRole("button", { name: "Admin actions for id 1000" }));
    // Only the actions whose subject is this table.
    expect(screen.getAllByRole("menuitem").map((item) => item.textContent)).toEqual(["Refund order"]);
    await user.click(screen.getByRole("menuitem", { name: "Refund order" }));

    const dialog = await screen.findByTestId("row-action-dialog");
    expect(screen.getByRole("dialog", { name: "Refund order" })).toHaveTextContent("On public.orders · id 1000 in prod");
    expect(within(dialog).getByTestId("admin-action-from-row-order_id")).toHaveTextContent("1000");
    expect(within(dialog).queryByLabelText("Order id *")).toBeNull();
    expect(within(dialog).queryByTestId("admin-action-back")).toBeNull();

    await user.type(within(dialog).getByLabelText("Amount cents *"), "1500");
    await user.click(within(dialog).getByTestId("admin-action-review"));
    await confirm(user, "Customer asked in #4412");
    await waitFor(() => expect(fake.invocations()).toHaveLength(1));
    const sent = fake.invocations()[0]!;
    expect(JSON.parse(sent.requestJson as string)).toEqual({ order_id: "1000", amount_cents: 1500 });
    expect(sent).toMatchObject({ procedure: "/orders.v1.OrderService/RefundOrder", environmentId: ENV.id, via: "console", reason: "Customer asked in #4412" });
    expect(await within(dialog).findByTestId("admin-run-result")).toHaveTextContent("Succeeded");
    // The whole flow (grid, menu, form, confirm, run) ran past the default
    // 15s budget on a loaded release gate.
  }, 30_000);

  it("reads the whole row first when the grid hides the column the action fills from", async () => {
    const user = userEvent.setup();
    const api = openApi();
    const fake = adminActionsFake([creditUser()]);
    renderBrowser(fake, api, { db: "shop", table: "public.orders", cols: ["status"] });
    await gridReady();
    await user.click(await within(screen.getAllByTestId("data-row")[0]!).findByRole("button", { name: "Admin actions for id 1000" }));
    await user.click(screen.getByRole("menuitem", { name: "Credit customer" }));
    const dialog = await screen.findByTestId("row-action-dialog");
    expect(await within(dialog).findByTestId("admin-action-from-row-user_id")).toHaveTextContent(fixtureUserId(0));
    const rowRead = api.calls.filter((call) => call.method === "browseTable").map((call) => call.req as { columns: string[]; filters: unknown[]; limit: number }).at(-1)!;
    expect(rowRead).toMatchObject({ columns: [], filters: [{ column: "id", op: "eq", values: ["1000"] }], limit: 1 });
  });

  it.each(["grid", "row", "reread"])("refuses flagged cut from_row cells on the %s path", async (path) => {
    const user = userEvent.setup();
    const fixture = openApi();
    const api = {
      ...fixture,
      browseTable: async (...args: Parameters<typeof fixture.browseTable>) => {
        const page = await fixture.browseTable(...args);
        const index = page.columns.findIndex((column) => column.name === "user_id");
        return { ...page, truncatedCells: page.rows.map(() => index < 0 ? [] : [index]) };
      },
    };
    const fake = adminActionsFake([creditUser()]);
    renderBrowser(fake, api, { db: "shop", table: "public.orders", ...(path === "row" ? { row: "1000" } : path === "reread" ? { cols: ["status"] } : {}) });
    await user.click((await screen.findAllByRole("button", { name: "Admin actions for id 1000" }))[0]!);
    await user.click(screen.getByRole("menuitem", { name: "Credit customer" }));
    expect(await screen.findByTestId("row-action-incomplete")).toHaveTextContent("user_id");
    expect(screen.queryByTestId("admin-action-review")).toBeNull();
    expect(fake.invocations()).toHaveLength(0);
  });

  it("offers a row page an Actions menu", async () => {
    const user = userEvent.setup();
    renderBrowser(adminActionsFake([rowRefund()]), openApi(), { db: "shop", table: "public.orders", row: "1003" });
    await user.click(await screen.findByRole("button", { name: "Admin actions for id 1003" }));
    await user.click(screen.getByRole("menuitem", { name: "Refund order" }));
    expect(await screen.findByTestId("admin-action-from-row-order_id")).toHaveTextContent("1003");
  });

  it("shows no actions and asks the control plane nothing while ADMIN_ACTIONS_UI is off", async () => {
    setRuntimeConfig({});
    const fake = adminActionsFake([rowRefund()]);
    renderBrowser(fake, openApi(), { db: "shop", table: "public.orders" });
    await gridReady();
    expect(screen.queryByTestId("data-row-actions")).toBeNull();
    expect(fake.calls.filter((c) => c.rpc === "ListAdminActions")).toHaveLength(0);
  });
});

describe("an action over a saved view's rows", () => {
  const paid: DataSearch = { db: "shop", table: "public.orders", f: [encodeFilter({ column: "status", op: "eq", values: ["paid"] })] };

  function renderBulk(fake: ReturnType<typeof adminActionsFake>, actions: FakeAction[], search: DataSearch, api = openApi()) {
    const onClose = vi.fn();
    render(
      <BulkActionDialog
        env={ENV}
        database="shop"
        table={ORDERS}
        search={search}
        actions={actions.map((a) => mapAction(a as never))}
        releaseId="rel-1"
        onClose={onClose}
      />,
      { wrapper: wrapperFor(fake, api) }
    );
    return { onClose, api };
  }

  it.each(["flag", "marker", "legacy"])("skips cut bulk inputs (%s) without invoking them", async (kind) => {
    const fixture = openApi();
    const api = {
      ...fixture,
      browseTable: async (...args: Parameters<typeof fixture.browseTable>) => {
        const page = await fixture.browseTable(...args);
        const index = page.columns.findIndex((column) => column.name === "id");
        return {
          ...page,
          rows: page.rows.map((row) => row.map((cell, i) => i === index && kind !== "flag" ? `${cell}${kind === "marker" ? "…[truncated: 4096 of 5000 bytes shown]" : "…[truncated]"}` : cell)),
          truncatedCells: page.rows.map(() => kind === "flag" ? [index] : []),
        };
      },
    };
    const action = rowRefund({ bulkMaxRows: 1000 });
    const fake = adminActionsFake([action]);
    renderBulk(fake, [action], paid, api);
    expect(await screen.findByTestId("bulk-skipped")).toHaveTextContent("truncated");
    expect(screen.getByTestId("bulk-run-button")).toBeDisabled();
    expect(fake.rpcCalls("InvokeAdminActionBatch")).toHaveLength(0);
  });

  it("refuses a view over the action's cap before anything is sent", async () => {
    const action = rowRefund({ bulkMaxRows: 100, supportsDryRun: true });
    const fake = adminActionsFake([action]);
    // Every order: 230 rows.
    renderBulk(fake, [action], { db: "shop", table: "public.orders" });
    const refused = await screen.findByTestId("bulk-refused");
    expect(refused).toHaveAttribute("data-refusal", "over_cap");
    expect(refused).toHaveTextContent("This view has more than 100 rows, the most Refund order runs on at once in prod. Narrow the view with a filter first.");
    expect(screen.queryByTestId("bulk-run-button")).toBeNull();
    expect(fake.rpcCalls("InvokeAdminActionBatch")).toHaveLength(0);
  });

  it("lists a dangerous action and one without a cap, disabled, saying why", async () => {
    const dangerous = rowRefund({ dangerous: true, bulkMaxRows: 0 });
    const single = fakeAction("VoidOrder", { label: "Void order", subject: "orders", bulkMaxRows: 0 });
    renderBulk(adminActionsFake([dangerous, single]), [dangerous, single], paid);
    expect(screen.getByTestId("bulk-action-option-RefundOrder").querySelector("input")).toBeDisabled();
    expect(screen.getByTestId("bulk-action-cap-RefundOrder")).toHaveTextContent("Refund order is marked dangerous, so it never runs on several rows at once.");
    expect(screen.getByTestId("bulk-action-cap-VoidOrder")).toHaveTextContent("Void order doesn't run on several rows at once in prod");
  });

  it("dry runs the view's requests first, then runs them as one batch and follows each row", async () => {
    const user = userEvent.setup();
    const action = rowRefund({ bulkMaxRows: 100, supportsDryRun: true });
    // The fourth row's real run fails; every dry run succeeds.
    const fake = adminActionsFake([action], { batchOutcome: (index, dryRun) => (!dryRun && index === 3 ? AdminActionRunStatus.FAILED : AdminActionRunStatus.SUCCEEDED) });
    renderBulk(fake, [action], paid);

    expect(await screen.findByTestId("bulk-row-count")).toHaveTextContent("58 rows in this view, of at most 100 at once.");
    expect(screen.getByTestId("bulk-run-button")).toBeDisabled();
    expect(screen.getByTestId("bulk-dry-run-first")).toBeInTheDocument();

    await user.type(screen.getByLabelText("Amount cents *"), "100");
    await user.click(screen.getByTestId("bulk-dry-run"));
    expect(await screen.findByRole("dialog", { name: "Dry run Refund order on 58 rows in prod?" })).toBeInTheDocument();
    await confirm(user, "Refund the paid orders hit by the outage");
    const dry = await waitFor(() => {
      const calls = fake.rpcCalls("InvokeAdminActionBatch");
      expect(calls).toHaveLength(1);
      return calls[0] as { items: { requestJson: string; idempotencyKey: string }[]; dryRun: boolean; reason: string };
    });
    expect(dry.dryRun).toBe(true);
    expect(dry.items).toHaveLength(58);
    expect(JSON.parse(dry.items[0]!.requestJson)).toEqual({ order_id: "1001", amount_cents: 100 });
    expect(await screen.findByTestId("bulk-dry-run-progress")).toHaveTextContent("Dry run finished");

    await waitFor(() => expect(screen.getByTestId("bulk-run-button")).toBeEnabled());
    await user.click(screen.getByTestId("bulk-run-button"));
    // The dry run's reason is offered again.
    await confirm(user);
    const real = await waitFor(() => {
      const calls = fake.rpcCalls("InvokeAdminActionBatch");
      expect(calls).toHaveLength(2);
      return calls[1] as typeof dry;
    });
    expect(real).toMatchObject({ dryRun: false, reason: "Refund the paid orders hit by the outage", via: "console" });
    // A dry run and the real run never share an idempotency key.
    const dryKeys = new Set(dry.items.map((i) => i.idempotencyKey));
    expect(real.items.some((i) => dryKeys.has(i.idempotencyKey))).toBe(false);

    const progress = await screen.findByTestId("bulk-progress");
    await waitFor(() => expect(within(progress).getByTestId("bulk-progress-counts")).toHaveTextContent("58 of 58 ended: 57 succeeded, 1 failed"));
    expect(within(screen.getByTestId("bulk-row-3")).getByTestId("admin-run-status-failed")).toBeInTheDocument();
    expect(within(screen.getByTestId("bulk-row-0")).getByTestId("admin-run-status-succeeded")).toBeInTheDocument();
  });

  it("says a batch that needs approval waits for one approval covering it", async () => {
    const user = userEvent.setup();
    const action = rowRefund({ bulkMaxRows: 100, requiresApproval: true, approvalsRequired: 1 });
    const fake = adminActionsFake([action]);
    renderBulk(fake, [action], paid);
    await user.type(await screen.findByLabelText("Amount cents *"), "100");
    await user.click(screen.getByTestId("bulk-run-button"));
    await confirm(user, "Outage refunds");
    expect(await screen.findByTestId("bulk-waiting-approval")).toHaveTextContent("One approval covers the whole batch (0 of 1 approval)");
    expect(screen.getByTestId("bulk-progress")).toHaveTextContent("Refund order is waiting for approval");
  });
});

describe("approving a waiting run", () => {
  function renderApprovals(runs: FakeRun[]) {
    const fake = adminActionsFake([rowRefund()], { runs });
    render(<AdminApprovalsSection env={ENV} viewer={VIEWER} />, { wrapper: wrapperFor(fake, openApi()) });
    return fake;
  }
  const waiting = (over: Partial<FakeRun> = {}): FakeRun => ({
    id: "11111111-1111-4111-8111-111111111111",
    procedure: "/orders.v1.OrderService/RefundOrder",
    label: "Refund order",
    status: AdminActionRunStatus.PENDING_APPROVAL,
    reason: "Customer asked in #4412",
    actor: "ana@acme.test",
    actorId: "u-ana",
    approval: { required: 2, approvals: 1, expiresAtMs: Date.now() + 3 * 3600_000 },
    ...over,
  });

  it("shows who asked and why, the approvals so far and the expiry, and approves with a reason", async () => {
    const user = userEvent.setup();
    const fake = renderApprovals([waiting()]);
    const card = await screen.findByTestId(`admin-approval-${waiting().id}`);
    expect(card).toHaveTextContent("Asked by ana@acme.test via console");
    expect(within(card).getByTestId("admin-approval-reason")).toHaveTextContent("Customer asked in #4412");
    expect(within(card).getByTestId("admin-approval-progress")).toHaveTextContent("1 of 2 approvals · expires in 3h");
    expect(within(card).getByTestId("admin-approval-decisions")).toHaveTextContent("a0@acme.test approved: ok");

    // Either decision needs a reason.
    expect(within(card).getByTestId("admin-approval-approve")).toBeDisabled();
    expect(within(card).getByTestId("admin-approval-decline")).toBeDisabled();
    await user.type(within(card).getByTestId("admin-approval-reason-input"), "Checked the order");
    await user.click(within(card).getByTestId("admin-approval-approve"));

    await waitFor(() => expect(fake.rpcCalls("DecideAdminActionRun")).toHaveLength(1));
    expect(fake.rpcCalls("DecideAdminActionRun")[0]).toMatchObject({ runId: waiting().id, decision: 1, reason: "Checked the order" });
    expect(await screen.findByTestId("admin-approvals-outcomes")).toHaveTextContent("Approved Refund order, and it ran: succeeded.");
    expect(screen.queryByTestId(`admin-approval-${waiting().id}`)).toBeNull();
  });

  it("declines with a reason", async () => {
    const user = userEvent.setup();
    const fake = renderApprovals([waiting()]);
    const card = await screen.findByTestId(`admin-approval-${waiting().id}`);
    await user.type(within(card).getByTestId("admin-approval-reason-input"), "Already refunded");
    await user.click(within(card).getByTestId("admin-approval-decline"));
    await waitFor(() => expect(fake.rpcCalls("DecideAdminActionRun")[0]).toMatchObject({ decision: 2, reason: "Already refunded" }));
    expect(await screen.findByTestId("admin-approvals-outcomes")).toHaveTextContent("Declined Refund order. It won't run.");
  });

  it("never lets the requester approve their own run: they may only withdraw it", async () => {
    const user = userEvent.setup();
    const fake = renderApprovals([waiting({ actor: VIEWER.email, actorId: VIEWER.id })]);
    const card = await screen.findByTestId(`admin-approval-${waiting().id}`);
    expect(within(card).getByTestId("admin-approval-blocked")).toHaveTextContent("You asked for this run, so someone else has to approve it.");
    expect(within(card).queryByTestId("admin-approval-approve")).toBeNull();
    expect(within(card).queryByTestId("admin-approval-decline")).toBeNull();
    await user.click(within(card).getByTestId("admin-approval-withdraw"));
    await user.click(within(card).getByTestId("admin-approval-withdraw-confirm"));
    await waitFor(() => expect(fake.rpcCalls("CancelAdminActionRun")).toHaveLength(1));
    expect(fake.rpcCalls("DecideAdminActionRun")).toHaveLength(0);
    expect(await screen.findByTestId("admin-approvals-outcomes")).toHaveTextContent("Withdrew Refund order. It won't run.");
  });

  it("lets the requester decide when the environment's rule counts them", async () => {
    renderApprovals([waiting({ actor: VIEWER.email, actorId: VIEWER.id, approval: { required: 1, approvals: 0, requesterCounts: true } })]);
    const card = await screen.findByTestId(`admin-approval-${waiting().id}`);
    expect(within(card).getByTestId("admin-approval-approve")).toBeInTheDocument();
  });

  it("reads multiple pending pages and the complete 1000-row batch before offering a decision", async () => {
    const batch = Array.from({ length: 1000 }, (_, index) => waiting({ id: `batch-run-${index}`, batchId: "large-batch" }));
    // Include a non-pending member: the decision's scope is not just the pending subset.
    batch[999]!.status = AdminActionRunStatus.SUCCEEDED;
    const fake = renderApprovals([...batch, waiting({ id: "older-request" })]);
    const card = await screen.findByTestId("admin-approval-large-batch");
    expect(card).toHaveTextContent("Refund order on 1,000 rows");
    expect(await screen.findByTestId("admin-approval-older-request")).toBeInTheDocument();
    const reads = fake.rpcCalls("ListAdminActionRuns");
    expect(reads.filter((read) => (read as { batchId?: string }).batchId === "large-batch")).toHaveLength(5);
    expect(reads.length).toBe(10);
  });

  it("folds a batch into one card, and leaves when someone else decided it first", async () => {
    const user = userEvent.setup();
    const ids = ["22222222-2222-4222-8222-222222222221", "22222222-2222-4222-8222-222222222222", "22222222-2222-4222-8222-222222222223"];
    const fake = renderApprovals(ids.map((id) => waiting({ id, batchId: "batch-9", approval: { required: 1, approvals: 0 } })));
    const card = await screen.findByTestId("admin-approval-batch-9");
    expect(card).toHaveTextContent("Refund order on 3 rows");
    expect(screen.getAllByRole("article")).toHaveLength(1);
    // Someone else declines it meanwhile.
    for (const run of fake.runs()) run.status = AdminActionRunStatus.DECLINED;
    await user.type(within(card).getByTestId("admin-approval-reason-input"), "ok");
    await user.click(within(card).getByTestId("admin-approval-approve"));
    expect(await screen.findByTestId("admin-approvals-outcomes")).toHaveTextContent("Refund order: It was already decided, withdrawn or expired.");
  });
});
