/**
 * The machine the repo step clones onto, made first when there is no usable one.
 *
 * Checkout is the only earlier step that commits, and a person who owes nothing
 * never sees it. They have no machine when they reach the repo step, and the
 * commit that step runs after the clone is never reached if the clone cannot
 * start.
 */
import type { DaemonInfo } from "@/gen/reliant/v1/daemon_registry_pb";
import { fetchDaemonList } from "@/hooks/daemon-registry-queries";
import { queryClient } from "@/lib/query-client";
import { isFailedDaemon } from "@/components/Projects/cloneTargets";

import { pickOnboardingDaemon } from "./addRepoProject";
import { commitForMachine, retryCommit } from "./commitLaunchPlan";
import type { LaunchPlan } from "./types";
import { hasUsableDaemonForOnboarding } from "./usableDaemon";

/** How long a new machine may take to appear in the list: 30 seconds. */
const LIST_ATTEMPTS = 15;
const LIST_INTERVAL_MS = 2_000;

/**
 * The id of the machine to clone onto, once the machine list has it.
 *
 * May create a billable machine, so call it from a person's click and nowhere
 * else. `onStarting` runs when there is a machine to wait for.
 */
export async function ensureMachineForClone(
  plan: Partial<LaunchPlan> & { commitKey: string },
  onStarting: () => void,
): Promise<string> {
  // The commit's own idea of a machine: anything else, it replaces.
  const listed = await fetchDaemonList(queryClient);
  const usable = pickOnboardingDaemon(listed.filter((d) => hasUsableDaemonForOnboarding([d])));
  if (usable) return usable.daemonId;
  onStarting();

  const commit = await commitForMachine(plan);
  const task = commit.tasks.find((t) => t.name === "provision_daemon");
  if (task?.status === "failed" || task?.status === "pending") throw new Error(task.detail);

  // The list hears of a new machine after CreateDaemon answers. A clone sent
  // to it before then is refused as "no such machine", which marks it gone.
  let daemons: DaemonInfo[] = [];
  for (let attempt = 0; attempt < LIST_ATTEMPTS; attempt++) {
    if (attempt > 0) await new Promise((resolve) => setTimeout(resolve, LIST_INTERVAL_MS));
    daemons = await fetchDaemonList(queryClient);
    const made = commit.daemonId ? daemons.find((d) => d.daemonId === commit.daemonId) : pickOnboardingDaemon(daemons);
    if (made && !isFailedDaemon(made)) return made.daemonId;
  }

  const failed = daemons.find((d) => d.daemonId === commit.daemonId);
  if (failed) {
    // It will not appear on its own: let the next click ask for it again.
    retryCommit(plan.commitKey);
    const reason = failed.lastStatusMessage ? ` (${failed.lastStatusMessage})` : "";
    throw new Error(`Your machine didn't start${reason}. Click Clone and continue to try again.`);
  }
  // Keep the commit: the machine was asked for, and must not be asked for twice.
  throw new Error("Your machine was requested but isn't listed yet. Click Clone and continue to check again.");
}
