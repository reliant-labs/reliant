/**
 * The free sandbox trial on the machine step: its row in the list, and the
 * note that says why there is no trial.
 */
import { CheckCircle2 } from "lucide-react";

import {
  TRIAL_REFUSALS,
  trialFilesEstimate,
  trialOfferCredit,
  trialOfferTerms,
  trialTimeLeft,
} from "@/components/SandboxTrial/trialCopy";
import type { TrialActive, TrialOffer, TrialRefusal } from "@/components/SandboxTrial/trialView";
import { cn } from "@/lib/utils";

// Same geometry as the step's other rows (ComputeStep, PlanTileRow).
export function TrialRow({
  trial,
  selected,
  onSelect,
}: {
  trial: TrialOffer | TrialActive;
  selected: boolean;
  onSelect: () => void;
}) {
  return (
    <button
      type="button"
      onClick={onSelect}
      aria-pressed={selected}
      data-testid="compute-trial-option"
      className={cn(
        "flex w-full min-w-0 items-center justify-between gap-4 rounded-lg border px-4 py-3 text-left transition-colors",
        selected
          ? "border-primary bg-primary/10"
          : "border-border bg-background hover:border-primary/40 hover:bg-muted/50",
      )}
    >
      <span className="min-w-0">
        <span className="flex items-center gap-2 text-sm font-medium text-foreground">
          {trial.kind === "offer" ? "Free cloud trial" : "Your free cloud trial"}
          {selected && <CheckCircle2 className="h-4 w-4 text-primary-ink" />}
        </span>
        {trial.kind === "offer" ? (
          <>
            <span className="block text-xs text-muted-foreground">
              A Reliant Cloud sandbox with nothing to install.{" "}
              {trialOfferTerms(trial)}
            </span>
            <span className="block text-xs text-muted-foreground">{trialOfferCredit(trial)}</span>
          </>
        ) : (
          <span className="block text-xs text-muted-foreground">
            {trialTimeLeft(trial)} {trialFilesEstimate(trial)}
          </span>
        )}
      </span>
      <span className="flex-shrink-0 text-sm font-medium text-foreground">Free</span>
    </button>
  );
}

export function TrialNote({
  refusal,
  onCheckAgain,
}: {
  refusal: TrialRefusal;
  onCheckAgain: () => void;
}) {
  const { what, next } = TRIAL_REFUSALS[refusal];
  return (
    <div
      role="status"
      data-testid="compute-trial-note"
      className="rounded-lg border border-border/60 bg-background px-4 py-3 text-xs leading-relaxed"
    >
      <p className="font-medium text-foreground">{what}</p>
      <p className="text-muted-foreground">
        {next}
        {refusal === "email_unverified" && (
          <>
            {" "}
            <button
              type="button"
              onClick={onCheckAgain}
              className="font-medium text-primary-ink underline-offset-2 hover:underline"
            >
              Check again
            </button>
          </>
        )}
      </p>
    </div>
  );
}
