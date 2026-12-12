// Copyright (c) 2025 Reliant Labs

/**
 * A workflow's request to use a secret of the hosted secret store, as the
 * org's owners and admins decide it: in the Inbox, and as the chat's
 * approval card. Where the secret goes (its hosts) comes first, since that is
 * what an approval sends it to.
 *
 * Approve / Deny run the one-press decision (services/secretRequests.ts): the
 * person's own browser decides at control-plane, then reliant closes the
 * card. The reason is the requester's text and is shown as plain text only.
 *
 * A request filed by a workflow save the person just approved (toolCallId
 * with a live intent, lib/secretRequestIntents) is approved once on its own;
 * a provide request never is.
<<<<<<< HEAD
 *
 * A provide request's approver may type the value under the hosts. It is
 * write-only: sent to control-plane's secret store on approve and cleared
 * from state as the decision starts, never logged, cached or shown again.
 */

import { useEffect, useId, useState, type ReactNode } from "react";
=======
 */

import { useEffect, type ReactNode } from "react";
>>>>>>> refs/remotes/origin/main

import { StepUpDialog } from "@/components/Forge/Secrets/StepUpDialog";
import { SecretRequestCardStatus, type SecretRequestCard as SecretRequestCardData } from "@/gen/reliant/v1/approval_pb";
import { useSecretRequestDecision } from "@/hooks/useSecretRequestDecision";
import { formatAbsoluteTime } from "@/lib/relativeTime";
import { consumeSecretRequestIntent } from "@/lib/secretRequestIntents";
<<<<<<< HEAD
import { MAX_PROVIDED_VALUE_BYTES, providedValueBytes, type SecretDecision } from "@/services/secretRequests";
=======
import type { SecretDecision } from "@/services/secretRequests";
>>>>>>> refs/remotes/origin/main
import { ApprovalActions } from "./ApprovalActions";

export interface SecretRequestCardProps {
  card: SecretRequestCardData;
  /** The reliant approval that closes with the decision. */
  approvalId: string;
  /** Called once the card closed by this person's decision. */
  onDecided?: (decision: SecretDecision) => void;
  /** Override the clock (tests). */
  now?: number;
}

const STATUS_LABEL: Partial<Record<SecretRequestCardStatus, string>> = {
  [SecretRequestCardStatus.APPROVED]: "Approved",
  [SecretRequestCardStatus.DENIED]: "Denied",
  [SecretRequestCardStatus.EXPIRED]: "Expired",
  [SecretRequestCardStatus.CANCELLED]: "Cancelled",
};

/** The workflow's name for copy. */
export function secretRequestWorkflowName(card: SecretRequestCardData): string {
  const wf = card.workflow;
  return wf?.displayName || wf?.path || wf?.workflowId || "A workflow";
}

/** True while the request can still be decided. */
export function isSecretRequestOpen(card: SecretRequestCardData, now: number = Date.now()): boolean {
  if (card.status !== SecretRequestCardStatus.PENDING) return false;
  const expires = card.expiresAt ? Date.parse(card.expiresAt) : NaN;
  return !Number.isFinite(expires) || expires > now;
}

function shortDigest(digest: string): string {
  return digest.replace(/^sha256:/, "").slice(0, 12);
}

function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="grid grid-cols-[8rem_1fr] gap-x-3 gap-y-0.5 max-sm:grid-cols-1">
      <dt className="text-meta text-muted-foreground">{label}</dt>
      <dd className="min-w-0 break-words text-ui text-foreground">{children}</dd>
    </div>
  );
}

