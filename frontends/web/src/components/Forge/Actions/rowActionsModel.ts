// Copyright (c) 2026 Reliant Labs

/**
 * Admin actions on data-browser rows, free of React: which actions a table's
 * rows offer (the action's `subject`), a row as the object the form is
 * prefilled from (`from_row`), and running one action over a saved view's
 * rows as a batch: whether it may (the bulk cap, never a dangerous action),
 * the requests it sends, and how far the batch has got.
 *
 * Nothing here is authority. InvokeAdminActionBatch refuses a batch over the
 * action's cap or of a dangerous action itself (reason batch_too_large); the
 * console only says so before anyone asks.
 */

import { Code, ConnectError } from "@connectrpc/connect";

import { hasErrorReason } from "@/lib/errorReasons";
import type { AdminActionView, AdminRunStatus, AdminRunView } from "@/services/controlPlane/adminActions/adminActionsApi";
import type { DbCell } from "@/services/controlPlane/observability/appDatabaseApi";

import { cellCut } from "../Data/dataCells-model";
import { adminActionForm, newIdempotencyKey, requestJson } from "./adminActionForm";
import { invokeFailure, type InvokeFailure } from "./adminActionsModel";

// ── Which actions a table offers ────────────────────────────────────────────

/**
 * Whether an action's subject names `table`. The subject is a table name as
 * db/migrations declares it: bare (`orders`, any schema's) or qualified
 * (`billing.invoices`, that schema's only).
 */
export function subjectMatches(subject: string, table: { schema: string; name: string }): boolean {
  if (!subject) return false;
  const at = subject.lastIndexOf(".");
  if (at < 0) return subject === table.name;
  return subject.slice(0, at) === table.schema && subject.slice(at + 1) === table.name;
}

/** The actions whose subject is `table`, in the server's order. */
export function actionsForTable(actions: readonly AdminActionView[], table: { schema: string; name: string }): AdminActionView[] {
  return actions.filter((action) => subjectMatches(action.subject, table));
}

// ── A row ───────────────────────────────────────────────────────────────────

/** Only complete values may prefill an action; cut cells are unavailable, not prefixes. */
export function rowObject(record: ReadonlyMap<string, DbCell>, truncatedColumns: readonly string[] = []): Record<string, unknown> {
  return Object.fromEntries([...record].map(([column, value]) => [column, truncatedColumns.includes(column) || isCutValue(value) ? undefined : value]));
}

function isCutValue(value: unknown): boolean {
  return cellCut(value as DbCell, false).cut !== null || (typeof value === "string" && /(?:…|\.\.\.)\s*\[truncated(?:: \d+ of \d+ bytes shown)?\]$/.test(value));
}

/** The subject-row columns the action prefills from that `row` does not hold (not read, or NULL). */
export function missingRowColumns(action: Pick<AdminActionView, "fromRow">, row: Record<string, unknown>): string[] {
  const columns = [...new Set(Object.values(action.fromRow))];
  return columns.filter((column) => row[column] === undefined || row[column] === null || isCutValue(row[column]));
}

/** What the row gives each prefilled request field, for the operator to see before running: `order_id = 1042`. */
export function prefilledFromRow(action: Pick<AdminActionView, "fromRow">, row: Record<string, unknown>): { field: string; column: string; value: string }[] {
  return Object.entries(action.fromRow)
    .filter(([, column]) => row[column] !== undefined && row[column] !== null)
    .map(([field, column]) => ({ field, column, value: typeof row[column] === "string" ? (row[column] as string) : JSON.stringify(row[column]) }));
}

// ── Bulk over a saved view ──────────────────────────────────────────────────

/** The hard ceiling of a batch, whatever the action or the environment says (InvokeAdminActionBatchRequest.items). */
export const ADMIN_BULK_CEILING = 1000;

/** The most rows one run over a view may carry: the listing's cap (already the smallest of the action's, the environment's and 1000), 0 when it never runs in bulk. */
export function bulkCap(action: Pick<AdminActionView, "bulkMaxRows" | "dangerous">): number {
  if (action.dangerous) return 0;
  return Math.max(0, Math.min(action.bulkMaxRows, ADMIN_BULK_CEILING));
}

export type BulkRefusal = "dangerous" | "not_bulk" | "not_invocable" | "no_rows" | "over_cap";

export type BulkCheck = { ok: true; cap: number } | { ok: false; refusal: BulkRefusal; cap: number; text: string };

/**
 * Whether `action` may run over a view of `rows` rows (`more`: the view holds
 * rows past those, which were not read). `rows` is null before the rows are
 * read: only what the action alone decides is answered then.
 */
