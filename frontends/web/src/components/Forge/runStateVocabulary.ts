// Copyright (c) 2025 Reliant Labs

/**
 * RUN-STATE WORDS: what a hosted workload's declared run state (what its owner
 * asked for) and observed state (what the platform confirmed) add up to.
 *
 * The control plane reports WHY a workload is suspended (suspend_reason, read
 * off the tier CR's Suspended condition), and that is used whenever it is
 * present. Only when it is absent (an older control plane) are the owner's stop
 * and a billing suspension told apart by inference from the pair:
 *
 *   suspend_reason claimable_expired            the platform expired an
 *                                               unclaimed preview; claiming
 *                                               it is the fix, not Start
 *   suspend_reason sleeping                     asleep (scale-to-zero): nothing
 *                                               used it for its idle window; the
 *                                               next request wakes it, and so
 *                                               does "Wake now". Not a stop,
 *                                               not billing: nobody has to act
 *   declared suspended + observed suspended     the owner stopped it
 *   declared suspended + still running          stopping (converging)
 *   declared running   + observed suspended     billing — the platform holds
 *                                               it down; the server's own
 *                                               explanation is in last_error —
 *                                               unless there is no explanation
 *                                               yet, which is a start in flight
 *   declared running   + not yet ready          starting
 */

import type { WakeOutcome } from "@/services/forge/cloudEnvs";
import type { ForgeHostedWorkload } from "@/services/forge/topology";

export type RunStateKind = "running" | "asleep" | "stopped" | "billing" | "expired" | "starting" | "stopping" | "unknown";

export interface RunStateView {
  kind: RunStateKind;
  label: string;
  /** One sentence for a tooltip or inline note. */
  detail: string;
}

export const BILLING_FIX =
  "Suspended — billing. Resolve Reliant Cloud billing in Settings → Billing, then start it again. A machine subscription does not enable Reliant Cloud billing.";
export const NO_COMPUTE_PLAN_FIX = "Enable independent Reliant Cloud billing, then start it again. No machine purchase is required.";
export const BILLING_LAPSED_FIX = "Settle the invoice in Billing, then start it again.";

export const CLAIMABLE_EXPIRED_FIX = "This unclaimed preview expired. Claim it before it is deleted to bring it back.";

/** The platform's scale-to-zero, in one line: what it is and what ends it. */
export const ASLEEP_LABEL = "Asleep — wakes on the next request";
/** Why it is asleep (the idle reason), and that nothing is lost or owed. */
export const ASLEEP_DETAIL =
  "Nothing used it for its idle window, so the platform scaled it to zero. The next request to its URL wakes it, as does Wake now on its environment. Data and URLs are kept.";

const ASLEEP: RunStateView = { kind: "asleep", label: ASLEEP_LABEL, detail: ASLEEP_DETAIL };

const STOPPED_BY_OWNER: RunStateView = {
  kind: "stopped",
  label: "Stopped by you",
  detail: "Compute is off. Data and URLs are kept. Start it to bring it back.",
};

/** The exact reading for a reported reason, or null when none was reported. */
function viewForSuspendReason(reason: string | undefined, error: string): RunStateView | null {
  const platform = error !== "" ? ` Platform says: ${error}` : "";
  switch (reason) {
    case "owner":
      return STOPPED_BY_OWNER;
    case "no_compute_plan":
      return {
        kind: "billing",
        label: "Suspended — Reliant Cloud billing required",
        detail: `${NO_COMPUTE_PLAN_FIX}${platform}`,
      };
    case "billing_lapsed":
      return {
        kind: "billing",
        label: "Suspended — billing",
        detail: `${BILLING_LAPSED_FIX}${platform}`,
      };
    case "claimable_expired":
      return { kind: "expired", label: "Expired (unclaimed)", detail: CLAIMABLE_EXPIRED_FIX };
    case "sleeping":
      return ASLEEP;
    default:
      return null;
  }
}

