// Copyright (c) 2026 Reliant Labs

/**
 * One admin action run (or batch) waiting for approval, as a person decides
 * it: what runs where, who asked and why, how many approvals it has of how
 * many it needs and when it expires, then Approve or Decline with a reason
 * (DecideAdminActionRun requires one either way: it is kept on the approval,
 * beside the requester's).
 *
 * Modelled on the Inbox's ML remediation card (inbox/MlRemediationAction.tsx):
 * a decision someone else made first, or an expiry, comes back as
 * run_not_pending, and the card says so and leaves like any Inbox item that
 * lost the race. Four eyes (adminApprovalModel.ts): the requester sees why
 * they cannot decide their own run and may withdraw it instead.
 *
 * Free of where it is listed: the Admin actions page lists an environment's
 * waiting runs with it (AdminApprovalsSection.tsx), and the Inbox lists the
 * ones the person may decide across every environment of their orgs
 * (inbox/AdminActionApprovalInbox.tsx).
 */

import { useId, useState } from "react";

import Button from "@/components/forge-ui/button";
import Label from "@/components/forge-ui/label";
import Textarea from "@/components/forge-ui/textarea";
import { useCancelAdminRun, useDecideAdminRun } from "@/hooks/admin-action-queries";
import type { AdminDecisionKind } from "@/services/controlPlane/adminActions/adminActionsApi";

import { formatAgo } from "../Observability/format";
import { ADMIN_REASON_MAX } from "./adminActionForm";
import { approvalProgress } from "./adminActionsModel";
import { decideBlock, decideBlockText, decideFailure, decisionOutcome, expiryText, type AdminViewer, type PendingApproval } from "./adminApprovalModel";

export function AdminActionApproval({
  item,
  env,
  viewer,
  onDone,
  reasonPending = false,
}: {
  item: PendingApproval;
  /** The environment's name. */
  env: string;
  viewer: AdminViewer;
  /** The request was decided or withdrawn (by the viewer, or by someone first): what came of it, for the list to say. */
  onDone: (text: string) => void;
  /** The requester gave a reason the card has not read yet (the Inbox reads the run for it). */
  reasonPending?: boolean;
}) {
  const { run, runs } = item;
  const decider = useDecideAdminRun();
  const canceller = useCancelAdminRun();
  const reasonId = useId();
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState<AdminDecisionKind | "withdraw" | null>(null);
  const [confirmWithdraw, setConfirmWithdraw] = useState(false);
  const [error, setError] = useState("");
  const block = decideBlock(run, viewer);
  const approval = run.approval;
  const expires = approval ? expiryText(approval.expiresAtMs) : "";
  const why = reason.trim();

  const fail = (err: unknown) => {
    const failure = decideFailure(err);
    if (failure.lost) onDone(`${run.label}: ${failure.text}`);
    else setError(failure.text);
  };

  async function decide(decision: AdminDecisionKind) {
    if (!why) return;
    setBusy(decision);
    setError("");
    try {
      const result = await decider.decide(run.id, decision, why);
      onDone(decisionOutcome(decision, result.run, runs));
    } catch (err) {
      fail(err);
    } finally {
      setBusy(null);
    }
  }

  async function withdraw() {
    setBusy("withdraw");
    setError("");
    try {
      await canceller.cancel(run.id, why);
      onDone(`Withdrew ${runs > 1 ? `${run.label} on ${runs} rows` : run.label}. It won't run.`);
    } catch (err) {
      fail(err);
    } finally {
      setBusy(null);
    }
  }

  return (
    <article className="space-y-3 rounded-lg border border-border bg-surface px-4 py-3" aria-labelledby={`${reasonId}-title`} data-testid={`admin-approval-${item.key}`}>
      <header className="space-y-0.5">
        <h4 id={`${reasonId}-title`} className="flex flex-wrap items-baseline gap-x-2 text-ui font-medium text-ink">
          <span>
            {run.label}
            {runs > 1 && <> on {runs.toLocaleString("en-US")} rows</>}
          </span>
          <span className="font-mono text-meta font-normal text-ink-muted">{env}</span>
          {run.dryRun && <span className="rounded-md border border-border px-1.5 py-0.5 text-meta font-normal text-ink-muted">Dry run</span>}
        </h4>
        <p className="text-meta text-ink-muted">
          Asked by <span className="text-ink">{run.actor.name || run.actor.id || "someone"}</span> via {run.via}
          {run.createdAtMs ? <> · {formatAgo(run.createdAtMs)}</> : null}
        </p>
      </header>

      <p className="whitespace-pre-line break-words text-ui text-ink" data-testid="admin-approval-reason">
        {run.reason || <span className="italic text-ink-muted">{reasonPending ? "Reading the reason…" : "No reason given"}</span>}
      </p>

      {approval && (
        <p className="text-meta text-ink-muted" data-testid="admin-approval-progress">
          <span className="text-ink">{approvalProgress(approval)}</span>
          {expires && <> · {expires}</>}
        </p>
      )}
      {approval && approval.decisions.length > 0 && (
        <ul className="space-y-0.5 text-meta text-ink-muted" data-testid="admin-approval-decisions">
          {approval.decisions.map((d) => (
            <li key={`${d.email}-${d.decidedAtMs}`} className="break-words">
              <span className="text-ink">{d.email}</span> {d.decision === "approve" ? "approved" : d.decision === "decline" ? "declined" : "decided"}
              {d.reason && <>: {d.reason}</>}
            </li>
          ))}
        </ul>
      )}

      {block ? (
        <div className="space-y-2">
          <p className="text-ui text-ink-muted" data-testid="admin-approval-blocked" data-block={block}>
            {decideBlockText(block, run, viewer)}
          </p>
          {block === "self" &&
            (confirmWithdraw ? (
              <div className="flex flex-wrap items-center gap-2">
                <span className="text-ui text-ink">Withdraw this request?</span>
                <Button size="sm" variant="outline" loading={busy === "withdraw"} disabled={!!busy} onClick={() => void withdraw()} data-testid="admin-approval-withdraw-confirm">
                  Withdraw
                </Button>
                <Button size="sm" variant="ghost" disabled={!!busy} onClick={() => setConfirmWithdraw(false)}>
                  Keep it
                </Button>
              </div>
            ) : (
              <Button size="sm" variant="outline" onClick={() => setConfirmWithdraw(true)} data-testid="admin-approval-withdraw">
                Withdraw request
              </Button>
            ))}
        </div>
      ) : (
        <div className="space-y-2">
          <div className="max-w-xl space-y-1">
            <Label htmlFor={reasonId}>Your reason</Label>
            <Textarea
              id={reasonId}
              rows={2}
              value={reason}
              maxLength={ADMIN_REASON_MAX}
              placeholder="Why approve or decline it"
              onChange={(event) => setReason(event.target.value)}
              data-testid="admin-approval-reason-input"
            />
            <p className="text-meta text-ink-muted">Kept on the approval with your decision. Approving or declining both need one.</p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" variant="primary" loading={busy === "approve"} disabled={!why || !!busy} onClick={() => void decide("approve")} data-testid="admin-approval-approve">
              Approve
            </Button>
            <Button size="sm" variant="outline" loading={busy === "decline"} disabled={!why || !!busy} onClick={() => void decide("decline")} data-testid="admin-approval-decline">
              Decline
            </Button>
          </div>
        </div>
      )}

      {error && (
        <p role="alert" className="break-words text-ui text-danger-ink" data-testid="admin-approval-error">
          {error}
        </p>
      )}
    </article>
  );
}
