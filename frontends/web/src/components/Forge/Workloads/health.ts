// Copyright (c) 2025 Reliant Labs

/**
 * How the server's workload verdict (WorkloadHealth) reads on screen: one
 * dot tone and one word per verdict, shared by every surface that shows a
 * workload's health — the Overview, the workload page and the Observability
 * home — so none of them can word it differently.
 */

import type { StatusTone } from "@/components/forge-ui/status";
import type { Workload, WorkloadHealth } from "@/services/controlPlane/observability/types";

export const HEALTH_STATUS: Record<WorkloadHealth, { tone: StatusTone; label: string }> = {
  healthy: { tone: "success", label: "Healthy" },
  degraded: { tone: "warning", label: "Degraded" },
  crash_looping: { tone: "danger", label: "Crash-looping" },
  pending: { tone: "neutral", label: "Pending" },
  suspended: { tone: "neutral", label: "Suspended" },
  unknown: { tone: "neutral", label: "Unknown" },
};

/** A workload the platform scaled to zero for inactivity: SUSPENDED on the wire, never a stop. */
export const ASLEEP_STATUS = { tone: "neutral", label: "Asleep" } as const satisfies { tone: StatusTone; label: string };

/** What isAsleep reads: the verdict, its sentence, and the structured reason when the control plane sends one. */
export type SleepInput = Pick<Workload, "health" | "healthReason" | "suspendReason">;

/**
 * Whether the server's SUSPENDED verdict is scale-to-zero sleep, on the
 * surfaces that read only the observability verdict (the deploy ledger's
 * reason, runStateVocabulary, is the same fact elsewhere).
 *
 * The structured `suspendReason` decides whenever the control plane names one.
 * A control plane that predates the field sends none ("unspecified"), and only
 * then is the plain-language reason its workloadhealth writes for a sleeping
 * workload ("Sleeping: nothing used it for a while, and it wakes on its next
 * visit") matched instead. The wording match is that fallback alone: keep it
 * until no supported control plane lacks the field.
 */
export function isAsleep(workload: SleepInput): boolean {
  const reason = workload.suspendReason ?? "unspecified";
  if (reason !== "unspecified") return reason === "sleeping";
  return workload.health === "suspended" && /^sleeping\b/i.test(workload.healthReason.trim());
}

/** The verdict's dot and word: HEALTH_STATUS, except that a sleeping workload reads "Asleep", not "Suspended". */
export function healthStatusOf(workload: SleepInput): { tone: StatusTone; label: string } {
  return isAsleep(workload) ? ASLEEP_STATUS : HEALTH_STATUS[workload.health];
}
