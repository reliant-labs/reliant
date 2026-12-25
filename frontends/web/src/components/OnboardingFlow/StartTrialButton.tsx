/**
 * The click that takes the free sandbox trial.
 *
 * It claims, re-reads what the claim changed (compute eligibility and the
 * wallet), and records the plan with both legs settled by the claim's own
 * answer, so a lagging read cannot put a purchase screen in the way. The
 * machine itself is still created at the commit point (FinishStep,
 * commitLaunchPlan), which also connects Reliant AI.
 *
 * Its own component so that nothing here is mounted unless a trial is offered.
 */
import { useState } from "react";
import { Loader2 } from "lucide-react";

import { trialRefusalOf } from "@/components/SandboxTrial/trialCopy";
import { trialViewOf, type TrialRefusal } from "@/components/SandboxTrial/trialView";
import { useClaimSandboxTrial } from "@/hooks/controlplane/billing-service-hooks_gen";
import { trackEvent } from "@/lib/analytics";
import { logger } from "@/lib/logger";

import type { LaunchPlan } from "./types";
import { useOnboardingFacts } from "./useOnboardingFacts";

export interface TrialFailure {
  /** The server's reason, when it gave one the trial knows. */
  refusal: TrialRefusal | null;
}

export function StartTrialButton({
  resuming,
  label,
  className,
  updatePlan,
  onStart,
  onFail,
}: {
  /** The trial was claimed earlier: its credit may already be spent. */
  resuming: boolean;
  label: string;
  className: string;
  updatePlan: (updates: Partial<LaunchPlan>) => Promise<void> | void;
  onStart: () => void;
  onFail: (failure: TrialFailure) => void;
}) {
  const claim = useClaimSandboxTrial();
  const { refetch } = useOnboardingFacts();
  const [starting, setStarting] = useState(false);

  const start = async () => {
    setStarting(true);
    onStart();
    try {
      const view = trialViewOf((await claim.mutateAsync({})).status);
      if (view.kind !== "active") throw new Error("the claim returned no live trial");
      const facts = await refetch();
      // Reliant's models only when there is credit to run them on. Otherwise
      // the model step asks, and says why.
      const onCredit = view.aiCreditCents > 0 && (!resuming || facts.walletFunded);
      trackEvent("onboarding_compute_selected", { compute: "trial" });
      await updatePlan({
        compute: "cloud_free_trial",
        computePlanId: undefined,
        computeSettled: true,
        // Straight to a chat: with this intent derivation skips the brief
        // offer and the "what first" question (isTrialStart).
        intent: "chat",
        brief: undefined,
        modelProvider: onCredit ? "reliant_credits" : undefined,
        creditSettled: onCredit ? true : undefined,
        aiCreditCents: undefined,
        localPath: undefined,
        projectName: undefined,
      });
    } catch (err) {
      logger.warn("[StartTrialButton] could not start the trial", err);
      setStarting(false);
      onFail({ refusal: trialRefusalOf(err) });
    }
  };

  return (
    <button type="button" onClick={() => void start()} disabled={starting} className={className}>
      {starting && <Loader2 className="h-4 w-4 animate-spin" aria-hidden />}
      {starting ? "Starting your trial…" : label}
    </button>
  );
}
