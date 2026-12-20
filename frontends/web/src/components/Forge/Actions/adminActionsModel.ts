// Copyright (c) 2026 Reliant Labs

/**
 * The Admin actions area's words and small decisions, free of React: the
 * actions grouped by service, why an action cannot run
 * (in the reader's terms, naming where it is fixed), a run's status, and what
 * a refused invocation means. The views render these; the tests read them.
 */

import { Code, ConnectError } from "@connectrpc/connect";

import { hasErrorReason } from "@/lib/errorReasons";
import type { AdminActionView, AdminRunStatus, AdminUnavailable } from "@/services/controlPlane/adminActions/adminActionsApi";

// ── The list ────────────────────────────────────────────────────────────────

/** `orders.v1.OrderService` → `OrderService`. */
export function serviceName(service: string): string {
  return service.slice(service.lastIndexOf(".") + 1) || service;
}

export interface ActionGroup {
  service: string;
  actions: AdminActionView[];
}

/** The actions by service, in the server's order (service, then label). */
export function groupByService(actions: readonly AdminActionView[]): ActionGroup[] {
  const groups = new Map<string, AdminActionView[]>();
  for (const action of actions) {
    const list = groups.get(action.service) ?? [];
    list.push(action);
    groups.set(action.service, list);
  }
  return [...groups.entries()].map(([service, list]) => ({ service, actions: list }));
}

/** The first sentence of an action's help, for its row. */
export function helpSummary(help: string): string {
  const text = help.trim().replace(/\s+/g, " ");
  const end = text.search(/[.!?](\s|$)/);
  return end >= 0 ? text.slice(0, end + 1) : text;
}

const list = (items: readonly string[]) => (items.length === 0 ? "" : items.length === 1 ? items[0] : `${items.slice(0, -1).join(", ")} or ${items.at(-1)}`);

/** Why `action` cannot run for the caller in `env`, as a sentence that says where it is changed. */
export function whyNotText(reason: AdminUnavailable, env: string, roles: readonly string[] = []): string {
  switch (reason) {
    case "none":
      return "";
    case "no_grant":
      return `You don't hold the admin:invoke grant for ${env}. An org admin grants it to you for this environment.`;
    case "no_role":
      return roles.length > 0
        ? `It needs the ${list(roles)} role in ${env}, which you don't hold. Roles are given in ${env}'s KCL (forge.AdminActions roles).`
        : `You hold none of its roles in ${env}. Roles are given in ${env}'s KCL (forge.AdminActions roles).`;
    case "role_unheld":
      return roles.length > 0
        ? `No one holds the ${list(roles)} role in ${env}. Give it to someone in ${env}'s KCL (forge.AdminActions roles).`
        : `No one holds any of its roles in ${env}.`;
    case "person_required":
      return `It is dangerous, so only a person runs it: from the Forge console signed in as yourself, or with \`forge admin call\`. Access tokens, workflows and agents never do.`;
    case "action_disabled":
      return `${env}'s KCL turns this action off (forge.AdminActions actions).`;
    case "environment_disabled":
      return `Admin actions are off for ${env}. Enable them in its KCL: Bundle.admin_actions.`;
    case "no_capability":
      return `This control plane can't run admin actions for ${env}'s runtime yet.`;
    case "keys_not_delivered":
      return `${env}'s signing keys haven't reached the app yet. They are delivered on its next deploy.`;
    case "unknown":
      return `It can't be run in ${env} right now.`;
  }
}

// ── Runs ────────────────────────────────────────────────────────────────────

export type StatusTone = "success" | "warning" | "error" | "info" | "neutral";

export const RUN_STATUS_LABELS: Record<AdminRunStatus, string> = {
  pending_approval: "Pending approval",
  queued: "Queued",
  running: "Running",
  succeeded: "Succeeded",
  failed: "Failed",
  declined: "Declined",
  expired: "Expired",
  cancelled: "Cancelled",
  unreported: "Unreported",
  unknown: "Unknown",
};

export const RUN_STATUS_TONES: Record<AdminRunStatus, StatusTone> = {
  pending_approval: "warning",
  queued: "info",
  running: "info",
  succeeded: "success",
  failed: "error",
  declined: "neutral",
  expired: "neutral",
  cancelled: "neutral",
  unreported: "warning",
  unknown: "neutral",
};

/** "1 of 2 approvals" for a run waiting on approvers. */
export function approvalProgress(approval: { required: number; decisions: readonly { decision: string }[] }): string {
  const approvals = approval.decisions.filter((d) => d.decision === "approve").length;
  const noun = approval.required === 1 ? "approval" : "approvals";
  return `${Math.min(approvals, approval.required)} of ${approval.required} ${noun}`;
}

// ── Failures ────────────────────────────────────────────────────────────────

/** What a failed Admin actions read means to the reader. */
export function readErrorKind(error: unknown): "not-served" | "not-found" | "denied" | "other" {
  if (!(error instanceof ConnectError)) return "other";
  if (error.code === Code.Unimplemented) return "not-served";
  if (error.code === Code.Unavailable && /not configured/i.test(error.rawMessage)) return "not-served";
  if (error.code === Code.NotFound) return "not-found";
  if (error.code === Code.PermissionDenied) return "denied";
  return "other";
}

export interface InvokeFailure {
  title: string;
  detail: string;
  /** The action list is stale: refetch it before running again. */
  refetch: boolean;
}

/** What a refused or failed InvokeAdminAction means, from its code and reason (never its prose, which is shown as detail). */
export function invokeFailure(error: unknown, env: string): InvokeFailure {
  const message = error instanceof ConnectError ? error.rawMessage : error instanceof Error ? error.message : String(error);
  const code = error instanceof ConnectError ? error.code : null;
  if (hasErrorReason(error, "release_changed")) {
    return { title: `${env} is running another release now`, detail: "The action list was refreshed. Check the form against it and run again.", refetch: true };
  }
  if (hasErrorReason(error, "admin_actions_disabled")) {
    return { title: `Admin actions are off for ${env}`, detail: "Enable them in its KCL: Bundle.admin_actions.", refetch: true };
  }
  if (hasErrorReason(error, "admin_keys_unavailable")) {
    return { title: `${env}'s signing keys haven't reached the app yet`, detail: "They are delivered on its next deploy.", refetch: true };
  }
  if (hasErrorReason(error, "confirmation_required")) {
    return { title: "The confirmation didn't match", detail: `Type ${env} exactly, and give a reason if the action asks for one.`, refetch: false };
  }
  if (hasErrorReason(error, "person_required")) {
    return { title: "Only a person runs this action", detail: whyNotText("person_required", env), refetch: false };
  }
  if (hasErrorReason(error, "rate_limited") || code === Code.ResourceExhausted) {
    return { title: "Too many runs in a short time", detail: "Wait a minute and run it again.", refetch: false };
  }
  switch (code) {
    case Code.Unimplemented:
      return { title: "This control plane doesn't run admin actions yet", detail: "Nothing was run.", refetch: false };
    case Code.PermissionDenied:
      return { title: "You can't run this action", detail: message, refetch: true };
    case Code.InvalidArgument:
      return { title: "The control plane refused the request", detail: message, refetch: false };
    case Code.AlreadyExists:
      return { title: "This attempt was already sent with other values", detail: "Start a new run to send the changed form.", refetch: false };
    case Code.Unavailable:
      return { title: "The app couldn't be reached", detail: message || "No pod of its workload is ready.", refetch: false };
    default:
      return { title: "The action couldn't be run", detail: message, refetch: false };
  }
}
