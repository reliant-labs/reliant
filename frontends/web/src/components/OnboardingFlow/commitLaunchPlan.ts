/**
 * The onboarding commit point.
 *
 * Onboarding steps RECORD INTENT into the URL-backed `LaunchPlan`. Exactly one
 * operation acts on that intent, and this is it. The rule it exists to enforce:
 *
 *   > A call that CREATES, CANCELS or CHARGES may be issued only at a commit
 *   > point — a direct user action, or a webhook confirming money moved. Never
 *   > from a `useEffect` observing a state change, and never as a side effect of
 *   > preparing an option the user has not yet taken.
 *
 * Before this existed, `ComputeStep` fired a billable `CreateDaemon` from an
 * effect watching cloud eligibility. A coupon redemption flipping a server fact
 * was enough to provision a machine, which is speculative execution of a call
 * that spends money. That effect is gone; provisioning happens here.
 *
 * ── Why this is orchestrated client-side rather than a `CommitLaunchPlan` RPC ──
 *
 * The target design names a server-side `reliant.v1.OnboardingService/
 * CommitLaunchPlan` as the eventual home, and that is the right end state: a
 * server-owned commit survives a closed tab. It is deliberately NOT what this
 * module is, for one verifiable reason — reliant's Go server has no
 * control-plane client at all (`internal/` imports nothing from
 * `gen/controlplane`). Every daemon RPC in the product is issued by the
 * browser directly against the control plane. A server-side commit therefore
 * means building an outbound control-plane client, a `commits` table, and a
 * `GetCommitStatus` polling RPC before a single line of the actual fix lands.
 *
 * The defect being fixed is *when* the call fires, not *who* fires it. Moving
 * the call from an effect to a single explicit commit function fixes that
 * completely, client-side, today.
 *
 * The seam is drawn so the server version can subsume this without touching a
 * caller: {@link commitLaunchPlan} takes a plan and returns a
 * {@link CommitResult} of named tasks, which is the shape `CommitLaunchPlanResponse`
 * would carry. Replacing the body with one RPC + polling leaves the signature,
 * the idempotency contract and the gate rendering it unchanged.
 *
 * ── The four properties, and where each is enforced ──
 *
 * 1. IDEMPOTENT — keyed on `plan.commitKey`. A repeat call (double click,
 *    reload, a webhook landing twice) returns the in-flight promise or the
 *    settled result; it does not act twice. `CreateDaemon` is additionally
 *    idempotent by name server-side, which is why {@link ONBOARDING_DAEMON_NAME}
 *    is fixed — belt and braces on the one call that had it.
 * 2. ORDERED — AI access is granted before compute is provisioned, sequentially.
 *    Compute waits on entitlement; the grant does not wait on compute.
 * 3. PARTIAL FAILURE IS VISIBLE AND RECOVERABLE — a failing task never throws
 *    out of here. It comes back as a task with the server's own reason, and the
 *    overall status is `partial` when something else did succeed. The caller
 *    completes onboarding and shows the failure rather than trapping a user who
 *    has already paid.
 * 4. NO AUTOMATIC RETRY OF A BILLABLE CALL — a settled failure stays settled.
 *    Re-invoking with the same key returns the cached failure. Only a person
 *    asking again clears it: the gate's Retry button ({@link retryCommit}), or
 *    the repo step's "Clone and continue" ({@link commitForMachine}).
 */
import { DaemonStatus } from "@/gen/reliant/v1/daemon_registry_pb";
import { fetchDaemonList } from "@/hooks/daemon-registry-queries";
import { queryClient } from "@/lib/query-client";
import { ACCOUNT_REQUIRED_MACHINE_COPY } from "@/lib/accountRequired";
import { isAnonymousSession } from "@/lib/anonymousSession";
import { describeOnboardingFailure } from "./onboardingErrors";
import { isCloudCompute } from "./types";
import type { LaunchPlan } from "./types";

