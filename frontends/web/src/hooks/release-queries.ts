// Copyright (c) 2025 Reliant Labs

/**
 * The Releases pages' reads, on DeployService's generated hooks
 * (hooks/controlplane/deploy-service-hooks_gen.ts), each mapped through
 * services/forge/releases.ts and deployAttempts.ts in `select`.
 *
 * Every request names the tab's org (lib/orgScope), so its generated key does
 * too: one org's ledger is never served as another's, and nothing is read
 * before the org is known. A forge project name and an environment are read in
 * that org. A promote invalidates the whole area in the org it ran in, in one
 * call (invalidateReleaseReadsInOrg). No poll: the ledger moves when somebody
 * promotes, and that path invalidates it — except a rollout or a deploy, which
 * move on their own and are re-read while they are moving.
 *
 * Under a TransportScope (lib/transportScope.tsx: the forge tour's sample app,
 * a test's fixture ledger) the generated hooks read the scope's transport.
 */

import type { QueryClient, QueryFunction } from "@tanstack/react-query";
import { useInfiniteQuery, useQueries, useQuery } from "@tanstack/react-query";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { DeployAttemptState } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { DeployService, GetDeployReleaseResponseSchema, type GetDeployReleaseResponse } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { deployServiceKeys, deployServiceQueries } from "@/hooks/controlplane/deploy-service-hooks_gen";
import { connectClient } from "@/lib/connect";
import { orgQueryEnabled, orgRequest, requestOrgOfKey, useOrgScope, withOrgFailure } from "@/lib/orgScope";
import { useClient } from "@/lib/transportScope";
import { DEPLOY_RUN_LIST_LIMIT, toDeployRunDetail, toDeployRuns } from "@/services/forge/deployAttempts";
import {
  PROMOTIONS_PAGE,
  RELEASE_LIST_LIMIT,
  toPromotionBundle,
  toPromotionRollout,
  toProjectRelease,
  toProjectReleases,
  toReleaseComparison,
  toReleasePromotions,
  toReleaseRecord,
  type ReleasePromotion,
  type ReleaseRecord,
  type ReleaseRollout,
} from "@/services/forge/releases";

import { forgeRetry } from "./forge-model";

/** Every DeployService read the Releases pages make: what a promote refetches. */
const RELEASE_READS = [
  deployServiceKeys.listReleases.all,
  deployServiceKeys.getRelease.all,
  deployServiceKeys.compareReleases.all,
  deployServiceKeys.listPromotions.all,
  deployServiceKeys.getRollout.all,
  deployServiceKeys.getBundle.all,
  deployServiceKeys.listDeployAttempts.all,
  deployServiceKeys.getDeployAttempt.all,
] as const;

/** Refetch every Releases read made in `orgId` (null: those that named none), and no other org's. */
export function invalidateReleaseReadsInOrg(queryClient: QueryClient, orgId: string | null): Promise<void> {
  const inOrg = (query: { queryKey: readonly unknown[] }) => requestOrgOfKey(query.queryKey) === (orgId || null);
  return Promise.all(RELEASE_READS.map((queryKey) => queryClient.invalidateQueries({ queryKey, predicate: inOrg }))).then(() => undefined);
}

/**
 * The project's deploys, newest first (one environment's when `env` names
 * one). Re-read every 10s while one is running — a deploy moves on its own,
 * and the reader is usually watching it — and every minute otherwise, since a
 * deploy can start from any terminal without this page knowing.
 */
export function useDeployRuns(project: string | null | undefined, env?: string) {
  const org = useOrgScope();
  return useQuery(
    withOrgFailure(
      deployServiceQueries.listDeployAttempts(orgRequest({ project: project ?? "", environmentName: env, limit: DEPLOY_RUN_LIST_LIMIT }, org.orgId), {
        enabled: !!project && orgQueryEnabled(org),
        staleTime: 0,
        retry: forgeRetry,
        refetchInterval: (query) => ((query.state.data?.attempts ?? []).some((attempt) => attempt.state === DeployAttemptState.RUNNING) ? 10_000 : 60_000),
        select: toDeployRuns,
      }),
      org,
    ),
  );
}

/** One deploy with its log, re-read while it runs. */
export function useDeployRun(id: string | null) {
  const org = useOrgScope();
  return useQuery(
    withOrgFailure(
      deployServiceQueries.getDeployAttempt(orgRequest({ id: id ?? "" }, org.orgId), {
        enabled: !!id && orgQueryEnabled(org),
        retry: forgeRetry,
        refetchInterval: (query) => (query.state.data?.attempt?.state === DeployAttemptState.RUNNING ? 5_000 : false),
        select: (res) => toDeployRunDetail(res, id ?? ""),
      }),
      org,
    ),
  );
}

/** The project's releases, newest first. */
export function useProjectReleases(project: string | null | undefined) {
  const org = useOrgScope();
  return useQuery(
    withOrgFailure(
      deployServiceQueries.listReleases(orgRequest({ project: project ?? "", limit: RELEASE_LIST_LIMIT }, org.orgId), {
        enabled: !!project && orgQueryEnabled(org),
        staleTime: 15_000,
        retry: forgeRetry,
        select: (res) => toProjectReleases(res, project ?? ""),
      }),
      org,
    ),
  );
}

