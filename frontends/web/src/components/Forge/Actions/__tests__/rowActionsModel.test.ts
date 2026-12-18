// Copyright (c) 2026 Reliant Labs

import { describe, expect, it } from "vitest";

import type { AdminActionView, AdminRunStatus, AdminRunView } from "@/services/controlPlane/adminActions/adminActionsApi";

import { asSchemaValue } from "../adminActionForm";
import { decideBlock, decisionOutcome, isRequester, pendingApprovals, viewerDecision } from "../adminApprovalModel";
import { actionsForTable, batchProgress, batchSettled, bulkCap, bulkCheck, bulkPlan, missingRowColumns, prefilledFromRow, subjectMatches } from "../rowActionsModel";

function action(over: Partial<AdminActionView> = {}): AdminActionView {
  return {
    procedure: "/orders.v1.OrderService/RefundOrder",
    service: "orders.v1.OrderService",
    method: "RefundOrder",
    label: "Refund order",
    help: "",
    roles: ["support"],
    subject: "orders",
    fromRow: { orderId: "id" },
    hiddenFields: ["orderId"],
    confirm: "click",
    reason: "required",
    idempotent: false,
    impersonate: false,
    dangerous: false,
    supportsDryRun: false,
    bulkMaxRows: 100,
    mutating: true,
    requestSchema: { type: "object", properties: { orderId: { type: "string" }, amountCents: { type: "integer" } }, required: ["orderId"] },
    responseSchema: undefined,
    schemaDigest: "d",
    workload: "api",
    requiresApproval: false,
    approvalsRequired: 0,
    invocable: true,
    whyNot: "none",
    ...over,
  };
}

function run(id: string, over: Partial<AdminRunView> = {}): AdminRunView {
  return {
    id,
    environmentId: "env",
    releaseId: "rel",
    workload: "api",
    procedure: "/orders.v1.OrderService/RefundOrder",
    label: "Refund order",
    actor: { kind: "user", id: "u-ana", name: "ana@acme.test" },
    via: "console",
    actAsUserId: "",
    reason: "ticket 1",
    requestSha256: "",
    idempotencyKey: "",
    batchId: "",
    dryRun: false,
    status: "pending_approval",
    connectCode: "",
    errorMessage: "",
    pod: "",
    reportedByCli: false,
    approval: { required: 2, requesterCounts: false, status: "pending", expiresAtMs: Date.now() + 3_600_000, decisions: [] },
    createdAtMs: 0,
    startedAtMs: 0,
    finishedAtMs: 0,
    ...over,
  };
}

describe("which actions a table offers", () => {
  it.each([
    ["orders", "public", "orders", true],
    ["orders", "billing", "orders", true],
    ["billing.invoices", "billing", "invoices", true],
    ["billing.invoices", "public", "invoices", false],
    ["order", "public", "orders", false],
    ["", "public", "orders", false],
  ])("subject %j on %s.%s: %s", (subject, schema, name, want) => {
    expect(subjectMatches(subject, { schema, name })).toBe(want);
  });

  it("keeps the actions whose subject is the table, in order", () => {
    const list = [action(), action({ method: "Other", subject: "users" }), action({ method: "Cancel", subject: "public.orders" })];
    expect(actionsForTable(list, { schema: "public", name: "orders" }).map((a) => a.method)).toEqual(["RefundOrder", "Cancel"]);
  });
});

describe("a row", () => {
  it("names the prefilled columns it lacks, and what it gives", () => {
    expect(missingRowColumns(action(), { status: "paid" })).toEqual(["id"]);
    expect(missingRowColumns(action(), { id: null })).toEqual(["id"]);
    expect(missingRowColumns(action(), { id: 1042 })).toEqual([]);
    expect(prefilledFromRow(action(), { id: 1042 })).toEqual([{ field: "orderId", column: "id", value: "1042" }]);
  });

  it.each([
    [{ type: "string" }, 1042, "1042"],
    [{ type: "integer" }, "42", 42],
    [{ type: "integer" }, "9007199254740993", "9007199254740993"],
    [{ type: "number" }, "1.5", 1.5],
    [{ type: "string" }, "x", "x"],
    [undefined, 7, 7],
  ])("a row value as the field's JSON type: %j %j", (property, value, want) => {
    expect(asSchemaValue(property as never, value)).toEqual(want);
  });
});

