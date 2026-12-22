// Copyright (c) 2026 Reliant Labs

/**
 * An in-memory AdminActionsService on the wire (lib/test-utils mockTransport),
 * so the views' generated reads and the invocation, adminActionsApi.ts's
 * requests and mapping included, run as in production. It keeps the server's
 * rules the views depend on: the release the form was built from must be the
 * running one (release_changed), a typed confirmation must name the
 * environment (confirmation_required), a required reason must be given, an
 * action that needs approval answers PENDING_APPROVAL, and the response's
 * redacted fields arrive cleared.
 *
 * Batches, approvals and withdrawals keep the rules the data browser's bulk
 * flow and the approval card depend on: a batch over the action's cap, of a
 * dangerous action or of one not batch-runnable is batch_too_large; a batch
 * shares one approval; a queued run has ended by the next read (the
 * background executor, done at once); the requester may not decide their own
 * run unless the rule counts them (approval_not_allowed); a run that no
 * longer waits is run_not_pending; only its requester withdraws it.
 */

import { Code, ConnectError } from "@connectrpc/connect";

import {
  AdminActionConfirm,
  AdminActionReason,
  AdminActionRunStatus,
  AdminActionUnavailableReason,
} from "@/gen/controlplane/services/admin_actions/v1/admin_actions_pb";
import type { MockHandlers } from "@/lib/test-utils";

const ts = (ms: number) => ({ seconds: BigInt(Math.floor(ms / 1000)), nanos: 0 });
export const reasonHeader = (r: string) => new Headers({ "x-forge-error-reason": r });

export const ENV = { id: "env-prod", name: "prod" };

export interface FakeAction {
  procedure: string;
  service: string;
  method: string;
  label: string;
  help: string;
  roles: string[];
  subject: string;
  fromRow: Record<string, string>;
  hiddenFields: string[];
  confirm: AdminActionConfirm;
  reason: AdminActionReason;
  idempotent: boolean;
  dangerous: boolean;
  supportsDryRun: boolean;
  bulkMaxRows: number;
  mutating: boolean;
  requestSchemaJson: string;
  responseSchemaJson: string;
  schemaDigest: string;
  workload: string;
  requiresApproval: boolean;
  approvalsRequired: number;
  invocable: boolean;
  whyNot: AdminActionUnavailableReason;
}

export const REFUND_REQUEST = {
  type: "object",
  properties: {
    order_id: { type: "string", description: "The order to refund.", pattern: "^ord_[a-z0-9]+$" },
    amount_cents: { type: "integer", description: "How much to refund, in cents.", minimum: 1 },
    note: { type: "string", description: "Shown to the customer." },
    internal_ref: { type: "string" },
  },
  required: ["order_id", "amount_cents"],
};

export const REFUND_RESPONSE = {
  type: "object",
  properties: {
    refund_id: { type: "string" },
    card: { type: "object", properties: { last4: { type: "string" }, number: { type: "string", "x-forge-redact": true } } },
    token: { type: "string", "x-forge-redact": true },
  },
};

export function fakeAction(method: string, over: Partial<FakeAction> = {}): FakeAction {
  const service = over.service ?? "orders.v1.OrderService";
  return {
    procedure: `/${service}/${method}`,
    service,
    method,
    label: method.replace(/([a-z])([A-Z])/g, "$1 $2"),
    help: `${method} does a thing. More detail follows.`,
    roles: ["support"],
    subject: "",
    fromRow: {},
    hiddenFields: [],
    confirm: AdminActionConfirm.CLICK,
    reason: AdminActionReason.REQUIRED,
    idempotent: false,
    dangerous: false,
    supportsDryRun: false,
    bulkMaxRows: 0,
    mutating: true,
    requestSchemaJson: JSON.stringify({ type: "object", properties: {} }),
    responseSchemaJson: JSON.stringify({ type: "object", properties: {} }),
    schemaDigest: "sha256:1",
    workload: "api",
    requiresApproval: false,
    approvalsRequired: 0,
    invocable: true,
    whyNot: AdminActionUnavailableReason.UNSPECIFIED,
    ...over,
  };
}

export const refundOrder = (over: Partial<FakeAction> = {}) =>
  fakeAction("RefundOrder", {
    label: "Refund order",
    help: "Refunds an order to the card it was paid with. The customer is emailed.",
    subject: "orders",
    fromRow: { order_id: "id" },
    hiddenFields: ["order_id", "internal_ref"],
    requestSchemaJson: JSON.stringify(REFUND_REQUEST),
    responseSchemaJson: JSON.stringify(REFUND_RESPONSE),
    ...over,
  });

