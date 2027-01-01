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
 *   suspend_reason org_suspended                its organization is suspended:
 *                                               it runs again when that ends,
 *                                               and nothing the owner does here
 *                                               changes it
 *   suspend_reason sleeping                     asleep (scale-to-zero): nothing
 *                                               used it for its idle window; the
 *                                               next request wakes it, and so
 *                                               does "Wake now". Not a stop,
 *                                               not billing: nobody has to act.
 *                                               A database's sleep wakes on its
 *                                               app's next visit or a query
 *   declared running + progressing, last_error  waking: held at zero until a
 *     "WaitingForDatabase: …"                   database it reads accepts
 *                                               connections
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

export type RunStateKind = "running" | "asleep" | "stopped" | "billing" | "expired" | "org-suspended" | "starting" | "stopping" | "unknown";

export interface RunStateView {
  kind: RunStateKind;
  label: string;
  /** One sentence for a tooltip or inline note. */
  detail: string;
  /** Starting, held at zero until a database it reads has woken (WaitingForDatabase). */
  waitingForDatabase?: boolean;
}

export const BILLING_FIX =
  "Suspended — billing. Resolve Reliant Cloud billing in Settings → Billing, then start it again. A machine subscription does not enable Reliant Cloud billing.";
export const NO_COMPUTE_PLAN_FIX = "Set up Reliant Cloud billing to run it again. Data is kept. No machine purchase is required.";
export const BILLING_LAPSED_FIX = "Settle the invoice in Billing, then start it again.";

export const CLAIMABLE_EXPIRED_FIX = "This unclaimed preview expired. Claim it before it is deleted to bring it back.";

/** Its organization is suspended: nobody in it can start it, and it needs no start afterwards. */
export const ORG_SUSPENDED_DETAIL = "Its organization is suspended. Data is kept, and it runs again when the suspension ends.";

/** The platform's scale-to-zero, in one line: what it is and what ends it. */
export const ASLEEP_LABEL = "Asleep — wakes on the next request";
/** Why it is asleep (the idle reason), and that nothing is lost or owed. */
export const ASLEEP_DETAIL =
  "Nothing used it for its idle window, so the platform scaled it to zero. The next request to its URL wakes it, as does Wake now on its environment. Data and URLs are kept.";

const ASLEEP: RunStateView = { kind: "asleep", label: ASLEEP_LABEL, detail: ASLEEP_DETAIL };

/**
 * A managed database the platform hibernated (design-db-sleep): it sleeps when
 * every app that uses it sleeps, or when nothing connected for its idle window.
 * Its wake is the app's next visit or a query, not "the next request" to it.
 */
export const DATABASE_ASLEEP_LABEL = "Asleep — wakes when your app or a query needs it";
export const DATABASE_ASLEEP_DETAIL =
  "Nothing used it for its idle window, so the platform stopped its instances. Its storage and backups are kept. It wakes in about a minute when its app is next visited, when it is queried (the data browser, forge db query), or on Wake now.";

const DATABASE_ASLEEP: RunStateView = { kind: "asleep", label: DATABASE_ASLEEP_LABEL, detail: DATABASE_ASLEEP_DETAIL };

/** A workload the platform holds at zero until a database it reads has woken (the operator's WaitingForDatabase). */
export const WAITING_FOR_DATABASE_LABEL = "Waking — waiting for the database";

/** The Ready reason the control plane's workload operator writes, as `last_error` carries it ("WaitingForDatabase: …"). */
const WAITING_FOR_DATABASE = /^WaitingForDatabase:\s*/;

/**
 * Why a workload waits for its database, in the platform's words ("database
 * \"shop\" was asleep and is waking up; …"), or null when it does not wait.
 * Only a workload still coming up (pending, progressing) waits: a stale
 * reason beside a ready or stopped workload is history.
 */
export function waitingForDatabase(workload: ForgeHostedWorkload): string | null {
  const observed = workload.observed_state;
  if (observed !== "pending" && observed !== "progressing") return null;
  const error = (workload.last_error ?? "").trim();
  if (!WAITING_FOR_DATABASE.test(error)) return null;
  const why = error.replace(WAITING_FOR_DATABASE, "");
  return why === "" ? "A database it reads was asleep and is waking up." : `${why.charAt(0).toUpperCase()}${why.slice(1)}.`;
}

const STOPPED_BY_OWNER: RunStateView = {
  kind: "stopped",
  label: "Stopped by you",
  detail: "Compute is off. Data and URLs are kept. Start it to bring it back.",
};

/** The exact reading for a reported reason, or null when none was reported. */
function viewForSuspendReason(reason: string | undefined, error: string, tier?: string): RunStateView | null {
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
    case "org_suspended":
      return { kind: "org-suspended", label: "Suspended — organization", detail: ORG_SUSPENDED_DETAIL };
    case "sleeping":
      return tier === "database" ? DATABASE_ASLEEP : ASLEEP;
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
    const exact = viewForSuspendReason(workload.suspend_reason, error, workload.tier);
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
      // Held at zero until its database wakes: starting, and saying on what.
      const why = waitingForDatabase(workload);
      if (why !== null) return { kind: "starting", label: WAITING_FOR_DATABASE_LABEL, detail: why, waitingForDatabase: true };
      return { kind: "starting", label: "Starting…", detail: "Coming up; not ready yet." };
    }
  }
  return { kind: "unknown", label: "", detail: "" };
}

