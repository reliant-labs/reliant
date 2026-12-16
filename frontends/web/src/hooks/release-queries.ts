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

import type { QueryClient, QueryFunction, QueryKey, UseQueryOptions } from "@tanstack/react-query";
import { useInfiniteQuery, useQueries, useQuery } from "@tanstack/react-query";
import { useCallback } from "react";
import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";

import { DeployAttemptState } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { DeployService, GetDeployReleaseResponseSchema, type GetDeployReleaseResponse, type ListDeployReleasesResponse } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { deployServiceKeys, deployServiceQueries } from "@/hooks/controlplane/deploy-service-hooks_gen";
import { connectClient } from "@/lib/connect";
import { orgQueryEnabled, orgRequest, requestOrgOfKey, useOrgScope, withOrgFailure } from "@/lib/orgScope";
import { useClient } from "@/lib/transportScope";
import { DEPLOY_RUN_LIST_LIMIT, toDeployRunDetail, toDeployRuns, type DeployRun } from "@/services/forge/deployAttempts";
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
import { appOfEnvId, expandEnvIds, isMergedEnvId, ownersOf, qualify, qualifyBy, useAppSet, useAppsOf } from "./appSet";
import { useOneOrSet, type MemberResult } from "./appSetQueries";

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
  // A set's app (hooks/appSet.tsx) is every member's deploys, newest first, each with its app.
  const apps = useAppsOf(project);
  const optionsFor = (app: string) =>
    withOrgFailure(
      deployServiceQueries.listDeployAttempts(orgRequest({ project: app, environmentName: env, limit: DEPLOY_RUN_LIST_LIMIT }, org.orgId), {
        enabled: !!app && orgQueryEnabled(org),
        staleTime: 0,
        retry: forgeRetry,
        refetchInterval: (query) => ((query.state.data?.attempts ?? []).some((attempt) => attempt.state === DeployAttemptState.RUNNING) ? 10_000 : 60_000),
        select: toDeployRuns,
      }),
      org,
    ) as unknown as UseQueryOptions<DeployRun[], Error, DeployRun[], QueryKey>;
  const set = useAppSet();
  const merge = useCallback(
    (results: MemberResult<DeployRun[]>[]): DeployRun[] =>
      results
        .flatMap(({ app, data }) => data.map((run) => ({ ...run, project: run.project ?? app, release: qualify(set, "versions", app, run.release) })))
        .sort((a, b) => (b.startedAt ?? "").localeCompare(a.startedAt ?? "")),
    [set],
  );
  return useOneOrSet(apps, optionsFor, merge);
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
  // A set's app (hooks/appSet.tsx) is every member's releases in ONE read (setReleasesQuery), newest first; each names its project.
  const apps = useAppsOf(project);
  const several = apps.length > 1;
  const oneOptions = projectReleasesQuery(org, several ? "" : (apps[0] ?? ""));
  const one = useQuery({ ...oneOptions, enabled: !several && (oneOptions.enabled ?? true) });
  const owner = setReleaseOwner(apps, project ?? "");
  const select = useCallback((res: ListDeployReleasesResponse) => qualifyReleases(toSetReleases(res, apps, owner)), [apps, owner]);
  const set = useQuery(setReleasesQuery(org, apps, select));
  return several ? set : one;
}

/** One app's releases read in `org`: useProjectReleases' query, for a set's members too (hooks/appSet.tsx). */
export function projectReleasesQuery(org: ReturnType<typeof useOrgScope>, app: string) {
  return withOrgFailure(
    deployServiceQueries.listReleases(orgRequest({ project: app, limit: RELEASE_LIST_LIMIT }, org.orgId), {
      enabled: !!app && orgQueryEnabled(org),
      staleTime: 15_000,
      retry: forgeRetry,
      select: (res) => toProjectReleases(res, app),
    }),
    org,
  ) as unknown as UseQueryOptions<ReleaseRecord[], Error, ReleaseRecord[], QueryKey>;
}

/**
 * A set's releases page: as many releases as its members' own reads loaded
 * together (RELEASE_LIST_LIMIT each), within ListReleases' 500.
 */
export function setReleaseLimit(members: number): number {
  return Math.min(500, RELEASE_LIST_LIMIT * Math.max(1, members));
}

/**
 * Who a set's pre-project releases (project "") are shown as cut by: the
 * console's app when it is a member, else the first member (where a link to
 * an object of no known member goes, consoleAppSet.tsx resolveTarget).
 * ListReleases.projects returns them once for the whole set, and which
 * member cut them is not recorded anywhere.
 */
export function setReleaseOwner(apps: readonly string[], focus: string): string {
  return apps.includes(focus) ? focus : (apps[0] ?? focus);
}

/**
 * A set of apps' releases in ONE read (ListReleases.projects, control-plane#4015;
 * hooks/appSet.tsx): newest first across the members, `setReleaseLimit` of
 * them. Shared by the set's naming (appSetValue.ts) and useProjectReleases,
 * each with its own `select`. A server from before #4015 ignores `projects`
 * and answers the org's newest releases: toSetReleases keeps the members'.
 */