export interface FakeRun {
  id: string;
  procedure: string;
  label: string;
  status: AdminActionRunStatus;
  reason: string;
  dryRun?: boolean;
  /** The requester's email (AdminActionActor.name). */
  actor?: string;
  /** The requester's id (AdminActionActor.id). */
  actorId?: string;
  batchId?: string;
  idempotencyKey?: string;
  /** `approvals` approve decisions by a0@…, a1@…; `decisions` are more, by name. */
  approval?: {
    required: number;
    approvals: number;
    expiresAtMs?: number;
    requesterCounts?: boolean;
    decisions?: { userId: string; email: string; decision: "approve" | "decline"; reason: string }[];
  };
  connectCode?: string;
  errorMessage?: string;
  createdAtMs?: number;
}

export interface FakeOptions {
  enabled?: boolean;
  releaseId?: string;
  unavailable?: AdminActionUnavailableReason;
  callerRoles?: string[];
  /** Every rpc answers Unimplemented: a control plane without the handlers. */
  unimplemented?: boolean;
  runs?: FakeRun[];
  pageSize?: number;
  /** What a successful invocation's app answered, before redaction; a function answers by the request message. */
  response?: Record<string, unknown> | ((request: Record<string, unknown>) => Record<string, unknown> | string);
  /** The next invocations fail with these, in order, before any succeeds. */
  invokeErrors?: ConnectError[];
  /** Who is calling (deciding, withdrawing, invoking). Default: viewer@acme.test, id u-viewer. */
  caller?: { id: string; email: string };
  /** How a queued batch run ends, by its place in the batch. Default: succeeded. */
  batchOutcome?: (index: number, dryRun: boolean) => AdminActionRunStatus;
}

export const VIEWER = { id: "u-viewer", email: "viewer@acme.test" };

function wireRun(r: FakeRun) {
  return {
    id: r.id,
    environmentId: ENV.id,
    releaseId: "rel-1",
    workload: "api",
    procedure: r.procedure,
    label: r.label,
    actor: { kind: "user", id: r.actorId ?? "u1", name: r.actor ?? "ana@acme.test" },
    via: "console",
    reason: r.reason,
    batchId: r.batchId ?? "",
    idempotencyKey: r.idempotencyKey ?? "",
    dryRun: r.dryRun ?? false,
    status: r.status,
    connectCode: r.connectCode ?? "",
    errorMessage: r.errorMessage ?? "",
    approval: r.approval
      ? {
          id: `appr-${r.id}`,
          required: r.approval.required,
          requesterCounts: r.approval.requesterCounts ?? false,
          status: "pending",
          expiresAt: ts(r.approval.expiresAtMs ?? Date.now() + 3 * 3600_000),
          decisions: [
            ...Array.from({ length: r.approval.approvals }, (_, i) => ({ userId: `a${i}`, email: `a${i}@acme.test`, decision: 1, reason: "ok", decidedAt: ts(Date.now()) })),
            ...(r.approval.decisions ?? []).map((d) => ({ ...d, decision: d.decision === "approve" ? 1 : 2, decidedAt: ts(Date.now()) })),
          ],
        }
      : undefined,
    createdAt: ts(r.createdAtMs ?? Date.now() - 5 * 60_000),
  };
}

/** Clear every `x-forge-redact` path, as the app and the control plane do. */
function redact(value: Record<string, unknown>, schema: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  const props = (schema.properties ?? {}) as Record<string, Record<string, unknown>>;
  for (const [key, v] of Object.entries(value)) {
    const prop = props[key];
    if (prop?.["x-forge-redact"] === true) continue;
    out[key] = prop && v && typeof v === "object" && !Array.isArray(v) ? redact(v as Record<string, unknown>, prop) : v;
  }
  return out;
}

