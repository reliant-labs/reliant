import { createProjectFromRepo, type CreateProjectFromRepoResult } from "@/hooks/project-queries";
import type { DaemonInfo as CloudDaemon } from "@/gen/reliant/v1/daemon_registry_pb";
import { fetchDaemonList } from "@/hooks/daemon-registry-queries";
import { queryClient } from "@/lib/query-client";
import { createDaemon } from "@/services/controlPlane/daemon";
import {
  cloneAvailability,
  describeCloneError,
  isCloneTargetGone,
  isFailedDaemon,
  pickCloneTarget,
} from "@/components/Projects/cloneTargets";
import { markMachineGone, withoutGoneMachines } from "@/lib/goneMachines";
import { machineDisplayName } from "@/lib/machineName";

/**
 * Add a GitHub repo as a project during onboarding.
 *
 * # Why this is a module rather than inline in the step
 *
 * The step used to run the clone sequence inline, and its test re-implemented
 * that sequence in the test file so it could assert on it. Two copies of the
 * orchestration meant the test could pass while the component did something
 * else entirely — it was pinning the copy, not the product. This is the one
 * implementation, and the test drives it.
 *
 * # What changed
 *
 * The four-call client chain (CloneRepo → CreateProject → MarkProjectInstalled,
 * plus an already-exists recovery) is gone. CreateProjectFromRepo does all of
 * it server-side in one call, so a failure can no longer leave a project with
 * no checkout or a checkout with no project.
 *
 * # What is still a separate call, and why
 *
 * The CreateDaemon refresh stays. It is not part of adding the project — it
 * records the picked repo and branch on the machine's control-plane record,
 * which is a concern about the MACHINE. It names no size, so the machine keeps
 * the one the user chose, and it runs only when the clone is going to the
 * machine onboarding made: refresh-by-name CREATES a machine when the name is
 * free. It is best-effort: the clone below populates the working tree
 * regardless, so a refresh failure must not block onboarding.
 */
export interface AddRepoProjectResult {
  projectId: string | undefined;
  clonedPath: string;
  daemonId: string;
  /** True when the checkout does NOT exist yet — the command is queued. */
  queued: boolean;
  /**
   * The machine the clone is waiting on, for user-facing copy. Named
   * "machine", not "daemon": onboarding must not leak internal vocabulary,
   * and the vocabulary test enforces that in the strings it reaches.
   */
  machineName: string;
}

export const ONBOARDING_DAEMON_NAME = "onboarding-daemon";
const DAEMON_TYPE_MANAGED = 1;
/** controlplane.v1.DaemonSize.UNSPECIFIED: a refresh keeps the machine's size. */
const DAEMON_SIZE_UNSPECIFIED = 0;

/**
 * Chooses the machine to clone onto during onboarding.
 *
 * Shares `pickCloneTarget` with the project picker so the two surfaces cannot
 * disagree about which machine "the user's machine" means: running first, then
 * most recently used. Falls back to the first machine whose status is not yet
 * known, because onboarding's machine is frequently still booting and the
 * clone is durably queued — refusing there would strand the user at the last
 * step. Never a FAILED machine (nothing will drain its queue) and never one
 * the control plane has said is gone (lib/goneMachines).
 */
export function pickOnboardingDaemon(daemons: CloudDaemon[]): CloudDaemon | undefined {
  const offered = withoutGoneMachines(daemons);
  return pickCloneTarget(offered) ?? offered.find((d) => !isFailedDaemon(d));
}

export async function addRepoProject({
  cloneUrl,
  branch,
  path,
  name,
  daemonId,
}: {
  cloneUrl: string;
  branch: string;
  path: string;
  name: string;
  /** The machine the caller already chose (ensureMachineForClone). */
  daemonId?: string;
}): Promise<AddRepoProjectResult> {
  // The registry, not control-plane: it is the one list that knows whether a
  // machine has actually attached (docs/design/one-daemon-list.md). CreateDaemon
  // below stays on the control-plane transport — that is a genuine
  // control-plane COMMAND about the machine, not a read of the list.
  const daemons = await fetchDaemonList(queryClient);
  const daemon = daemons.find((d) => d.daemonId === daemonId) ?? pickOnboardingDaemon(daemons);
  if (!daemon) {
    // Say WHY there is no target — still starting, failed, or gone — rather
    // than assuming the first.
    const availability = cloneAvailability(withoutGoneMachines(daemons));
    throw new Error(
      availability.kind === "blocked" && daemons.length > 0
        ? availability.reason
        : "Your machine is still starting. Try again in a moment.",
    );
  }

  // Best-effort, and deliberately before the clone: it records which repo this
  // machine is for. A failure here (plan limit, transient) must not stop the
  // clone, which populates the tree by itself. Any other machine is left alone:
  // asking for this name then would make a second one.
  if (daemon.name === ONBOARDING_DAEMON_NAME) {
    try {
      await createDaemon({
        name: ONBOARDING_DAEMON_NAME,
        daemonType: DAEMON_TYPE_MANAGED,
        size: DAEMON_SIZE_UNSPECIFIED,
        gitRepo: cloneUrl,
        gitBranch: branch,
        refreshExisting: true,
      });
    } catch (refreshErr) {
      console.warn("CreateDaemon refresh with git_repo failed (continuing with clone):", refreshErr);
    }
  }

  // ONE call: starts the clone, creates the project, records where the
  // checkout will live. Errors propagate — the step shows them inline, and a
  // silent failure here is what left onboarding pointing at a project that
  // did not exist.
  let result: CreateProjectFromRepoResult;
  try {
    result = await createProjectFromRepo({
      cloneUrl,
      daemonId: daemon.daemonId,
      name,
      branch,
      path,
    });
  } catch (err) {
    // The control plane does not have this machine: stop offering it, and
    // say so in words rather than as `[not_found] daemon "…" not found`.
    if (isCloneTargetGone(err)) {
      markMachineGone(daemon.daemonId);
      throw new Error(describeCloneError(err, machineDisplayName(daemon)));
    }
    throw err;
  }

  return {
    projectId: result.project?.id,
    clonedPath: result.projectDaemon?.path || path,
    daemonId: daemon.daemonId,
    queued: result.queued,
    machineName: result.daemonName || machineDisplayName(daemon),
  };
}
