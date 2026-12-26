/**
 * The trial's part of the machine step's state: whether it is on offer, whether
 * it is the selected answer, and why there is none.
 */
import { useState } from "react";

import { HIDDEN_TRIAL, type TrialRefusal, type TrialView } from "@/components/SandboxTrial/trialView";
import { useBoundedWait, useSandboxTrial } from "@/components/SandboxTrial/useSandboxTrial";

import type { TrialFailure } from "./StartTrialButton";

/** How long the step holds for the status before showing itself without a trial. */
export const TRIAL_STATUS_WAIT_MS = 2_500;

/** Refusals after which the row is not worth clicking again. */
const CLOSES_THE_OFFER: ReadonlySet<TrialRefusal> = new Set([
  "sandbox_trial_off",
  "sandbox_trial_already_used",
  "sandbox_trial_has_compute",
  "email_unverified",
]);

export function useTrialChoice({
  enabled,
  preselect,
}: {
  enabled: boolean;
  /** Lead with the trial: a browser whose owner has not answered yet. */
  preselect: boolean;
}) {
  const trial = useSandboxTrial({ enabled });
  const wait = useBoundedWait(trial.loading, TRIAL_STATUS_WAIT_MS);
  // Past the wait the step is on screen: a late answer is dropped rather than
  // moving it under the person.
  const read: TrialView = wait.expired ? HIDDEN_TRIAL : trial.view;

  const [picked, setPicked] = useState<boolean | null>(null);
  const [failure, setFailure] = useState<TrialFailure | null>(null);
  // What was on screen at the click, held while the claim changes the status.
  const [claiming, setClaiming] = useState<TrialView | null>(null);

  const view = claiming ?? read;
  const closed = !!failure?.refusal && CLOSES_THE_OFFER.has(failure.refusal);
  const offer = enabled && !closed && (view.kind === "offer" || view.kind === "active") ? view : null;

  return {
    holding: wait.holding,
    offer,
    selected: offer !== null && (picked ?? preselect),
    // Not while claiming: the answer is on its way and will be acted on.
    select: (on: boolean) => {
      if (!claiming) setPicked(on);
    },
    refusal: failure?.refusal ?? (view.kind === "blocked" ? view.refusal : null),
    /** A claim that failed for no reason the trial knows. */
    failed: failure !== null && failure.refusal === null,
    start: () => {
      setClaiming(read);
      setFailure(null);
    },
    fail: (next: TrialFailure) => {
      setClaiming(null);
      setFailure(next);
      void trial.refetch();
    },
    checkAgain: () => {
      setFailure(null);
      void trial.refetch();
    },
  };
}