/**
 * One release; `data` is null when the project has no such release.
 *
 * GetRelease answers a release it does not hold with NotFound. That is an
 * answer, not a failure, so it is cached as the empty response (no release),
 * which toProjectRelease reads as null — never retried, never an error state.
 */
export function useProjectRelease(project: string | null | undefined, version: string | null | undefined) {
  const org = useOrgScope();
  const options = deployServiceQueries.getRelease(orgRequest({ project: project ?? "", version: version ?? "" }, org.orgId), {
    enabled: !!project && !!version && orgQueryEnabled(org),
    staleTime: 15_000,
    retry: forgeRetry,
    select: toProjectRelease,
  });
  const fetchRelease = options.queryFn as QueryFunction<GetDeployReleaseResponse, readonly unknown[]>;
  return useQuery(
    withOrgFailure(
      {
        ...options,
        queryFn: async (context: Parameters<typeof fetchRelease>[0]) => {
          try {
            return await fetchRelease(context);
          } catch (err) {
            if (err instanceof ConnectError && err.code === Code.NotFound) return create(GetDeployReleaseResponseSchema);
            throw err;
          }
        },
      },
      org,
    ),
  );
}

/** What changed from `from` to `to`. Records only, so it is cached for as long as the page lives. */
export function useReleaseComparison(project: string, from: string | null, to: string, environmentId: string | null) {
  const org = useOrgScope();
  return useQuery(
    withOrgFailure(
      deployServiceQueries.compareReleases(orgRequest({ project, fromVersion: from ?? "", toVersion: to, environmentId: environmentId ?? "" }, org.orgId), {
        enabled: !!project && !!from && !!to && from !== to && orgQueryEnabled(org),
        staleTime: 5 * 60_000,
        retry: forgeRetry,
        select: toReleaseComparison,
      }),
      org,
    ),
  );
}

/** What changed from `from` to `to` in one environment, for one workload's objects (the workload History tab). */
export function useWorkloadReleaseComparison(project: string, from: string | null, to: string, environmentId: string, workload: string) {
  const org = useOrgScope();
  return useQuery(
    withOrgFailure(
      deployServiceQueries.compareReleases(
        orgRequest({ project, fromVersion: from ?? "", toVersion: to, environmentId, ...(workload ? { workload } : {}) }, org.orgId),
        {
          enabled: !!project && !!from && !!to && from !== to && !!environmentId && !!workload && orgQueryEnabled(org),
          staleTime: 5 * 60_000,
          retry: forgeRetry,
          select: toReleaseComparison,
        },
      ),
      org,
    ),
  );
}

export interface PromotionsEntry {
  data?: ReleasePromotion[];
  isLoading: boolean;
  error: unknown;
}

/** One environment's promotion ledger request in `orgId`: the key every reader of that ledger shares. */
export function promotionsRequest(environmentId: string, orgId: string | null) {
  return orgRequest({ environmentId, limit: PROMOTIONS_PAGE }, orgId);
}

/** Each environment's promotion ledger, newest first: one cache entry per environment, shared by both pages. */
export function useEnvPromotions(environmentIds: readonly string[]): Map<string, PromotionsEntry> {
  const org = useOrgScope();
  const results = useQueries({
    queries: environmentIds.map((id) =>
      withOrgFailure(
        deployServiceQueries.listPromotions(promotionsRequest(id, org.orgId), {
          enabled: orgQueryEnabled(org),
          staleTime: 15_000,
          retry: forgeRetry,
          select: toReleasePromotions,
        }),
        org,
      ),
    ),
  });
  const byId = new Map<string, PromotionsEntry>();
  environmentIds.forEach((id, index) => {
    const result = results[index];
    byId.set(id, { data: result?.data, isLoading: !!result?.isLoading, error: result?.error ?? null });
  });
  return byId;
}

const SETTLED: readonly ReleaseRollout["phase"][] = ["succeeded", "superseded", "degraded"];

/** One promotion's rollout. Re-read every 10s while it is still moving. */
export function usePromotionRollout(environmentId: string | null, promotionId: string | null) {
  const org = useOrgScope();
  return useQuery(
    withOrgFailure(
      deployServiceQueries.getRollout(orgRequest({ environmentId: environmentId ?? "", promotionId: promotionId ?? "" }, org.orgId), {
        enabled: !!environmentId && !!promotionId && orgQueryEnabled(org),
        staleTime: 10_000,
        refetchInterval: (query) => {
          const phase = query.state.data ? toPromotionRollout(query.state.data)?.phase : undefined;
          return query.state.error || !phase || SETTLED.includes(phase) ? false : 10_000;
        },
        retry: forgeRetry,
        select: toPromotionRollout,
      }),
      org,
    ),
  );
}

