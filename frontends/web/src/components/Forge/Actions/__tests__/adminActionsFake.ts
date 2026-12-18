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
  actor?: string;
  approval?: { required: number; approvals: number; expiresAtMs?: number };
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
  /** What a successful invocation's app answered, before redaction. */
  response?: Record<string, unknown>;
  /** The next invocations fail with these, in order, before any succeeds. */
  invokeErrors?: ConnectError[];
}

function wireRun(r: FakeRun) {
  return {
    id: r.id,
    environmentId: ENV.id,
    releaseId: "rel-1",
    workload: "api",
    procedure: r.procedure,
    label: r.label,
    actor: { kind: "user", id: "u1", name: r.actor ?? "ana@acme.test" },
    via: "console",
    reason: r.reason,
    dryRun: r.dryRun ?? false,
    status: r.status,
    connectCode: r.connectCode ?? "",
    errorMessage: r.errorMessage ?? "",
    approval: r.approval
      ? {
          id: `appr-${r.id}`,
          required: r.approval.required,
          status: "pending",
          expiresAt: ts(r.approval.expiresAtMs ?? Date.now() + 3 * 3600_000),
          decisions: Array.from({ length: r.approval.approvals }, (_, i) => ({ userId: `a${i}`, email: `a${i}@acme.test`, decision: 1, reason: "ok", decidedAt: ts(Date.now()) })),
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
      const r = req as { procedure?: string; statuses: AdminActionRunStatus[]; cursor: string; pageSize: number };
      calls.push({ rpc: "ListAdminActionRuns", req: r as unknown as Record<string, unknown> });
      if (opts.unimplemented) unimplemented();
      const matching = runs.filter((run) => (!r.procedure || run.procedure === r.procedure) && (r.statuses.length === 0 || r.statuses.includes(run.status)));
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
      const response = !pending && opts.response ? JSON.stringify(redact(opts.response, JSON.parse(action.responseSchemaJson) as Record<string, unknown>)) : "";
      return { run: wireRun(run), responseJson: response };
    },
  };

  return {
    handlers,
    calls,
    invocations: () => calls.filter((c) => c.rpc === "InvokeAdminAction").map((c) => c.req),
    /** Deploy another release: the next ListAdminActions answers it. */
    release: (id: string) => {
      state.releaseId = id;
    },
  };
}
