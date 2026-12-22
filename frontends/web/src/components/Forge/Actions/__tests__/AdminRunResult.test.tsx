// Copyright (c) 2026 Reliant Labs

/**
 * An action's result as its page draws it: laid out from the response schema,
 * paged, downloaded, and still readable when the answer doesn't fit. The runs
 * go through the generated client against the in-memory service.
 */

import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";

import { AdminActionReason } from "@/gen/controlplane/services/admin_actions/v1/admin_actions_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";

import { CUSTOMER_ANSWER, CUSTOMER_PAGES, FIND_CUSTOMERS, ISSUE_VOUCHER, LIST_VOUCHERS, LOOK_UP_CUSTOMER, VOUCHERS_ANSWER } from "../__fixtures__/resultActions";
import { AdminActionPanel } from "../AdminActionPanel";
import { fromLocalInputValue } from "../../Data/Backups/restoreModel";
import { adminActionsFake, ENV, fakeAction, reasonHeader, type FakeAction, type FakeOptions } from "./adminActionsFake";

type Fixture = { requestSchema: object; responseSchema: object; service: string; method: string; label: string; mutating: boolean };
const wire = (fixture: Fixture, over: Partial<FakeAction> = {}) => {
  const { requestSchema, responseSchema, ...rest } = fixture;
  return fakeAction(fixture.method, { ...rest, requestSchemaJson: JSON.stringify(requestSchema), responseSchemaJson: JSON.stringify(responseSchema), ...over });
};

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

/** Mount the action's page and run it with a reason, answering its result. */
async function runAction(action: FakeAction, opts: FakeOptions, fill?: (user: ReturnType<typeof userEvent.setup>) => Promise<void>) {
  const user = userEvent.setup();
  const fake = adminActionsFake([action], opts);
  setTransport(mockTransport(fake.handlers));
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const hrefs = { list: () => "/a", runs: () => "/a?view=runs", action: () => "/a/x" };
  render(
    <QueryClientProvider client={client}>
      <AdminActionPanel env={ENV} procedure={action.procedure} hrefs={hrefs} />
    </QueryClientProvider>
  );
  await screen.findByTestId("admin-action-form");
  await fill?.(user);
  await user.click(screen.getByTestId("admin-action-review"));
  const dialog = await screen.findByTestId("admin-action-confirm-dialog");
  if (action.reason !== AdminActionReason.OPTIONAL) await user.type(within(dialog).getByTestId("admin-action-confirm-reason"), "Ticket #5120");
  await user.click(screen.getByTestId("admin-action-confirm-run"));
  return { user, fake, result: await screen.findByTestId("admin-run-result") };
}

const bodyRows = (table: HTMLElement) => within(table).getAllByRole("row").slice(1);
const headers = (table: HTMLElement) => within(table).getAllByRole("columnheader").map((th) => th.textContent?.trim());

/** The text of the CSV the next click downloads, and its file name. */
function catchDownload() {
  const blobs: Blob[] = [];
  const names: string[] = [];
  // jsdom has neither.
  Object.assign(URL, { createObjectURL: (blob: Blob) => (blobs.push(blob), "blob:x"), revokeObjectURL: () => {} });
  vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function (this: HTMLAnchorElement) {
    names.push(this.download);
  });
  return { names, text: () => new Promise<string>((resolve) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result));
    reader.readAsText(blobs[blobs.length - 1]);
  }) };
}

