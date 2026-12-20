// Copyright (c) 2026 Reliant Labs

/**
 * Deciding admin action runs that wait for approval, free of React: the
 * waiting runs as the requests a person decides (a batch is ONE request, its
 * runs sharing one approval), whether the viewer may decide one and why not,
 * and what a decision or a refusal came to.
 *
 * FOUR EYES. When the environment's approvals do not count the requester
 * (`requester_counts` false, the default), the person who asked can neither
 * approve nor decline their own run: they can only withdraw it. The control
 * plane enforces it (reason approval_not_allowed); the card says so first
 * and offers Withdraw instead.
 */

import { Code, ConnectError } from "@connectrpc/connect";

import { hasErrorReason } from "@/lib/errorReasons";
import type { AdminDecisionKind, AdminRunView } from "@/services/controlPlane/adminActions/adminActionsApi";

import { formatIn } from "../Observability/format";
import { approvalProgress } from "./adminActionsModel";

/** Who is looking: the signed-in account's id and email (either may be unknown). */
export interface AdminViewer {
  id: string | null;
  email: string | null;
}

/** One request a person decides: a single run, or a batch's runs under one approval. */
export interface PendingApproval {
  /** The batch id, else the run id. */
  key: string;
  /** The run a decision names (any run of a batch decides the batch). */
  run: AdminRunView;
  /** How many runs the decision covers. */
  runs: number;
}

/** The waiting runs as requests: a batch's runs folded into one, in the order they arrived. */
export function pendingApprovals(runs: readonly AdminRunView[]): PendingApproval[] {
  const out = new Map<string, PendingApproval>();
  for (const run of runs) {
    if (run.status !== "pending_approval") continue;
    const key = run.batchId || run.id;
    const seen = out.get(key);
    if (seen) seen.runs += 1;
    else out.set(key, { key, run, runs: 1 });
  }
  for (const item of out.values()) {
    if (item.run.batchId) item.runs = new Set(runs.filter((run) => run.batchId === item.run.batchId).map((run) => run.id)).size;
  }
  return [...out.values()];
}

const same = (a: string | null | undefined, b: string | null | undefined) => !!a && !!b && a.toLowerCase() === b.toLowerCase();

/** Whether the viewer asked for the run. The control plane names its person actor by id and email. */
export function isRequester(run: Pick<AdminRunView, "actor">, viewer: AdminViewer): boolean {
  if (run.actor.kind && run.actor.kind !== "user") return false;
  return same(run.actor.id, viewer.id) || same(run.actor.name, viewer.email);
}

/** The viewer's own decision on the run, when they made one. */
export function viewerDecision(run: Pick<AdminRunView, "approval">, viewer: AdminViewer): "approve" | "decline" | null {
  const mine = run.approval?.decisions.find((d) => same(d.email, viewer.email));
  return mine && mine.decision !== "unknown" ? mine.decision : null;
}

export type DecideBlock =
  /** The requester, and the rule does not count them: four eyes. */
  | "self"
  /** The viewer already decided it. */
  | "decided"
  /** Its approval window has passed. */
  | "expired"
  /** It no longer waits. */
  | "not_pending";

/** Why the viewer cannot decide `run` now, or null when they can. */
export function decideBlock(run: AdminRunView, viewer: AdminViewer, now: number = Date.now()): DecideBlock | null {
  if (run.status !== "pending_approval") return "not_pending";
  if (run.approval?.expiresAtMs && run.approval.expiresAtMs <= now) return "expired";
  if (isRequester(run, viewer) && !run.approval?.requesterCounts) return "self";
  if (viewerDecision(run, viewer)) return "decided";
  return null;
}

/** The sentence a blocked card shows in place of Approve and Decline. */
export function decideBlockText(block: DecideBlock, run: AdminRunView, viewer: AdminViewer): string {
  switch (block) {
    case "self":
      return "You asked for this run, so someone else has to approve it. You can withdraw it.";
    case "decided": {
      const verb = viewerDecision(run, viewer) === "approve" ? "approved" : "declined";
      return run.approval ? `You ${verb} it. ${approvalProgress(run.approval)} so far.` : `You ${verb} it.`;
    }
    case "expired":
      return "Its approval window has passed: it won't run. Ask again from the action if it is still needed.";
    case "not_pending":
      return "It no longer waits for approval.";
  }
}

/** "expires in 3h", or "expired". */
export function expiryText(expiresAtMs: number, now: number = Date.now()): string {
  if (!expiresAtMs) return "";
  const when = formatIn(expiresAtMs, now);
  return when === "expired" ? "expired" : `expires ${when}`;
}

/** What a decision came to, from the run the control plane answered. */
export function decisionOutcome(decision: AdminDecisionKind, run: AdminRunView | null, runs: number): string {
  const subject = runs > 1 ? `${run?.label ?? "The action"} on ${runs} rows` : (run?.label ?? "The run");
  if (decision === "decline") return `Declined ${subject}. It won't run.`;
  if (!run) return `Approved ${subject}.`;
  switch (run.status) {
    case "pending_approval":
      return run.approval ? `Approved ${subject}. It runs once more approvers agree (${approvalProgress(run.approval)}).` : `Approved ${subject}.`;
    case "queued":
    case "running":
      return `Approved ${subject}. It is running now.`;
    case "succeeded":
      return `Approved ${subject}, and it ran: succeeded.`;
    case "failed":
      return `Approved ${subject}, and it ran: failed${run.connectCode ? ` (${run.connectCode})` : ""}.`;
    default:
      return `Approved ${subject}.`;
  }
}

/** What a refused decision or withdrawal means. `lost`: someone else got there first; the card leaves. */
export function decideFailure(error: unknown): { text: string; lost: boolean } {
  const message = error instanceof ConnectError ? error.rawMessage : error instanceof Error ? error.message : String(error);
  if (hasErrorReason(error, "run_not_pending") || (error instanceof ConnectError && error.code === Code.NotFound)) {
    return { text: "It was already decided, withdrawn or expired.", lost: true };
  }
  if (hasErrorReason(error, "approval_not_allowed")) return { text: `You can't decide this run: ${message}`, lost: false };
  if (hasErrorReason(error, "not_run_actor")) return { text: "Only the person who asked for it, or an org admin, can withdraw it.", lost: false };
  if (error instanceof ConnectError && error.code === Code.Unimplemented) return { text: "This control plane doesn't decide admin action runs yet.", lost: false };
  return { text: message || "It couldn't be decided.", lost: false };
}
