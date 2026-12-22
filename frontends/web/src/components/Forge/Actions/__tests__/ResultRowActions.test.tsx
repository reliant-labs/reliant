// Copyright (c) 2026 Reliant Labs

/**
 * Actions on a result's rows: a list forge marks as rows of a subject opens a
 * side panel with the row and that subject's actions, each run through the
 * same form, confirmation and approval as from a data-browser row.
 */

import { afterEach, describe, expect, it } from "vitest";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import { AdminActionReason, AdminActionUnavailableReason } from "@/gen/controlplane/services/admin_actions/v1/admin_actions_pb";
import { setTransport } from "@/lib/connect";
import type { JsonSchema } from "@/lib/jsonSchema";
import { mockTransport } from "@/lib/test-utils";

import { CUSTOMER_ANSWER, CUSTOMER_PAGES, DELETE_DEVICE, FIND_CUSTOMERS, LOOK_UP_CUSTOMER, RESTART_DEVICE } from "../__fixtures__/resultActions";
import { AdminActionPanel } from "../AdminActionPanel";
import { fieldsOf } from "../result/responseShape";
import { itemRow, rowSubjectOf } from "../result/resultRows";
import { adminActionsFake, ENV, fakeAction, type FakeAction, type FakeOptions } from "./adminActionsFake";

type Fixture = { requestSchema: object; responseSchema: object; method: string };
const wire = ({ requestSchema, responseSchema, ...rest }: Fixture, over: Partial<FakeAction> = {}) =>
  fakeAction(rest.method, { ...rest, requestSchemaJson: JSON.stringify(requestSchema), responseSchemaJson: JSON.stringify(responseSchema), ...over });

afterEach(() => cleanup());

const read = (fixture: Fixture = LOOK_UP_CUSTOMER, over: Partial<FakeAction> = {}) => wire(fixture, { reason: AdminActionReason.OPTIONAL, ...over });
const answers = (request: Record<string, unknown>) => ("deviceId" in request ? { device: { id: request.deviceId, status: "DEVICE_STATUS_ACTIVE" } } : CUSTOMER_ANSWER) as Record<string, unknown>;

/** Run `actions[0]`, a read, on its page. */
async function runRead(actions: FakeAction[], opts: FakeOptions = { response: answers }) {
  const user = userEvent.setup();
  const fake = adminActionsFake(actions, opts);
  setTransport(mockTransport(fake.handlers));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  render(
    <QueryClientProvider client={client}>
      <AdminActionPanel env={ENV} procedure={actions[0].procedure} hrefs={{ list: () => "/a", runs: () => "/a?view=runs", action: () => "/a/x" }} />
    </QueryClientProvider>
  );
  await user.click(await screen.findByTestId("admin-action-review"));
  await user.click(await screen.findByTestId("admin-action-confirm-run"));
  await screen.findByTestId("admin-run-result");
  return { user, fake };
}

const devices = () => screen.getByRole("table", { name: "Northwind, Devices" });
const openDevice = async (user: ReturnType<typeof userEvent.setup>, name: string) => {
  await user.click(within(devices()).getByRole("button", { name }));
  return screen.findByTestId("admin-result-row-panel");
};