export function runStateOf(workload: ForgeHostedWorkload): RunStateView {
  const declared = workload.declared_run_state;
  const observed = workload.observed_state;
  const error = (workload.last_error ?? "").trim();

  // The reported reason is exact; inference below is only for UNSPECIFIED.
  if (observed === "suspended") {
    const exact = viewForSuspendReason(workload.suspend_reason, error);
    if (exact) {
      // A stop the owner has since reversed (declared running) is the start
      // in flight, not a stop: the CR has not caught up yet.
      if (exact.kind === "stopped" && declared === "running") {
        return { kind: "starting", label: "Starting…", detail: "Asked to start; the platform has not confirmed yet." };
      }
      // The owner stopped a workload that was asleep: the stop is what they
      // asked for, and the platform has not reported it yet.
      if (exact.kind === "asleep" && declared === "suspended") {
        return { kind: "stopping", label: "Stopping…", detail: "Asked to stop; the platform has not confirmed yet." };
      }
      return exact;
    }
  }

  if (declared === "suspended") {
    if (observed === "suspended") {
      return STOPPED_BY_OWNER;
    }
    return { kind: "stopping", label: "Stopping…", detail: "Asked to stop; the platform has not confirmed yet." };
  }
  if (declared === "running") {
    if (observed === "suspended") {
      if (error !== "") {
        return { kind: "billing", label: "Suspended — billing", detail: `${BILLING_FIX} Platform says: ${error}` };
      }
      return { kind: "starting", label: "Starting…", detail: "Asked to start; the platform has not confirmed yet." };
    }
    if (observed === "ready") {
      return { kind: "running", label: "Running", detail: "Serving." };
    }
    if (observed === "pending" || observed === "progressing") {
      return { kind: "starting", label: "Starting…", detail: "Coming up; not ready yet." };
    }
  }
  return { kind: "unknown", label: "", detail: "" };
}

/** Whether the whole environment reads as stopped: every workload declared suspended. */
export function environmentStopped(workloads: ForgeHostedWorkload[]): boolean {
  return workloads.length > 0 && workloads.every((w) => w.declared_run_state === "suspended");
}

/** The workloads the platform holds asleep (scale-to-zero). */
export function asleepWorkloads(workloads: ForgeHostedWorkload[]): ForgeHostedWorkload[] {
  return workloads.filter((w) => runStateOf(w).kind === "asleep");
}

/**
 * Whether the environment reads as asleep: every workload that runs compute is
 * asleep. A static site is files on the edge and a database sleeps on its own
 * clock, so neither keeps an environment "awake" here. A paid environment that
 * lets only some workloads sleep is not asleep: those show asleep on their own.
 */
export function environmentAsleep(workloads: ForgeHostedWorkload[]): boolean {
  const compute = workloads.filter((w) => w.tier !== "static" && w.tier !== "database");
  return compute.length > 0 && compute.every((w) => runStateOf(w).kind === "asleep");
}

/**
 * Why "Wake now" cannot work, or null when it can. The control plane refuses a
 * wake when ANY workload of the environment is held at zero by something above
 * sleep (an owner's stop, billing, an expired unclaimed deploy): a wake never
 * lifts one (DeployService.WakeEnvironment). So the button says which, and what
 * does lift it, instead of offering a click that is refused.
 */
export function wakeBlockedReason(workloads: ForgeHostedWorkload[]): string | null {
  for (const w of workloads) {
    const name = w.name || "A workload";
    const view = runStateOf(w);
    if (w.declared_run_state === "suspended" || view.kind === "stopped") {
      return `${name} is stopped by you, and waking never undoes a stop. Start it to bring it back.`;
    }
    if (view.kind === "billing") return `${name} is suspended for billing, and waking can't start it. ${view.detail}`;
    if (view.kind === "expired") return `${name} is an unclaimed preview that expired. ${CLAIMABLE_EXPIRED_FIX}`;
  }
  return null;
}

/** What a recorded wake means, in one sentence. */
export function wakeOutcomeText(envName: string, outcome: WakeOutcome): string {
  if (!outcome.sleeping) return `Nothing in ${envName} was asleep, so there was nothing to wake.`;
  const eta = outcome.data
    ? "Its databases were asleep too, so it takes about a minute."
    : "It serves again in a few seconds.";
  if (outcome.woken === 0 && outcome.alreadyWaking > 0) return `${envName} is already waking. ${eta}`;
  return `Waking ${envName}. ${eta}`;
}