/** The bundle a promotion applied. Immutable once recorded. */
export function usePromotionBundle(environmentId: string | null, bundleId: string, digest: string) {
  const org = useOrgScope();
  return useQuery(
    withOrgFailure(
      deployServiceQueries.getBundle(orgRequest({ environmentId: environmentId ?? "", bundleId, digest }, org.orgId), {
        enabled: !!environmentId && (!!bundleId || !!digest) && orgQueryEnabled(org),
        staleTime: Infinity,
        retry: forgeRetry,
        select: toPromotionBundle,
      }),
      org,
    ),
  );
}

/** ListReleases names at most this many projects in one timeline. */
export const RELEASES_MAX_PROJECTS = 50;

/** One page of the merged timeline. No next cursor ends paging, but incomplete means completeness is unproven. */
export interface ReleasesAcrossPage {
  releases: ReleaseRecord[];
  next: string;
  incomplete?: boolean;
}

/**
 * Several projects' releases as one newest-first timeline (the aggregate
 * Releases page), paged by the server's keyset cursor (before_release_id,
 * control-plane#4015): `projects` sorted, each once, or `"all"` for every
 * project of the org (neither project nor projects set). The pre-project
 * releases (project "") come once, whatever is named.
 *
 * A server from before #4015 ignores both fields it does not know: it answers
 * every project's newest releases with no cursor. Without a cursor we cannot
 * distinguish that bounded legacy response from a complete filtered timeline,
 * so a selected-project read stays explicitly incomplete until paging proves
 * continuation support. Each page is held to the projects named (and "").
 * Servers that page but ignore projects are scanned up to ten pages per
 * operation; an unmatched batch with a cursor remains explicitly continuable.
 * More than one read names is `tooMany`, and
 * nothing is fetched. Keyed under listReleases' generated scope (plus a
 * `pages` segment: this entry holds pages, not one response), so a promote's
 * invalidation (invalidateReleaseReadsInOrg) refetches it too.
 */
export function useReleasesAcross(projects: readonly string[] | "all" | null) {
  const org = useOrgScope();
  // The nearest TransportScope's client (a fixture pack, a test), else the app's: what the generated hooks read too.
  const client = useClient(DeployService, connectClient(DeployService));
  const named = projects === null || projects === "all" ? [] : [...new Set(projects)].sort();
  const tooMany = named.length > RELEASES_MAX_PROJECTS;
  const req = orgRequest({ limit: RELEASE_LIST_LIMIT, ...(named.length > 0 ? { projects: named } : {}) }, org.orgId);
  const keep = projects === "all" ? null : new Set(["", ...named]);
  const query = useInfiniteQuery(
    withOrgFailure(
      {
        queryKey: [...deployServiceKeys.listReleases(req), "pages"],
        queryFn: async ({ pageParam, signal }: { pageParam: string; signal: AbortSignal }): Promise<ReleasesAcrossPage> => {
          let cursor = pageParam;
          // Older servers can page without filtering projects. Skip unrelated
          // pages, but bound each operation; the UI can explicitly continue it.
          for (let page = 0; page < 10; page++) {
            signal.throwIfAborted();
            const res = await client.listReleases(cursor ? { ...req, beforeReleaseId: cursor } : req, { signal });
            const releases = (res.releases ?? []).map(toReleaseRecord).filter((release) => release.version !== "" && (keep === null || keep.has(release.project)));
            const next = res.nextBeforeReleaseId ?? "";
            if (next && next === cursor) throw new Error("The release cursor did not advance. Try again later.");
            if (releases.length > 0 || !next) return { releases, next, incomplete: keep !== null && !cursor && !next };
            cursor = next;
          }
          return { releases: [], next: cursor };
        },
        initialPageParam: "",
        getNextPageParam: (last: ReleasesAcrossPage) => last.next || undefined,
        enabled: projects !== null && !tooMany && (projects === "all" || named.length > 0) && orgQueryEnabled(org),
        staleTime: 15_000,
        retry: forgeRetry,
      },
      org,
    ),
  );
  return { ...query, tooMany };
}

/**
 * The environments of several projects in ONE ListEnvironments read (the
 * aggregate Environments grid): `projects` named for a chosen several of at
 * most 50 (control-plane#4015), else the org's (`"all"` only). Oversized
 * selections are disabled, and answers are held to `apps` in `select`, so the grid never lists a
 * project the shell does not show. A server from before #4015 ignores
 * `projects` and answers the org's environments: the same filter keeps the
 * grid right there too.
 */
export function useEnvironmentsAcross(apps: readonly string[], mode: "many" | "all") {
  const org = useOrgScope();
  const named = [...new Set(apps)].sort();
  const tooMany = mode === "many" && named.length > RELEASES_MAX_PROJECTS;
  const request = mode === "many" ? { projects: named } : {};
  const keep = new Set(named);
  const query = useQuery(
    withOrgFailure(
      deployServiceQueries.listEnvironments(orgRequest(request, org.orgId), {
        enabled: !tooMany && named.length > 0 && orgQueryEnabled(org),
        staleTime: 30_000,
        retry: forgeRetry,
        select: (res) => (res.environments ?? []).filter((env) => keep.has(env.project)),
      }),
      org,
    ),
  );
  return { ...query, tooMany };
}