export function bulkCheck(action: AdminActionView, rows: number | null, more: boolean, env: string): BulkCheck {
  const cap = bulkCap(action);
  if (action.dangerous) {
    return { ok: false, refusal: "dangerous", cap, text: `${action.label} is marked dangerous, so it never runs on several rows at once. Run it from one row at a time.` };
  }
  if (cap === 0) {
    return { ok: false, refusal: "not_bulk", cap, text: `${action.label} doesn't run on several rows at once in ${env}: its rpc declares no bulk_max_rows, or ${env}'s KCL sets forge.AdminActions bulk_max_rows to 0.` };
  }
  if (!action.invocable) {
    return { ok: false, refusal: "not_invocable", cap, text: `You can't run ${action.label} in ${env}.` };
  }
  if (rows === null) return { ok: true, cap };
  if (rows === 0) return { ok: false, refusal: "no_rows", cap, text: "This view has no rows to run it on." };
  if (rows > cap || more) {
    return {
      ok: false,
      refusal: "over_cap",
      cap,
      text: `This view has more than ${cap.toLocaleString("en-US")} ${cap === 1 ? "row" : "rows"}, the most ${action.label} runs on at once in ${env}. Narrow the view with a filter first.`,
    };
  }
  return { ok: true, cap };
}

export interface BulkItem {
  /** The row's place in the view, 0-based. */
  index: number;
  /** The request message as Connect JSON. */
  requestJson: string;
  /** One per row: a retry of the batch answers the same runs, and the runs map back to their rows by it. */
  idempotencyKey: string;
}

export interface BulkPlan {
  items: BulkItem[];
  /** Rows the action cannot run on: a column it prefills from is NULL (or missing) there. */
  skipped: { index: number; missing: string[] }[];
}

/**
 * One request per row: the row's `from_row` fields, then the values the
 * operator gave once for every row. A row missing a prefilled column is
 * skipped and said so, never sent with the field blank.
 */
export function bulkPlan(action: AdminActionView, rows: readonly Record<string, unknown>[], values: Record<string, unknown>, keyOf: () => string = newIdempotencyKey): BulkPlan {
  const items: BulkItem[] = [];
  const skipped: BulkPlan["skipped"] = [];
  rows.forEach((row, index) => {
    const missing = missingRowColumns(action, row);
    if (missing.length > 0) {
      skipped.push({ index, missing });
      return;
    }
    items.push({ index, requestJson: requestJson(adminActionForm(action, row), values), idempotencyKey: keyOf() });
  });
  return { items, skipped };
}

// ── A batch's progress ──────────────────────────────────────────────────────

/** A run in one of these has ended: nothing more happens to it. */
export const ENDED_STATUSES: ReadonlySet<AdminRunStatus> = new Set(["succeeded", "failed", "declined", "expired", "cancelled", "unreported"]);

export interface BatchProgress {
  total: number;
  ended: number;
  succeeded: number;
  failed: number;
  /** Declined, expired or withdrawn before it ran. */
  stopped: number;
  waitingApproval: number;
  /** Queued or running. */
  inFlight: number;
  /** Every run has ended. */
  done: boolean;
}

/** How far a batch of `total` runs has got, from the runs read so far. */
export function batchProgress(runs: readonly AdminRunView[], total: number): BatchProgress {
  const count = (statuses: readonly AdminRunStatus[]) => runs.filter((run) => statuses.includes(run.status)).length;
  const ended = runs.filter((run) => ENDED_STATUSES.has(run.status)).length;
  return {
    total,
    ended,
    succeeded: count(["succeeded"]),
    failed: count(["failed", "unreported"]),
    stopped: count(["declined", "expired", "cancelled"]),
    waitingApproval: count(["pending_approval"]),
    inFlight: count(["queued", "running"]),
    done: total > 0 && ended >= total,
  };
}

/**
 * Whether a batch of `total` runs will move no further on its own: every run
 * has ended, or what has not waits for an approver. Reading it again before a
 * person acts only repeats the answer.
 */
export function batchSettled(runs: readonly AdminRunView[], total: number): boolean {
  if (runs.length < total) return false;
  return runs.every((run) => ENDED_STATUSES.has(run.status) || run.status === "pending_approval");
}

/** The batch's runs by the idempotency key their item carried: how each maps back to its row. */
export function runsByKey(runs: readonly AdminRunView[]): Map<string, AdminRunView> {
  return new Map(runs.filter((run) => run.idempotencyKey).map((run) => [run.idempotencyKey, run]));
}

/** What a refused InvokeAdminActionBatch means: the bulk refusals, else a single run's. */
export function batchFailure(error: unknown, env: string): InvokeFailure {
  if (hasErrorReason(error, "batch_too_large")) {
    const message = error instanceof ConnectError ? error.rawMessage : "";
    return { title: "The control plane refused a batch this size", detail: message || "Narrow the view and run it again.", refetch: true };
  }
  if (hasErrorReason(error, "cli_delivered")) {
    return { title: `The control plane doesn't reach ${env}'s app`, detail: "Run each with `forge admin call` instead.", refetch: false };
  }
  if (error instanceof ConnectError && error.code === Code.InvalidArgument && /^items\[\d+\]/.test(error.rawMessage)) {
    return { title: "A row's request doesn't fit the action", detail: error.rawMessage, refetch: false };
  }
  return invokeFailure(error, env);
}