/** Whether the whole environment reads as stopped: every workload declared suspended. */
export function environmentStopped(workloads: ForgeHostedWorkload[]): boolean {
  return workloads.length > 0 && workloads.every((w) => w.declared_run_state === "suspended");
}

/** Whether the environment's organization is suspended: nobody in it can start or stop anything here. */
export function environmentOrgSuspended(workloads: ForgeHostedWorkload[]): boolean {
  return workloads.some((w) => runStateOf(w).kind === "org-suspended");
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
 * The managed databases the platform hibernated (design-db-sleep): asleep
 * because every app that uses them is, or nothing connected for their idle
 * window. They sleep on their own clock, so one can sleep in an environment
 * that is not asleep (a database only crons use).
 */
export function asleepDatabases(workloads: ForgeHostedWorkload[]): ForgeHostedWorkload[] {
  return workloads.filter((w) => w.tier === "database" && runStateOf(w).kind === "asleep");
}

/**
 * Why a managed database runs no instance, for its card and its row: ASLEEP
 * (the platform's sleep: it wakes by itself) or HELD (an owner's stop, billing,
 * an expired preview: nothing wakes it, and the data browser and forge db
 * query are refused until the hold ends).
 */
export interface DatabaseHold {
  kind: "asleep" | "waking" | "held";
  /** The word for a status cell: "Asleep", "Held — billing". */
  status: string;
  /** The one line that says what ends it. */
  line: string;
  /** What is kept and what is refused meanwhile. */
  detail: string;
}

const HELD_DETAIL = "Its storage and backups are kept. Until then the data browser and forge db query are refused, and retrying does not help.";

const DATABASE_HOLDS: Record<string, DatabaseHold> = {
  sleeping: { kind: "asleep", status: "Asleep", line: DATABASE_ASLEEP_LABEL, detail: DATABASE_ASLEEP_DETAIL },
  owner: {
    kind: "held",
    status: "Held — stopped",
    line: "Held — its environment is stopped. It starts again when you start the environment; a wake never does.",
    detail: HELD_DETAIL,
  },
  no_compute_plan: {
    kind: "held",
    status: "Held — billing",
    line: `Held — the organization has no Reliant Cloud billing. ${NO_COMPUTE_PLAN_FIX}`,
    detail: HELD_DETAIL,
  },
  billing_lapsed: { kind: "held", status: "Held — billing", line: `Held — the plan lapsed. ${BILLING_LAPSED_FIX}`, detail: HELD_DETAIL },
  claimable_expired: { kind: "held", status: "Held — expired", line: `Held — ${CLAIMABLE_EXPIRED_FIX}`, detail: HELD_DETAIL },
  org_suspended: { kind: "held", status: "Held — organization", line: "Held — its organization is suspended. It starts again when the suspension ends.", detail: HELD_DETAIL },
};

/** A database's hold for the platform's suspend reason (sleeping, owner, …), or null when it names none. */
export function databaseHoldFor(reason: string | undefined): DatabaseHold | null {
  return DATABASE_HOLDS[(reason ?? "").trim()] ?? null;
}

/** A database deployment's hold, from GetStatus: only while it is observed suspended. */
export function databaseHoldOf(deployment: ForgeHostedWorkload): DatabaseHold | null {
  if (deployment.observed_state !== "suspended") return null;
  return databaseHoldFor(deployment.suspend_reason);
}

/** The workloads held at zero until a database they read has woken. */
export function workloadsWaitingForDatabase(workloads: ForgeHostedWorkload[]): ForgeHostedWorkload[] {
  return workloads.filter((w) => runStateOf(w).waitingForDatabase === true);
}

/**
 * The databases a waiting workload names as waking (`database "shop" was
 * asleep and is waking up`): a database stays reported asleep until its
 * primary accepts connections, so this is how its card learns it is waking.
 */
export function databasesBeingWoken(workloads: ForgeHostedWorkload[]): Set<string> {
  const out = new Set<string>();
  for (const w of workloadsWaitingForDatabase(workloads)) {
    for (const match of (w.last_error ?? "").matchAll(/database "([^"]+)"/g)) out.add(match[1]);
  }
  return out;
}

/** A sleeping database one of its apps is waking: the card says so instead of "asleep". */
export const DATABASE_WAKING: DatabaseHold = {
  kind: "waking",
  status: "Waking",
  line: "Waking — an app that uses it is starting, so the platform is waking it. It accepts connections in about a minute.",
  detail: "Its apps wait for it, so none of them crash while it starts. Its storage and backups were kept while it slept.",
};

/** What "Wake now" will do, for its hover: a sleeping database wakes with it, and takes about a minute. */
export function wakeActionTitle(envName: string, workloads: ForgeHostedWorkload[]): string {
  const databases = asleepDatabases(workloads).length;
  if (databases === 0) return `Wake ${envName} now instead of on its next request`;
  return `Wake ${envName} now, ${databases === 1 ? "its database" : "its databases"} included (about a minute), instead of on its next request or query`;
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
    if (view.kind === "org-suspended") return `${name}'s organization is suspended, and waking can't start it until the suspension ends.`;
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
