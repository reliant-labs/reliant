// Copyright (c) 2026 Reliant Labs

/**
 * The set of apps the console shows as one (appSet.tsx), read: each member's
 * live view merged by environment name, and the names each member uses (its
 * workloads, its release versions), which decide what a page shows qualified.
 *
 * Every read here is a page's own cache entry: each member's live view (the
 * one-app entry; GetLiveView names one project), the set's releases
 * (useProjectReleases' one ListReleases.projects read), and the set's
 * workloads read the Overview and Services make at their default window, so
 * building the set costs the pages nothing extra.
 */

import { useCallback, useMemo } from "react";
import { useQueries, useQuery, type QueryKey, type UseQueryOptions } from "@tanstack/react-query";

import type { ListDeployReleasesResponse } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { transport as appTransport } from "@/lib/connect";
import { orgQueryEnabled, useOrgScope, withOrgFailure } from "@/lib/orgScope";
import { useTransport } from "@/lib/transportScope";
import type { ObsScope } from "@/services/controlPlane/observability/types";

import { liveViewFailure, mergeLiveEnvs, ownersOf, type AppSetMember, type AppSetNaming, type AppSetValue } from "./appSet";
import { useSetQuery, type MemberResult } from "./appSetQueries";
import { liveViewQuery, type LiveViewResult } from "./forge-queries";
import { hasLiveControlPlane } from "../services/forge/live";
import { useObservabilityOrg, useWorkloads } from "./observability-queries";
import { setReleaseOwner, setReleasesQuery, toSetReleases } from "./release-queries";

/** The window the set's names are read over: the Overview's and Services' default, so the read is theirs. */
const NAMING_RANGE = "24h";

/**
 * The set of `members` read as one app; null `members`: no set (nothing is
 * read). `focus` is the console's app, which stands for the set.
 */
export function useAppSetValue(focus: string, members: readonly AppSetMember[] | null, beyondCap = 0): AppSetValue | null {
  const org = useOrgScope();
  const transport = useTransport(appTransport);
  const apps = useMemo(() => (members ?? []).map((member) => member.app), [members]);
  const several = !!members;

  // ── The names: workloads over the set and its releases, one plural read each. ──
  const obsOrg = useObservabilityOrg();
  const workloadsScope = useMemo<ObsScope | null>(
    () => (several && obsOrg.orgId ? { orgId: obsOrg.orgId, projectIds: apps, envIds: [], filters: [] } : null),
    [several, obsOrg.orgId, apps],
  );
  const workloads = useWorkloads(workloadsScope, NAMING_RANGE);
  // The set's releases (ListReleases.projects): useProjectReleases' cache entry over the set, unqualified here.
  const releaseOwner = setReleaseOwner(apps, focus);
  const selectReleases = useCallback((res: ListDeployReleasesResponse) => toSetReleases(res, apps, releaseOwner), [apps, releaseOwner]);
  const releasesOptions = setReleasesQuery(org, apps, selectReleases);
  const releases = useQuery({ ...releasesOptions, enabled: several && (releasesOptions.enabled ?? true) });

  // Each member's live view (the one-app entries): the env ids, which say whose a workload is.
  const liveEnabled = hasLiveControlPlane() && orgQueryEnabled(org);
  const memberViews = useQueries({ queries: apps.map((app) => withOrgFailure({ ...liveViewQuery(transport, app, org.orgId), enabled: several && liveEnabled }, org)) });
  const viewsKey = memberViews.map((result) => result.dataUpdatedAt).join(",");
  const byApp = useMemo(
    () => memberViews.map((result, index) => ({ app: apps[index]!, envs: result.data?.envs ?? [] })),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [apps, viewsKey],
  );
  const appOfEnvFromViews = useMemo(() => new Map(byApp.flatMap(({ app, envs }) => envs.map((env) => [env.id, app] as const))), [byApp]);

  const naming = useMemo<AppSetNaming>(() => {
    const listed = [...(workloads.data?.workloads ?? []).map((w) => ({ envId: w.envId, name: w.workload })), ...(workloads.data?.jobs ?? []).map((j) => ({ envId: j.envId, name: j.workload }))];
    return {
      workloads: ownersOf(listed, (item) => appOfEnvFromViews.get(item.envId), (item) => item.name),
      versions: ownersOf(releases.data ?? [], (release) => release.project, (release) => release.version),
    };
  }, [workloads.data, appOfEnvFromViews, releases.data]);

  // ── The merged live view. ──
  const merge = useCallback(
    (results: MemberResult<LiveViewResult>[]): LiveViewResult => {
      const available = results.filter((result) => result.data.availability === "available");
      const first = results[0]?.data;
      return {
        // One member read is enough to show the set; none read says why the first failed.
        availability: available.length > 0 ? "available" : (first?.availability ?? "available"),
        envs: mergeLiveEnvs(focus, available.map((result) => ({ app: result.app, envs: result.data.envs })), naming).envs,
        detail: available.length > 0 ? "" : (first?.detail ?? ""),
      };
    },
    [focus, naming],
  );
  const liveView = useSetQuery(
    apps,
    (app) => withOrgFailure({ ...liveViewQuery(transport, app, org.orgId), enabled: liveEnabled }, org) as UseQueryOptions<LiveViewResult, Error, LiveViewResult, QueryKey>,
    merge,
    { enabled: several, failureOf: liveViewFailure },
  );
  const maps = useMemo(() => mergeLiveEnvs(focus, byApp, naming), [focus, byApp, naming]);

  return useMemo(
    () => (members ? { focus, members, beyondCap, appOfEnv: maps.appOfEnv, membersOfEnv: maps.membersOfEnv, liveView, naming } : null),
    [focus, members, beyondCap, maps, liveView, naming],
  );
}
