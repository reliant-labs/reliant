// Copyright (c) 2026 Reliant Labs

/**
 * shop's staging DATABASE asleep, waking and held (design-db-sleep): the
 * managed Postgres of ./databases.ts, which sleeps when every app that uses it
 * sleeps (or nothing connected for its idle window) and wakes before them.
 * (/forge-pane-preview?scenario=databases-asleep&path=/forge/p/shop/data,
 * …&path=/forge/p/shop/environments/staging)
 *
 * The control plane reports it as DeployService.GetStatus and
 * GetManagedDatabase do: the database observed SUSPENDED with suspend_reason
 * SLEEPING (or the hold), its phase still READY; an app held for its wake
 * observed PROGRESSING with last_error "WaitingForDatabase: …", the Ready
 * reason the workload operator writes (internal/operators/workload
 * database_sleep.go).
 *
 *   databases-asleep   staging asleep, its database too: Wake now says it
 *                      takes about a minute.
 *   databases-waking   a visit woke staging: its apps wait for `shop`, which
 *                      is still starting.
 *   databases-held     staging's owner stopped it: the database is held, not
 *                      asleep, and nothing wakes it.
 */

import type { MessageShape } from "@bufbuild/protobuf";

import { DeployObservedState, DeployRunState, DeploySuspendReason, DeployTier, DeployVerdict } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { DeployService, type GetDeploymentStatusResponseSchema } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { ObservabilityService, WorkloadCause, WorkloadHealth, type Workload } from "@/gen/controlplane/services/observability/v1/observability_pb";

import { refining } from "../../overlay";
import type { FixturePack } from "../../transport";
import { consoleScenarioHandlers } from "../handlers/console";
import { shopScenario } from "../index";
import { answeringShopDatabase, pushShopDatabase } from "./databases";
import { sleepingWorkloads, wakes } from "./sleep";

const deploy = DeployService.method;
const obs = ObservabilityService.method;

/** The environment whose database sleeps. */
const ENV = { id: "env-staging", name: "staging" } as const;

/** What the workload operator writes while a workload waits for `shop` (database_sleep.go). */
export const WAITING_FOR_SHOP = 'WaitingForDatabase: database "shop" was asleep and is waking up; this workload starts once it accepts connections';

type Mode = "asleep" | "waking" | "held";

const isEnv = (environmentId: string | undefined) => environmentId === ENV.id || environmentId === ENV.name;

/** Every environment lists `shop`; staging's deployments read as `mode` says. */
function status(name: string, mode: Mode): FixturePack {
  return refining(name, deploy.getStatus, () => consoleScenarioHandlers(), (answer: MessageShape<typeof GetDeploymentStatusResponseSchema>, req) => {
    pushShopDatabase(answer);
    if (!isEnv(req.environmentId)) return;
    for (const row of answer.deployments) {
      const d = row.deployment;
      if (!d || d.tier === DeployTier.STATIC || !d.observed) continue;
      const database = d.tier === DeployTier.DATABASE;
      if (mode === "held") {
        d.runState = DeployRunState.SUSPENDED;
        Object.assign(d.observed, { state: DeployObservedState.SUSPENDED, suspendReason: DeploySuspendReason.OWNER, replicas: 0 });
      } else if (mode === "asleep" || database) {
        // A waking database is reported asleep until its primary accepts connections.
        Object.assign(d.observed, { state: DeployObservedState.SUSPENDED, suspendReason: DeploySuspendReason.SLEEPING, replicas: 0 });
      } else {
        Object.assign(d.observed, { state: DeployObservedState.PROGRESSING, suspendReason: DeploySuspendReason.UNSPECIFIED, replicas: 0, lastError: WAITING_FOR_SHOP });
      }
      // Settled (or held) at zero, as declared: not drift.
      row.verdict = mode === "waking" && !database ? DeployVerdict.CONVERGING : DeployVerdict.CONVERGED;
    }
  });
}

/** staging's `shop` as GetManagedDatabase reports it: ready by phase, and why no instance runs. */
function managed(name: string, mode: Mode): FixturePack {
  const reason = mode === "held" ? DeploySuspendReason.OWNER : DeploySuspendReason.SLEEPING;
  return answeringShopDatabase(name, "healthy", (env, db) => (env === ENV.name ? { ...db, suspendReason: reason } : db));
}

/** staging's long-running workloads in the observability verdict, with `fields` turned. */
function stagingWorkloads(name: string, fields: Partial<Workload>): FixturePack[] {
  const pack = () => shopScenario().handlers as Record<string, unknown>;
  const turn = (workloads: Workload[]) => {
    for (const w of workloads) if (w.envName === ENV.name) Object.assign(w, { healthCause: WorkloadCause.NONE, healthDetail: "", replicasObserved: 0, readyReplicas: 0, pods: [] }, fields);
  };
  return [
    refining(`${name}.list`, obs.listWorkloads, pack, (list) => turn(list.workloads)),
    refining(`${name}.get`, obs.getWorkload, pack, (detail) => turn(detail.workloads)),
  ];
}

/** An app held for its database reads, to telemetry, as rolling out with nothing ready yet. */
const waitingWorkloads = (name: string) =>
  stagingWorkloads(name, { health: WorkloadHealth.PENDING, healthReason: "Rolling out a new version", suspendReason: DeploySuspendReason.UNSPECIFIED });

/** The owner's stop, as workloadhealth words it. */
const stoppedWorkloads = (name: string) =>
  stagingWorkloads(name, { health: WorkloadHealth.SUSPENDED, healthReason: "Stopped by its owner", suspendReason: DeploySuspendReason.OWNER, desiredReplicas: 0 });

export const databaseSleepOverlays = {
  "databases-asleep": [
    status("dbsleep.asleep.status", "asleep"),
    managed("dbsleep.asleep", "asleep"),
    ...sleepingWorkloads("dbsleep.asleep.workloads"),
    wakes("dbsleep.asleep.wake", true),
  ],
  "databases-waking": [status("dbsleep.waking.status", "waking"), managed("dbsleep.waking", "waking"), ...waitingWorkloads("dbsleep.waking.workloads")],
  "databases-held": [
    status("dbsleep.held.status", "held"),
    managed("dbsleep.held", "held"),
    ...stoppedWorkloads("dbsleep.held.workloads"),
  ],
} satisfies Record<string, FixturePack | readonly FixturePack[]>;
