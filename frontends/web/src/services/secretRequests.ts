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
<<<<<<< HEAD
 * Approving a provide request may carry the value the approver typed. It goes
 * to control-plane only (the secret's next version, attributed to them), is
 * never part of an error message, and is not kept here past the call.
 *
=======
>>>>>>> refs/remotes/origin/main
 * Pure of React: the clients come in as `SecretDecisionDeps`.
 */

import { Code, ConnectError } from "@connectrpc/connect";

import { CredentialDecision } from "@/gen/controlplane/services/secret_store/v1/secret_store_pb";
import type { SecretRequestCard } from "@/gen/reliant/v1/approval_pb";
import { hasErrorReason } from "@/lib/errorReasons";

export const STALE_REQUEST_NOTICE = "The workflow changed since this request; the next run files a new one.";
export const NOT_ADMIN_MESSAGE = "Only an owner or admin of the organization can decide this.";
<<<<<<< HEAD
export const NO_VALUE_YET_MESSAGE = "The secret has no value yet: type one to approve.";
export const VALUE_REJECTED_MESSAGE = "control-plane refused the value.";

/** control-plane's cap on a provided value, in UTF-8 bytes. */
export const MAX_PROVIDED_VALUE_BYTES = 64 * 1024;

/** The UTF-8 size of a value an approver typed. */
export function providedValueBytes(value: string): number {
  return new TextEncoder().encode(value).length;
}
=======
>>>>>>> refs/remotes/origin/main

export interface SecretDecisionDeps {
  /** control-plane SecretStoreService.DecideCredentialRequest, as the signed-in person. */
  decideCredentialRequest(req: {
    environmentId: string;
    requestId: string;
    decision: CredentialDecision;
    reviewedDigest: string;
<<<<<<< HEAD
    /** Only on approving a provide request: the secret's next version. */
    value?: string;
=======
>>>>>>> refs/remotes/origin/main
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

<<<<<<< HEAD
function isNotFound(err: unknown): boolean {
  return err instanceof ConnectError && err.code === Code.NotFound;
}

=======
>>>>>>> refs/remotes/origin/main
export async function decideSecretRequest(
  deps: SecretDecisionDeps,
  card: SecretRequestCard,
  approvalId: string,
  decision: SecretDecision,
<<<<<<< HEAD
  value?: string,
): Promise<SecretDecisionResult> {
  // A value is only ever the answer to a provide request, and only on approve;
  // control-plane refuses it anywhere else, so passing one is a caller bug.
  if (value !== undefined && (decision !== "approve" || card.kind !== "provide")) {
    throw new Error("decideSecretRequest: a value is only sent when approving a provide request");
  }
  const providing = value !== undefined && value !== "";
  if (providing && providedValueBytes(value) > MAX_PROVIDED_VALUE_BYTES) {
    throw new SecretDecisionError("The value is larger than 64 KiB.", null);
  }
=======
): Promise<SecretDecisionResult> {
>>>>>>> refs/remotes/origin/main
  const decide = () =>
    deps.decideCredentialRequest({
      environmentId: card.environmentId,
      requestId: card.requestId,
      decision: decision === "approve" ? CredentialDecision.APPROVE : CredentialDecision.DENY,
      reviewedDigest: decision === "approve" ? (card.workflow?.definitionDigest ?? "") : "",
<<<<<<< HEAD
      ...(providing ? { value } : {}),
=======
>>>>>>> refs/remotes/origin/main
    });
  try {
    // A denial never needs a step-up: refusing a secret cannot leak one.
    await (decision === "approve" ? deps.withStepUp(decide) : decide());
  } catch (err) {
    if (hasErrorReason(err, "credential_request_stale")) {
      return { notice: STALE_REQUEST_NOTICE };
    } else if (!hasErrorReason(err, "credential_request_not_pending")) {
<<<<<<< HEAD
      // Approving a provide with no value grants the current one: NOT_FOUND
      // there means the secret has none yet.
      if (card.kind === "provide" && decision === "approve" && !providing && isNotFound(err)) {
        throw new SecretDecisionError(NO_VALUE_YET_MESSAGE, err);
      }
      const message = isForbidden(err) ? NOT_ADMIN_MESSAGE : messageOf(err);
      // Never show the value back, even if a server echoed it.
      throw new SecretDecisionError(providing && message.includes(value) ? VALUE_REJECTED_MESSAGE : message, err);
=======
      throw new SecretDecisionError(isForbidden(err) ? NOT_ADMIN_MESSAGE : messageOf(err), err);
>>>>>>> refs/remotes/origin/main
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