/**
 * The daemon name onboarding always uses.
 *
 * Load-bearing, not cosmetic: onboarding's `CreateDaemon` asks for
 * refresh-by-name (`refreshExisting`), so a second commit with the same name
 * refreshes the existing row rather than minting a second machine. Any caller
 * that re-runs CreateDaemon for this user during onboarding must use this
 * exact name AND set refreshExisting — `GitHubConnectStep` re-runs it to
 * attach the picked repo when it clones onto this machine. Without the flag the
 * server refuses a repeated name.
 */
export const ONBOARDING_DAEMON_NAME = "onboarding-daemon";

/** controlplane.v1.DaemonType.MANAGED */
const DAEMON_TYPE_MANAGED = 1;

/**
 * controlplane.v1.DaemonSize, keyed by the machine size a plan sells.
 *
 * The compute step offers ONE plan per size — picking a size picks the
 * cheapest plan that runs it — so the plan id the user recorded is the size
 * they chose, and this is the map back.
 */
const DAEMON_SIZE_M = 8;
const DAEMON_SIZE_BY_NAME: Record<string, number> = {
  s1: 6,
  s2: 7,
  m: DAEMON_SIZE_M,
  l: 9,
  xl: 10,
  "2xl": 11,
  "3xl": 12,
};

/**
 * The machine size a recorded compute plan id asks for.
 *
 * ── Why this is derived from the id rather than passed alongside it ───
 *
 * The size was HARDCODED to SMALL here. A user who picked "XL — $160.00/mo"
 * on the compute step was shown that price, charged that price at checkout,
 * and provisioned the smallest machine: the tile moved the money and nothing else.
 *
 * Reading it back out of the plan id keeps ONE field in the URL describing the
 * purchase. Carrying a second `daemonSize` field beside it would let the two
 * disagree — a plan id for XL next to a size of M is a state with no
 * correct interpretation, and the URL is user-editable.
 *
 * Unknown or absent falls back to M, the coupon unit and the default size, so
 * the user still gets a working machine rather than a failed commit.
 */
export function daemonSizeForPlan(computePlanId: string | undefined): number {
  if (!computePlanId) return DAEMON_SIZE_M;
  // Plan ids are `plan_compute_<size>` in the catalog; match on the suffix
  // rather than the whole string so a renamed prefix does not silently
  // downgrade every machine.
  const suffix = computePlanId.split("_").pop()?.toLowerCase() ?? "";
  return DAEMON_SIZE_BY_NAME[suffix] ?? DAEMON_SIZE_M;
}

/**
 * The machine size to provision: the recorded plan's size when the server
 * admits it, otherwise the first size the server says this account may run.
 *
 * The recorded size can predate the entitlement that pays for the machine. A
 * user who reaches checkout uncovered has the cheapest tile (S1) recorded;
 * redeeming a compute coupon there settles the bill and commits that plan, but
 * a coupon runs only its unit tier (M), so CreateDaemon refused the S1 with
 * "your plan does not include daemon size s1" at the last step of onboarding
 * (prod, 2026-11-04). The coupon paid for a machine; provisioning the machine
 * it pays for is the honest reading of that plan. A subscriber's own size is
 * always in their allowance, so a paid choice is never overridden.
 *
 * `allowedSizes` is the server's `allowed_daemon_sizes`, read at the commit
 * point. Empty or absent (an older server, a failed read) changes nothing.
 */
export function daemonSizeForCommit(
  computePlanId: string | undefined,
  allowedSizes: readonly string[] | undefined,
): number {
  const recorded = daemonSizeForPlan(computePlanId);
  const allowed = (allowedSizes ?? [])
    .map((size) => DAEMON_SIZE_BY_NAME[size.toLowerCase()])
    .filter((size): size is number => size !== undefined);
  if (allowed.length === 0 || allowed.includes(recorded)) return recorded;
  return allowed[0];
}

/**
 * reliant.v1.DaemonStatus, from the generated enum.
 *
 * These were hand-written literals (1/2/3) for control-plane's enum, which is
 * precisely the drift hazard consolidating the daemon list removes: the two
 * enums disagreed numerically, so a literal was only correct for whichever
 * list the caller happened to hold. Deriving from the generated source means a
 * renumbered proto cannot leave a stale number behind here.
 */
