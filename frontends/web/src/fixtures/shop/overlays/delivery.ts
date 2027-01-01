// Copyright (c) 2025 Reliant Labs

/**
 * The shop pack's overlays for Releases and Workloads
 * (/forge-releases-preview, /forge-workloads-preview), by the preview's
 * `?case=` id: the ledger and workload states shop's story never reaches.
 * Each is put over the pack's app layer, under the real console.
 */

import { create } from "@bufbuild/protobuf";
import { Code } from "@connectrpc/connect";

import { DeploySecretPosture, DeployTier, WorkloadKind } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { DeployService } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { DomainService } from "@/gen/controlplane/services/domain/v1/domain_pb";
import {
  ObservabilityService,
  WorkloadHealth,
  WorkloadJobResult,
  WorkloadJobSchema,
  WorkloadSchema,
} from "@/gen/controlplane/services/observability/v1/observability_pb";

import { ChangeAttributionService, ListChangeContributionsResponseSchema, TeamContributions } from "@/gen/reliant/v1/change_attribution_pb";

import { answering, emptying, failing, refining, stalling } from "../../overlay";
import type { FixturePack } from "../../transport";
import { consoleScenarioHandlers } from "../handlers/console";
import { observabilityHandlers } from "../handlers/observability";
import { createShopApi } from "../model/shopApi";

const deploy = DeployService.method;
const obs = ObservabilityService.method;
const story = consoleScenarioHandlers();

/** The pack's telemetry answers, built at the first answer: building them reads the pack clock, which no module may do at import. */
let telemetryHandlers: Record<string, unknown> | null = null;
const telemetry = () => (telemetryHandlers ??= observabilityHandlers(createShopApi()) as Record<string, unknown>);

/** Every read the Releases pages make of the ledger. */
const LEDGER = [deploy.listReleases, deploy.getRelease, deploy.compareReleases, deploy.listPromotions, deploy.getRollout, deploy.getBundle, deploy.listDeployAttempts, deploy.getDeployAttempt];

/** The Overview's and a workload page's telemetry reads. */
const WORKLOADS = [obs.listWorkloads, obs.getWorkload];

/** prod, as the roster reads it, with one fact of its kind turned. */
function prodAs(name: string, turn: (environment: { hostedSlot: boolean; secretPosture: DeploySecretPosture }) => void): FixturePack {
  return refining(name, deploy.getLiveView, story, (view) => {
    for (const live of view.environments) if (live.environment?.name === "prod") turn(live.environment);
  });
}

/** The pull request each of shop's commits was merged by, which the story leaves out. */
const MERGED_BY: Record<string, number> = { e7d93a2b5c18: 214, a40f6c2d9e77: 212, "3b81d5f0e2c4": 211, c51f08e3a96b: 208 };

/** The comparison's subjects as a squash merge writes them. */
const squashMerged = refining("releases.squash-merged", deploy.compareReleases, story, (comparison) => {
  for (const commit of comparison.commits?.commits ?? []) {
    if (MERGED_BY[commit.sha]) commit.subject += ` (#${MERGED_BY[commit.sha]})`;
  }
});

/**
 * Who made them, as an organization's billing reader who made #214 sees it:
 * their own chat, a teammate's with what the organization paid, their own that
 * nothing confirms, and one nobody recorded.
 */
const madeBy = answering("releases.made-by", ChangeAttributionService.method.listChangeContributions, () =>
  create(ListChangeContributionsResponseSchema, {
    team: TeamContributions.INCLUDED,
    contributions: [
      { pullRequestNumber: 214, workflow: "fix-bug", models: ["claude-opus-5-5", "claude-haiku-4-5"], chatId: "chat-retry", cost: { usdNanos: 4_100_000_000n } },
      { pullRequestNumber: 212, workflow: "agent", models: ["claude-sonnet-5"], cost: { usdNanos: 12_380_000_000n, orgPaidOnly: true, shared: true } },
      { pullRequestNumber: 208, workflow: "agent", models: ["claude-opus-5-5"], chatId: "chat-status", cost: { callsWithoutPrice: 31n }, unconfirmed: true },
    ],
  }),
);

/** The same page for someone whose GitHub account cannot access the repository. */
const madeByNoAccess = answering("releases.made-by-no-access", ChangeAttributionService.method.listChangeContributions, () =>
  create(ListChangeContributionsResponseSchema, { team: TeamContributions.NO_REPOSITORY_ACCESS }),
);

