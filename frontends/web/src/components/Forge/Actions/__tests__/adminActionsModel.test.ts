// Copyright (c) 2026 Reliant Labs

import { describe, expect, it } from "vitest";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import {
  AdminActionConfirm,
  AdminActionReason,
  AdminActionSchema,
  AdminActionUnavailableReason,
} from "@/gen/controlplane/services/admin_actions/v1/admin_actions_pb";
import { listAdminActionRunsRequest, mapAction } from "@/services/controlPlane/adminActions/adminActionsApi";

import { adminActionForm, canConfirm, confirmPolicy, fieldError, formErrors, initialValues, isRedactedPath, redactedPaths, requestJson } from "../adminActionForm";
import { approvalProgress, groupByService, helpSummary, invokeFailure, readErrorKind, whyNotText } from "../adminActionsModel";
import { REFUND_REQUEST, REFUND_RESPONSE, reasonHeader } from "./adminActionsFake";

const wire = (over: Omit<MessageInitShape<typeof AdminActionSchema>, "$typeName"> = {}) =>
  create(AdminActionSchema, { procedure: "/orders.v1.OrderService/RefundOrder", service: "orders.v1.OrderService", method: "RefundOrder", ...over });

const refund = (over: Omit<MessageInitShape<typeof AdminActionSchema>, "$typeName"> = {}) =>
  mapAction(
    wire({
      requestSchemaJson: JSON.stringify(REFUND_REQUEST),
      responseSchemaJson: JSON.stringify(REFUND_RESPONSE),
      fromRow: { order_id: "id" },
      hiddenFields: ["order_id", "internal_ref"],
      ...over,
    })
  );

describe("mapping an action", () => {
  it("never reads an unknown or unset policy as the weaker one", () => {
    const unset = mapAction(wire());
    expect(unset.reason).toBe("required");
    expect(unset.confirm).toBe("click");
    expect(unset.label).toBe("RefundOrder");
    expect(mapAction(wire({ confirm: 7 as AdminActionConfirm })).confirm).toBe("typed");
    expect(mapAction(wire({ reason: AdminActionReason.OPTIONAL })).reason).toBe("optional");
    // Not invocable with no reason given, or one this web does not know: still not invocable.
    expect(mapAction(wire({ invocable: false })).whyNot).toBe("unknown");
    expect(mapAction(wire({ invocable: false, whyNot: 99 as AdminActionUnavailableReason })).whyNot).toBe("unknown");
    expect(mapAction(wire({ invocable: true, whyNot: AdminActionUnavailableReason.NO_ROLE })).whyNot).toBe("none");
  });

  it("leaves a schema that does not parse undefined, and the form says it cannot be drawn", () => {
    const action = mapAction(wire({ requestSchemaJson: "{not json" }));
    expect(action.requestSchema).toBeUndefined();
    expect(adminActionForm(action).unrenderable).toBe(true);
  });
});

