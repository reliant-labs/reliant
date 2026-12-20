// Copyright (c) 2026 Reliant Labs

/**
 * An admin action approval in the Inbox: a run (or a batch's runs) of an
 * app's admin action, in one environment of one of the person's orgs, that
 * waits for them to agree (control-plane AdminActionsService
 * .ListAdminActionApprovals, read by the server for each org). The control
 * plane lists only what the person may decide now, so the decision card
 * (Forge/Actions/AdminActionApproval.tsx, the same one the environment's
 * Admin actions page shows) offers Approve and Decline with a reason.
 *
 * The item carries neither the requester's reason nor the decisions so far:
 * the card reads the run for them (GetAdminActionRun) and draws from the
 * item until it arrives. A batch's decision covers every run of the batch,
 * so, as on the Admin actions page, the card reads the whole batch (every
 * cursor) and offers the decision only once it knows that scope; the item's
 * run_count is only the runs still waiting. Deciding it, or losing the race to someone else,
 * says so on the row for a moment and then takes the row out of the Inbox,
 * like the ML remediation card.
 */

import { useEffect, useMemo, useState } from "react";

import type { InboxAdminActionApproval } from "@/gen/reliant/v1/inbox_pb";
import { useAdminBatchScope, useAdminRun } from "@/hooks/admin-action-queries";
import { removeInboxItems } from "@/hooks/inbox-queries";
import { useAuthIdentity } from "@/lib/auth/use-auth";
import type { AdminRunView } from "@/services/controlPlane/adminActions/adminActionsApi";
import { AdminActionApproval } from "@/components/Forge/Actions/AdminActionApproval";
import type { AdminViewer, PendingApproval } from "@/components/Forge/Actions/adminApprovalModel";
import { approvalProgress } from "@/components/Forge/Actions/adminActionsModel";
import { formatRelativeTime } from "@/lib/relativeTime";

const msOf = (rfc3339: string) => {
  const ms = rfc3339 ? Date.parse(rfc3339) : NaN;
  return Number.isFinite(ms) ? ms : 0;
};

/** The item as the run the card draws, before (or without) reading the run itself. */
export function inboxApprovalRun(a: InboxAdminActionApproval, waitingSince = ""): AdminRunView {
  return {
    id: a.runId,
    environmentId: a.environmentId,
    releaseId: a.releaseId,
    workload: a.workload,
    procedure: a.procedure,
    label: a.label || a.procedure.split("/").pop() || a.procedure,
    actor: { kind: a.requesterKind, id: a.requesterId, name: a.requesterName },
    via: a.via || "console",
    actAsUserId: a.actAsUserId,
    reason: "",
    requestSha256: "",
    idempotencyKey: "",
    batchId: a.batchId,
    dryRun: a.dryRun,
    status: "pending_approval",
    connectCode: "",
    errorMessage: "",
    pod: "",
    reportedByCli: false,
    approval: {
      required: a.approvalsRequired,
      received: a.approvalsReceived,
      requesterCounts: a.requesterCounts,
      status: "pending",
      expiresAtMs: msOf(a.expiresAt),
      decisions: [],
    },
    createdAtMs: msOf(waitingSince),
    startedAtMs: 0,
    finishedAtMs: 0,
  };
}

/** The request the card decides: the item's run, enriched by the run read, keyed by the approval. */
export function inboxPendingApproval(a: InboxAdminActionApproval, read: AdminRunView | null | undefined, waitingSince = "", batchScope?: number): PendingApproval {
  const base = inboxApprovalRun(a, waitingSince);
  // A run read from the server adds the reason and the decisions; the item's count still holds where it knows more.
  const run: AdminRunView =
    read && read.status === "pending_approval"
      ? { ...base, ...read, label: read.label || base.label, approval: read.approval ? { ...read.approval, received: a.approvalsReceived } : base.approval }
      : base;
  return { key: a.batchId || a.approvalId || a.runId, run, runs: Math.max(1, batchScope ?? a.runCount) };
}

/**
 * The row's subject: "Refund order", or for a batch "Refund order: 2 rows
 * waiting". The item counts only the batch's runs still waiting; the card
 * below reads the whole batch and says how many rows the decision covers.
 */
export function adminApprovalSubject(a: InboxAdminActionApproval): string {
  const label = a.label || a.procedure.split("/").pop() || "Admin action";
  if (!a.batchId && a.runCount <= 1) return label;
  const n = Math.max(1, a.runCount);
  return `${label}: ${n.toLocaleString("en-US")} ${n === 1 ? "row" : "rows"} waiting`;
}

/** The row's detail: "prod · asked by ana@acme.test · 1 of 2 approvals · expires in 3 hours". */
export function adminApprovalDetail(a: InboxAdminActionApproval, now: number = Date.now()): string {
  const parts: string[] = [];
  if (a.environmentName) parts.push(a.environmentName);
  if (a.requesterName || a.requesterId) parts.push(`asked by ${a.requesterName || a.requesterId}`);
  if (a.approvalsRequired > 0) parts.push(approvalProgress({ required: a.approvalsRequired, received: a.approvalsReceived, decisions: [] }));
  if (a.dryRun) parts.push("dry run");
  if (a.expiresAt) parts.push(`expires ${formatRelativeTime(a.expiresAt, now)}`);
  return parts.join(" · ");
}

const HANDLED_MS = 2000;

export function AdminActionApprovalInbox({ itemId, approval, waitingSince }: { itemId: string; approval: InboxAdminActionApproval; waitingSince: string }) {
  const identity = useAuthIdentity();
  const viewer: AdminViewer = { id: identity?.id ?? null, email: identity?.email ?? null };
  const read = useAdminRun(approval.runId);
  const scope = useAdminBatchScope(approval.environmentId, approval.batchId);
  const item = useMemo(() => inboxPendingApproval(approval, read.data, waitingSince, scope.data), [approval, read.data, waitingSince, scope.data]);
  const [handled, setHandled] = useState("");
  useEffect(() => {
    if (!handled) return;
    const timer = window.setTimeout(() => removeInboxItems([itemId]), HANDLED_MS);
    return () => window.clearTimeout(timer);
  }, [handled, itemId]);

  if (handled) {
    return (
      <p role="status" className="text-xs text-muted-foreground" data-testid="inbox-admin-approval-handled">
        {handled}
      </p>
    );
  }
  if (approval.batchId && !scope.data) {
    // Never a decision over a scope the card has not read.
    return (
      <p role="status" className="text-xs text-muted-foreground" data-testid="inbox-admin-approval-scope">
        {scope.isError ? "Couldn't read this batch's runs, so it can't be decided here. Open the environment's Admin actions page." : "Reading the batch's runs…"}
      </p>
    );
  }
  return (
    <div className="forge-ui w-full max-w-2xl" data-testid="inbox-admin-approval">
      <AdminActionApproval
        item={item}
        env={approval.environmentName || approval.environmentId}
        viewer={viewer}
        reasonPending={approval.reasonPresent && !item.run.reason && read.isPending}
        onDone={setHandled}
      />
    </div>
  );
}
