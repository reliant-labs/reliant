// Copyright (c) 2026 Reliant Labs

/**
 * control-plane `controlplane.v1.AdminActionsService`, mapped into the
 * console's model. The only file that knows its wire shape: the Admin actions
 * views (components/Forge/Actions) read the model, and their hooks build
 * requests here.
 *
 * An environment's actions are its running release's: the manifest forge
 * generates from rpcs declaring `(forge.v1.method).admin`, joined with the
 * environment's `forge.AdminActions` KCL. The control plane decides who may
 * run what and why not (`invocable`, `why_not`); nothing here decides policy,
 * it only reads what the server answered so the form can ask for what the
 * server will require (a reason, a typed confirmation).
 *
 * Every request names the control-plane environment id
 * (`deploy_environments.id`, a roster env's `live.id`).
 */

import type { MessageInitShape } from "@bufbuild/protobuf";
import type { Timestamp } from "@bufbuild/protobuf/wkt";

import {
  AdminActionConfirm as WireConfirm,
  AdminActionDecisionKind as WireDecision,
  AdminActionReason as WireReason,
  AdminActionRunStatus as WireStatus,
  AdminActionUnavailableReason as WireUnavailable,
  type AdminAction as WireAction,
  type AdminActionRun as WireRun,
  type CancelAdminActionRunRequestSchema,
  type CancelAdminActionRunResponse,
  type DecideAdminActionRunRequestSchema,
  type DecideAdminActionRunResponse,
  type InvokeAdminActionBatchRequestSchema,
  type InvokeAdminActionBatchResponse,
  type InvokeAdminActionRequestSchema,
  type InvokeAdminActionResponse,
  type ListAdminActionRunsRequestSchema,
  type ListAdminActionRunsResponse,
  type ListAdminActionsRequestSchema,
  type ListAdminActionsResponse,
} from "@/gen/controlplane/services/admin_actions/v1/admin_actions_pb";
import { asJsonSchema, type JsonSchema } from "@/lib/jsonSchema";

import type {
  AdminActionsListing,
  AdminActionView,
  AdminBatchResult,
  AdminDecisionKind,
  AdminInvokeResult,
  AdminRunsPage,
  AdminRunStatus,
  AdminRunView,
  AdminUnavailable,
} from "./adminActionsTypes";

export * from "./adminActionsTypes";

const UNAVAILABLE_OF: Record<WireUnavailable, AdminUnavailable> = {
  [WireUnavailable.UNSPECIFIED]: "none",
  [WireUnavailable.NO_GRANT]: "no_grant",
  [WireUnavailable.NO_ROLE]: "no_role",
  [WireUnavailable.ACTION_DISABLED]: "action_disabled",
  [WireUnavailable.ENVIRONMENT_DISABLED]: "environment_disabled",
  [WireUnavailable.NO_CAPABILITY]: "no_capability",
  [WireUnavailable.KEYS_NOT_DELIVERED]: "keys_not_delivered",
  [WireUnavailable.ROLE_UNHELD]: "role_unheld",
  [WireUnavailable.PERSON_REQUIRED]: "person_required",
};

const STATUS_OF: Record<WireStatus, AdminRunStatus> = {
  [WireStatus.UNSPECIFIED]: "unknown",
  [WireStatus.PENDING_APPROVAL]: "pending_approval",
  [WireStatus.QUEUED]: "queued",
  [WireStatus.RUNNING]: "running",
  [WireStatus.SUCCEEDED]: "succeeded",
  [WireStatus.FAILED]: "failed",
  [WireStatus.DECLINED]: "declined",
  [WireStatus.EXPIRED]: "expired",
  [WireStatus.CANCELLED]: "cancelled",
  [WireStatus.UNREPORTED]: "unreported",
};

const WIRE_STATUS = Object.fromEntries(Object.entries(STATUS_OF).map(([wire, status]) => [status, Number(wire) as WireStatus])) as Record<
  AdminRunStatus,
  WireStatus
>;

/** A value added after this web was built reads as "unknown", never as available. */
const unavailableOf = (value: WireUnavailable): AdminUnavailable => UNAVAILABLE_OF[value] ?? "unknown";