describe("the layout", () => {
  it("draws a list as a sortable table, naming a column every row agrees on instead of showing it", async () => {
    const { user, result } = await runAction(wire(LIST_VOUCHERS), { response: VOUCHERS_ANSWER });
    const list = within(result).getByTestId("admin-result-list-vouchers");
    const table = within(list).getByRole("table", { name: "Vouchers" });
    expect(bodyRows(table)).toHaveLength(8);
    expect(headers(table).slice(0, 4)).toEqual(["ID", "Code", "Kind", "Amount"]);
    expect(within(list).getByTestId("admin-result-constant")).toHaveTextContent("Max redemptions per store 1, Batch ID empty");
    expect(headers(table)).not.toContain("Batch ID");
    await user.click(within(table).getByRole("button", { name: /Redemption count/ }));
    expect(bodyRows(table)[0]).toHaveTextContent("GOODWILL");
    await user.click(within(table).getByRole("button", { name: /Redemption count/ }));
    expect(bodyRows(table)[0]).toHaveTextContent("FREE-MONTH");
  });

  it("shows and hides columns from the picker, the constant ones included", async () => {
    const { user, result } = await runAction(wire(LIST_VOUCHERS), { response: VOUCHERS_ANSWER });
    await user.click(within(result).getByTestId("data-columns"));
    await user.click(screen.getByTestId("data-column-batchId"));
    await user.click(screen.getByTestId("data-column-code"));
    const shown = headers(within(result).getByRole("table"));
    expect(shown).toContain("Batch ID");
    expect(shown).not.toContain("Code");
    expect(within(result).getByTestId("admin-result-constant")).not.toHaveTextContent("Batch ID");
  });

  it("gives each nested message a section and each nested list a table, row by row, with redacted cells said to be", async () => {
    const { result } = await runAction(wire(LOOK_UP_CUSTOMER), { response: CUSTOMER_ANSWER });
    expect(within(result).getByRole("heading", { name: "User" })).toBeInTheDocument();
    expect(result.querySelector('[data-field="user.email"]')).toHaveTextContent("priya@northwind.example");
    expect(bodyRows(within(result).getByRole("table", { name: "Stores" }))).toHaveLength(2);
    const [northwind, sandbox] = within(result).getAllByTestId("admin-result-row");
    expect(within(northwind).getByRole("heading", { level: 2, name: /Stores.*Northwind/ })).toBeInTheDocument();
    expect(northwind.querySelector('[data-field="stores.subscription.budgetCents"]')).toHaveTextContent("500.00");
    expect(northwind.querySelector('[data-field="stores.wallet.balanceCents"]')).toHaveTextContent("$184.50");
    // A message in a message.
    expect(northwind.querySelector('[data-field="stores.limits.override.maxDevices"]')).toHaveTextContent("25");
    const invoices = within(northwind).getByRole("table", { name: "Northwind, Invoices" });
    expect(bodyRows(invoices)).toHaveLength(4);
    expect(within(invoices).getAllByText("Redacted")).toHaveLength(8);
    // What has nothing in it is named, not drawn.
    expect(northwind).toHaveTextContent("Empty: Grants");
    expect(sandbox).toHaveTextContent(/Empty: .*Invoices/);
    expect(result).toHaveTextContent("Empty: Deletion");
    // An optional amount that is not set is not zero.
    expect(sandbox.querySelector('[data-field="stores.subscription.budgetCents"]')).toHaveTextContent("—");
  });

  it("draws rows' sections ten at a time", async () => {
    const stores = Array.from({ length: 23 }, (_, i) => ({ id: `s${i}`, name: `Store ${i}`, wallet: { balanceCents: "100" } }));
    const { user, result } = await runAction(wire(LOOK_UP_CUSTOMER), { response: { stores } });
    expect(within(result).getAllByTestId("admin-result-row")).toHaveLength(10);
    await user.click(within(result).getByRole("button", { name: "Show 10 more of 23 stores in full" }));
    await user.click(within(result).getByRole("button", { name: "Show 3 more of 23 stores in full" }));
    expect(within(result).getAllByTestId("admin-result-row")).toHaveLength(23);
  });

  it("answers an empty list with None, not with nothing", async () => {
    const { result } = await runAction(wire(LIST_VOUCHERS), { response: () => "{}" });
    expect(within(result).getByRole("table", { name: "Vouchers" })).toHaveTextContent("None");
  });

  it("downloads every column of the rows, redacted ones still redacted and formulas disarmed", async () => {
    const answer = structuredClone(CUSTOMER_ANSWER) as { stores: { name: string }[] };
    answer.stores[0].name = "=HYPERLINK(\"http://evil\")";
    const { user, result } = await runAction(wire(LOOK_UP_CUSTOMER), { response: answer as never });
    const download = catchDownload();
    const stores = within(result).getByTestId("admin-result-list-stores");
    await user.click(within(stores).getAllByTestId("admin-result-csv")[0]);
    expect(download.names).toEqual(["LookUpCustomer-stores.csv"]);
    const csv = await download.text();
    expect(csv.split("\r\n")[0].split(",")).toContain("invoices_unavailable");
    expect(csv).toContain("\"'=HYPERLINK(\"\"http://evil\"\")\"");
    const invoices = within(result).getByRole("table", { name: /Invoices/ }).closest("section")!;
    await user.click(within(invoices as HTMLElement).getByTestId("admin-result-csv"));
    expect((await download.text()).split("\r\n")[1]).toMatch(/Redacted.*Redacted/);
  });
});