describe("the form", () => {
  it("renders, requires and sends connection like any other admin request field", () => {
    const form = adminActionForm(refund({ requestSchemaJson: JSON.stringify({ type: "object", properties: { connection: { type: "string" } }, required: ["connection"] }) }));
    expect(form.fields[0]).toMatchObject({ name: "connection", schema: { widget: "text" } });
    expect(formErrors(form, {})).toEqual({ connection: "Required." });
    expect(formErrors(form, { connection: "primary" })).toEqual({});
    expect(requestJson(form, { connection: "primary" })).toBe('{"connection":"primary"}');
  });

  it.each(["integer", "number"])("validates literal %s input without truncating or accepting nonfinite values", (type) => {
    const form = adminActionForm(refund({ requestSchemaJson: JSON.stringify({ type: "object", properties: { amount: { type } } }) }));
    const field = form.fields[0];
    for (const value of [NaN, Infinity, -Infinity, "1e999", "{{amount}}", "1invalid"]) {
      expect(fieldError(field, value)).toBe("Enter a number.");
    }
    for (const value of [1.5, "1.5", "15e-1"]) {
      expect(fieldError(field, value)).toBe(type === "integer" ? "Enter a whole number." : null);
    }
    expect(fieldError(field, "1e3")).toBeNull();
    expect(JSON.parse(requestJson(form, { amount: "1e3" }))).toEqual({ amount: 1000 });
    if (type === "number") expect(JSON.parse(requestJson(form, { amount: "1.5" }))).toEqual({ amount: 1.5 });
  });

  it.each(["integer", "number"])("uses typed JSON for %s arrays and rejects invalid items", (type) => {
    const form = adminActionForm(refund({ requestSchemaJson: JSON.stringify({ type: "object", properties: { counts: { type: "array", items: { type, minimum: 0 }, default: [1, 2] } } }) }));
    const field = form.fields[0];
    expect(field.valueKind).toBe("json");
    expect(JSON.parse(requestJson(form, initialValues(form)))).toEqual({ counts: [1, 2] });
    expect(fieldError(field, '[1, "2"]')).toBe("Enter a number.");
    expect(fieldError(field, '[null]')).toBe("Enter a number.");
    expect(fieldError(field, '[-1]')).toBe("At least 0.");
    expect(fieldError(field, '[1.5]')).toBe(type === "integer" ? "Enter a whole number." : null);
    expect(fieldError(field, '[1, 2]')).toBeNull();
    expect(requestJson(form, { counts: '[1, 2]' })).toBe('{"counts":[1,2]}');
  });

  it("resolves forge's local definitions for nested request widgets and validation", () => {
    const form = adminActionForm(refund({ requestSchemaJson: JSON.stringify({
      type: "object",
      $defs: { "orders.v1.Line": { type: "object", required: ["sku"], properties: { sku: { type: "string" } } } },
      properties: { line: { $ref: "#/$defs/orders.v1.Line" }, lines: { type: "array", items: { $ref: "#/$defs/orders.v1.Line" } } },
    }) }));
    expect(form.fields.map((field) => field.valueKind)).toEqual(["json", "json"]);
    expect(fieldError(form.fields[0], '"not an object"')).toBe("Enter a JSON object.");
    expect(fieldError(form.fields[0], '{}')).toBe("sku: Required.");
    expect(fieldError(form.fields[1], '[{"sku": 1}]')).toBe("sku: Enter a string.");
    const values = { line: '{"sku":"a"}', lines: '[{"sku":"b"}]' };
    expect(formErrors(form, values)).toEqual({});
    expect(JSON.parse(requestJson(form, values))).toEqual({ line: { sku: "a" }, lines: [{ sku: "b" }] });
  });
  it("shows a row's field without a row, fills and hides it with one, and drops a hidden field no row fills", () => {
    const action = refund();
    const bare = adminActionForm(action);
    expect(bare.fields.map((f) => f.name)).toEqual(["order_id", "amount_cents", "note"]);
    expect(bare.fields[0].fromRow).toBe("id");
    expect(bare.fields.every((f) => f.schema.celCapable === false)).toBe(true);
    const onRow = adminActionForm(action, { id: "ord_7", total: 900 });
    expect(onRow.fields.map((f) => f.name)).toEqual(["amount_cents", "note"]);
    expect(onRow.fixed).toEqual({ order_id: "ord_7" });
    expect(JSON.parse(requestJson(onRow, { amount_cents: 900 }))).toEqual({ order_id: "ord_7", amount_cents: 900 });
  });

  it("matches hidden and from_row names by proto or JSON name", () => {
    const action = refund({ hiddenFields: ["orderId"], fromRow: { orderId: "id" } });
    const onRow = adminActionForm(action, { id: "ord_7" });
    expect(onRow.fields.map((f) => f.name)).not.toContain("order_id");
    expect(onRow.fixed).toEqual({ order_id: "ord_7" });
  });

  it("checks required, pattern, range, enum and JSON values", () => {
    const form = adminActionForm(
      mapAction(
        wire({
          requestSchemaJson: JSON.stringify({
            type: "object",
            properties: {
              code: { type: "string", pattern: "^[A-Z]{3}$", maxLength: 3 },
              count: { type: "integer", minimum: 1, maximum: 10 },
              mode: { type: "string", enum: ["soft", "hard"] },
              meta: { type: "object" },
              name: { type: "string", minLength: 2 },
            },
            required: ["count"],
          }),
        })
      )
    );
    const by = (name: string) => form.fields.find((f) => f.name === name)!;
    expect(fieldError(by("count"), undefined)).toBe("Required.");
    expect(fieldError(by("count"), 0)).toBe("At least 1.");
    expect(fieldError(by("count"), 11)).toBe("At most 10.");
    expect(fieldError(by("count"), 3)).toBeNull();
    expect(fieldError(by("code"), "abc")).toBe("Doesn't match the expected format.");
    expect(fieldError(by("code"), "ABC")).toBeNull();
    expect(fieldError(by("code"), "ABCD")).toBe("At most 3 characters.");
    expect(fieldError(by("mode"), "medium")).toBe("Pick one of the options.");
    expect(fieldError(by("meta"), "{oops")).toBe("Not valid JSON.");
    expect(fieldError(by("meta"), '{"a": 1}')).toBeNull();
    expect(fieldError(by("name"), "x")).toBe("At least 2 characters.");
    // Optional and empty is fine.
    expect(fieldError(by("name"), "")).toBeNull();
    expect(Object.keys(formErrors(form, {}))).toEqual(["count"]);
  });

  it("starts from the schema's defaults and sends only what was set", () => {
    const form = adminActionForm(
      mapAction(wire({ requestSchemaJson: JSON.stringify({ type: "object", properties: { notify: { type: "boolean", default: true }, tags: { type: "array", items: { type: "string" } } } }) }))
    );
    const values = initialValues(form);
    expect(values).toEqual({ notify: true });
    expect(requestJson(form, { ...values, tags: "a, b" })).toBe('{"notify":true,"tags":["a","b"]}');
    expect(requestJson(form, {})).toBe("{}");
  });
});