export function SecretRequestCard({ card, approvalId, onDecided, now }: SecretRequestCardProps) {
  const { gate, busy, error, notice, decide } = useSecretRequestDecision(card, approvalId);
  const workflow = secretRequestWorkflowName(card);
  const open = isSecretRequestOpen(card, now);
  const status =
    card.status === SecretRequestCardStatus.PENDING && !open ? "Expired" : STATUS_LABEL[card.status];

<<<<<<< HEAD
  const valueId = useId();
  const [value, setValue] = useState("");
  const tooLarge = providedValueBytes(value) > MAX_PROVIDED_VALUE_BYTES;

  const act = async (decision: SecretDecision, quiet = false) => {
    // The value leaves state before the call: it lives only in this frame.
    const provided = card.kind === "provide" && decision === "approve" && value !== "" ? value : undefined;
    setValue("");
    if (await decide(decision, provided === undefined ? { quiet } : { quiet, value: provided })) onDecided?.(decision);
=======
  const act = async (decision: SecretDecision, quiet = false) => {
    if (await decide(decision, { quiet })) onDecided?.(decision);
>>>>>>> refs/remotes/origin/main
  };

  const autoApprove = open && (card.kind === "grant" || card.kind === "mint") && !!card.toolCallId;
  useEffect(() => {
    if (!autoApprove || !consumeSecretRequestIntent(card.toolCallId, card.requestId)) return;
    void act("approve", true);
    // Once per request: the intent is consumed above.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [autoApprove, card.toolCallId, card.requestId]);

  return (
    <div className="space-y-3" data-testid={`secret-request-${card.requestId}`}>
      <p className="text-ui text-foreground">
        {card.kind === "mint" ? (
          <>
            {workflow} asks for a minted control-plane token in{" "}
            <span className="font-mono">{card.secretName}</span>.
          </>
        ) : (
          <>
            {workflow} asks to use the secret <span className="font-mono">{card.secretName}</span>.
          </>
        )}
      </p>
      {card.kind === "provide" && (
        <p className="text-ui text-muted-foreground">
<<<<<<< HEAD
          An approver supplies the value. Approve grants the secret's current value unless you type a new one.
        </p>
      )}
=======
          An approver supplies the value. Approve grants the secret's current value.
        </p>
      )}

>>>>>>> refs/remotes/origin/main
      <dl className="space-y-1.5">
        <Field label="Sent only to">
          {card.hosts.length > 0 ? (
            <ul className="space-y-0.5">
              {card.hosts.map((host) => (
                <li key={host} className="font-mono font-medium">
                  {host}
                </li>
              ))}
            </ul>
          ) : (
            <span className="text-muted-foreground">No hosts named</span>
          )}
        </Field>
        {card.kind === "mint" && (
          <Field label="Mints">
            {card.scopes.length > 0 ? (
              <span className="font-mono">{card.scopes.join(", ")}</span>
            ) : (
              <span className="text-muted-foreground">No scopes named</span>
            )}
            {card.ttl && <span className="text-muted-foreground">, replaced every {card.ttl}</span>}
          </Field>
        )}
        <Field label="Secret">
          <span className="font-mono">{card.secretName}</span>
        </Field>
        <Field label="Environment">
          <span className="font-mono">{card.environment || card.environmentId}</span>
        </Field>
        <Field label="Workflow">
          {workflow}
          {card.workflow?.definitionDigest && (
            <span className="ml-2 font-mono text-meta text-muted-foreground" title={card.workflow.definitionDigest}>
              {shortDigest(card.workflow.definitionDigest)}
            </span>
          )}
        </Field>
        {card.reason && (
          <Field label="Reason">
            <span className="whitespace-pre-wrap">{card.reason}</span>
          </Field>
        )}
        {card.requestedAt && <Field label="Requested">{formatAbsoluteTime(card.requestedAt)}</Field>}
        {card.expiresAt && <Field label="Expires">{formatAbsoluteTime(card.expiresAt)}</Field>}
      </dl>
<<<<<<< HEAD
      {open && card.kind === "provide" && (
        <div className="space-y-1">
          <label htmlFor={valueId} className="block text-meta font-medium text-foreground">
            Value for <span className="font-mono">{card.secretName}</span>
          </label>
          <input
            id={valueId}
            type="password"
            value={value}
            onChange={(e) => setValue(e.target.value)}
            disabled={busy}
            /* new-password: browsers never offer to save it into a password manager. */
            autoComplete="new-password"
            spellCheck={false}
            aria-invalid={tooLarge || undefined}
            aria-describedby={`${valueId}-help`}
            className="w-full rounded-md border border-border bg-background px-3 py-1.5 font-mono text-ui text-foreground focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:text-muted-foreground"
          />
          <p id={`${valueId}-help`} className={tooLarge ? "text-meta text-destructive-ink" : "text-meta text-muted-foreground"}>
            {tooLarge
              ? "The value is larger than 64 KiB; control-plane refuses it."
              : "Sent only to the control plane's secret store; Reliant never stores it. Leave empty to grant the secret's current value."}
          </p>
        </div>
      )}
=======
>>>>>>> refs/remotes/origin/main
      {status && (
        <p className="text-ui text-muted-foreground" role="status">
          <span className="font-medium text-foreground">{status}</span>
          {card.decidedBy && ` by ${card.decidedBy}`}
        </p>
      )}
      {notice && (
        <p className="text-ui text-warning-ink" role="status">
          {notice}
        </p>
      )}
      {error && (
        <p className="text-ui text-destructive-ink" role="alert">
          {error}
        </p>
      )}
      {open && (
        <div className="flex justify-end">
          <ApprovalActions
            compact
            approveName={`Approve ${workflow} using ${card.secretName}`}
            denyName={`Deny ${workflow} using ${card.secretName}`}
<<<<<<< HEAD
            disabled={busy || tooLarge}
=======
            disabled={busy}
>>>>>>> refs/remotes/origin/main
            onApprove={() => void act("approve")}
            onDeny={() => void act("deny")}
          />
        </div>
      )}
      <StepUpDialog gate={gate} env={card.environment || card.environmentId} open={gate.isOpen} />
    </div>
  );
}