describe("Load more", () => {
  const search = () => wire(FIND_CUSTOMERS, { hiddenFields: ["page_token"] });
  const pages = (request: Record<string, unknown>) => (request.pageToken === "page-2" ? CUSTOMER_PAGES[1] : CUSTOMER_PAGES[0]);

  it("runs the read again for the next page, under the same reason and request, and says so first", async () => {
    const { user, fake, result } = await runAction(search(), { response: pages }, async (u) => {
      await u.type(await screen.findByLabelText("query"), "p");
    });
    const footer = within(result).getByTestId("admin-result-paging");
    expect(footer).toHaveTextContent("1 page loaded");
    expect(footer).toHaveTextContent("Load more runs Find customers again, recorded with the same reason: “Ticket #5120”.");
    expect(screen.queryByLabelText("page_token")).toBeNull();
    await user.click(within(footer).getByTestId("admin-result-load-more"));
    await waitFor(() => expect(bodyRows(within(screen.getByTestId("admin-run-result")).getByRole("table", { name: "Customers" }))).toHaveLength(37));
    const [first, second] = fake.invocations();
    expect(JSON.parse(first.requestJson as string)).toEqual({ query: "p" });
    expect(JSON.parse(second.requestJson as string)).toEqual({ query: "p", pageToken: "page-2" });
    expect(second).toMatchObject({ reason: "Ticket #5120", releaseId: first.releaseId, procedure: first.procedure });
    expect(second.idempotencyKey).not.toBe(first.idempotencyKey);
    expect(screen.getByTestId("admin-result-paging")).toHaveTextContent("2 pages loaded, the last one included.");
    expect(screen.queryByTestId("admin-result-load-more")).toBeNull();
  });

  it("keeps the rows when the next page is refused, and asks again as the same attempt", async () => {
    const { user, fake, result } = await runAction(search(), { response: pages });
    const refused = new ConnectError("slow down", Code.ResourceExhausted, reasonHeader("rate_limited"));
    const invoke = fake.handlers["AdminActionsService.InvokeAdminAction"] as (req: unknown) => unknown;
    let refusals = 1;
    const keys: string[] = [];
    fake.handlers["AdminActionsService.InvokeAdminAction"] = (req: unknown) => {
      keys.push((req as { idempotencyKey: string }).idempotencyKey);
      if (refusals-- > 0) throw refused;
      return invoke(req);
    };
    setTransport(mockTransport(fake.handlers));
    await user.click(within(result).getByTestId("admin-result-load-more"));
    expect(await screen.findByTestId("admin-result-paging-error")).toHaveTextContent("Too many runs in a short time");
    expect(bodyRows(screen.getByRole("table", { name: "Customers" }))).toHaveLength(25);
    await user.click(screen.getByTestId("admin-result-load-more"));
    await waitFor(() => expect(bodyRows(screen.getByRole("table", { name: "Customers" }))).toHaveLength(37));
    expect(screen.queryByTestId("admin-result-paging-error")).toBeNull();
    expect(keys[1]).toBe(keys[0]);
  });

  it("ends when another release is running, keeping the rows and the list of actions fresh", async () => {
    const { user, fake, result } = await runAction(search(), { response: pages });
    fake.release("rel-2");
    await user.click(within(result).getByTestId("admin-result-load-more"));
    await waitFor(() => expect(screen.getByTestId("admin-result-paging")).toHaveTextContent("another release is running now: run Find customers again to see it"));
    expect(screen.queryByTestId("admin-result-load-more")).toBeNull();
    expect(bodyRows(screen.getByRole("table", { name: "Customers" }))).toHaveLength(25);
    // The next run is built from the release that runs now.
    await user.click(screen.getByTestId("admin-action-review"));
    await user.type(await screen.findByTestId("admin-action-confirm-reason"), "again");
    await user.click(screen.getByTestId("admin-action-confirm-run"));
    await waitFor(() => expect(fake.invocations().at(-1)).toMatchObject({ releaseId: "rel-2", reason: "again" }));
    expect(await screen.findByTestId("admin-result-load-more")).toBeInTheDocument();
  });

  it("is not offered for a mutation, nor for a list that takes no page token", async () => {
    const { result } = await runAction(wire({ ...FIND_CUSTOMERS, mutating: true }), { response: pages });
    expect(within(result).queryByTestId("admin-result-paging")).toBeNull();
    cleanup();
    const other = await runAction(wire(LIST_VOUCHERS), { response: { ...VOUCHERS_ANSWER, nextPageToken: "x" } });
    expect(within(other.result).queryByTestId("admin-result-paging")).toBeNull();
  });
});