describe("redaction", () => {
  it("reads redaction from forge's referenced array items and stops recursive references", () => {
    const schema = {
      type: "object",
      $defs: {
        "orders.v1.Line": {
          type: "object",
          properties: {
            costCents: { type: "string", format: "int64", "x-forge-redact": true },
            sku: { type: "string" },
            next: { $ref: "#/$defs/orders.v1.Line" },
          },
        },
      },
      properties: { lines: { type: "array", items: { $ref: "#/$defs/orders.v1.Line" } } },
    };
    expect(redactedPaths(schema)).toEqual(["lines.costCents"]);
    expect(adminActionForm({ requestSchema: schema, hiddenFields: [], fromRow: {} }).fields[0].valueKind).toBe("json");
  });
  it("reads every x-forge-redact path, nested and in arrays", () => {
    expect(redactedPaths(REFUND_RESPONSE as never)).toEqual(["card.number", "token"]);
    expect(
      redactedPaths({ type: "object", properties: { items: { type: "array", items: { type: "object", properties: { secret: { type: "string", "x-forge-redact": true } as never } } } } })
    ).toEqual(["items.secret"]);
    expect(isRedactedPath(["card.number"], ["card", "number"])).toBe(true);
    expect(isRedactedPath(["card_number"], ["cardNumber"])).toBe(true);
    expect(isRedactedPath(["card.number"], ["card"])).toBe(false);
  });
});

describe("confirmation", () => {
  it("forces typing for a dangerous action and asks a reason unless optional", () => {
    expect(confirmPolicy({ confirm: "click", dangerous: true, reason: "required" })).toEqual({ typed: true, reasonRequired: true });
    expect(confirmPolicy({ confirm: "click", dangerous: false, reason: "optional" })).toEqual({ typed: false, reasonRequired: false });
    const typed = { typed: true, reasonRequired: true };
    expect(canConfirm(typed, "prod", "Prod", "why")).toBe(false);
    expect(canConfirm(typed, "prod", " prod ", "why")).toBe(true);
    expect(canConfirm(typed, "prod", "prod", "   ")).toBe(false);
    expect(canConfirm({ typed: false, reasonRequired: false }, "prod", "", "")).toBe(true);
    expect(canConfirm({ typed: false, reasonRequired: true }, "prod", "", "x".repeat(513))).toBe(false);
  });
});