const DAEMON_STATUS_PENDING = DaemonStatus.PENDING;
const DAEMON_STATUS_ACTIVE = DaemonStatus.ACTIVE;
const DAEMON_STATUS_SUSPENDED = DaemonStatus.SUSPENDED;

/**
 * What a requested-but-not-yet-running machine goes through. The stages are
 * named here so every surface describes the wait the same way; the live gate
 * beneath the checklist reports which one the machine is actually in.
 */
export const STARTING_MACHINE_DETAIL =
  "Requesting compute → pulling the image → starting Reliant on it → connected. A first start can take a few minutes.";

export type CommitTaskName = "grant_ai_access" | "provision_daemon";

export type CommitTaskStatus =
  /** Nothing to do for this plan — e.g. compute on the user's own machine. */
  | "skipped"
  /** Not finished, and not failed: waiting on a server fact (entitlement). */
  | "pending"
  /**
   * The request was accepted and the work is under way, but the result is not
   * observable yet: a machine that was asked for is not a machine that is up.
   * Shown with a spinner; it becomes done only once the machine is ACTIVE.
   */
  | "starting"
  | "complete"
  | "failed";

export interface CommitTask {
  name: CommitTaskName;
  status: CommitTaskStatus;
  /** Human-readable and safe to show. Carries the SERVER's reason on failure. */
  detail: string;
  /** Set by `provision_daemon` so the gate polls the right row. */
  daemonId?: string;
  /**
   * The task did not run because the account has no email yet. Not a failure
   * to report: the gate asks for an identity and re-runs the commit.
   */
  needsIdentity?: boolean;
}

export type CommitStatus = "complete" | "partial" | "failed";

export interface CommitResult {
  commitKey: string;
  status: CommitStatus;
  tasks: CommitTask[];
  /** The daemon the caller should wait on, when one was provisioned. */
  daemonId?: string;
}

/**
 * Everything the commit touches, injected.
 *
 * Not for testability alone: it is the list of side effects this module is
 * allowed to have, written down. A call that is not in this interface cannot be
 * made from the commit point, which is the property the whole design rests on.
 */
export interface CommitDeps {
  /** True for an anonymous session, which may not create a managed machine. */
  isAnonymous: () => boolean;
  grantAiAccess: () => Promise<{ synced: boolean }>;
  getComputeEligibility: () => Promise<{
    eligible: boolean;
    reason?: string | null;
    /** The sizes the daemon service will admit (`allowed_daemon_sizes`). */
    allowedDaemonSizes?: string[];
  }>;
  listDaemons: () => Promise<
    { daemons: Array<{ daemonId: string; status: number }> }
  >;
  createDaemon: (args: {
    name: string;
    daemonType: number;
    size: number;
    gitRepo: string;
    gitBranch: string;
    refreshExisting: boolean;
  }) => Promise<string>;
  resumeDaemon: (daemonId: string) => Promise<void>;
  /** Injected so tests do not sleep. */
  sleep: (ms: number) => Promise<void>;
}

/**
 * How long the commit will wait for entitlement to become true before reporting
 * `pending` rather than failing.
 *
 * Compute eligibility is webhook-driven: `handleComputeCheckoutCompleted` must
 * write the subscription row before `GetCurrentUserComputeEligibility` reports
 * eligible. Calling `CreateDaemon` ahead of that returns an entitlement denial,
 * which the global upgrade interceptor turns into "please upgrade" — shown to a
 * user who has just paid. So we wait rather than assume.
 */
const ELIGIBILITY_POLL_ATTEMPTS = 15;
const ELIGIBILITY_POLL_INTERVAL_MS = 2_000;

