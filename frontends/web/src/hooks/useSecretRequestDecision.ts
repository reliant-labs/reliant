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
<<<<<<< HEAD
  /**
   * Resolves true when the card was closed by this decision. `quiet` keeps a
   * failure off the card (an automatic attempt leaves it open for others).
   */
  decide(decision: SecretDecision, options?: { quiet?: boolean }): Promise<boolean>;
=======
  /** Resolves true when the card was closed by this decision. */
  decide(decision: SecretDecision): Promise<boolean>;
>>>>>>> refs/remotes/origin/main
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
<<<<<<< HEAD
    async (decision: SecretDecision, options?: { quiet?: boolean }) => {
=======
    async (decision: SecretDecision) => {
>>>>>>> refs/remotes/origin/main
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
        );
        setNotice(result.notice);
        void queryClient.invalidateQueries({ queryKey: inboxServiceKeys.all });
        return true;
      } catch (err) {
        const cause = err instanceof SecretDecisionError ? err.cause : err;
        // Closing the step-up dialog is a choice, not a failure.
<<<<<<< HEAD
        if (!isStepUpCancelled(cause) && !options?.quiet) setError(err instanceof Error ? err.message : String(err));
=======
        if (!isStepUpCancelled(cause)) setError(err instanceof Error ? err.message : String(err));
>>>>>>> refs/remotes/origin/main
        return false;
      } finally {
        setBusy(false);
      }
    },
    [writes, gate.run, approvals, card, approvalId, queryClient],
  );

  return { gate, busy, error, notice, decide };
}
