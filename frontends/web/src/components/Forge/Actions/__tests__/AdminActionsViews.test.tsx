// Copyright (c) 2026 Reliant Labs

/**
 * The Admin actions list, an action's form, confirmation and result, and the
 * runs list against an in-memory AdminActionsService (adminActionsFake.ts) on
 * the wire: the generated hooks, adminActionsApi.ts's requests and mapping,
 * and the server's refusals all run as in production.
 */

import { afterEach, describe, expect, it } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";

import {
  AdminActionConfirm,
  AdminActionReason,
  AdminActionRunStatus,
  AdminActionUnavailableReason,
} from "@/gen/controlplane/services/admin_actions/v1/admin_actions_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";

import type { AdminActionHrefs } from "../AdminActionBits";
import { AdminActionPanel } from "../AdminActionPanel";
import { AdminActionsList } from "../AdminActionsList";
import { AdminRunsList } from "../AdminRunsList";
import { adminActionsFake, ENV, fakeAction, refundOrder } from "./adminActionsFake";

const HREFS: AdminActionHrefs = {
  list: () => "/forge/p/shop/actions",
  runs: () => "/forge/p/shop/actions?view=runs",
  action: (procedure) => `/forge/p/shop/actions/${procedure.slice(1).replace("/", ".")}`,
};

afterEach(() => cleanup());

function mount(fake: ReturnType<typeof adminActionsFake>, ui: React.ReactElement) {
  setTransport(mockTransport(fake.handlers));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return { ...render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>), client };
}

const panel = (procedure: string) => <AdminActionPanel env={ENV} procedure={procedure} hrefs={HREFS} />;
const REFUND = "/orders.v1.OrderService/RefundOrder";

/** Fill the refund form validly. */
async function fillRefund(user: ReturnType<typeof userEvent.setup>) {
  await user.type(await screen.findByLabelText("Order id *"), "ord_42");
  await user.type(screen.getByLabelText("Amount cents *"), "1500");
}

async function confirmWith(user: ReturnType<typeof userEvent.setup>, answers: { reason?: string; typed?: string }) {
  const dialog = await screen.findByTestId("admin-action-confirm-dialog");
  if (answers.reason) await user.type(within(dialog).getByTestId("admin-action-confirm-reason"), answers.reason);
  if (answers.typed) await user.type(within(dialog).getByTestId("admin-action-confirm-typed"), answers.typed);
  await user.click(screen.getByTestId("admin-action-confirm-run"));
}

