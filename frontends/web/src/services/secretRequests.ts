// Copyright (c) 2025 Reliant Labs

/**
 * The one-press decision on a secret request (SecretRequestCard).
 *
 * Only a person decides, and control-plane proves it: the approver's own
 * browser calls control-plane's DecideCredentialRequest with their session
 * (control-plane refuses every token). Reliant never decides; its approval
 * only closes the card to the state it reads back from control-plane. So a
 * decision is two calls, in order:
 *
 *   1. control-plane DecideCredentialRequest (step-up for a protected
 *      environment, through the caller's gate, then retried once).
 *      - `credential_request_stale`: the workflow changed since the request.
 *        Nothing was decided and control-plane still holds it as pending, so
 *        the card stays open (it expires, or a person denies it); the next
 *        run files a request for the new version. Stop with a notice.
 *      - `credential_request_not_pending`: decided elsewhere. Go on.
 *   2. reliant ApprovalService approve / deny on the card's approval.
 *      `secret_request_still_pending` means step 1 did not land.
 *
 * Pure of React: the clients come in as `SecretDecisionDeps`.
 */

import { Code, ConnectError } from "@connectrpc/connect";

import { CredentialDecision } from "@/gen/controlplane/services/secret_store/v1/secret_store_pb";
import type { SecretRequestCard } from "@/gen/reliant/v1/approval_pb";
import { hasErrorReason } from "@/lib/errorReasons";

export const STALE_REQUEST_NOTICE = "The workflow changed since this request; the next run files a new one.";
export const NOT_ADMIN_MESSAGE = "Only an owner or admin of the organization can decide this.";

export interface SecretDecisionDeps {
  /** control-plane SecretStoreService.DecideCredentialRequest, as the signed-in person. */
  decideCredentialRequest(req: {
    environmentId: string;
    requestId: string;
    decision: CredentialDecision;
    reviewedDigest: string;
  }): Promise<unknown>;
  /**
   * Run a write behind the environment's step-up: when it is refused with
   * `step_up_required`, ask for a code and run it again once (useStepUpGate's
   * `run`). Rejects when the person closes the dialog.
   */
  withStepUp<T>(write: () => Promise<T>): Promise<T>;
  /** reliant ApprovalService.Approve. */
  approve(approvalId: string): Promise<void>;
  /** reliant ApprovalService.Deny. */
  deny(approvalId: string): Promise<void>;
}

export type SecretDecision = "approve" | "deny";

export interface SecretDecisionResult {
  /** Something the person should read instead of a closed card (a stale request). */
  notice: string | null;
}

/** A decision that failed, with the sentence to show. */
export class SecretDecisionError extends Error {
  constructor(message: string, cause: unknown) {
    super(message, { cause });
    this.name = "SecretDecisionError";
  }
}

function messageOf(err: unknown): string {
  if (err instanceof ConnectError) return err.rawMessage || err.message;
  return err instanceof Error ? err.message : String(err);
}

function isForbidden(err: unknown): boolean {
  return err instanceof ConnectError && (err.code === Code.PermissionDenied || err.code === Code.NotFound);
}

export async function decideSecretRequest(
  deps: SecretDecisionDeps,
  card: SecretRequestCard,
  approvalId: string,
  decision: SecretDecision,
): Promise<SecretDecisionResult> {
  const decide = () =>
    deps.decideCredentialRequest({
      environmentId: card.environmentId,
      requestId: card.requestId,
      decision: decision === "approve" ? CredentialDecision.APPROVE : CredentialDecision.DENY,
      reviewedDigest: decision === "approve" ? (card.workflow?.definitionDigest ?? "") : "",
    });
  try {
    // A denial never needs a step-up: refusing a secret cannot leak one.
    await (decision === "approve" ? deps.withStepUp(decide) : decide());
  } catch (err) {
    if (hasErrorReason(err, "credential_request_stale")) {
      return { notice: STALE_REQUEST_NOTICE };
    } else if (!hasErrorReason(err, "credential_request_not_pending")) {
      throw new SecretDecisionError(isForbidden(err) ? NOT_ADMIN_MESSAGE : messageOf(err), err);
    }
  }
  try {
    if (decision === "approve") await deps.approve(approvalId);
    else await deps.deny(approvalId);
  } catch (err) {
    throw new SecretDecisionError(messageOf(err), err);
  }
  return { notice: null };
}
