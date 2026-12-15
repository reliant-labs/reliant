// Copyright (c) 2026 Reliant Labs

/**
 * shop's staging ASLEEP (scale-to-zero): nothing used it for its idle window,
 * so the platform scaled its long-running workloads to zero. The static site
 * stays published (files on the edge never sleep).
 * (/forge-pane-preview?scenario=asleep&path=/forge/p/shop/environments/staging)
 *
 * The control plane reports it as DeployService.GetStatus does: observed
 * SUSPENDED with suspend_reason SLEEPING, declared RUNNING; and as the
 * observability verdict does: SUSPENDED, with the plain-language reason
 * control-plane's workloadhealth writes. DeployService.WakeEnvironment answers
 * the "Wake now" button.
 *
 *   asleep          staging asleep; Wake now records the wake (3 workloads).
 *   asleep-data     the whole environment slept, its databases too, so the
 *                   wake takes about a minute.
 *   asleep-held     staging asleep, but its owner stopped `worker`: a wake
 *                   never lifts a stop, so Wake now is off and says why.
 *   asleep-refused  the status said asleep, but the control plane refuses the
 *                   wake (the plan lapsed since): the refusal, verbatim.
 *
 * An overlay, not the pack's story: a sleeping environment moves every
 * surface that lists deployments (Overview, Services, the visual baselines).
 */

import { Code, ConnectError } from "@connectrpc/connect";

import { DeployObservedState, DeployRunState, DeploySuspendReason, DeployTier, DeployVerdict } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { DeployService } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { ObservabilityService, WorkloadCause, WorkloadHealth, type Workload } from "@/gen/controlplane/services/observability/v1/observability_pb";

import { answering, refining } from "../../overlay";
import type { FixturePack } from "../../transport";
import { consoleScenarioHandlers } from "../handlers/console";
import { shopScenario } from "../index";

const deploy = DeployService.method;
const obs = ObservabilityService.method;

/** The environment that sleeps. */
const ENV = { id: "env-staging", name: "staging" } as const;
/** What control-plane's workloadhealth says of a sleeping workload (internal/workloadhealth/health.go). */
export const SLEEPING_HEALTH_REASON = "Sleeping: nothing used it for a while, and it wakes on its next visit";

/** The pack's own answers, built at the first answer (they read the pack clock, which a harness pins after import). */
let handlers: Record<string, unknown> | null = null;
const pack = (): Record<string, unknown> => (handlers ??= shopScenario().handlers as Record<string, unknown>);

const isEnv = (environmentId: string | undefined) => environmentId === ENV.id || environmentId === ENV.name;

/** staging's status: every backend asleep; `stopped` names workloads its owner stopped instead. */
function sleepingStatus(name: string, stopped: readonly string[] = []): FixturePack {
  return refining(name, deploy.getStatus, () => consoleScenarioHandlers(), (status, req) => {
    if (!isEnv(req.environmentId)) return;
    for (const row of status.deployments) {
      const d = row.deployment;
      if (!d || d.tier === DeployTier.STATIC || !d.observed) continue;
      const owner = stopped.includes(d.name);
      if (owner) d.runState = DeployRunState.SUSPENDED;
      Object.assign(d.observed, {
        state: DeployObservedState.SUSPENDED,
        suspendReason: owner ? DeploySuspendReason.OWNER : DeploySuspendReason.SLEEPING,
        replicas: 0,
      });
      // Settled at zero, as declared: a sleeping workload is not drift.
      row.verdict = DeployVerdict.CONVERGED;
    }
  });
}

/** The observability verdict of staging's long-running workloads: SUSPENDED, saying it wakes (or the owner's stop). */
export function sleepingWorkloads(name: string, stopped: readonly string[] = []): FixturePack[] {
  const turn = (workloads: Workload[]) => {
    for (const w of workloads) {
      if (w.envName !== ENV.name) continue;
      Object.assign(w, {
        health: WorkloadHealth.SUSPENDED,
        healthReason: stopped.includes(w.workload) ? "Stopped by its owner" : SLEEPING_HEALTH_REASON,
        healthCause: WorkloadCause.NONE,
        healthDetail: "",
        suspendReason: stopped.includes(w.workload) ? DeploySuspendReason.OWNER : DeploySuspendReason.SLEEPING,
        replicasObserved: 0,
        readyReplicas: 0,
        desiredReplicas: 0,
        pods: [],
      });
    }
  };
  return [
    refining(`${name}.list`, obs.listWorkloads, pack, (list) => turn(list.workloads)),
    refining(`${name}.get`, obs.getWorkload, pack, (detail) => turn(detail.workloads)),
  ];
}

/** "Wake now", as WakeEnvironment records it. */
export function wakes(name: string, data: boolean): FixturePack {
  return answering(name, deploy.wakeEnvironment, () => ({ sleeping: true, woken: 3, alreadyWaking: 0, data }));
}

export const sleepOverlays = {
  asleep: [sleepingStatus("sleep.asleep"), ...sleepingWorkloads("sleep.asleep.workloads"), wakes("sleep.asleep.wake", false)],
  "asleep-data": [sleepingStatus("sleep.data"), ...sleepingWorkloads("sleep.data.workloads"), wakes("sleep.data.wake", true)],
  "asleep-held": [sleepingStatus("sleep.held", ["worker"]), ...sleepingWorkloads("sleep.held.workloads", ["worker"]), wakes("sleep.held.wake", false)],
  "asleep-refused": [
    sleepingStatus("sleep.refused"),
    ...sleepingWorkloads("sleep.refused.workloads"),
    answering("sleep.refused.wake", deploy.wakeEnvironment, () => {
      throw new ConnectError(
        "deployment api is suspended because the organization's plan lapsed; waking cannot start it until billing is restored",
        Code.FailedPrecondition,
      );
    }),
  ],
} satisfies Record<string, FixturePack | readonly FixturePack[]>;
