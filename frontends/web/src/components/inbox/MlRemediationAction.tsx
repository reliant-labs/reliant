// Copyright (c) 2026 Reliant Labs

/**
 * An ML remediation proposal's decision (forge docs/proposals/ml-remediation.md
 * §7.4): the planner proposed an action for the org's fleet — cordon a node
 * with a failing GPU, replace a run's pods, resume it — and a member approves
 * or declines it on the control plane (MlRemediationService).
 *
 * RECOMMEND MODE (§3.2 R4): Approve records the decision and answers the
 * commands to run, each kubectl with an explicit --context. Nothing runs in
 * the cluster: the person copies and runs them. The row keeps the commands on
 * screen until they say Done, then leaves. In ACT MODE the cluster's executor can
 * carry an approved action out. Whether it does (its budget may be 0, it may
 * be halted) is not known here, so the row says what can happen and promises
 * nothing. A mode this client does not know is named as unknown. Decline asks
 * why (the control plane requires a reason) and puts the finding back to open.
 *
 * Someone else deciding it first, or the proposal expiring, comes back as
 * FailedPrecondition or NotFound: the row says so and leaves, like any other
 * Inbox action that lost the race.
 */

import { useId, useState } from "react";
import { Code, ConnectError } from "@connectrpc/connect";
import { useQueryClient } from "@tanstack/react-query";

import type { InboxMlRemediation } from "@/gen/reliant/v1/inbox_pb";
import { forgetApprovedMl, retainApprovedMl, useApprovedMlRemediations, removeInboxItems } from "@/hooks/inbox-queries";
import { approveMlRemediation, declineMlRemediation } from "@/services/controlPlane/ml/remediationApi";
import { orgPath } from "@/components/Forge/Console/paths";
import { CopyButton } from "@/components/Forge/Ml/Recommendations/CopyCommand";
import Button from "@/components/forge-ui/button";
import { formatRelativeTime } from "@/lib/relativeTime";
import { currentSessionOwner, isCurrentSessionOwner } from "@/lib/auth/sessionOwner";

const ACTION_LABEL: Record<string, string> = {
  cordon_node: "Cordon node",
  replace: "Replace pods",
  resume: "Resume run",
  rewind: "Rewind run",
};

const RULE_LABEL: Record<string, string> = {
  gpu_error: "GPU error",
  node_lost: "node lost",
  loss_spike: "loss spike",
};

/** "Cordon node", or the planner's own word for an action this client does not know. */
export function mlActionLabel(action: string): string {
  return ACTION_LABEL[action] ?? action.replace(/_/g, " ");
}

/** The row's name: what it proposes, on what. "Cordon node gpu-node-7". */
export function mlRemediationSubject(p: InboxMlRemediation): string {
  return [mlActionLabel(p.action), p.subjectName].filter(Boolean).join(" ");
}

/** The row's detail: "GPU error · cluster gpu-east (prod) · run research/llama-ft · expires in 20 minutes". */
export function mlRemediationDetail(p: InboxMlRemediation, now: number = Date.now()): string {
  const parts: string[] = [];
  if (p.rule) parts.push(sentence(RULE_LABEL[p.rule] ?? p.rule.replace(/_/g, " ")));
  if (p.clusterId) parts.push(`cluster ${p.clusterId}${p.env ? ` (${p.env})` : ""}`);
  if (p.subjectKind === "Node" && p.subjectName) parts.push(`node ${p.subjectName}`);
  if (p.runName) parts.push(`run ${p.runNamespace ? `${p.runNamespace}/` : ""}${p.runName}`);
  if (p.expiresAt) parts.push(`expires ${formatRelativeTime(p.expiresAt, now)}`);
  return parts.join(" · ");
}

function sentence(text: string): string {
  return text.charAt(0).toUpperCase() + text.slice(1);
}

/** What an approval does, by the mode the action was planned under: before it, and once it is given. */
function approvalText(mode: string): { before: string; after: string } {
  switch (mode) {
    case "recommend":
      return {
        before: "Recommend mode: approving shows the commands; nothing runs.",
        after: "Approved. Nothing runs in your cluster in recommend mode: run these yourself, in the context each names.",
      };
    case "act":
      return {
        before: "Act mode: once you approve, the cluster's executor can carry this out in your cluster.",
        after:
          "Approved. The cluster's executor can carry this out now, unless its policy allows no actions or it is halted. Check the cluster before you run anything yourself.",
      };
    default:
      return {
        before: "It isn't known whether approving runs something in your cluster. Approve only if it may.",
        after: "Approved. It isn't known whether something now runs in your cluster. Check the cluster before you run anything yourself.",
      };
  }
}

/** The kube context a command names (`--context prod-east` or `--context=prod-east`), or "". */
export function commandContext(command: string): string {
  return /--context(?:=|\s+)(\S+)/.exec(command)?.[1] ?? "";
}

/**
 * The finding the proposal was made for, in ML Recommendations of the
 * proposal's own org (its slug), whatever org the Inbox is showing. An older
 * server sends no slug: the tab's org, as before.
 */
export function mlFindingHref(findingId: string, orgSlug = ""): string {
  const base = orgPath({ kind: "ml", view: "recommendations" }, orgSlug ? { org: orgSlug } : undefined);
  return findingId ? `${base}?sel=${encodeURIComponent(findingId)}` : base;
}