describe("the list", () => {
  it("groups the release's actions by service, each with its policy and why it can't run", async () => {
    const fake = adminActionsFake([
      refundOrder({ dangerous: true, confirm: AdminActionConfirm.TYPED }),
      fakeAction("ResendReceipt", { requiresApproval: true, approvalsRequired: 2, supportsDryRun: true }),
      fakeAction("LookupUser", { service: "users.v1.UserService", mutating: false, reason: AdminActionReason.OPTIONAL, invocable: false, whyNot: AdminActionUnavailableReason.NO_ROLE, roles: ["billing", "support"] }),
    ]);
    mount(fake, <AdminActionsList env={ENV} hrefs={HREFS} />);
    await screen.findByTestId("admin-actions-list");
    expect(screen.getAllByTestId(/^admin-actions-group-/).map((g) => g.getAttribute("data-testid"))).toEqual([
      "admin-actions-group-orders.v1.OrderService",
      "admin-actions-group-users.v1.UserService",
    ]);
    const refund = screen.getByTestId("admin-action-row-RefundOrder");
    expect(within(refund).getByText("Refund order")).toBeInTheDocument();
    // The help's first sentence only.
    expect(within(refund).getByText("Refunds an order to the card it was paid with.")).toBeInTheDocument();
    expect(within(refund).getByTestId("admin-action-tag-dangerous")).toBeInTheDocument();
    expect(within(refund).getByTestId("admin-action-tag-typed")).toBeInTheDocument();
    expect(within(refund).getByRole("link")).toHaveAttribute("href", expect.stringContaining("/forge/p/shop/actions/orders.v1.OrderService.RefundOrder"));
    const resend = screen.getByTestId("admin-action-row-ResendReceipt");
    expect(within(resend).getByTestId("admin-action-tag-approval")).toHaveTextContent("Needs 2 approvals");
    expect(within(resend).getByTestId("admin-action-tag-dry-run")).toBeInTheDocument();
    const lookup = screen.getByTestId("admin-action-row-LookupUser");
    expect(within(lookup).getByTestId("admin-action-tag-read-only")).toBeInTheDocument();
    expect(within(lookup).getByTestId("admin-action-why-not-LookupUser")).toHaveTextContent("It needs the billing or support role in prod");
    expect(screen.getByTestId("admin-actions-caller-roles")).toHaveTextContent("support");
    expect(fake.calls[0].req).toMatchObject({ environmentId: ENV.id });
  });

  it("says the control plane doesn't serve admin actions when the rpc is Unimplemented", async () => {
    mount(adminActionsFake([], { unimplemented: true }), <AdminActionsList env={ENV} hrefs={HREFS} />);
    expect(await screen.findByTestId("admin-actions-not-served")).toHaveTextContent("This control plane doesn't serve admin actions yet");
  });

  it("says admin actions are off, and where to enable them, when the environment leaves them off", async () => {
    mount(adminActionsFake([refundOrder()], { enabled: false }), <AdminActionsList env={ENV} hrefs={HREFS} />);
    const off = await screen.findByTestId("admin-actions-off");
    expect(off).toHaveTextContent("Admin actions are off for prod");
    expect(off).toHaveTextContent("Bundle.admin_actions");
    expect(off).toHaveTextContent("deploy/kcl/prod/main.k");
  });

  it("says the release declares none, and how to declare one", async () => {
    mount(adminActionsFake([]), <AdminActionsList env={ENV} hrefs={HREFS} />);
    expect(await screen.findByTestId("admin-actions-none")).toHaveTextContent("(forge.v1.method).admin");
  });

  it("says why nothing can run when the environment's keys are not delivered", async () => {
    mount(adminActionsFake([refundOrder()], { unavailable: AdminActionUnavailableReason.KEYS_NOT_DELIVERED }), <AdminActionsList env={ENV} hrefs={HREFS} />);
    expect(await screen.findByTestId("admin-actions-env-unavailable")).toHaveTextContent("signing keys haven't reached the app yet");
  });
});