function defaultDeps(): CommitDeps {
  return {
    isAnonymous: isAnonymousSession,
    grantAiAccess: async () => {
      const { onboardingService } = await import(
        "@/services/controlPlane/onboarding"
      );
      return onboardingService.provisionManagedKey();
    },
    getComputeEligibility: async () => {
      const [{ getComputeEligibility }, { computeIneligibleCopy }] =
        await Promise.all([
          import("@/services/controlPlane/billing"),
          import("@/hooks/useOnboardingQueries"),
        ]);
      // Onboarding acts in the org it is provisioning: the active org on the wire.
      const result = await getComputeEligibility(null);
      return {
        eligible: result.eligible,
        allowedDaemonSizes: result.allowedDaemonSizes,
        // Rendered through the same table the compute step uses, so the user
        // is not told two different things about one server fact.
        reason: result.eligible ? null : computeIneligibleCopy(result.reason),
      };
    },
    // The registry list: the one service that knows whether a machine has
    // actually attached, which is the question every branch below asks.
    // See docs/design/one-daemon-list.md.
    // Read through the shared daemon list, so the answer also refreshes
    // every mounted reader of it.
    listDaemons: async () => ({ daemons: await fetchDaemonList(queryClient) }),
    createDaemon: async (args) => {
      const { createDaemon } = await import("@/services/controlPlane/daemon");
      return createDaemon(args);
    },
    resumeDaemon: async (daemonId) => {
      const { resumeDaemon } = await import("@/services/controlPlane/daemon");
      return resumeDaemon(daemonId);
    },
    sleep: (ms) => new Promise((resolve) => setTimeout(resolve, ms)),
  };
}

/**
 * In-flight and settled commits, keyed by `commitKey`.
 *
 * Module-level on purpose. The key survives a reload because it lives in the
 * URL plan, but the map does not — which is exactly the split we want: within a
 * session a double click or a re-render cannot commit twice, and across a
 * reload the server-side name idempotency of `CreateDaemon` is what stops a
 * second machine.
 */
const commits = new Map<string, Promise<CommitResult>>();

/** Test seam: forget every recorded commit. */
export function __resetCommitsForTest(): void {
  commits.clear();
}

/**
 * Discard a settled commit so the next call re-runs it.
 *
 * The ONLY way a failed commit is retried. A commit that retried itself would
 * be a billable call firing without a user asking for it — the same class of
 * defect as provisioning from an effect, just on a timer.
 */
export function retryCommit(commitKey: string): void {
  commits.delete(commitKey);
}

// The server's sentence, without the `[code]` framing ConnectError.message adds.
function messageOf(err: unknown, fallback: string): string {
  return describeOnboardingFailure(err, fallback);
}

/** Grant AI access. Runs FIRST — it is fast and often a no-op. */
async function grantAiAccess(
  plan: Partial<LaunchPlan>,
  deps: CommitDeps,
): Promise<CommitTask> {
  if (plan.modelProvider !== "reliant_credits") {
    return {
      name: "grant_ai_access",
      status: "skipped",
      detail: "Using your own model provider.",
    };
  }
  try {
    const { synced } = await deps.grantAiAccess();
    return {
      name: "grant_ai_access",
      status: synced ? "complete" : "failed",
      detail: synced
        ? "AI access ready."
        : "We couldn't finish setting up Reliant's models.",
    };
  } catch (err) {
    return {
      name: "grant_ai_access",
      status: "failed",
      detail: messageOf(err, "We couldn't finish setting up Reliant's models."),
    };
  }
}

/**
 * Wait for the server to agree the user may run a machine.
 *
 * Returns the last reason when it never does, so the caller reports what the
 * server said rather than a generic timeout.
 */
async function awaitComputeEligibility(
  deps: CommitDeps,
): Promise<{ eligible: boolean; reason: string; allowedDaemonSizes?: string[] }> {
  let reason = "";
  for (let attempt = 0; attempt < ELIGIBILITY_POLL_ATTEMPTS; attempt++) {
    if (attempt > 0) await deps.sleep(ELIGIBILITY_POLL_INTERVAL_MS);
    try {
      const result = await deps.getComputeEligibility();
      if (result.eligible) {
        return { eligible: true, reason: "", allowedDaemonSizes: result.allowedDaemonSizes };
      }
      reason = result.reason ?? "";
    } catch (err) {
      reason = messageOf(err, "");
    }
  }
  return { eligible: false, reason };
}

/**
 * Provision the hosted machine. Runs AFTER the AI grant, and only for a cloud
 * plan.
 *
 * Eligibility is a PREDICTION of the daemon service's own gate — it skips the
 * per-size and minute-exhaustion checks — so being eligible is not permission.
 * The daemon service refusing is a normal outcome on the happy timeline, and it
 * is reported with the server's own reason rather than a generic error.
 */
