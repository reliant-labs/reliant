// Copyright (c) 2025 Reliant Labs

/**
 * The React wiring of services/secretRequests.ts: control-plane's
 * DecideCredentialRequest as the signed-in person (the generated
 * SecretStoreService call), the environment's step-up gate, and reliant's
 * approve / deny. The gate is returned so the caller renders its dialog.
 */

import { useCallback, useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";

import type { SecretRequestCard } from "@/gen/reliant/v1/approval_pb";
import { secretStoreServiceMutations } from "@/hooks/controlplane/secret-store-service-hooks_gen";
import { useInboxApprovalActions } from "@/hooks/approval-queries";
import { inboxServiceKeys } from "@/hooks/inbox-service-hooks_gen";
import { isStepUpCancelled, useStepUpGate, type StepUpGate } from "@/components/Forge/Secrets/useStepUpGate";
import { decideSecretRequest, SecretDecisionError, type SecretDecision } from "@/services/secretRequests";

export interface SecretRequestDecision {
  gate: StepUpGate;
  busy: boolean;
  /** The last decision's failure, or a notice it closed with. */
  error: string | null;
  notice: string | null;
  /**
   * Resolves true when the card was closed by this decision. `quiet` keeps a
   * failure off the card (an automatic attempt leaves it open for others).
   * `value` answers a provide request on approve; it is passed straight to
   * control-plane and never held in state, a query or the MutationCache.
   */
  decide(decision: SecretDecision, options?: { quiet?: boolean; value?: string }): Promise<boolean>;
}

export function useSecretRequestDecision(card: SecretRequestCard, approvalId: string): SecretRequestDecision {
  const queryClient = useQueryClient();
  const writes = useMemo(() => secretStoreServiceMutations(queryClient), [queryClient]);
  const approvals = useInboxApprovalActions();
  const gate = useStepUpGate(card.environmentId || null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  const decide = useCallback(
    async (decision: SecretDecision, options?: { quiet?: boolean; value?: string }) => {
      setBusy(true);
      setError(null);
      setNotice(null);
      try {
        const result = await decideSecretRequest(
          {
            decideCredentialRequest: (req) => writes.decideCredentialRequest(req),
            withStepUp: gate.run,
            approve: (id) => approvals.approve(id),
            deny: (id) => approvals.deny(id),
          },
          card,
          approvalId,
          decision,
          options?.value,
        );
        setNotice(result.notice);
        void queryClient.invalidateQueries({ queryKey: inboxServiceKeys.all });
        return true;
      } catch (err) {
        const cause = err instanceof SecretDecisionError ? err.cause : err;
        // The message is ours (SecretDecisionError) and never holds the value.
        // Closing the step-up dialog is a choice, not a failure.
        if (!isStepUpCancelled(cause) && !options?.quiet) setError(err instanceof Error ? err.message : String(err));
        return false;
      } finally {
        setBusy(false);
      }
    },
    [writes, gate.run, approvals, card, approvalId, queryClient],
  );

  return { gate, busy, error, notice, decide };
}