describe("words", () => {
  it("says why an action can't run and where that is changed", () => {
    expect(whyNotText("none", "prod")).toBe("");
    expect(whyNotText("no_grant", "prod")).toContain("admin:invoke");
    expect(whyNotText("no_role", "prod", ["billing"])).toContain("the billing role in prod");
    expect(whyNotText("role_unheld", "prod", ["a", "b", "c"])).toContain("the a, b or c role");
    expect(whyNotText("environment_disabled", "prod")).toContain("Bundle.admin_actions");
    expect(whyNotText("action_disabled", "prod")).toContain("forge.AdminActions actions");
    expect(whyNotText("keys_not_delivered", "prod")).toContain("next deploy");
    expect(whyNotText("no_capability", "prod")).toContain("can't run admin actions");
    expect(whyNotText("unknown", "prod")).toContain("can't be run in prod");
    expect(whyNotText("person_required", "prod")).toContain("forge admin call");
  });

  it("groups by service in the server's order and summarises help", () => {
    const a = mapAction(wire({ service: "b.Svc", procedure: "/b.Svc/X" }));
    const b = mapAction(wire({ service: "a.Svc", procedure: "/a.Svc/Y" }));
    const c = mapAction(wire({ service: "b.Svc", procedure: "/b.Svc/Z" }));
    expect(groupByService([a, b, c]).map((g) => [g.service, g.actions.length])).toEqual([
      ["b.Svc", 2],
      ["a.Svc", 1],
    ]);
    expect(helpSummary("Refunds it.  Then emails.")).toBe("Refunds it.");
    expect(helpSummary("no stop")).toBe("no stop");
    expect(approvalProgress({ required: 1, decisions: [] })).toBe("0 of 1 approval");
    expect(approvalProgress({ required: 2, decisions: [{ decision: "approve" }, { decision: "decline" }] })).toBe("1 of 2 approvals");
  });

  it("reads a failure by its code and reason, never its prose", () => {
    expect(readErrorKind(new ConnectError("x", Code.Unimplemented))).toBe("not-served");
    expect(readErrorKind(new ConnectError("admin actions not configured", Code.Unavailable))).toBe("not-served");
    expect(readErrorKind(new ConnectError("x", Code.Unavailable))).toBe("other");
    expect(readErrorKind(new ConnectError("x", Code.PermissionDenied))).toBe("denied");
    expect(invokeFailure(new ConnectError("x", Code.FailedPrecondition, reasonHeader("release_changed")), "prod")).toMatchObject({ refetch: true, title: "prod is running another release now" });
    expect(invokeFailure(new ConnectError("x", Code.FailedPrecondition, reasonHeader("confirmation_required")), "prod").refetch).toBe(false);
    expect(invokeFailure(new ConnectError("slow down", Code.ResourceExhausted, reasonHeader("rate_limited")), "prod").title).toBe("Too many runs in a short time");
    expect(invokeFailure(new ConnectError("bad field", Code.InvalidArgument), "prod")).toMatchObject({ detail: "bad field", refetch: false });
    expect(invokeFailure(new ConnectError("no", Code.PermissionDenied), "prod").refetch).toBe(true);
    expect(invokeFailure(new ConnectError("no", Code.PermissionDenied, reasonHeader("person_required")), "prod")).toMatchObject({
      title: "Only a person runs this action",
      refetch: false,
    });
  });

  it("asks the server for runs by status, never an unknown one", () => {
    expect(listAdminActionRunsRequest("env-1", { statuses: ["pending_approval", "unknown"] })).toMatchObject({ environmentId: "env-1", statuses: [1], cursor: "", pageSize: 25 });
    expect(listAdminActionRunsRequest("env-1", {}, "50")).not.toHaveProperty("procedure");
  });
});
