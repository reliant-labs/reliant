// Copyright (c) 2026 Reliant Labs

/**
 * The console's model of admin actions (AdminActionsService), free of the
 * wire: the views, the route schemas and the tests import these without
 * pulling in the generated client. adminActionsApi.ts maps the wire into
 * them.
 */

import type { JsonSchema } from "@/lib/jsonSchema";

/** How an operator confirms a run: a click, or typing the environment's name. */
export type AdminConfirm = "click" | "typed";
/** Whether a run needs a reason. Unspecified is required: the server's default. */
export type AdminReasonPolicy = "required" | "optional";

/** Why an action (or the whole environment) cannot be invoked by the caller now. */
export type AdminUnavailable =
  | "none"
  | "no_grant"
  | "no_role"
  | "action_disabled"
  | "environment_disabled"
  | "no_capability"
  | "keys_not_delivered"
  | "role_unheld"
  /** A dangerous action, and the caller's credential is software's (an access token, an agent acting for a person). */
  | "person_required"
  /** A value this web does not know yet (the enum only grows): shown as "not available". */
  | "unknown";

export interface AdminActionView {
  /** "/pkg.Service/Method": the action's identity. */
  procedure: string;
  /** "pkg.Service". */
  service: string;
  method: string;
  label: string;
  /** The rpc's leading comment. UNTRUSTED: shown as text, never markup. */
  help: string;
  roles: string[];
  /** The table whose data-browser rows offer it, "" for none. */
  subject: string;
  /** Request field → the subject row's column that prefills it. */
  fromRow: Record<string, string>;
  /** Request fields the form does not show when a row provides them. */
  hiddenFields: string[];
  confirm: AdminConfirm;
  reason: AdminReasonPolicy;
  idempotent: boolean;
  impersonate: boolean;
  /** Red, typed confirmation forced, never in a batch. */
  dangerous: boolean;
  supportsDryRun: boolean;
  bulkMaxRows: number;
  /** False for a NO_SIDE_EFFECTS rpc: it reads and changes nothing. */
  mutating: boolean;
  /** The request message's JSON Schema; undefined when the manifest's is missing or does not parse. */
  requestSchema: JsonSchema | undefined;
  responseSchema: JsonSchema | undefined;
  schemaDigest: string;
  workload: string;
  requiresApproval: boolean;
  approvalsRequired: number;
  invocable: boolean;
  whyNot: AdminUnavailable;
}

export interface AdminActionsListing {
  /** The environment's KCL enables admin actions in its running release. */
  enabled: boolean;
  /** The running release the actions were read from: what InvokeAdminAction's release_id must be. */
  releaseId: string;
  actions: AdminActionView[];
  /** The roles the caller holds in this environment. */
  callerRoles: string[];
  /** Why no action is invocable at all, when that is the environment's doing; "none" when it can run actions. */
  unavailable: AdminUnavailable;
}

export type AdminRunStatus =
  | "pending_approval"
  | "queued"
  | "running"
  | "succeeded"
  | "failed"
  | "declined"
  | "expired"
  | "cancelled"
  | "unreported"
  | "unknown";

/** The statuses a person filters runs by, in the order the filter lists them. */
export const ADMIN_RUN_STATUSES = [
  "pending_approval",
  "queued",
  "running",
  "succeeded",
  "failed",
  "declined",
  "expired",
  "cancelled",
  "unreported",
] as const satisfies readonly AdminRunStatus[];

export interface AdminRunDecision {
  email: string;
  decision: "approve" | "decline" | "unknown";
  /** UNTRUSTED (the approver wrote it). */
  reason: string;
  decidedAtMs: number;
}

export interface AdminRunApproval {
  required: number;
  /** Approvals so far, when the source counts them without listing the decisions (the Inbox's item). */
  received?: number;
  requesterCounts: boolean;
  /** "pending", "approved", "declined", "expired", "cancelled" or "executed". */
  status: string;
  expiresAtMs: number;
  decisions: AdminRunDecision[];
}

export interface AdminRunView {
  id: string;
  environmentId: string;
  releaseId: string;
  workload: string;
  procedure: string;
  label: string;
  actor: { kind: string; id: string; name: string };
  via: string;
  actAsUserId: string;
  /** UNTRUSTED (the operator wrote it). */
  reason: string;
  requestSha256: string;
  idempotencyKey: string;
  batchId: string;
  dryRun: boolean;
  status: AdminRunStatus;
  connectCode: string;
  /** UNTRUSTED (the app wrote it). */
  errorMessage: string;
  pod: string;
  reportedByCli: boolean;
  approval: AdminRunApproval | null;
  createdAtMs: number;
  startedAtMs: number;
  finishedAtMs: number;
}

export interface AdminRunsPage {
  runs: AdminRunView[];
  nextCursor: string;
}

export interface AdminInvokeResult {
  run: AdminRunView | null;
  /** The app's response as Connect JSON, redacted by the app and the control plane. "" unless the run SUCCEEDED in this call. */
  responseJson: string;
}

/** What InvokeAdminActionBatch accepted: the batch's runs, in the order of its items. */
export interface AdminBatchResult {
  /** Groups the runs (AdminRunView.batchId); ListAdminActionRuns follows them by it. */
  batchId: string;
  /** PENDING_APPROVAL or QUEUED as accepted; an item that repeated an earlier run's key answers that run. */
  runs: AdminRunView[];
}

/** A decision on a run waiting for approval. */
export type AdminDecisionKind = "approve" | "decline";
