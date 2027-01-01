// Copyright (c) 2025 Reliant Labs

/**
 * THE HEADER'S ONE STATUS LINE: the glance, visible from every tab.
 *
 * The Overview's state panel (LiveState) is the explanation — intent, who
 * promoted it, the drift verdict, the provenance. This is the summary a
 * reader takes in before choosing a tab, so it says exactly one thing.
 *
 * It is derived from the same fields LiveState reads and follows the same
 * rule: ABSENCE IS NEVER AGREEMENT. Only `converged` produces "Running";
 * "not confirmed yet" and "can't confirm" stay in the quiet register, and only
 * an actual reported failure is a problem. Freshness is the control plane's
 * call — this does not second-guess an `unknown` into something friendlier.
 *
 * The OWNER'S run state outranks the rollout reading: an environment its
 * owner stopped is "Stopped by you" whatever its last convergence said.
 *
 * No branch on environment kind, for the reason LiveState has none: the
 * reading is the platform's, for every kind. The caller passes null for an
 * environment that has nothing to read (unregistered, local).
 */

import { formatRelativeTime } from "@/lib/relativeTime";
import type { CloudEnvStatus } from "@/services/forge/cloudEnvs";
import { declaredNotBuilt, isQueued, neverBuilt, queuedOnLabel, type LiveEnv } from "@/services/forge/live";

import {
  ASLEEP_DETAIL,
  ASLEEP_LABEL,
  asleepDatabases,
  DATABASE_ASLEEP_DETAIL,
  environmentAsleep,
  environmentStopped,
  runStateOf,
  WAITING_FOR_DATABASE_LABEL,
} from "../runStateVocabulary";

/**
 * ok = confirmed good; progress = moving; problem = needs a look; quiet =
 * nothing to say yet; waiting = nothing is wrong, and nothing moves until a
 * person acts (a queued deploy).
 */
export type HeadlineTone = "ok" | "progress" | "problem" | "quiet" | "waiting";

export interface EnvHeadline {
  tone: HeadlineTone;
  text: string;
  /** Why, in the platform's own words. Empty when the line says it all. */
  detail: string;
}

export function envHeadline(
  live: LiveEnv,
  status: CloudEnvStatus | undefined,
  now: number = Date.now()
): EnvHeadline {
  const workloads = status?.workloads ?? [];
  const runStates = workloads.map(runStateOf);

  // A suspended organization stops everything in it, whatever else holds a
  // workload, and nobody here can end it.
  const orgSuspended = runStates.find((state) => state.kind === "org-suspended");
  if (orgSuspended) return { tone: "problem", text: orgSuspended.label, detail: orgSuspended.detail };

  // Billing next: when the owner stopped it AND billing lapsed, the platform
  // reports billing (the one the owner cannot clear by pressing Start), and
  // "Stopped by you" would hide the fix.
  const billing = runStates.find((state) => state.kind === "billing");
  if (billing) return { tone: "problem", text: billing.label, detail: billing.detail };

  // An unclaimed preview the platform expired is not the owner's stop either:
  // "Stopped by you" would hide that claiming it is the fix.
  const expired = runStates.find((state) => state.kind === "expired");
  if (expired) return { tone: "problem", text: expired.label, detail: expired.detail };

  // A QUEUED deploy outranks the run state and the readings: both describe
  // the release still running, and what the reader needs is that the new one
  // has not started and who has to do what for it to.
  if (isQueued(live)) {
    return {
      tone: "waiting",
      text: `Queued · waiting on ${queuedOnLabel(live.holds)}`,
      detail: live.holds[0]?.reason ?? "",
    };
  }

  if (environmentStopped(workloads)) {
    return runStates.some((state) => state.kind === "stopping")
      ? { tone: "progress", text: "Stopping…", detail: "" }
      : {
          tone: "quiet",
          text: "Stopped by you",
          detail: "Compute is off. Data and URLs are kept. Start it to bring it back.",
        };
  }
  // Waking: the apps are held at zero until the database they read accepts
  // connections, which takes longer than an app's own start. Say on what.
  const waiting = runStates.find((state) => state.waitingForDatabase);
  if (waiting) return { tone: "progress", text: WAITING_FOR_DATABASE_LABEL, detail: waiting.detail };

  // Asleep (scale-to-zero) is the platform's, not a stop and not a failure:
  // nobody has to act, and the next request brings it back. It outranks the
  // rollout reading, which still describes the release it ran when awake.
  const databases = asleepDatabases(workloads);
  if (environmentAsleep(workloads)) {
    const data = databases.length === 0 ? "" : ` ${databases.length === 1 ? "Its database is" : "Its databases are"} asleep too, so the first request takes about a minute.`;
    return { tone: "quiet", text: ASLEEP_LABEL, detail: `${ASLEEP_DETAIL}${data}` };
  }
  // A database sleeps on its own clock (every app that uses it asleep, or no
  // connection for its idle window), so it can sleep while the env does not.
  // Its normal idle state must not hide an actionable rollout failure.
  if (databases.length > 0 && live.observed.state !== "failed") {
    const names = databases.map((w) => w.name).filter(Boolean).join(", ");
    return { tone: "quiet", text: "Database asleep — wakes when your app or a query needs it", detail: names ? `${names}: ${DATABASE_ASLEEP_DETAIL}` : DATABASE_ASLEEP_DETAIL };
  }

  if (declaredNotBuilt(live)) return { tone: "quiet", text: "Declared, not built yet", detail: "" };
  if (neverBuilt(live)) return { tone: "quiet", text: "Nothing released yet", detail: "" };

  switch (live.observed.state) {
    case "converged": {
      const when = live.observed.observedAt ? formatRelativeTime(live.observed.observedAt, now) : "";
      return { tone: "ok", text: when ? `Running · confirmed ${when}` : "Running · confirmed", detail: "" };
    }
    case "converging":
      return { tone: "progress", text: "Rolling out…", detail: "" };
    case "failed":
      return { tone: "problem", text: "Couldn't finish rolling out", detail: live.driftDetail };
    case "unknown":
      return { tone: "quiet", text: "Can't confirm what's running", detail: live.driftDetail };
    default:
      return { tone: "quiet", text: "Not confirmed running yet", detail: "" };
  }
}