function msOf(ts: Timestamp | undefined): number {
  return ts ? Number(ts.seconds) * 1000 + Math.floor(ts.nanos / 1_000_000) : 0;
}

/** A manifest schema as JSON Schema, or undefined: a schema that does not parse leaves the form to say so. */
export function parseSchema(text: string): JsonSchema | undefined {
  if (!text) return undefined;
  try {
    return asJsonSchema(JSON.parse(text));
  } catch {
    return undefined;
  }
}

export function mapAction(a: WireAction): AdminActionView {
  return {
    procedure: a.procedure,
    service: a.service,
    method: a.method,
    label: a.label || a.method,
    help: a.help,
    roles: [...a.roles],
    subject: a.subject,
    fromRow: { ...a.fromRow },
    hiddenFields: [...a.hiddenFields],
    // Typed is the stricter answer: an unknown value never weakens it.
    confirm: a.confirm === WireConfirm.CLICK || a.confirm === WireConfirm.UNSPECIFIED ? "click" : "typed",
    // Unspecified is the server's default, REQUIRED; only OPTIONAL relaxes it.
    reason: a.reason === WireReason.OPTIONAL ? "optional" : "required",
    idempotent: a.idempotent,
    impersonate: a.impersonate,
    dangerous: a.dangerous,
    supportsDryRun: a.supportsDryRun,
    bulkMaxRows: a.bulkMaxRows,
    mutating: a.mutating,
    requestSchema: parseSchema(a.requestSchemaJson),
    responseSchema: parseSchema(a.responseSchemaJson),
    schemaDigest: a.schemaDigest,
    workload: a.workload,
    requiresApproval: a.requiresApproval,
    approvalsRequired: a.approvalsRequired,
    invocable: a.invocable,
    whyNot: a.invocable ? "none" : unavailableOf(a.whyNot) === "none" ? "unknown" : unavailableOf(a.whyNot),
  };
}

export function toListing(res: ListAdminActionsResponse): AdminActionsListing {
  return {
    enabled: res.enabled,
    releaseId: res.releaseId,
    actions: res.actions.map(mapAction),
    callerRoles: [...res.callerRoles],
    unavailable: unavailableOf(res.unavailableReason),
  };
}

export function mapRun(r: WireRun): AdminRunView {
  const approval = r.approval;
  return {
    id: r.id,
    environmentId: r.environmentId,
    releaseId: r.releaseId,
    workload: r.workload,
    procedure: r.procedure,
    label: r.label || r.procedure.split("/").pop() || r.procedure,
    actor: { kind: r.actor?.kind ?? "", id: r.actor?.id ?? "", name: r.actor?.name ?? "" },
    via: r.via || "console",
    actAsUserId: r.actAsUserId,
    reason: r.reason,
    requestSha256: r.requestSha256,
    idempotencyKey: r.idempotencyKey,
    batchId: r.batchId,
    dryRun: r.dryRun,
    status: STATUS_OF[r.status] ?? "unknown",
    connectCode: r.connectCode,
    errorMessage: r.errorMessage,
    pod: r.pod,
    reportedByCli: r.reportedByCli,
    approval: approval
      ? {
          required: approval.required,
          requesterCounts: approval.requesterCounts,
          status: approval.status,
          expiresAtMs: msOf(approval.expiresAt),
          decisions: approval.decisions.map((d) => ({
            email: d.email,
            decision: d.decision === WireDecision.APPROVE ? "approve" : d.decision === WireDecision.DECLINE ? "decline" : "unknown",
            reason: d.reason,
            decidedAtMs: msOf(d.decidedAt),
          })),
        }
      : null,
    createdAtMs: msOf(r.createdAt),
    startedAtMs: msOf(r.startedAt),
    finishedAtMs: msOf(r.finishedAt),
  };
}

export function toRunsPage(res: ListAdminActionRunsResponse): AdminRunsPage {
  return { runs: res.runs.map(mapRun), nextCursor: res.nextCursor };
}

export function toInvokeResult(res: InvokeAdminActionResponse): AdminInvokeResult {
  return { run: res.run ? mapRun(res.run) : null, responseJson: res.responseJson };
}