export function adminActionsFake(initial: FakeAction[], opts: FakeOptions = {}) {
  const actions = [...initial];
  const runs = [...(opts.runs ?? [])];
  const invokeErrors = [...(opts.invokeErrors ?? [])];
  const calls: { rpc: string; req: Record<string, unknown> }[] = [];
  const state = { releaseId: opts.releaseId ?? "rel-1", seq: 0 };
  const unimplemented = () => {
    throw new ConnectError("not implemented", Code.Unimplemented);
  };
  const caller = opts.caller ?? VIEWER;
  const pendingOnly = (run: FakeRun | undefined) => {
    if (!run) throw new ConnectError("run", Code.NotFound);
    if (run.status !== AdminActionRunStatus.PENDING_APPROVAL) throw new ConnectError("the run does not wait for approval", Code.FailedPrecondition, reasonHeader("run_not_pending"));
    return run;
  };
  /** The runs one approval covers: the batch's, or the run alone. */
  const covered = (run: FakeRun) => (run.batchId ? runs.filter((other) => other.batchId === run.batchId) : [run]);
  /** The background executor, done at once: every queued run ends by the next read. */
  const executeQueued = () => {
    for (const run of runs) {
      if (run.status !== AdminActionRunStatus.QUEUED) continue;
      const index = run.batchId ? runs.filter((other) => other.batchId === run.batchId).reverse().indexOf(run) : 0;
      run.status = opts.batchOutcome?.(index, !!run.dryRun) ?? AdminActionRunStatus.SUCCEEDED;
    }
  };

  const handlers: MockHandlers = {
    "AdminActionsService.ListAdminActions": (req: unknown) => {
      calls.push({ rpc: "ListAdminActions", req: req as Record<string, unknown> });
      if (opts.unimplemented) unimplemented();
      const enabled = opts.enabled ?? true;
      return {
        enabled,
        releaseId: state.releaseId,
        actions: enabled ? actions : [],
        callerRoles: opts.callerRoles ?? ["support"],
        unavailableReason: opts.unavailable ?? AdminActionUnavailableReason.UNSPECIFIED,
      };
    },
    "AdminActionsService.ListAdminActionRuns": (req: unknown) => {
      const r = req as { procedure?: string; batchId?: string; statuses: AdminActionRunStatus[]; cursor: string; pageSize: number };
      calls.push({ rpc: "ListAdminActionRuns", req: r as unknown as Record<string, unknown> });
      if (opts.unimplemented) unimplemented();
      executeQueued();
      const matching = runs.filter(
        (run) => (!r.procedure || run.procedure === r.procedure) && (!r.batchId || run.batchId === r.batchId) && (r.statuses.length === 0 || r.statuses.includes(run.status))
      );
      const size = opts.pageSize ?? r.pageSize ?? 50;
      const start = r.cursor ? Number(r.cursor) : 0;
      const page = matching.slice(start, start + size);
      const next = start + size < matching.length ? String(start + size) : "";
      return { runs: page.map(wireRun), nextCursor: next };
    },
    "AdminActionsService.InvokeAdminAction": (req: unknown) => {
      const r = req as {
        environmentId: string;
        procedure: string;
        requestJson: string;
        reason: string;
        idempotencyKey: string;
        confirmEnv: string;
        dryRun: boolean;
        releaseId: string;
        via: string;
      };
      calls.push({ rpc: "InvokeAdminAction", req: r as unknown as Record<string, unknown> });
      if (opts.unimplemented) unimplemented();
      const next = invokeErrors.shift();
      if (next) throw next;
      const action = actions.find((a) => a.procedure === r.procedure);
      if (!action || r.releaseId !== state.releaseId) throw new ConnectError("the release changed", Code.FailedPrecondition, reasonHeader("release_changed"));
      const typed = action.confirm === AdminActionConfirm.TYPED || action.dangerous;
      if (typed && r.confirmEnv !== ENV.name) throw new ConnectError("type the environment", Code.FailedPrecondition, reasonHeader("confirmation_required"));
      if (action.reason !== AdminActionReason.OPTIONAL && !r.reason) throw new ConnectError("a reason is required", Code.FailedPrecondition, reasonHeader("confirmation_required"));
      const id = `run-${++state.seq}`;
      const pending = action.requiresApproval && !r.dryRun;
      const run: FakeRun = {
        id,
        procedure: action.procedure,
        label: action.label,
        status: pending ? AdminActionRunStatus.PENDING_APPROVAL : AdminActionRunStatus.SUCCEEDED,
        reason: r.reason,
        dryRun: r.dryRun,
        approval: pending ? { required: action.approvalsRequired, approvals: 0 } : undefined,
        createdAtMs: Date.now(),
      };
      runs.unshift(run);
      const answer = typeof opts.response === "function" ? opts.response(JSON.parse(r.requestJson) as Record<string, unknown>) : opts.response;
      // A string is the response JSON itself, whatever it holds.
      const response = pending || !answer ? "" : typeof answer === "string" ? answer : JSON.stringify(redact(answer, JSON.parse(action.responseSchemaJson || "{}") as Record<string, unknown>));
      return { run: wireRun(run), responseJson: response };
    },
  };

  handlers["AdminActionsService.InvokeAdminActionBatch"] = (req: unknown) => {
    const r = req as {
      environmentId: string;
      procedure: string;
      items: { requestJson: string; idempotencyKey: string }[];
      reason: string;
      confirmEnv: string;
      dryRun: boolean;
      releaseId: string;
      via: string;
    };
    calls.push({ rpc: "InvokeAdminActionBatch", req: r as unknown as Record<string, unknown> });
    if (opts.unimplemented) unimplemented();
    const action = actions.find((a) => a.procedure === r.procedure);
    if (!action || r.releaseId !== state.releaseId) throw new ConnectError("the release changed", Code.FailedPrecondition, reasonHeader("release_changed"));
    if (action.dangerous) throw new ConnectError("a dangerous action is never run in a batch", Code.InvalidArgument, reasonHeader("batch_too_large"));
    if (action.bulkMaxRows === 0) throw new ConnectError("this action is not batch-runnable in this environment", Code.InvalidArgument, reasonHeader("batch_too_large"));
    if (r.items.length > action.bulkMaxRows) throw new ConnectError(`a batch of this action carries at most ${action.bulkMaxRows} requests`, Code.InvalidArgument, reasonHeader("batch_too_large"));
    if (action.reason !== AdminActionReason.OPTIONAL && !r.reason) throw new ConnectError("a reason is required", Code.FailedPrecondition, reasonHeader("confirmation_required"));
    const batchId = `batch-${++state.seq}`;
    const pending = action.requiresApproval && !r.dryRun;
    const created = r.items.map((item): FakeRun => ({
      id: `run-${++state.seq}`,
      procedure: action.procedure,
      label: action.label,
      status: pending ? AdminActionRunStatus.PENDING_APPROVAL : AdminActionRunStatus.QUEUED,
      reason: r.reason,
      dryRun: r.dryRun,
      actor: caller.email,
      actorId: caller.id,
      batchId,
      idempotencyKey: item.idempotencyKey,
      approval: pending ? { required: action.approvalsRequired, approvals: 0 } : undefined,
      createdAtMs: Date.now(),
    }));
    runs.unshift(...[...created].reverse());
    return { batchId, runs: created.map(wireRun) };
  };

  handlers["AdminActionsService.DecideAdminActionRun"] = (req: unknown) => {
    const r = req as { runId: string; decision: number; reason: string };
    calls.push({ rpc: "DecideAdminActionRun", req: r as unknown as Record<string, unknown> });
    if (opts.unimplemented) unimplemented();
    const run = pendingOnly(runs.find((candidate) => candidate.id === r.runId));
    const approval = run.approval ?? { required: 1, approvals: 0 };
    if (!approval.requesterCounts && run.actorId === caller.id) {
      throw new ConnectError("the requester may not decide their own request", Code.PermissionDenied, reasonHeader("approval_not_allowed"));
    }
    const decision = r.decision === 1 ? ("approve" as const) : ("decline" as const);
    for (const one of covered(run)) {
      const a = (one.approval ??= { required: 1, approvals: 0 });
      a.decisions = [...(a.decisions ?? []), { userId: caller.id, email: caller.email, decision, reason: r.reason }];
      if (decision === "decline") one.status = AdminActionRunStatus.DECLINED;
      else if (a.approvals + a.decisions.filter((d) => d.decision === "approve").length >= a.required) {
        one.status = one.batchId ? AdminActionRunStatus.QUEUED : AdminActionRunStatus.SUCCEEDED;
      }
    }
    return { run: wireRun(run), responseJson: "" };
  };

  handlers["AdminActionsService.GetAdminActionRun"] = (req: unknown) => {
    const r = req as { runId: string };
    calls.push({ rpc: "GetAdminActionRun", req: r as unknown as Record<string, unknown> });
    if (opts.unimplemented) unimplemented();
    const run = runs.find((candidate) => candidate.id === r.runId);
    if (!run) throw new ConnectError("run", Code.NotFound);
    return { run: wireRun(run) };
  };

  handlers["AdminActionsService.CancelAdminActionRun"] = (req: unknown) => {
    const r = req as { runId: string; reason: string };
    calls.push({ rpc: "CancelAdminActionRun", req: r as unknown as Record<string, unknown> });
    if (opts.unimplemented) unimplemented();
    const run = pendingOnly(runs.find((candidate) => candidate.id === r.runId));
    if (run.actorId !== caller.id) throw new ConnectError("only the run's operator withdraws it", Code.PermissionDenied, reasonHeader("not_run_actor"));
    for (const one of covered(run)) one.status = AdminActionRunStatus.CANCELLED;
    return { run: wireRun(run) };
  };

  return {
    handlers,
    calls,
    /** The runs as the fake holds them now, newest first. */
    runs: () => runs,
    rpcCalls: (rpc: string) => calls.filter((c) => c.rpc === rpc).map((c) => c.req),
    invocations: () => calls.filter((c) => c.rpc === "InvokeAdminAction").map((c) => c.req),
    /** Deploy another release: the next ListAdminActions answers it. */
    release: (id: string) => {
      state.releaseId = id;
    },
  };
}