async function provisionDaemon(
  plan: Partial<LaunchPlan>,
  deps: CommitDeps,
): Promise<CommitTask> {
  if (!isCloudCompute(plan.compute)) {
    return {
      name: "provision_daemon",
      status: "skipped",
      detail: "Running on your own computer.",
    };
  }

  // Before anything is created or waited on: the server refuses a managed
  // machine to an anonymous account, and we must be able to email whoever owns
  // a cloud disk before it is reclaimed.
  if (deps.isAnonymous()) {
    return {
      name: "provision_daemon",
      status: "failed",
      detail: ACCOUNT_REQUIRED_MACHINE_COPY,
      needsIdentity: true,
    };
  }

  const { eligible, reason, allowedDaemonSizes } = await awaitComputeEligibility(deps);
  if (!eligible) {
    // PENDING, not failed. A webhook that has not landed yet is a wait, and
    // calling CreateDaemon into a denial would tell a paying user to upgrade.
    return {
      name: "provision_daemon",
      status: "pending",
      detail: reason || "Waiting for payment confirmation.",
    };
  }

  try {
    const { daemons } = await deps.listDaemons();

    // ── One decision per machine status ──────────────────────────────
    //
    // This used to be "active? done : resume whatever we found", and the
    // fallback was the bug: it explicitly PREFERRED a PENDING daemon and
    // resumed it. `svcdaemon.ResumeDaemon` refuses anything that is not
    // SUSPENDED, so a machine that was already booting came back
    // `[failed_precondition] daemon is not suspended` and onboarding failed
    // at its last step — for a user whose machine was, in fact, on its way up.
    //
    // Resume is a wake-up for a stopped machine and nothing else. Each status
    // gets the move that matches what the machine is actually doing.

    const active = daemons.find((d) => d.status === DAEMON_STATUS_ACTIVE);
    if (active) {
      return {
        name: "provision_daemon",
        status: "complete",
        detail: "Your machine is already running.",
        daemonId: active.daemonId,
      };
    }

    // PENDING: already provisioning. There is nothing to start and nothing to
    // wake — the correct action is to WAIT, which is what handing the id to
    // the gate does. Checked before SUSPENDED so list order cannot decide.
    const booting = daemons.find((d) => d.status === DAEMON_STATUS_PENDING);
    if (booting) {
      return {
        name: "provision_daemon",
        status: "starting",
        detail: STARTING_MACHINE_DETAIL,
        daemonId: booting.daemonId,
      };
    }

    // SUSPENDED: the one status resume is for. CreateDaemon is not a wake-up
    // for a suspended workspace, so calling it here would leave the daemon
    // suspended and the user without a machine.
    const suspended = daemons.find((d) => d.status === DAEMON_STATUS_SUSPENDED);
    if (suspended) {
      await deps.resumeDaemon(suspended.daemonId);
      return {
        name: "provision_daemon",
        status: "starting",
        detail: STARTING_MACHINE_DETAIL,
        daemonId: suspended.daemonId,
      };
    }

    // Anything else — DISCONNECTED, FAILED, UNSPECIFIED — is a row we cannot
    // route to and cannot resume. Fall through to CreateDaemon, which is
    // idempotent BY NAME (see ONBOARDING_DAEMON_NAME): it refreshes the
    // existing row rather than minting a second machine.

    const daemonId = await deps.createDaemon({
      name: ONBOARDING_DAEMON_NAME,
      daemonType: DAEMON_TYPE_MANAGED,
      // The size the user actually picked, not a hardcoded SMALL.
      size: daemonSizeForCommit(plan.computePlanId, allowedDaemonSizes),
      gitRepo: "",
      gitBranch: "main",
      refreshExisting: true,
    });
    return {
      name: "provision_daemon",
      status: daemonId ? "starting" : "complete",
      detail: daemonId ? STARTING_MACHINE_DETAIL : "Your machine was requested.",
      daemonId: daemonId || undefined,
    };
  } catch (err) {
    return {
      name: "provision_daemon",
      status: "failed",
      detail: messageOf(err, "We couldn't start your machine."),
    };
  }
}