export function setReleasesQuery<T>(org: ReturnType<typeof useOrgScope>, apps: readonly string[], select: (res: ListDeployReleasesResponse) => T) {
  // At most APP_SET_MAX (12) members, within ListReleases' 50 projects.
  const projects = [...new Set(apps)].sort();
  return withOrgFailure(
    deployServiceQueries.listReleases(orgRequest({ projects, limit: setReleaseLimit(projects.length) }, org.orgId), {
      enabled: projects.length > 1 && orgQueryEnabled(org),
      staleTime: 15_000,
      retry: forgeRetry,
      select,
    }),
    org,
  ) as unknown as UseQueryOptions<ListDeployReleasesResponse, Error, T, QueryKey>;
}

/**
 * The set's releases from one ListReleases.projects answer, newest first,
 * each naming the member that cut it; a pre-project release (project "")
 * names `owner` (setReleaseOwner). A release of no member is left out.
 */
export function toSetReleases(res: ListDeployReleasesResponse, apps: readonly string[], owner: string): ReleaseRecord[] {
  const members = new Set(apps);
  return (res.releases ?? [])
    .map(toReleaseRecord)
    .filter((release) => release.version !== "" && (release.project === "" || members.has(release.project)))
    .map((release) => (release.project ? release : { ...release, project: owner }))
    .sort((a, b) => (b.createdAt ?? "").localeCompare(a.createdAt ?? ""));
}

/** The set's releases as one app's list: a version two members both cut is shown as `app/version` (hooks/appSet.tsx). */
export function qualifyReleases(releases: readonly ReleaseRecord[]): ReleaseRecord[] {
  const owners = ownersOf(releases, (release) => release.project, (release) => release.version);
  return releases.map((release) => ({ ...release, version: qualifyBy(owners, release.project, release.version) }));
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
  // A set's environment (hooks/appSet.tsx) is every member's of that name: one ledger, newest first.
  const set = useAppSet();
  const read = expandEnvIds(set, environmentIds);
  const results = useQueries({
    queries: read.map((id) =>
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
  const byMember = new Map<string, PromotionsEntry>();
  read.forEach((id, index) => {
    const result = results[index];
    byMember.set(id, { data: result?.data, isLoading: !!result?.isLoading, error: result?.error ?? null });
  });
  const byId = new Map<string, PromotionsEntry>();
  for (const id of environmentIds) {
    if (!isMergedEnvId(id)) {
      byId.set(id, byMember.get(id) ?? { isLoading: false, error: null });
      continue;
    }
    const memberIds = expandEnvIds(set, [id]);
    const entries = memberIds.map((member) => byMember.get(member)!);
    const answered = memberIds.filter((member) => byMember.get(member)!.data);
    byId.set(id, {
      // One ledger, newest first; each promotion's version as the set names it.
      data:
        answered.length > 0
          ? answered
              .flatMap((member) => byMember.get(member)!.data!.map((promotion) => ({ ...promotion, releaseVersion: qualify(set, "versions", appOfEnvId(set, member), promotion.releaseVersion) })))
              .sort((a, b) => (b.createdAt ?? "").localeCompare(a.createdAt ?? ""))
          : undefined,
      isLoading: entries.some((entry) => entry.isLoading),
      error: entries.length > 0 && entries.every((entry) => entry.error) ? entries[0]!.error : null,
    });
  }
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

/** One page of the merged timeline. No next cursor ends paging; `incomplete`: a bounded answer from a server that does not page, so releases may be missing. */
export interface ReleasesAcrossPage {
  releases: ReleaseRecord[];
  next: string;
  incomplete?: boolean;
}

/**
 * Several projects' releases as one newest-first timeline (the blended
 * Releases page), paged by the server's keyset cursor (before_release_id,
 * control-plane#4015): `projects` sorted, each once, or `"all"` for every
 * project of the org (neither project nor projects set). The pre-project
 * releases (project "") come once, whatever is named.
 *
 * A server from before #4015 ignores both fields it does not know: it answers
 * every project's newest releases, at most RELEASE_LIST_LIMIT, with no
 * cursor. A full page with no cursor is that bounded answer, so a
 * selected-project read marks it `incomplete` (a server that pages always
 * sends a cursor after a full page). Each page is held to the projects named
 * (and "").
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
            const raw = res.releases ?? [];
            const releases = raw.map(toReleaseRecord).filter((release) => release.version !== "" && (keep === null || keep.has(release.project)));
            const next = res.nextBeforeReleaseId ?? "";
            if (next && next === cursor) throw new Error("The release cursor did not advance. Try again later.");
            if (releases.length > 0 || !next) return { releases, next, incomplete: keep !== null && !next && raw.length >= RELEASE_LIST_LIMIT };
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
