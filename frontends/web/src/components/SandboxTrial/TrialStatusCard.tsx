// Copyright (c) 2026 Reliant Labs

/**
 * A live free sandbox trial on the billing screens: hours left, the end date
 * and about when the files go. Renders nothing without one.
 */
import { trialFilesEstimate, trialTimeLeft } from "./trialCopy";
import { useSandboxTrial, useViewingOtherOrg } from "./useSandboxTrial";

export function TrialStatusCard() {
  const { view } = useSandboxTrial();
  const otherOrg = useViewingOtherOrg();
  if (view.kind !== "active" || otherOrg) return null;
  const files = trialFilesEstimate(view);
  return (
    <section
      aria-label="Free cloud trial"
      data-testid="trial-status-card"
      className="rounded-lg border border-border bg-card px-4 py-3"
    >
      <h3 className="text-sm font-medium text-foreground">Free cloud trial</h3>
      <p className="text-sm text-foreground">{trialTimeLeft(view)}</p>
      {files && <p className="text-xs text-muted-foreground">{files}</p>}
    </section>
  );
}
