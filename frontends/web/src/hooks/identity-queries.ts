// Copyright (c) 2025 Reliant Labs

/**
 * React Query hooks for an environment's Identity tab
 * (controlplane.v1.IdentityService), over its generated hooks
 * (hooks/controlplane/identity-service-hooks_gen.ts). Those resolve their
 * client from the QueryClient they run on, so the tab reads a
 * TransportScope's transport inside one (a sample app) and the app's
 * anywhere else; tests answer them at the transport.
 *
 * Every request names (org, env), so two environments never share an answer,
 * and a write re-reads exactly the environment it changed
 * (useIdentityWriteOptions).
 */

import { useMemo, useState } from "react";
import { useMutation, useQueries, useQuery, useQueryClient, type InfiniteData, type QueryClient } from "@tanstack/react-query";
import { useRouteOrgIdOverride } from "@/lib/orgScope";

import { IdentityService, type GetIdentityStatusResponse, type ListIdentityUsersResponse } from "@/gen/controlplane/services/identity/v1/identity_pb";
import {
  identityServiceKeys,
  identityServiceQueries,
  useGetIdentityStatus,
  useGetUser,
  useListUsersInfinite,
} from "@/hooks/controlplane/identity-service-hooks_gen";
import { connectClient } from "@/lib/connect";
import { scopedClient } from "@/lib/transportScope";
import { currentOrgId } from "@/services/controlPlane/orgs";
import {
  identityStateOf,
  listIdentityUsersRequest,
  toIdentityExportURL,
  toIdentityStatus,
  toIdentityUser,
  toIdentityUsersPage,
  type IdentityRole,
  type IdentityUser,
  type IdentityUserFilter,
  type IdentityUsersPage,
} from "@/services/controlPlane/identity/api";
import { identityErrorKind, identityRetry } from "@/services/controlPlane/identity/errors";

export const identityKeys = {
  /** The caller's org outside the org tree (currentOrgId), not an IdentityService read. */
  org: () => ["identity", "org"] as const,
};

/** The caller's current org, which every identity request is scoped by. The server verifies membership. */
export function useIdentityOrg() {
  // On an org page, the route's org (lib/orgScope.ts); the query only outside the org tree.
  const routeOrg = useRouteOrgIdOverride();
  const org = useQuery({
    queryKey: identityKeys.org(),
    // The active org (the switcher's choice, else the person's default): the app's, in a scope too.
    queryFn: () => currentOrgId(),
    staleTime: 5 * 60_000,
    retry: identityRetry,
    enabled: routeOrg === undefined,
  });
  if (routeOrg !== undefined) return { orgId: routeOrg, isLoading: routeOrg === null, error: null };
  return { orgId: org.data ?? null, isLoading: org.isLoading, error: org.error };
}

// A converging instance moves on its own; a settled one does not.
const CONVERGING = new Set(["pending", "creating", "provisioning", "deleting"]);
const STATUS_POLL_MS = 10_000;

function identityStatusOptions(orgId: string | null, envId: string) {
  return {
    enabled: !!orgId && !!envId,
    retry: identityRetry,
    refetchInterval: (query: { state: { data?: GetIdentityStatusResponse } }) => (query.state.data && CONVERGING.has(identityStateOf(query.state.data.state)) ? STATUS_POLL_MS : false),
    select: toIdentityStatus,
  };
}

export function useIdentityStatus(orgId: string | null, envId: string) {
  return useGetIdentityStatus({ orgId: orgId ?? "", environmentId: envId }, { ...identityStatusOptions(orgId, envId), enabled: !!orgId && !!envId });
}

/** useIdentityStatus for several environments at once (a set's environment's members, hooks/appSet.tsx): the same cache entries. */
export function useIdentityStatuses(orgId: string | null, envIds: readonly string[]) {
  return useQueries({
    queries: envIds.map((envId) =>
      identityServiceQueries.getIdentityStatus({ orgId: orgId ?? "", environmentId: envId }, { ...identityStatusOptions(orgId, envId), enabled: !!orgId && !!envId })
    ),
  });
}

export function useIdentityUser(orgId: string, envId: string, userId: string | null, enabled: boolean) {
  return useGetUser(
    { orgId, environmentId: envId, userId: userId ?? "" },
    {
      enabled: enabled && !!orgId && !!userId,
      retry: identityRetry,
      select: toIdentityUser,
    }
  );
}

/** Every loaded page in the console's model. Module-level, so `select` keeps one result per answer. */
function toUsersPages(data: InfiniteData<ListIdentityUsersResponse, string>): InfiniteData<IdentityUsersPage, string> {
  return { pages: data.pages.map(toIdentityUsersPage), pageParams: data.pageParams };
}

