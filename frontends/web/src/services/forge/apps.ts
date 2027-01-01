// Copyright (c) 2025 Reliant Labs

/**
 * APPS — what a user has built and deployed, as one list.
 *
 * An app is a FORGE PROJECT (forge.yaml `name`), which is already the identity
 * the control plane keys every environment by: (org, project, env). Nothing
 * here invents a new record. The list is the union of two sources the web
 * already reads:
 *
 *   the control plane   every environment in the org (ListEnvironments with
 *                       no project filter), grouped by project, with each
 *                       environment's live URLs from GetStatus.
 *   Reliant projects    a project whose checkout is a forge project but which
 *                       has never been deployed: an app that is not live yet.
 *
 * Plain functions over the cloudEnvs.ts shapes, so the Apps page, the sidebar,
 * the home view and a chat's deploy card all read one model, and the tests
 * build it from object literals.
 */

import type { CloudEnv, CloudEnvStatus } from "./cloudEnvs";
import {
  hostedVerdictOf,
  workloadCustomDomain,
  workloadOpenUrl,
  type ForgeHostedWorkload,
  type HostedVerdict,
} from "./topology";

/**
 * One site a person can open: a frontend (a static site), at its custom
 * domain when that is live and healthy, else at its generated address.
 */
export interface AppLink {
  workload: string;
  url: string;
  /** The URL without its scheme or trailing slash, for display. */
  host: string;
  /** `url` is the tenant's own domain rather than the platform's generated hostname. */
  custom: boolean;
}

export interface AppEnv {
  id: string;
  name: string;
  preview: boolean;
  /** The worst of the environment's deployments, as the control plane judged it. */
  verdict: HostedVerdict;
  /** The release live there, "" before the first deploy. */
  release: string;
  /** When that release was promoted here: the last deploy. */
  deployedAt?: string;
  /** Its sites. Empty while the status loads, and for an environment with no frontend. */
  links: AppLink[];
  /** The status read has not answered yet. */
  loading: boolean;
  /** The status read failed: `release` is "" because nothing could be read, not because nothing was deployed. */
  unread: boolean;
  /**
   * Its live deployments as GetStatus counts them: every one, the ones the
   * control plane judged converged, and the static sites among them. Absent
   * until the status answers.
   */
  workloadCounts?: { total: number; converged: number; static: number };
}

/** The deployments an environment's status lists, counted (AppEnv.workloadCounts). */
export function workloadCountsOf(workloads: readonly ForgeHostedWorkload[]): NonNullable<AppEnv["workloadCounts"]> {
  return {
    total: workloads.length,
    converged: workloads.filter((workload) => workload.verdict === "converged").length,
    static: workloads.filter((workload) => workload.tier === "static").length,
  };
}

export interface AppSummary {
  /** The forge project name — the app's identity, and its console's URL segment. */
  name: string;
  /** The Reliant project whose checkout this app is built from, when there is one. */
  projectId?: string;
  /** Long-lived environments, prod first. */
  envs: AppEnv[];
  /** Preview environments, counted rather than listed: one per open pull request. */
  previews: number;
  /** The newest deploy across every environment. */
  lastDeployedAt?: string;
}

/** The Reliant project fields the app list reads. */
export interface AppProjectRow {
  id: string;
  is_forge: boolean;
  forge_project_name?: string;
}

