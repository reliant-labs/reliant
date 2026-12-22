// Copyright (c) 2026 Reliant Labs

import { describe, expect, it } from "vitest";

import type { JsonSchema } from "@/lib/jsonSchema";

import { CUSTOMER_ANSWER, CUSTOMER_PAGES, FIND_CUSTOMERS, LIST_VOUCHERS, LOOK_UP_CUSTOMER, VOUCHERS_ANSWER } from "../__fixtures__/resultActions";
import { compareShown, enumPrefix, fieldsOf, labelOf, resolveNode, rowTitle, show, valueOf, type ResultField } from "../result/responseShape";
import { csvText, resultCsv } from "../result/resultCsv";
import { canLoadMore, mergePages, nextPageRequest, nextPageToken } from "../result/resultPages";

/** The fields of the items of `list` in an action's response. */
function itemFields(action: { responseSchema: Record<string, unknown> }, list: string, rows: readonly unknown[]): ResultField[] {
  const root = action.responseSchema as JsonSchema;
  return fieldsOf(root, resolveNode(root, root.properties?.[list]?.items).schema, rows);
}
const field = (fields: ResultField[], name: string) => fields.find((f) => f.name === name)!;
/** One field named `name` of an inline schema. */
const one = (name: string, schema: Record<string, unknown>) => fieldsOf(undefined, { type: "object", properties: { [name]: schema as JsonSchema } }, [])[0];