describe("bulk", () => {
  it("never runs a dangerous action in bulk, nor one without a cap", () => {
    expect(bulkCap(action({ dangerous: true, bulkMaxRows: 50 }))).toBe(0);
    expect(bulkCheck(action({ dangerous: true }), null, false, "prod")).toMatchObject({ ok: false, refusal: "dangerous" });
    expect(bulkCheck(action({ bulkMaxRows: 0 }), null, false, "prod")).toMatchObject({ ok: false, refusal: "not_bulk" });
    expect(bulkCheck(action({ invocable: false, whyNot: "no_role" }), null, false, "prod")).toMatchObject({ ok: false, refusal: "not_invocable" });
  });

  it("refuses a view over the cap, counting unread rows past it", () => {
    expect(bulkCheck(action(), 100, false, "prod")).toEqual({ ok: true, cap: 100 });
    const over = bulkCheck(action(), 100, true, "prod");
    expect(over).toMatchObject({ ok: false, refusal: "over_cap" });
    expect(over.ok ? "" : over.text).toContain("more than 100 rows");
    expect(bulkCheck(action(), 0, false, "prod")).toMatchObject({ ok: false, refusal: "no_rows" });
    expect(bulkCap(action({ bulkMaxRows: 5000 }))).toBe(1000);
  });

  it("builds one request per row from its column, and skips a row without it", () => {
    let n = 0;
    const plan = bulkPlan(action(), [{ id: 1 }, { id: null }, { id: 3 }], { amountCents: "250" }, () => `k${++n}`);
    expect(plan.items.map((i) => [i.index, JSON.parse(i.requestJson), i.idempotencyKey])).toEqual([
      [0, { orderId: "1", amountCents: 250 }, "k1"],
      [2, { orderId: "3", amountCents: 250 }, "k2"],
    ]);
    expect(plan.skipped).toEqual([{ index: 1, missing: ["id"] }]);
  });

  it("counts a batch's progress and knows when it has settled", () => {
    const statuses: AdminRunStatus[] = ["succeeded", "failed", "queued", "declined"];
    const runs = statuses.map((status, i) => run(`r${i}`, { status }));
    expect(batchProgress(runs, 4)).toMatchObject({ ended: 3, succeeded: 1, failed: 1, stopped: 1, inFlight: 1, done: false });
    expect(batchSettled(runs, 4)).toBe(false);
    expect(batchSettled([run("a"), run("b", { status: "succeeded" })], 2)).toBe(true);
    // Not every run read yet: not settled.
    expect(batchSettled([run("a", { status: "succeeded" })], 2)).toBe(false);
  });
});

describe("approvals", () => {
  const viewer = { id: "u-viewer", email: "viewer@acme.test" };

  it("folds a batch's waiting runs into one request", () => {
    const items = pendingApprovals([run("a", { batchId: "b1" }), run("b", { batchId: "b1" }), run("c"), run("d", { status: "succeeded" })]);
    expect(items.map((i) => [i.key, i.run.id, i.runs])).toEqual([
      ["b1", "a", 2],
      ["c", "c", 1],
    ]);
  });

  it("four eyes: the requester cannot decide their own run unless the rule counts them", () => {
    const mine = run("a", { actor: { kind: "user", id: "u-viewer", name: "viewer@acme.test" } });
    expect(isRequester(mine, viewer)).toBe(true);
    expect(decideBlock(mine, viewer)).toBe("self");
    // Matched by email when the ids are spelled differently.
    expect(decideBlock(run("b", { actor: { kind: "user", id: "cp-7", name: "Viewer@Acme.test" } }), viewer)).toBe("self");
    expect(decideBlock({ ...mine, approval: { ...mine.approval!, requesterCounts: true } }, viewer)).toBeNull();
    expect(decideBlock(run("c"), viewer)).toBeNull();
  });

  it("knows a decision already made, an expired window and a run that no longer waits", () => {
    const decided = run("a", { approval: { ...run("a").approval!, decisions: [{ email: "viewer@acme.test", decision: "approve", reason: "ok", decidedAtMs: 1 }] } });
    expect(viewerDecision(decided, viewer)).toBe("approve");
    expect(decideBlock(decided, viewer)).toBe("decided");
    expect(decideBlock(run("b", { approval: { ...run("b").approval!, expiresAtMs: 1 } }), viewer)).toBe("expired");
    expect(decideBlock(run("c", { status: "succeeded" }), viewer)).toBe("not_pending");
  });

  it("says what a decision came to", () => {
    expect(decisionOutcome("decline", run("a"), 1)).toBe("Declined Refund order. It won't run.");
    expect(decisionOutcome("approve", run("a", { approval: { ...run("a").approval!, decisions: [{ email: "x", decision: "approve", reason: "", decidedAtMs: 0 }] } }), 1)).toBe(
      "Approved Refund order. It runs once more approvers agree (1 of 2 approvals)."
    );
    expect(decisionOutcome("approve", run("a", { status: "succeeded" }), 1)).toBe("Approved Refund order, and it ran: succeeded.");
    expect(decisionOutcome("approve", run("a", { status: "queued" }), 3)).toBe("Approved Refund order on 3 rows. It is running now.");
  });
});