export function hostOf(url: string): string {
  return url.replace(/^[a-z]+:\/\//i, "").replace(/\/+$/, "");
}

/**
 * The sites a person can open in one environment, by workload name.
 *
 * Frontends only. An API is a backend's address for the frontend and other
 * programs to call, not a destination for a person — its URL lives on the
 * workload's page in the console. A database has no URL, and a site whose
 * address is not allocated yet has nothing to link to: it is left out rather
 * than linked to an empty string. Each link goes through workloadOpenUrl, so a
 * live custom domain wins over the generated hostname here exactly as it does
 * everywhere else.
 */
export function appLinksOf(workloads: ForgeHostedWorkload[]): AppLink[] {
  const links: AppLink[] = [];
  for (const workload of workloads) {
    if (workload.tier !== "static") continue;
    const url = workloadOpenUrl(workload);
    if (!url) continue;
    links.push({ workload: workload.name ?? "", url, host: hostOf(url), custom: workloadCustomDomain(workload) !== "" });
  }
  return links.sort((a, b) => a.workload.localeCompare(b.workload));
}

const ENV_RANK: Record<string, number> = { prod: 0, production: 0, staging: 1 };

/** prod, then staging, then the rest by name. */
export function compareEnvNames(a: string, b: string): number {
  return (ENV_RANK[a] ?? 2) - (ENV_RANK[b] ?? 2) || a.localeCompare(b);
}

/**
 * One environment's status as the list reads it: the answer, `null` when the
 * read failed (nothing to show, but nothing pending either), or `undefined`
 * while it is still loading.
 */
export type AppEnvStatus = CloudEnvStatus | null | undefined;

function toAppEnv(env: CloudEnv, status: AppEnvStatus): AppEnv {
  return {
    id: env.id,
    name: env.name,
    preview: env.kind === "preview",
    verdict: status?.verdict ?? hostedVerdictOf(undefined),
    release: status?.currentPromotion?.releaseVersion ?? "",
    deployedAt: status?.currentPromotion?.createdAt,
    links: status ? appLinksOf(status.workloads) : [],
    loading: status === undefined,
    unread: status === null,
    ...(status ? { workloadCounts: workloadCountsOf(status.workloads) } : {}),
  };
}

/**
 * The environments an app is deployed to: the ones Reliant runs (persistent
 * and preview), and the self-managed ones — the customer's own cluster, which
 * Reliant does not run but whose promotions it records. Leaving those out is
 * how control-plane, deployed to its own cluster 160 times, was listed as "Not
 * deployed yet". A local environment runs on a developer's machine under
 * `forge env up` and is deployed nowhere; an unknown kind is not claimed.
 */
export function isAppEnv(env: CloudEnv): boolean {
  return env.kind === "persistent" || env.kind === "preview" || env.kind === "self_managed";
}

/**
 * Every app: the org's environments grouped by forge project, plus the forge
 * projects among `projects` that have none yet.
 *
 * Ordered by the newest deploy, so what the user just shipped leads; apps that
 * were never deployed follow, by name.
 */
export function buildApps(
  envs: CloudEnv[],
  statuses: ReadonlyMap<string, AppEnvStatus>,
  projects: AppProjectRow[]
): AppSummary[] {
  const byName = new Map<string, AppSummary>();
  const app = (name: string) => {
    let found = byName.get(name);
    if (!found) {
      found = { name, envs: [], previews: 0 };
      byName.set(name, found);
    }
    return found;
  };

  for (const env of envs) {
    if (!env.project || !isAppEnv(env)) continue;
    const summary = app(env.project);
    const appEnv = toAppEnv(env, statuses.get(env.id));
    if (appEnv.preview) summary.previews += 1;
    else summary.envs.push(appEnv);
    if (appEnv.deployedAt && (!summary.lastDeployedAt || appEnv.deployedAt > summary.lastDeployedAt)) {
      summary.lastDeployedAt = appEnv.deployedAt;
    }
  }

  for (const project of projects) {
    const name = (project.forge_project_name ?? "").trim();
    if (!project.is_forge || !name) continue;
    const summary = app(name);
    summary.projectId ??= project.id;
  }

  for (const summary of byName.values()) summary.envs.sort((a, b) => compareEnvNames(a.name, b.name));

  return [...byName.values()].sort((a, b) => {
    if (a.lastDeployedAt && b.lastDeployedAt) return b.lastDeployedAt.localeCompare(a.lastDeployedAt);
    if (a.lastDeployedAt) return -1;
    if (b.lastDeployedAt) return 1;
    return a.name.localeCompare(b.name);
  });
}

/** The one link that stands for the app: prod's site, else the first site in any environment. */
export function primaryLink(app: Pick<AppSummary, "envs">): AppLink | undefined {
  return app.envs.flatMap((env) => env.links)[0];
}

/** Whether the app has a site a person can open right now. */
export function isLive(app: Pick<AppSummary, "envs">): boolean {
  return app.envs.some((env) => env.links.length > 0);
}

/** Whether any long-lived environment has had a release promoted to it. */
export function isDeployed(app: Pick<AppSummary, "envs" | "lastDeployedAt">): boolean {
  return !!app.lastDeployedAt || app.envs.some((env) => env.release !== "");
}

/**
 * Whether the app is known never to have been deployed: no release anywhere,
 * and every environment's status was read. An environment whose read failed
 * may well have one, so the answer then is "unknown", never "not deployed".
 */
export function isNeverDeployed(app: Pick<AppSummary, "envs" | "lastDeployedAt">): boolean {
  return !isDeployed(app) && !app.envs.some((env) => env.unread);
}

// ── A deploy in a chat ──────────────────────────────────────────────────────

/** The environment a shell command deployed to (the transcript's rule, shared with native). */
export { deployedEnvOf } from "@reliantlabs/app-core/deploy-command";