export function useIdentityUsers(orgId: string | null, envId: string, filter: IdentityUserFilter, enabled: boolean) {
  return useListUsersInfinite(listIdentityUsersRequest(orgId ?? "", envId, filter), {
    enabled: enabled && !!orgId && !!envId,
    retry: identityRetry,
    select: toUsersPages,
  });
}

/** Whether a query key is one of this environment's IdentityService reads (its request names the org and env). */
function inEnvironment(key: readonly unknown[], orgId: string, envId: string): boolean {
  return key.some(
    (part) =>
      typeof part === "object" &&
      part !== null &&
      (part as { orgId?: unknown }).orgId === orgId &&
      (part as { environmentId?: unknown }).environmentId === envId
  );
}

/** Re-read everything the tab shows for one environment: its status, users list and opened users. */
export function invalidateIdentityEnvironment(queryClient: QueryClient, orgId: string, envId: string) {
  return queryClient.invalidateQueries({
    queryKey: identityServiceKeys.all,
    predicate: (query) => inEnvironment(query.queryKey, orgId, envId),
  });
}

/**
 * The options every identity write takes: it re-reads everything the tab
 * shows for this environment whatever the outcome — a verb that failed half
 * way may still have changed the instance. So the generated success-only
 * refresh is off (`invalidate: false`) and the re-read runs on settle, as a
 * promise the mutation waits for: the caller's own callbacks (a toast, closing
 * a dialog) run once the tab shows the new state.
 *
 * `secret`: the result is a credential (a password-set code, a signed export
 * URL). The mutation cache drops it as soon as nothing observes it, rather
 * than keeping it for the default five minutes; the caller holds the only
 * copy and clears it.
 */
export function useIdentityWriteOptions(orgId: string, envId: string, opts: { secret?: boolean } = {}) {
  const queryClient = useQueryClient();
  return {
    ...(opts.secret ? { gcTime: 0 } : {}),
    invalidate: false as const,
    // The environment the request named: `envId`, or over a set of apps the row's own (hooks/appSet.tsx).
    onSettled: (_data: unknown, _error: unknown, variables: unknown) =>
      invalidateIdentityEnvironment(queryClient, orgId, (variables as { environmentId?: string } | undefined)?.environmentId || envId),
  };
}

// The generated hooks' client: the scope's transport on a scope's QueryClient, the app's elsewhere.
const identityClientOf = scopedClient(IdentityService, connectClient(IdentityService));

/**
 * A fresh signed URL for the export that already exists (GetExportURL), on
 * a click. Hand-written rather than the generated useGetExportURL: the rpc is
 * named like a read, but its answer is a bearer credential for every password
 * hash, so it must never enter the query cache. It runs as a write instead,
 * on the scope-aware client, with the same `secret` handling and re-read.
 */
export function useIdentityExportURL(orgId: string, envId: string) {
  const queryClient = useQueryClient();
  return useMutation({
    gcTime: 0,
    mutationFn: async (_: void) =>
      toIdentityExportURL(await identityClientOf({ client: queryClient }).getExportURL({ orgId, environmentId: envId })),
    onSettled: () => invalidateIdentityEnvironment(queryClient, orgId, envId),
  });
}

// ── Several sign-in services as one list (a set of apps, hooks/appSet.tsx) ──

/**
 * The users of several identity instances (one per environment id) as ONE
 * list, in the infinite read's shape: a single page holding every loaded
 * user ordered by when they were added (the way the instances list them),
 * the totals summed, the roles of every
 * instance (declared where any declares it). `envOf` names the instance a
 * user (the object this list holds) belongs to, so each row's verbs name its
 * own environment; `rolesOf` is one instance's roles. Load more asks each
 * instance that has more for its next page.
 */