function errorText(error: unknown): string {
  if (error instanceof ConnectError) return error.rawMessage || error.message;
  return error instanceof Error ? error.message : String(error);
}

function alreadyDecided(error: unknown): boolean {
  return error instanceof ConnectError && (error.code === Code.FailedPrecondition || error.code === Code.NotFound);
}

const HANDLED_MS = 2000;

type Phase =
  | { kind: "idle" }
  | { kind: "declining" }
  | { kind: "approved"; commands: string[] }
  | { kind: "handled"; text: string };

export function MlRemediationAction({ itemId, proposal }: { itemId: string; proposal: InboxMlRemediation }) {
  const queryClient = useQueryClient();
  const reasonId = useId();
  const approved = useApprovedMlRemediations()[itemId];
  const [localPhase, setPhase] = useState<Phase>({ kind: "idle" });
  const phase: Phase = approved ? { kind: "approved", commands: approved.commands } : localPhase;
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const approval = approvalText(proposal.mode);

  const leave = () => {
    forgetApprovedMl(itemId, queryClient);
    removeInboxItems([itemId], queryClient);
  };
  const lost = (err: unknown) => {
    if (alreadyDecided(err)) {
      setPhase({ kind: "handled", text: `Already decided or expired: ${errorText(err)}` });
      window.setTimeout(leave, HANDLED_MS);
      return true;
    }
    return false;
  };

  async function approve() {
    const owner = currentSessionOwner();
    setBusy(true);
    setError("");
    try {
      const { commands } = await approveMlRemediation(proposal.orgId, proposal.actionId);
      if (!isCurrentSessionOwner(owner)) return;
      retainApprovedMl(itemId, proposal, commands, queryClient);
    } catch (err) {
      if (!isCurrentSessionOwner(owner)) return;
      if (!lost(err)) setError(`Could not approve: ${errorText(err)}`);
    } finally {
      setBusy(false);
    }
  }

  async function decline() {
    const why = reason.trim();
    if (!why) return;
    setBusy(true);
    setError("");
    try {
      await declineMlRemediation(proposal.orgId, proposal.actionId, why);
      leave();
    } catch (err) {
      if (!lost(err)) setError(`Could not decline: ${errorText(err)}`);
    } finally {
      setBusy(false);
    }
  }

  if (phase.kind === "handled") {
    return (
      <p role="status" className="text-xs text-muted-foreground">
        {phase.text}
      </p>
    );
  }

  return (
    <div className="w-full max-w-2xl space-y-2 text-xs" data-testid="ml-remediation-action">
      {proposal.reason && <p className="text-muted-foreground">{proposal.reason}</p>}
      {phase.kind === "approved" ? (
        <div className="space-y-2" data-testid="ml-remediation-commands">
          <p role="status" className="font-medium text-foreground">
            {approval.after}
          </p>
          {phase.commands.length === 0 && <p className="text-muted-foreground">The control plane returned no commands.</p>}
          {phase.commands.map((command, i) => {
            const context = commandContext(command);
            return (
              <figure key={i} className="min-w-0 space-y-1">
                <figcaption className="flex items-center justify-between gap-2 text-muted-foreground">
                  <span>{context ? `In context ${context}` : "No --context named: check your current context first"}</span>
                  <CopyButton text={command} label="Copy" testId={`ml-remediation-copy-${i}`} />
                </figcaption>
                <pre className="overflow-x-auto whitespace-pre rounded-md border border-border/60 bg-background px-3 py-2 font-mono text-code text-foreground">
                  {command}
                </pre>
              </figure>
            );
          })}
          <Button size="sm" variant="outline" onClick={leave}>
            Done
          </Button>
        </div>
      ) : phase.kind === "declining" ? (
        <div className="space-y-2">
          <label htmlFor={reasonId} className="block font-medium text-foreground">
            Why decline it?
          </label>
          <textarea
            id={reasonId}
            value={reason}
            maxLength={2000}
            rows={2}
            onChange={(e) => setReason(e.target.value)}
            className="block w-full rounded-md border border-border bg-background px-2 py-1 text-sm text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          />
          <div className="flex flex-wrap gap-2">
            <Button size="sm" variant="outline" disabled={busy || !reason.trim()} onClick={() => void decline()}>
              {busy ? "Declining…" : "Decline"}
            </Button>
            <Button size="sm" variant="ghost" disabled={busy} onClick={() => setPhase({ kind: "idle" })}>
              Cancel
            </Button>
          </div>
        </div>
      ) : (
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" disabled={busy} onClick={() => void approve()}>
            {busy ? "Approving…" : "Approve"}
          </Button>
          <Button size="sm" variant="outline" disabled={busy} onClick={() => setPhase({ kind: "declining" })}>
            Decline…
          </Button>
          <a
            href={mlFindingHref(proposal.findingId, proposal.orgSlug)}
            className="rounded-sm font-medium text-foreground underline-offset-2 hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            {proposal.findingId ? "View finding" : "Open ML Recommendations"}
          </a>
          <span className="text-muted-foreground">{approval.before}</span>
        </div>
      )}
      {error && (
        <p role="alert" className="break-words text-destructive">
          {error}
        </p>
      )}
    </div>
  );
}