describe("a response's fields", () => {
  const rows = CUSTOMER_PAGES[0].customers as unknown[];
  const fields = itemFields(FIND_CUSTOMERS, "customers", rows);

  it("reads kinds through forge's $refs, and labels from proto names", () => {
    expect(Object.fromEntries(fields.map((f) => [f.name, f.kind]))).toMatchObject({
      customer_id: "id",
      email: "text",
      plan_tier: "enum",
      wallet_balance_cents: "money",
      devices_active: "number",
      created_at: "datetime",
    });
    expect(["wallet_balance_cents", "created_at", "customer_id", "hosted_url", "in_force"].map(labelOf)).toEqual(["Wallet balance", "Created", "Customer ID", "Hosted URL", "In force"]);
  });

  it("puts what names a row first and its times last, whatever order the schema's sorted keys give", () => {
    expect(fields.map((f) => f.name)).toEqual([
      "name",
      "email",
      "plan_tier",
      "subscription_status",
      "wallet_balance_cents",
      "devices_active",
      "store_count",
      "default_store_name",
      "matched_by",
      "customer_id",
      "default_store_id",
      "created_at",
      "deleted_at",
    ]);
  });

  it("reads an absent field as protojson means it: the zero, or not set when it is optional", () => {
    const voucher = itemFields(LIST_VOUCHERS, "vouchers", VOUCHERS_ANSWER.vouchers);
    expect(show(field(voucher, "redemption_count"), undefined).text).toBe("0");
    expect(show(field(voucher, "active"), undefined).text).toBe("No");
    expect(show(field(voucher, "max_redemptions"), undefined)).toMatchObject({ text: "—", empty: true });
    expect(show(field(voucher, "expires_at"), undefined)).toMatchObject({ text: "—", empty: true });
  });

  it("shows an enum in words and says nothing for UNSPECIFIED", () => {
    const status = field(fields, "subscription_status");
    expect(enumPrefix(status.schema)).toBe("SUBSCRIPTION_STATUS_");
    expect(show(status, "SUBSCRIPTION_STATUS_PAST_DUE")).toMatchObject({ text: "Past due", title: "SUBSCRIPTION_STATUS_PAST_DUE" });
    expect(show(status, "SUBSCRIPTION_STATUS_UNSPECIFIED").empty).toBe(true);
    // A value newer than the schema, and protojson's number for one it can't name.
    expect(show(status, "SUBSCRIPTION_STATUS_PAUSED").text).toBe("Paused");
    expect(show(status, 9).text).toBe("9");
  });

  it("names a currency only when the message does", () => {
    const total = one("total_cents", { type: "string", format: "int64" });
    expect(show(total, "4900", { row: { currency: "usd" } }).text).toBe("$49.00");
    expect(show(total, "4900", { row: { currency: "eur" } }).text).toBe("€49.00");
    expect(show(total, "4900", { row: {} }).text).toBe("49.00");
    expect(show(total, "4900", { row: { currency: "not a code" } }).text).toBe("49.00");
  });

  it("keeps an int64's digits, and an id's as they are", () => {
    expect(show(one("bytes", { type: "string", format: "int64" }), "9007199254740993").text).toBe("9,007,199,254,740,993");
    expect(show(one("order_id", { type: "string", format: "int64" }), "1234567")).toMatchObject({ text: "1234567", mono: true });
  });

  it("follows a double's union and an optional message's null", () => {
    const rate = one("rate", { oneOf: [{ type: "number", format: "double" }, { type: "string", enum: ["NaN", "Infinity", "-Infinity"] }] });
    expect(rate.kind).toBe("number");
    expect(show(rate, 0.25).text).toBe("0.25");
    expect(show(rate, "NaN").text).toBe("NaN");
    const status = one("status", { oneOf: [{ type: "string", enum: ["A_X", "A_Y"] }, { type: "null" }] });
    expect(status).toMatchObject({ kind: "enum", nullable: true });
  });

  it("lays out what the schema doesn't declare from the values, and shows a value of another type as JSON", () => {
    const schema: JsonSchema = { type: "object", properties: { items: { type: "array", items: { type: "object", properties: {} } }, count: { type: "integer" } } };
    const value = { count: { weird: true }, items: "none", newField: "hello", rows: [{ a: 1 }] };
    const read = fieldsOf(schema, schema, [value]);
    expect(read.map((f) => [f.key, f.kind])).toEqual(expect.arrayContaining([["newField", "text"], ["rows", "list"]]));
    expect(show(read.find((f) => f.key === "count")!, value.count).text).toBe('{"weird":true}');
    expect(show(read.find((f) => f.key === "items")!, value.items).text).toBe("none");
    // No schema at all: everything is read from the answer.
    expect(fieldsOf(undefined, undefined, [value]).map((f) => f.key).sort()).toEqual(["count", "items", "newField", "rows"]);
  });

  it("ends a recursive message and an unknown $ref", () => {
    const root: JsonSchema = { $defs: { Node: { type: "object", properties: { next: { $ref: "#/$defs/Node" } } }, Loop: { $ref: "#/$defs/Loop" } } };
    expect(fieldsOf(root, resolveNode(root, { $ref: "#/$defs/Node" }).schema, [])[0].kind).toBe("message");
    expect(resolveNode(root, { $ref: "#/$defs/Loop" }).schema.type).toBeUndefined();
    expect(resolveNode(root, { $ref: "#/$defs/Gone" }).schema).toEqual({});
  });

  it("marks a redacted field at any depth", () => {
    const stores = CUSTOMER_ANSWER.stores as Record<string, unknown>[];
    const invoices = field(itemFields(LOOK_UP_CUSTOMER, "stores", stores), "invoices");
    const root = LOOK_UP_CUSTOMER.responseSchema as JsonSchema;
    const columns = fieldsOf(root, resolveNode(root, invoices.schema.items).schema, []);
    expect(columns.filter((c) => c.redacted).map((c) => c.name)).toEqual(["hosted_url", "pdf_url"]);
  });

  it("titles a row by its name, else its id, and reads either spelling of a key", () => {
    expect(rowTitle(rows[0], fields)).toBe("Priya Raman");
    expect(rowTitle({ customerId: "usr_1" }, fields)).toBe("usr_1");
    expect(rowTitle({}, fields)).toBe("");
    expect(valueOf({ customer_id: "usr_1" }, { key: "customerId", name: "customer_id" })).toBe("usr_1");
  });

  it("sorts figures as figures and leaves empty cells last either way", () => {
    const n = one("n", { type: ["integer", "null"] });
    const cells = [10, undefined, 9].map((v) => show(n, v));
    expect([...cells].sort((a, b) => compareShown(a, b, "asc")).map((c) => c.text)).toEqual(["9", "10", "—"]);
    expect([...cells].sort((a, b) => compareShown(a, b, "desc")).map((c) => c.text)).toEqual(["10", "9", "—"]);
  });
});