/** `complete` when nothing that was attempted failed; `failed` when nothing
 *  that was attempted succeeded; `partial` otherwise. Skipped work is not an
 *  attempt, so a local + own-key plan commits `complete` having done nothing.
 *  A `starting` task counts as done here: the commit's job is to make the
 *  request, and the gate (not the commit) watches the machine come up. */
export function deriveCommitStatus(tasks: CommitTask[]): CommitStatus {
  const attempted = tasks.filter((t) => t.status !== "skipped");
  if (attempted.length === 0) return "complete";
  const accepted = (t: CommitTask) => t.status === "complete" || t.status === "starting";
  const unfinished = attempted.filter((t) => !accepted(t));
  if (unfinished.length === 0) return "complete";
  const succeeded = attempted.some(accepted);
  return succeeded ? "partial" : "failed";
}

/**
 * Fulfil a recorded launch plan. The one place onboarding creates anything.
 *
 * Never throws: every failure comes back as a task. A commit that threw would
 * put the decision "does onboarding continue?" back in each caller's catch
 * block, which is how a paid-up user ends up stranded in the wizard.
 */
export function commitLaunchPlan(
  plan: Partial<LaunchPlan>,
  overrides?: Partial<CommitDeps>,
): Promise<CommitResult> {
  const commitKey = plan.commitKey;
  if (!commitKey) {
    // Not defensive noise: without a key there is no idempotency, so a retry
    // would provision twice. Callers get the key from the plan, and
    // `ensureCommitKey` puts it there before the first commit is possible.
    return Promise.reject(
      new Error("commitLaunchPlan requires plan.commitKey"),
    );
  }

  const inFlight = commits.get(commitKey);
  if (inFlight) return inFlight;

  const deps: CommitDeps = { ...defaultDeps(), ...overrides };

  const run = (async (): Promise<CommitResult> => {
    // Sequential and in this order. AI credit lands fast and has no dependency;
    // compute waits on a webhook-driven entitlement. Running them together
    // would provision before the grant on the one timeline where the order
    // matters.
    const aiTask = await grantAiAccess(plan, deps);
    const daemonTask = await provisionDaemon(plan, deps);
    const tasks = [aiTask, daemonTask];
    return {
      commitKey,
      status: deriveCommitStatus(tasks),
      tasks,
      daemonId: daemonTask.daemonId,
    };
  })();

  commits.set(commitKey, run);
  return run;
}

/**
 * The commit, for a person who is asking for something that needs the machine.
 *
 * One still running, or one that got a machine, is returned as it is. One that
 * settled without a machine is run again: the click that led here is the person
 * asking again.
 */
export async function commitForMachine(
  plan: Partial<LaunchPlan> & { commitKey: string },
): Promise<CommitResult> {
  const prior = commits.get(plan.commitKey);
  if (prior) {
    const settled = await prior;
    const task = settled.tasks.find((t) => t.name === "provision_daemon");
    if (task?.status !== "failed" && task?.status !== "pending") return settled;
    if (commits.get(plan.commitKey) === prior) commits.delete(plan.commitKey);
  }
  return commitLaunchPlan(plan);
}

/**
 * The plan's commit key, minting one into the URL if it has none.
 *
 * Stable for one onboarding run and stored in the plan, so it survives a reload
 * mid-provision — which is what makes "reload during provisioning" resume
 * rather than provision again.
 */
export async function ensureCommitKey(
  plan: Partial<LaunchPlan>,
  updatePlan: (updates: Partial<LaunchPlan>) => Promise<void> | void,
): Promise<string> {
  if (plan.commitKey) return plan.commitKey;
  const commitKey = newCommitKey();
  await updatePlan({ commitKey });
  return commitKey;
}

function newCommitKey(): string {
  const cryptoObj = globalThis.crypto;
  if (cryptoObj?.randomUUID) return cryptoObj.randomUUID();
  return `commit-${Date.now()}-${Math.random().toString(36).slice(2, 10)}`;
}