describe("an answer that doesn't fit its schema", () => {
  it("is laid out from its values when the release has no response schema", async () => {
    const { result } = await runAction(wire(LIST_VOUCHERS, { responseSchemaJson: "" }), { response: () => JSON.stringify(VOUCHERS_ANSWER) });
    expect(bodyRows(within(result).getByRole("table", { name: "Vouchers" }))).toHaveLength(8);
    expect(result).toHaveTextContent("LAUNCH-50");
  });

  it("shows fields the schema doesn't know, and values of another type", async () => {
    const { result } = await runAction(wire(LOOK_UP_CUSTOMER), { response: () => JSON.stringify({ user: "gone", stores: { not: "a list" }, addedLater: { note: "hi" }, flags: { a: { b: 1 } } }) });
    for (const text of ["gone", "a list", "hi"]) expect(result).toHaveTextContent(text);
    expect(within(result).getByRole("heading", { name: "Added later" })).toBeInTheDocument();
  });

  it("reads lists nested deep as a tree, and nesting past that as text", async () => {
    let deep: unknown = { leaf: "bottom" };
    for (let i = 0; i < 400; i++) deep = i % 2 ? [deep] : { next: deep };
    const { result } = await runAction(wire(LOOK_UP_CUSTOMER), { response: () => JSON.stringify({ stores: [{ id: "s1", rows: [{ id: "r1", cells: [{ id: "c1", deep }] }] }] }) });
    expect(result).toHaveTextContent("c1");
    expect(result).toHaveTextContent("bottom");
  });

  it("shows an answer that is not an object as the app sent it", async () => {
    const { result } = await runAction(wire(LIST_VOUCHERS), { response: () => "<html>proxy error</html>" });
    expect(within(result).getByTestId("admin-run-result-text")).toHaveTextContent("<html>proxy error</html>");
  });
});

describe("a timestamp field", () => {
  const issue = wire(ISSUE_VOUCHER);
  const picked = "2027-03-01T09:30";

  it("is picked in the reader's time zone and sent as an RFC 3339 instant", async () => {
    const { fake } = await runAction(issue, { response: { voucher: { id: "vch_1" } } }, async (user) => {
      await user.type(await screen.findByLabelText("code *"), "SPRING");
      const input = screen.getByLabelText("expires_at");
      expect(input).toHaveAttribute("type", "datetime-local");
      expect(screen.getByText(/In your time zone/)).toBeInTheDocument();
      fireEvent.change(input, { target: { value: picked } });
      expect(input).toHaveValue(picked);
    });
    const instant = new Date(fromLocalInputValue(picked)).toISOString();
    expect(JSON.parse(fake.invocations()[0].requestJson as string)).toEqual({ code: "SPRING", expiresAt: instant });
  });

  it("left empty is unset, and half typed is refused rather than sent as unset", async () => {
    const { fake } = await runAction(issue, { response: { voucher: { id: "vch_1" } } }, async (user) => {
      await user.type(await screen.findByLabelText("code *"), "SPRING");
      const input = screen.getByLabelText("expires_at") as HTMLInputElement;
      // The browser reads a partly typed date as "" and flags badInput.
      const validity = vi.spyOn(input, "validity", "get").mockReturnValue({ badInput: true } as ValidityState);
      fireEvent.blur(input);
      await user.click(screen.getByTestId("admin-action-review"));
      expect(await screen.findByTestId("admin-action-field-error-expiresAt")).toHaveTextContent("Finish the date and time, or clear it.");
      expect(screen.queryByTestId("admin-action-confirm-dialog")).toBeNull();
      validity.mockRestore();
      fireEvent.blur(input);
      expect(screen.queryByTestId("admin-action-field-error-expiresAt")).toBeNull();
    });
    expect(JSON.parse(fake.invocations()[0].requestJson as string)).toEqual({ code: "SPRING" });
  });
});