describe("a result's row", () => {
  it("opens beside the table with its fields and its subject's actions, and turns to another row", async () => {
    const { user } = await runRead([read(), wire(RESTART_DEVICE), wire(DELETE_DEVICE), fakeAction("RefundOrder", { subject: "orders" })]);
    const panel = await openDevice(user, "till-2");
    expect(within(panel).getByRole("heading", { level: 2 })).toHaveTextContent("till-2");
    expect(panel).toHaveTextContent("Northwind › Devices");
    expect(panel).toHaveTextContent("dev_3qv9zt");
    expect(within(panel).getAllByTestId(/^admin-result-row-action-/).map((b) => b.dataset.testid)).toEqual(["admin-result-row-action-RestartDevice", "admin-result-row-action-DeleteDevice"]);
    expect(panel).toHaveTextContent("Restarts the device.");
    expect(panel).toHaveTextContent("The fields below are as Look up customer answered them.");
    expect(panel).toHaveFocus();
    expect(within(devices()).getAllByRole("row").find((r) => r.getAttribute("aria-current") === "true")).toHaveTextContent("till-2");
    await openDevice(user, "kiosk");
    expect(within(screen.getByTestId("admin-result-row-panel")).getByRole("heading", { level: 2 })).toHaveTextContent("kiosk");
    await user.keyboard("{Escape}");
    expect(screen.queryByTestId("admin-result-row-panel")).toBeNull();
    // Back to the row it was last opened from.
    expect(within(devices()).getByRole("button", { name: "kiosk" })).toHaveFocus();
  });

  it("does not open in a list that is no subject's rows", async () => {
    await runRead([read(), wire(RESTART_DEVICE)]);
    for (const name of ["Stores", "Northwind, Invoices", "Northwind, Redemptions"]) {
      const table = screen.getByRole("table", { name });
      for (const row of within(table).getAllByRole("row").slice(1)) expect(within(row).queryByRole("button")).toBeNull();
    }
  });

  it("runs an action prefilled from the row, its hidden field listed and sent, and keeps the result", async () => {
    const { user, fake } = await runRead([read(), wire(RESTART_DEVICE)]);
    const panel = await openDevice(user, "till-2");
    await user.click(within(panel).getByTestId("admin-result-row-action-RestartDevice"));
    const dialog = await screen.findByTestId("row-action-dialog");
    expect(within(dialog).getByTestId("admin-action-from-row-device_id")).toHaveTextContent("dev_3qv9zt");
    expect(within(dialog).queryByLabelText(/device_id/)).toBeNull();
    await user.type(within(dialog).getByLabelText("message"), "Back soon");
    await user.click(within(dialog).getByTestId("admin-action-review"));
    // The mutation asks for its own reason; the read's is not reused.
    expect(await screen.findByTestId("admin-action-confirm-run")).toBeDisabled();
    await user.type(screen.getByTestId("admin-action-confirm-reason"), "Frozen till");
    await user.click(screen.getByTestId("admin-action-confirm-run"));
    expect(await within(dialog).findByTestId("admin-run-status-succeeded")).toBeInTheDocument();
    const sent = fake.invocations().at(-1)!;
    expect(sent).toMatchObject({ procedure: RESTART_DEVICE.procedure, reason: "Frozen till", releaseId: "rel-1" });
    expect(JSON.parse(sent.requestJson as string)).toEqual({ deviceId: "dev_3qv9zt", message: "Back soon" });
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByTestId("row-action-dialog")).toBeNull());
    expect(screen.getByTestId("admin-result-row-panel")).toBeInTheDocument();
    expect(devices()).toBeInTheDocument();
  });

  it("asks for the environment typed and waits for approval when the action does", async () => {
    const { user, fake } = await runRead([read(), wire(DELETE_DEVICE)]);
    await user.click(within(await openDevice(user, "till-1")).getByTestId("admin-result-row-action-DeleteDevice"));
    const dialog = await screen.findByTestId("row-action-dialog");
    expect(within(dialog).getByTestId("admin-action-dangerous")).toBeInTheDocument();
    await user.click(within(dialog).getByTestId("admin-action-review"));
    await user.type(await screen.findByTestId("admin-action-confirm-reason"), "Stolen");
    expect(screen.getByTestId("admin-action-confirm-run")).toBeDisabled();
    await user.type(screen.getByTestId("admin-action-confirm-typed"), ENV.name);
    await user.click(screen.getByTestId("admin-action-confirm-run"));
    expect(await within(dialog).findByTestId("admin-run-result-pending")).toHaveTextContent("Waiting for approval (0 of 1 approval)");
    expect(fake.invocations().at(-1)).toMatchObject({ confirmEnv: ENV.name });
  });

  it("lists an action the viewer can't run with why, and holds its form", async () => {
    const { user } = await runRead([read(), wire(RESTART_DEVICE, { invocable: false, whyNot: AdminActionUnavailableReason.NO_ROLE, roles: ["ops"] })]);
    const choice = within(await openDevice(user, "till-1")).getByTestId("admin-result-row-action-RestartDevice");
    expect(choice).toHaveTextContent("It needs the ops role in prod, which you don't hold.");
    await user.click(choice);
    const dialog = await screen.findByTestId("row-action-dialog");
    expect(within(dialog).getByTestId("admin-action-blocked")).toBeInTheDocument();
    expect(within(dialog).getByTestId("admin-action-review")).toBeDisabled();
  });

  it("refuses an action whose from_row column the item doesn't have, naming it", async () => {
    const { user, fake } = await runRead([read(), wire(RESTART_DEVICE, { fromRow: { device_id: "serial" } })]);
    await user.click(within(await openDevice(user, "till-1")).getByTestId("admin-result-row-action-RestartDevice"));
    expect(await screen.findByTestId("row-action-incomplete")).toHaveTextContent("missing, empty or truncated: serial");
    expect(fake.invocations()).toHaveLength(1);
  });

  it("says when no action has the subject", async () => {
    const { user } = await runRead([read()]);
    expect(within(await openDevice(user, "till-1")).getByTestId("admin-result-row-no-actions")).toHaveTextContent("has the subject devices");
  });

  it("keeps the row, the dialog and what it says when another release is found running", async () => {
    const { user, fake } = await runRead([read(), wire(RESTART_DEVICE)]);
    await user.click(within(await openDevice(user, "till-1")).getByTestId("admin-result-row-action-RestartDevice"));
    fake.release("rel-2");
    const run = async (reason: string) => {
      await user.click(within(screen.getByTestId("row-action-dialog")).getByTestId("admin-action-review"));
      await user.type(await screen.findByTestId("admin-action-confirm-reason"), reason);
      await user.click(screen.getByTestId("admin-action-confirm-run"));
    };
    await run("first");
    expect(await screen.findByTestId("admin-action-failure")).toHaveTextContent("prod is running another release now");
    expect(screen.getByTestId("admin-result-row-panel")).toBeInTheDocument();
    await waitFor(() => expect(fake.rpcCalls("ListAdminActions").length).toBeGreaterThan(1));
    await run("second");
    await waitFor(() => expect(fake.invocations().at(-1)).toMatchObject({ releaseId: "rel-2", reason: "second" }));
  });

  it("stays the same row when more pages load, and closes for a new run", async () => {
    const marked = structuredClone(FIND_CUSTOMERS.responseSchema) as { properties: Record<string, Record<string, unknown>> };
    marked.properties.customers["x-forge-row-subject"] = "customers";
    const pages = (request: Record<string, unknown>) => CUSTOMER_PAGES[request.pageToken ? 1 : 0] as Record<string, unknown>;
    const { user } = await runRead([read({ ...FIND_CUSTOMERS, responseSchema: marked })], { response: pages });
    const table = () => screen.getByRole("table", { name: "Customers" });
    await user.click(within(table()).getAllByRole("button", { name: "Lena Sato" })[0]);
    await user.click(screen.getByTestId("admin-result-load-more"));
    await waitFor(() => expect(within(table()).getAllByRole("row")).toHaveLength(38));
    expect(within(screen.getByTestId("admin-result-row-panel")).getByRole("heading", { level: 2 })).toHaveTextContent("Lena Sato");
    expect(within(table()).getAllByRole("row").filter((r) => r.getAttribute("aria-current") === "true")).toHaveLength(1);
    await user.click(screen.getByTestId("admin-action-review"));
    expect(screen.queryByTestId("admin-result-row-panel")).toBeNull();
  });
});