describe("the CSV", () => {
  it("never lets text run as a formula", () => {
    expect(csvText("=HYPERLINK(1)")).toBe("'=HYPERLINK(1)");
    for (const text of ["+1", "-1+cmd", "@SUM(A1)", " =1", "\t=1", "＝1"]) expect(csvText(text)).toBe(`'${text}`);
    expect(csvText('=A,"b"')).toBe('"\'=A,""b"""');
    expect(csvText("\r=1")).toBe('"\'\r=1"');
    for (const text of ["Ana", "a=b", "me@shop.example", ""]) expect(csvText(text)).toBe(text);
  });

  it("writes raw values for every column, keeps a number's minus sign and says a redacted field is one", () => {
    const schema: JsonSchema = {
      type: "object",
      properties: {
        name: { type: "string" },
        balance_cents: { type: "string", format: "int64" },
        limit: { type: ["integer", "null"] },
        active: { type: "boolean" },
        created_at: { type: "string", format: "date-time" },
        secret: { type: "string", "x-forge-redact": true } as JsonSchema,
        lines: { type: "array", items: { type: "object", properties: {} } },
        tags: { type: "array", items: { type: "string" } },
      },
    };
    const rows = [
      { name: "=cmd|' /C calc'!A0", balance_cents: "-1250", active: true, created_at: "2026-12-01T10:00:00Z", secret: "leaked", lines: [{}, {}], tags: ["a", "b"] },
      // A count that is not a number is text, and is treated as text.
      { name: "Zoë, Ltd", balance_cents: "=1+1", limit: 5 },
    ];
    const columns = fieldsOf(schema, schema, rows);
    const [header, ...lines] = resultCsv(columns, rows).split("\r\n");
    expect(header).toBe("name,balance_cents,limit,tags,active,lines,secret,created_at");
    expect(lines).toEqual([
      `'=cmd|' /C calc'!A0,-1250,,"[""a"",""b""]",true,2,Redacted,2026-12-01T10:00:00Z`,
      `"Zoë, Ltd",'=1+1,5,,false,0,Redacted,`,
    ]);
  });
});

describe("paging", () => {
  const action = (over: Record<string, unknown> = {}) => ({ ...FIND_CUSTOMERS, requiresApproval: false, ...over }) as unknown as Parameters<typeof canLoadMore>[0];

  it("pages a read that takes and answers a page token, never a mutation or one that waits for approval", () => {
    expect(canLoadMore(action())).toBe(true);
    expect(canLoadMore(action({ mutating: true }))).toBe(false);
    expect(canLoadMore(action({ requiresApproval: true }))).toBe(false);
    expect(canLoadMore(action({ requestSchema: LIST_VOUCHERS.requestSchema }))).toBe(false);
    expect(canLoadMore(action({ responseSchema: LIST_VOUCHERS.responseSchema }))).toBe(false);
    expect(canLoadMore(action({ responseSchema: undefined }))).toBe(false);
  });

  it("sends the first request with the next token, under the schema's own key", () => {
    expect(JSON.parse(nextPageRequest(action(), '{"query":"ana","pageToken":"page-1"}', "page-2"))).toEqual({ query: "ana", pageToken: "page-2" });
  });

  it("stops at an empty token, and at one it has already followed", () => {
    expect(nextPageToken([{ nextPageToken: "b" }])).toBe("b");
    expect(nextPageToken([{ next_page_token: "b" }])).toBe("b");
    expect(nextPageToken([{ nextPageToken: "b" }, {}])).toBe("");
    expect(nextPageToken([{ nextPageToken: "b" }, { nextPageToken: "c" }, { nextPageToken: "b" }])).toBe("");
    expect(nextPageToken(["text"])).toBe("");
  });

  it("joins every page's rows", () => {
    expect(mergePages([{ total: 3, rows: [1, 2] }, { total: 4, rows: [3] }, {}])).toEqual({ total: 3, rows: [1, 2, 3] });
    // The first page may hold none of the list: protojson leaves an empty one out.
    expect(mergePages([{}, { rows: [3] }])).toEqual({ rows: [3] });
  });
});
