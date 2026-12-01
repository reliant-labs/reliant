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

/**
 * Whether the server's SUSPENDED verdict is scale-to-zero sleep. The
 * observability Workload carries no structured suspend reason, only the
 * plain-language one control-plane's workloadhealth writes for a sleeping
 * workload ("Sleeping: nothing used it for a while, and it wakes on its next
 * visit"). The deploy ledger's reason (runStateVocabulary) is exact; this is
 * the same fact on the surfaces that only read the observability verdict.
 */
export function isAsleep(workload: Pick<Workload, "health" | "healthReason">): boolean {
  return workload.health === "suspended" && /^sleeping\b/i.test(workload.healthReason.trim());
}

/** The verdict's dot and word: HEALTH_STATUS, except that a sleeping workload reads "Asleep", not "Suspended". */
export function healthStatusOf(workload: Pick<Workload, "health" | "healthReason">): { tone: StatusTone; label: string } {
  return isAsleep(workload) ? ASLEEP_STATUS : HEALTH_STATUS[workload.health];
}