export function listAdminActionsRequest(environmentId: string): MessageInitShape<typeof ListAdminActionsRequestSchema> {
  return { environmentId };
}

export interface AdminRunsFilter {
  procedure?: string;
  /** Only one batch's runs (InvokeAdminActionBatch's batch_id). */
  batchId?: string;
  statuses?: readonly AdminRunStatus[];
}

/** Runs per page the console asks for (the server's default is 50, its max 200). */
export const ADMIN_RUNS_PAGE_SIZE = 25;

export function listAdminActionRunsRequest(
  environmentId: string,
  filter: AdminRunsFilter,
  cursor = "",
  pageSize = ADMIN_RUNS_PAGE_SIZE
): MessageInitShape<typeof ListAdminActionRunsRequestSchema> {
  return {
    environmentId,
    ...(filter.procedure ? { procedure: filter.procedure } : {}),
    ...(filter.batchId ? { batchId: filter.batchId } : {}),
    statuses: (filter.statuses ?? []).filter((s) => s !== "unknown").map((s) => WIRE_STATUS[s]),
    cursor,
    pageSize,
  };
}

export interface AdminInvokeInput {
  environmentId: string;
  procedure: string;
  /** The request message as Connect JSON: sent to the app byte for byte. */
  requestJson: string;
  reason: string;
  /** One per attempt: a retry of the same attempt answers the same run. */
  idempotencyKey: string;
  /** The environment's name, typed, when the action's confirmation is typed; "" otherwise. */
  confirmEnv: string;
  dryRun: boolean;
  /** The release the form was built from (AdminActionsListing.releaseId). */
  releaseId: string;
}

export function invokeAdminActionRequest(input: AdminInvokeInput): MessageInitShape<typeof InvokeAdminActionRequestSchema> {
  return {
    environmentId: input.environmentId,
    procedure: input.procedure,
    requestJson: input.requestJson,
    reason: input.reason,
    idempotencyKey: input.idempotencyKey,
    confirmEnv: input.confirmEnv,
    dryRun: input.dryRun,
    releaseId: input.releaseId,
    via: "console",
  };
}

export function toBatchResult(res: InvokeAdminActionBatchResponse): AdminBatchResult {
  return { batchId: res.batchId, runs: res.runs.map(mapRun) };
}

export function toDecideResult(res: DecideAdminActionRunResponse): AdminInvokeResult {
  return { run: res.run ? mapRun(res.run) : null, responseJson: res.responseJson };
}

export function toCancelResult(res: CancelAdminActionRunResponse): AdminRunView | null {
  return res.run ? mapRun(res.run) : null;
}

/** One request of a batch: its body and the key that makes a retry of it answer the same run. */
export interface AdminBatchItemInput {
  requestJson: string;
  idempotencyKey: string;
}

export interface AdminBatchInput {
  environmentId: string;
  procedure: string;
  /** One run per item, in order. At most the action's bulk_max_rows. */
  items: readonly AdminBatchItemInput[];
  /** One reason for the whole batch. */
  reason: string;
  confirmEnv: string;
  dryRun: boolean;
  releaseId: string;
}

export function invokeAdminActionBatchRequest(input: AdminBatchInput): MessageInitShape<typeof InvokeAdminActionBatchRequestSchema> {
  return {
    environmentId: input.environmentId,
    procedure: input.procedure,
    items: input.items.map((item) => ({ requestJson: item.requestJson, idempotencyKey: item.idempotencyKey })),
    reason: input.reason,
    confirmEnv: input.confirmEnv,
    dryRun: input.dryRun,
    releaseId: input.releaseId,
    via: "console",
  };
}

export function decideAdminActionRunRequest(runId: string, decision: AdminDecisionKind, reason: string): MessageInitShape<typeof DecideAdminActionRunRequestSchema> {
  return { runId, decision: decision === "approve" ? WireDecision.APPROVE : WireDecision.DECLINE, reason };
}

export function cancelAdminActionRunRequest(runId: string, reason: string): MessageInitShape<typeof CancelAdminActionRunRequestSchema> {
  return { runId, reason };
}