describe("an action", () => {
  it("draws the form from the request schema: help, required fields, a row's field shown, a hidden one left out", async () => {
    mount(adminActionsFake([refundOrder()]), panel(REFUND));
    expect(await screen.findByTestId("admin-action-help")).toHaveTextContent("The customer is emailed.");
    expect(screen.getByLabelText("Order id *")).toBeInTheDocument();
    expect(screen.getByLabelText("Amount cents *")).toBeInTheDocument();
    expect(screen.getByLabelText("Note")).toBeInTheDocument();
    // Hidden with no row to fill it: its default applies.
    expect(screen.queryByLabelText(/Internal ref/)).toBeNull();
    // Hidden but filled from a row: shown here, saying where a row fills it.
    expect(screen.getByText(/Run from a row in Data, it is that row's id\./)).toBeInTheDocument();
    // An admin form takes values, never expressions.
    expect(screen.queryByRole("button", { name: /Expression/ })).toBeNull();
  });

  it("checks fields before asking to confirm, beside each field", async () => {
    const user = userEvent.setup();
    const fake = adminActionsFake([refundOrder()]);
    mount(fake, panel(REFUND));
    await user.type(await screen.findByLabelText("Order id *"), "42");
    await user.click(screen.getByTestId("admin-action-review"));
    expect(screen.getByTestId("admin-action-field-error-order_id")).toHaveTextContent("Doesn't match the expected format.");
    expect(screen.getByTestId("admin-action-field-error-amount_cents")).toHaveTextContent("Required.");
    expect(screen.queryByTestId("admin-action-confirm-dialog")).toBeNull();
    await user.type(screen.getByLabelText("Amount cents *"), "0");
    expect(screen.getByTestId("admin-action-field-error-amount_cents")).toHaveTextContent("At least 1.");
    expect(fake.invocations()).toHaveLength(0);
  });

  it("rejects fractional integers without changing them, and sends exponent input at its actual value", async () => {
    const user = userEvent.setup();
    const fake = adminActionsFake([refundOrder()]);
    mount(fake, panel(REFUND));
    await user.type(await screen.findByLabelText("Order id *"), "ord_42");
    const amount = screen.getByLabelText("Amount cents *");
    fireEvent.change(amount, { target: { value: "1.5" } });
    await user.click(screen.getByTestId("admin-action-review"));
    expect(amount).toHaveValue(1.5);
    expect(screen.getByTestId("admin-action-field-error-amount_cents")).toHaveTextContent("Enter a whole number.");
    expect(screen.queryByTestId("admin-action-confirm-dialog")).toBeNull();
    expect(fake.invocations()).toHaveLength(0);

    fireEvent.change(amount, { target: { value: "1e3" } });
    expect(amount).toHaveValue(1000);
    await user.click(screen.getByTestId("admin-action-review"));
    await confirmWith(user, { reason: "Customer requested" });
    await screen.findByTestId("admin-run-result");
    expect(JSON.parse(fake.invocations()[0].requestJson as string)).toEqual({ order_id: "ord_42", amount_cents: 1000 });
  });

  it("sends template-looking text inside nested JSON as literal structured values", async () => {
    const user = userEvent.setup();
    const fake = adminActionsFake([refundOrder({
      requestSchemaJson: JSON.stringify({
        type: "object",
        properties: {
          payload: { type: "object", properties: { nested: { type: "object", properties: { note: { type: "string" } } } } },
          entries: { type: "array", items: { type: "object", properties: { note: { type: "string" } } } },
        },
      }),
    })]);
    mount(fake, panel(REFUND));
    fireEvent.change(await screen.findByLabelText("Payload"), { target: { value: '{"nested":{"note":"{{literal}}"}}' } });
    fireEvent.change(screen.getByLabelText("Entries"), { target: { value: '[{"note":"{{literal}}"}]' } });
    await user.click(screen.getByTestId("admin-action-review"));
    await confirmWith(user, { reason: "Literal data" });
    await screen.findByTestId("admin-run-result");
    expect(JSON.parse(fake.invocations()[0].requestJson as string)).toEqual({
      payload: { nested: { note: "{{literal}}" } },
      entries: [{ note: "{{literal}}" }],
    });
  });

  it("runs on a click with a required reason, and sends the release, an idempotency key and the exact body", async () => {
    const user = userEvent.setup();
    const fake = adminActionsFake([refundOrder()], { response: { refund_id: "rf_1", card: { last4: "4242", number: "4242424242424242" }, token: "tok_secret" } });
    mount(fake, panel(REFUND));
    await fillRefund(user);
    await user.click(screen.getByTestId("admin-action-review"));
    const dialog = await screen.findByTestId("admin-action-confirm-dialog");
    expect(within(dialog).queryByTestId("admin-action-confirm-typed")).toBeNull();
    expect(screen.getByTestId("admin-action-confirm-request")).toHaveTextContent('"order_id": "ord_42"');
    // A required reason holds the button.
    expect(screen.getByTestId("admin-action-confirm-run")).toBeDisabled();
    await confirmWith(user, { reason: "Customer asked in #4412" });
    const result = await screen.findByTestId("admin-run-result");
    expect(within(result).getByTestId("admin-run-status-succeeded")).toBeInTheDocument();
    const [sent] = fake.invocations();
    expect(sent).toMatchObject({
      environmentId: ENV.id,
      procedure: REFUND,
      reason: "Customer asked in #4412",
      confirmEnv: "",
      dryRun: false,
      releaseId: "rel-1",
      via: "console",
    });
    expect(JSON.parse(sent.requestJson as string)).toEqual({ order_id: "ord_42", amount_cents: 1500 });
    expect(sent.idempotencyKey).toMatch(/.{8,}/);
    // The response, its redacted fields shown as redacted rather than missing.
    const response = within(result).getByTestId("admin-run-result-response");
    expect(within(response).getByText("rf_1")).toBeInTheDocument();
    expect(within(response).getByText("4242")).toBeInTheDocument();
    expect(response.querySelector('[data-field="token"]')).toHaveTextContent("Redacted");
    expect(response.querySelector('[data-field="card.number"]')).toHaveTextContent("Redacted");
    expect(within(response).queryByText("tok_secret")).toBeNull();
  });

  it("asks for the environment's name typed when the action is dangerous, and styles it as such", async () => {
    const user = userEvent.setup();
    const fake = adminActionsFake([refundOrder({ dangerous: true })]);
    mount(fake, panel(REFUND));
    expect(await screen.findByTestId("admin-action-dangerous")).toBeInTheDocument();
    expect(screen.getByTestId("admin-action-review")).toHaveAttribute("data-variant", "danger");
    await fillRefund(user);
    await user.click(screen.getByTestId("admin-action-review"));
    const dialog = await screen.findByTestId("admin-action-confirm-dialog");
    expect(within(dialog).getByTestId("admin-action-confirm-dangerous")).toBeInTheDocument();
    await user.type(within(dialog).getByTestId("admin-action-confirm-reason"), "Chargeback");
    await user.type(within(dialog).getByTestId("admin-action-confirm-typed"), "pro");
    expect(screen.getByTestId("admin-action-confirm-run")).toBeDisabled();
    await user.type(within(dialog).getByTestId("admin-action-confirm-typed"), "d");
    expect(screen.getByTestId("admin-action-confirm-run")).toBeEnabled();
    expect(screen.getByTestId("admin-action-confirm-run")).toHaveAttribute("data-variant", "danger");
    await user.click(screen.getByTestId("admin-action-confirm-run"));
    await screen.findByTestId("admin-run-result");
    expect(fake.invocations()[0]).toMatchObject({ confirmEnv: "prod" });
  });

  it("runs without a reason when the action makes it optional", async () => {
    const user = userEvent.setup();
    const fake = adminActionsFake([fakeAction("LookupUser", { reason: AdminActionReason.OPTIONAL, mutating: false })]);
    mount(fake, panel("/orders.v1.OrderService/LookupUser"));
    expect(await screen.findByTestId("admin-action-no-fields")).toBeInTheDocument();
    await user.click(screen.getByTestId("admin-action-review"));
    await screen.findByTestId("admin-action-confirm-dialog");
    expect(screen.getByText("Why are you running it? (optional)")).toBeInTheDocument();
    expect(screen.getByTestId("admin-action-confirm-run")).toBeEnabled();
    await user.click(screen.getByTestId("admin-action-confirm-run"));
    await screen.findByTestId("admin-run-result");
    expect(fake.invocations()[0]).toMatchObject({ reason: "", requestJson: "{}" });
  });

  it("offers a dry run when the action supports one, on by default, and sends it", async () => {
    const user = userEvent.setup();
    const fake = adminActionsFake([refundOrder({ supportsDryRun: true, dangerous: true })]);
    mount(fake, panel(REFUND));
    const toggle = await screen.findByRole("switch", { name: "Dry run" });
    expect(toggle).toHaveAttribute("aria-checked", "true");
    expect(screen.getByTestId("admin-action-review")).toHaveTextContent("Review dry run");
    // A dry run changes nothing: not styled as the dangerous run.
    expect(screen.getByTestId("admin-action-review")).toHaveAttribute("data-variant", "primary");
    await fillRefund(user);
    await user.click(screen.getByTestId("admin-action-review"));
    expect(screen.getByTestId("admin-action-confirm-run")).toHaveTextContent("Dry run on prod");
    await confirmWith(user, { reason: "Checking", typed: "prod" });
    await screen.findByTestId("admin-run-result");
    expect(fake.invocations()[0]).toMatchObject({ dryRun: true });

    await user.click(toggle);
    expect(toggle).toHaveAttribute("aria-checked", "false");
    await user.click(screen.getByTestId("admin-action-review"));
    await confirmWith(user, { reason: "For real", typed: "prod" });
    await waitFor(() => expect(fake.invocations()).toHaveLength(2));
    expect(fake.invocations()[1]).toMatchObject({ dryRun: false });
  });

  it("answers a run that needs approval as waiting, and says how many", async () => {
    const user = userEvent.setup();
    mount(adminActionsFake([refundOrder({ requiresApproval: true, approvalsRequired: 2 })]), panel(REFUND));
    await fillRefund(user);
    await user.click(screen.getByTestId("admin-action-review"));
    expect(screen.getByTestId("admin-action-confirm-run")).toHaveTextContent("Request approval");
    await confirmWith(user, { reason: "Refund over the limit" });
    expect(await screen.findByTestId("admin-run-result-pending")).toHaveTextContent("Waiting for approval (0 of 2 approvals)");
    expect(within(screen.getByTestId("admin-run-result")).getByTestId("admin-run-status-pending_approval")).toBeInTheDocument();
    // The action's runs list shows it waiting too.
    expect(await screen.findByTestId("admin-run-approval-run-1")).toHaveTextContent("0 of 2 approvals");
  });

  it("keeps one idempotency key for a retried attempt and takes a new one for the next run", async () => {
    const user = userEvent.setup();
    const fake = adminActionsFake([refundOrder()], { invokeErrors: [new ConnectError("upstream connect error", Code.Unavailable)] });
    mount(fake, panel(REFUND));
    await fillRefund(user);
    await user.click(screen.getByTestId("admin-action-review"));
    await confirmWith(user, { reason: "First try" });
    expect(await screen.findByTestId("admin-action-failure")).toHaveTextContent("The app couldn't be reached");
    await user.click(screen.getByTestId("admin-action-review"));
    await confirmWith(user, { reason: "First try" });
    await screen.findByTestId("admin-run-result");
    await user.click(screen.getByTestId("admin-action-review"));
    await confirmWith(user, { reason: "Second run" });
    await waitFor(() => expect(fake.invocations()).toHaveLength(3));
    const [failed, retried, next] = fake.invocations().map((r) => r.idempotencyKey);
    expect(retried).toBe(failed);
    expect(next).not.toBe(failed);
  });

  it("re-reads the actions when the release changed under the form, and says so", async () => {
    const user = userEvent.setup();
    const fake = adminActionsFake([refundOrder()]);
    mount(fake, panel(REFUND));
    await fillRefund(user);
    fake.release("rel-2");
    await user.click(screen.getByTestId("admin-action-review"));
    await confirmWith(user, { reason: "Refund" });
    expect(await screen.findByTestId("admin-action-failure")).toHaveTextContent("prod is running another release now");
    await waitFor(() => expect(fake.calls.filter((c) => c.rpc === "ListAdminActions").length).toBeGreaterThan(1));
    // A new release is a new form: nothing typed for the old one is sent to it.
    await waitFor(() => expect(screen.getByLabelText("Order id *")).toHaveValue(""));
    expect(screen.getByTestId("admin-action-failure")).toBeInTheDocument();
  });

  it("shows why an action can't run, and holds the form", async () => {
    mount(adminActionsFake([refundOrder({ invocable: false, whyNot: AdminActionUnavailableReason.NO_GRANT })]), panel(REFUND));
    expect(await screen.findByTestId("admin-action-blocked")).toHaveTextContent("You don't hold the admin:invoke grant for prod");
    expect(screen.getByTestId("admin-action-review")).toBeDisabled();
  });

  it("says when the running release has no such action", async () => {
    mount(adminActionsFake([refundOrder()]), panel("/orders.v1.OrderService/Gone"));
    expect(await screen.findByTestId("admin-action-not-found")).toHaveTextContent("has no action /orders.v1.OrderService/Gone");
  });

  it("says the control plane doesn't serve admin actions on an action's page too", async () => {
    mount(adminActionsFake([], { unimplemented: true }), panel(REFUND));
    expect(await screen.findByTestId("admin-actions-not-served")).toBeInTheDocument();
  });
});

describe("runs", () => {
  const runs = [
    { id: "r1", procedure: REFUND, label: "Refund order", status: AdminActionRunStatus.PENDING_APPROVAL, reason: "Over the limit", approval: { required: 2, approvals: 1 } },
    { id: "r2", procedure: REFUND, label: "Refund order", status: AdminActionRunStatus.FAILED, reason: "Chargeback", connectCode: "not_found", errorMessage: "no such order" },
    { id: "r3", procedure: "/orders.v1.OrderService/ResendReceipt", label: "Resend receipt", status: AdminActionRunStatus.SUCCEEDED, reason: "", dryRun: true },
  ];

  it("lists who ran what and why, including runs waiting for approval", async () => {
    mount(adminActionsFake([], { runs }), <AdminRunsList env={ENV} hrefs={HREFS} />);
    await screen.findByTestId("admin-runs-table");
    const pending = screen.getByTestId("admin-run-row-r1");
    expect(within(pending).getByTestId("admin-run-status-pending_approval")).toHaveTextContent("Pending approval");
    expect(within(pending).getByTestId("admin-run-approval-r1")).toHaveTextContent(/^1 of 2 approvals, expires in \d+h$/);
    expect(within(pending).getByText("Over the limit")).toBeInTheDocument();
    expect(within(screen.getByTestId("admin-run-row-r2")).getByText("not_found: no such order")).toBeInTheDocument();
    expect(within(screen.getByTestId("admin-run-row-r3")).getByText("dry run")).toBeInTheDocument();
    expect(within(screen.getByTestId("admin-run-row-r3")).getByText("none given")).toBeInTheDocument();
  });

  it("narrows by status on the server", async () => {
    const user = userEvent.setup();
    const fake = adminActionsFake([], { runs });
    mount(fake, <AdminRunsList env={ENV} hrefs={HREFS} />);
    await screen.findByTestId("admin-runs-table");
    await user.selectOptions(screen.getByTestId("admin-runs-filter"), "pending_approval");
    await waitFor(() => expect(screen.queryByTestId("admin-run-row-r2")).toBeNull());
    expect(screen.getByTestId("admin-run-row-r1")).toBeInTheDocument();
    expect(fake.calls.filter((c) => c.rpc === "ListAdminActionRuns").at(-1)!.req).toMatchObject({ statuses: [AdminActionRunStatus.PENDING_APPROVAL] });
    await user.selectOptions(screen.getByTestId("admin-runs-filter"), "expired");
    expect(await screen.findByTestId("admin-runs-empty")).toHaveTextContent("No expired runs");
  });

  it("follows the cursor for more", async () => {
    const user = userEvent.setup();
    const fake = adminActionsFake([], { runs, pageSize: 2 });
    mount(fake, <AdminRunsList env={ENV} hrefs={HREFS} />);
    await screen.findByTestId("admin-run-row-r2");
    expect(screen.queryByTestId("admin-run-row-r3")).toBeNull();
    await user.click(screen.getByTestId("admin-runs-more"));
    await screen.findByTestId("admin-run-row-r3");
    expect(fake.calls.filter((c) => c.rpc === "ListAdminActionRuns").at(-1)!.req).toMatchObject({ cursor: "2" });
    expect(screen.queryByTestId("admin-runs-more")).toBeNull();
  });

  it("drops saved cursors before requesting a different environment", async () => {
    const user = userEvent.setup();
    const fake = adminActionsFake([], { runs, pageSize: 2 });
    const { rerender, client } = mount(fake, <AdminRunsList env={ENV} hrefs={HREFS} />);
    await screen.findByTestId("admin-run-row-r2");
    await user.click(screen.getByTestId("admin-runs-more"));
    await screen.findByTestId("admin-run-row-r3");
    const staging = { ...ENV, id: "env-staging", name: "staging" };
    rerender(<QueryClientProvider client={client}><AdminRunsList env={staging} hrefs={HREFS} /></QueryClientProvider>);
    await waitFor(() => expect(fake.calls.filter((call) => call.rpc === "ListAdminActionRuns" && call.req.environmentId === staging.id)).toHaveLength(1));
    await screen.findByTestId("admin-run-row-r2");
    expect(screen.queryByTestId("admin-run-row-r3")).toBeNull();
    expect(fake.calls.filter((call) => call.rpc === "ListAdminActionRuns" && call.req.environmentId === staging.id).map((call) => call.req.cursor)).toEqual([""]);
  });

  it("narrows to one action on its page", async () => {
    const fake = adminActionsFake([], { runs });
    mount(fake, <AdminRunsList env={ENV} hrefs={HREFS} procedure={REFUND} />);
    await screen.findByTestId("admin-run-row-r1");
    expect(screen.queryByTestId("admin-run-row-r3")).toBeNull();
    expect(fake.calls.at(-1)!.req).toMatchObject({ procedure: REFUND });
  });

  it("says the control plane doesn't serve admin actions when the runs rpc is Unimplemented", async () => {
    mount(adminActionsFake([], { unimplemented: true }), <AdminRunsList env={ENV} hrefs={HREFS} />);
    expect(await screen.findByTestId("admin-actions-not-served")).toBeInTheDocument();
  });
});