describe("an item as a subject row", () => {
  const schema = {
    type: "object",
    properties: {
      orderId: { type: "string", title: "order_id" },
      total_cents: { type: "string", format: "int64" },
      paid: { type: "boolean" },
      limit: { type: ["integer", "null"] },
      token: { type: "string", "x-forge-redact": true },
      note: { type: "string" },
    },
  } as unknown as JsonSchema;
  const fields = fieldsOf(schema, schema, []);
  const fromRow = Object.fromEntries(["order_id", "total_cents", "paid", "limit", "token", "note", "gone"].map((c) => [`f_${c}`, c]));

  it("reads columns by field name, and only fills what protojson's defaults settle", () => {
    expect(itemRow({ fromRow }, fields, { orderId: "o1", totalCents: "500", paid: true, limit: 3, token: "leaked", note: "hi" })).toEqual({ order_id: "o1", total_cents: "500", paid: true, limit: 3, note: "hi" });
    // Absent: a figure is 0 and a flag false, but an id, a text and an optional are not there, and "" names nothing.
    const bare = itemRow({ fromRow }, fields, { note: "" });
    expect(bare.total_cents).toBe(0);
    expect(bare.paid).toBe(false);
    for (const column of ["order_id", "limit", "token", "note", "gone"]) expect(bare[column]).toBeUndefined();
  });

  it("is only a list's", () => {
    expect(rowSubjectOf({ kind: "list", schema: { "x-forge-row-subject": "devices" } as JsonSchema })).toBe("devices");
    expect(rowSubjectOf({ kind: "message", schema: { "x-forge-row-subject": "devices" } as JsonSchema })).toBe("");
    expect(rowSubjectOf({ kind: "list", schema: {} })).toBe("");
  });
});