export function useIdentityUsersAcross(orgId: string | null, envIds: readonly string[], filter: IdentityUserFilter, enabled: boolean) {
  const key = `${envIds.join(",")}|${filter.query ?? ""}|${filter.state ?? ""}`;
  const [tokens, setTokens] = useState<{ key: string; byEnv: Record<string, string[]> }>({ key, byEnv: {} });
  const byEnv = tokens.key === key ? tokens.byEnv : {};
  const reads = envIds.flatMap((envId) => (byEnv[envId] ?? [""]).map((token, index) => ({ envId, token, index })));
  const results = useQueries({
    queries: reads.map(({ envId, token }) =>
      identityServiceQueries.listUsers({ ...listIdentityUsersRequest(orgId ?? "", envId, filter), pageToken: token }, { enabled: enabled && !!orgId && !!envId, retry: identityRetry, select: toIdentityUsersPage })
    ),
  });
  const dataKey = results.map((result) => result.dataUpdatedAt).join(",");
  const merged = useMemo(() => {
    const owners = new WeakMap<IdentityUser, string>();
    const rolesByEnv = new Map<string, IdentityRole[]>();
    const reports = new Map<string, boolean>();
    const next = new Map<string, string>();
    let total: number | null = 0;
    const users: IdentityUser[] = [];
    reads.forEach(({ envId, index }, i) => {
      const page = results[i]?.data;
      if (!page) return;
      if (index === 0) {
        rolesByEnv.set(envId, page.roles);
        reports.set(envId, page.reportsSignIns);
        total = total === null || page.totalSize === null ? null : total + page.totalSize;
      }
      next.set(envId, page.nextPageToken);
      for (const user of page.users) {
        owners.set(user, envId);
        users.push(user);
      }
    });
    // In the order each instance lists its people (by when they were added), whichever way that runs.
    const newestFirst = [...rolesByEnv.keys()].some((envId) => {
      const own = users.filter((user) => owners.get(user) === envId);
      return own.length > 1 && (own[0]!.createdAtMs ?? 0) > (own[own.length - 1]!.createdAtMs ?? 0);
    });
    users.sort((a, b) => (newestFirst ? -1 : 1) * ((a.createdAtMs ?? 0) - (b.createdAtMs ?? 0)));
    const roles = new Map<string, IdentityRole>();
    for (const list of rolesByEnv.values()) for (const role of list) roles.set(role.key, { ...role, declared: role.declared || !!roles.get(role.key)?.declared });
    const answered = rolesByEnv.size > 0;
    const page: IdentityUsersPage = { users, nextPageToken: "", roles: [...roles.values()], totalSize: total, reportsSignIns: [...reports.values()].some(Boolean) };
    return { data: answered ? { pages: [page], pageParams: [""] } : undefined, owners, rolesByEnv, reports, next };
    // `reads` and `results` are rebuilt per render; `dataKey` changes when any page lands.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, dataKey, reads.length]);
  const firsts = results.filter((_, i) => reads[i]!.index === 0);
  const errors = firsts.map((result) => result.error).filter((error) => !!error);
  const hasNextPage = [...merged.next.values()].some(Boolean);
  return {
    data: merged.data,
    error: firsts.length > 0 && errors.length === firsts.length ? errors[0]! : null,
    isLoading: !merged.data && firsts.some((result) => result.isLoading),
    isFetching: results.some((result) => result.isFetching),
    isFetchingNextPage: results.some((result, i) => reads[i]!.index > 0 && result.isFetching),
    hasNextPage,
    refetch: () => Promise.all(results.map((result) => result.refetch())),
    fetchNextPage: () => {
      const more = { ...byEnv };
      for (const envId of envIds) {
        const token = merged.next.get(envId);
        const have = more[envId] ?? [""];
        if (token && !have.includes(token)) more[envId] = [...have, token];
      }
      setTokens({ key, byEnv: more });
      return Promise.resolve();
    },
    /** The environment `user` (an object of this list) is read in. */
    envOf: (user: IdentityUser): string | undefined => merged.owners.get(user),
    rolesOf: (envId: string): IdentityRole[] => merged.rolesByEnv.get(envId) ?? [],
    reportsSignInsOf: (envId: string): boolean => merged.reports.get(envId) ?? false,
  };
}

/**
 * One user id, looked up in each of several instances. Two instances may each
 * hold a user with that id, and they are different people, so nothing is
 * chosen for the caller: `data`/`envId` are set only once every instance has
 * answered and exactly one has them, and no instance failed other than "not
 * here" (a failed one might hold them too). `matches` lists every instance
 * that does, so the caller can ask which one is meant.
 */
export function useIdentityUserAcross(orgId: string, envIds: readonly string[], userId: string | null, enabled: boolean) {
  const results = useQueries({
    queries: envIds.map((envId) =>
      identityServiceQueries.getUser({ orgId, environmentId: envId, userId: userId ?? "" }, { enabled: enabled && !!orgId && !!userId, retry: identityRetry, select: toIdentityUser })
    ),
  });
  const settled = !results.some((result) => result.isLoading);
  const matches = settled ? results.flatMap((result, i) => (userId && result.data?.userId === userId ? [{ envId: envIds[i]!, user: result.data }] : [])) : [];
  const unsure = results.some((result) => !!result.error && identityErrorKind(result.error) !== "not-found");
  const only = matches.length === 1 && !unsure ? matches[0]! : undefined;
  return {
    data: only?.user,
    envId: only?.envId,
    matches,
    isLoading: !settled,
    // Nobody is opened when an instance could not say whether it holds them.
    error: settled && !only && (unsure || (matches.length === 0 && results.length > 0 && results.every((result) => !!result.error))) ? (results.find((result) => !!result.error)?.error ?? null) : null,
  };
}