export const deliveryOverlays = {
  releases: {
    empty: emptying("releases.empty", [deploy.listReleases, deploy.getRelease, deploy.listPromotions, deploy.listDeployAttempts]),
    loading: stalling("releases.loading", LEDGER),
    error: failing("releases.error", LEDGER, Code.Unavailable, "control plane unavailable"),
    "ledger-failed": failing("releases.ledger-failed", deploy.listPromotions, Code.Unavailable, "ledger unavailable"),
    "compare-fails": failing("releases.compare-fails", deploy.compareReleases, Code.DeadlineExceeded, "compare timed out"),
    "made-by": [squashMerged, madeBy],
    "made-by-no-access": [squashMerged, madeByNoAccess],
    "made-by-loading": [squashMerged, stalling("releases.made-by-loading", ChangeAttributionService.method.listChangeContributions)],
  },
  workloads: {
    /** The worker crash-looping in every environment: the Overview's red row, and a workload worth restarting. */
    "crash-looping": refining("workloads.crash-looping", obs.listWorkloads, telemetry, (list) => {
      for (const row of list.workloads) {
        if (row.workload !== "worker") continue;
        Object.assign(row, { health: WorkloadHealth.CRASH_LOOPING, healthReason: "CrashLoopBackOff", restartsInWindow: 14n, readyReplicas: 0 });
      }
    }),
    /**
     * The shop's jobs listed as workloads, as a hosted environment's are
     * (owner, 2026-11-24): shop-migrate declared at one copy, its run
     * completed and nothing of it running — what the control plane called
     * "0 of 1 replicas ready", degraded, and the Overview drew yellow — beside
     * a seed job whose latest run failed. A job reads its runs: the migration
     * green with when it ran, the seed red with why.
     */
    jobs: refining("workloads.jobs", obs.listWorkloads, telemetry, (list) => {
      const envs = [...new Set(list.workloads.map((row) => row.envId))];
      for (const envId of envs) {
        const base = list.workloads.find((row) => row.envId === envId)!;
        const job = (workload: string) =>
          create(WorkloadSchema, {
            ...base,
            workload,
            kind: WorkloadKind.JOB,
            health: WorkloadHealth.DEGRADED,
            healthReason: "0 of 1 replicas ready",
            replicasObserved: 0,
            readyReplicas: 0,
            desiredReplicas: 1,
            containers: [],
            pods: [],
          });
        list.workloads.push(job("shop-migrate"), job("seed"));
        const migrated = list.jobs.find((run) => run.envId === envId && run.workload === "shop-migrate");
        const at = migrated?.finishedAt ?? base.latestWarning?.time;
        list.jobs.unshift(
          create(WorkloadJobSchema, {
            envId,
            envName: base.envName,
            name: "seed-3c81f0aa21",
            workload: "seed",
            result: WorkloadJobResult.FAILED,
            reason: "BackoffLimitExceeded",
            releaseVersion: base.releaseVersion,
            startedAt: at,
            finishedAt: at,
          })
        );
      }
    }),
    empty: emptying("workloads.empty", WORKLOADS),
    loading: stalling("workloads.loading", WORKLOADS),
    error: failing("workloads.error", WORKLOADS, Code.Unavailable, "upstream connect error"),
    "not-set-up": failing("workloads.not-set-up", WORKLOADS, Code.FailedPrecondition, "observability is not set up for this organization yet"),
    /** prod on the team's own cluster: no hosted slot, so no restart. */
    "self-managed": prodAs("workloads.self-managed", (environment) => {
      environment.hostedSlot = false;
    }),
    /** prod as a local stack (`forge env up`): readable secrets, so no restart. */
    local: prodAs("workloads.local", (environment) => {
      environment.secretPosture = DeploySecretPosture.READABLE;
    }),
    /** Restart and stop reach the control plane, which refuses them. */
    "action-fails": failing("workloads.action-fails", [deploy.restartWorkload, deploy.scale], Code.PermissionDenied, "the caller may not write deployments in this organization"),
    "config-denied": failing("workloads.config-denied", deploy.getWorkloadConfig, Code.PermissionDenied, "config read denied"),
    "config-unsupported": failing("workloads.config-unsupported", deploy.getWorkloadConfig, Code.Unimplemented, "old server"),
    "no-envs": emptying("workloads.no-envs", [deploy.getLiveView, deploy.listEnvironments]),
    "no-frontends": refining("workloads.no-frontends", deploy.getStatus, story, (status) => {
      status.deployments = status.deployments.filter((row) => row.deployment?.tier !== DeployTier.STATIC);
    }),
    "frontends-loading": stalling("workloads.frontends-loading", deploy.getStatus),
    "domains-unreadable": failing("workloads.domains-unreadable", DomainService.method.listDomains, Code.Unavailable, "custom domains unreachable"),
  },
} satisfies Record<string, Record<string, FixturePack | readonly FixturePack[]>>;
