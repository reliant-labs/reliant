// Copyright (c) 2026 Reliant Labs

/**
 * React Query hooks for runbooks (RunbooksService), on its generated hooks
 * (hooks/controlplane/runbooks-service-hooks_gen.ts): requests are built and
 * answers mapped into the console's model in
 * services/controlPlane/observability/runbooksApi.ts, and every call runs on
 * its QueryClient's transport (a TransportScope's, else the app's).
 *
 * The writes are the generated mutations themselves (usePutPage,
 * useReviewRevision, useRevertPage, useArchivePage): each invalidates every
 * RunbooksService read on success, so the index, the page, its history and an
 * issue's Runbooks panel all show the new revision.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { useMemo } from "react";
import { type QueryKey, type UseQueryOptions } from "@tanstack/react-query";

import { collidingNames, useAppsOf } from "@/hooks/appSet";
import { useOneOrSet, type MemberResult } from "@/hooks/appSetQueries";
import { useMergedInfinite, type MergeStream } from "@/hooks/mergedInfinite";
import { useListOrgMemberGrants } from "@/hooks/controlplane/access-token-service-hooks_gen";
import { runbooksServiceKeys, runbooksServiceQueries, useGetPage, useListPagesInfinite, useListRevisionsInfinite } from "@/hooks/controlplane/runbooks-service-hooks_gen";
import { whenOrgScopeReady } from "@/lib/orgScope";
import type { Runbook } from "@/services/controlPlane/observability/runbooksTypes";
import { obsRetry, obsRetryDelay } from "@/services/controlPlane/observability/errors";
import {
  getPageRequest,
  hasResolveKey,
  listPagesRequest,
  listRevisionsRequest,
  mapPage,
  resolvePagesRequest,
  RUNBOOK_LIST_PAGE_SIZE,
  toResolvedRunbooks,
  toRunbookList,
  toRunbookRevisions,
  type RunbookListFilters,
  type RunbookResolveKeys,
} from "@/services/controlPlane/observability/runbooksApi";

/** The scope every runbook read names: the org (verified server-side) and the forge project. */
export interface RunbookScope {
  orgId: string | null;
  projectId: string;
}

/** A page that is not there, or a read the caller may not make, is an answer: never retried. Otherwise the area's policy. */
export function runbooksRetry(failureCount: number, error: unknown): boolean {
  if (error instanceof ConnectError && (error.code === Code.NotFound || error.code === Code.Unimplemented)) return false;
  return obsRetry(failureCount, error);
}

const READ = { staleTime: 30_000, retry: runbooksRetry, retryDelay: obsRetryDelay } as const;

/**
 * A runbook page as a set of apps lists it (hooks/appSet.tsx): the member it
 * is of (`app`, which its link opens in) and, when another member has a page
 * of the same name, the name shown qualified (`label`, `billing/alerts/x`).
 * Outside a set neither is there.
 */
export type SetRunbook = Runbook & { app?: string; label?: string };

/** The page's name as the list shows it. */
export const runbookLabel = (page: Runbook): string => (page as SetRunbook).label ?? page.name;

/** The member a listed page is of; undefined outside a set. */
export const runbookApp = (page: Runbook): string | undefined => (page as SetRunbook).app;

/** Several members' pages as one list: each tagged with its app, a shared name qualified. */
export function mergeRunbookPages(results: readonly MemberResult<Runbook[]>[]): SetRunbook[] {
  const tagged = results.flatMap(({ app, data }) => data.map((page) => ({ ...page, app })));
  const colliding = collidingNames(tagged, (page) => page.app, (page) => page.name);
  return tagged.map((page) => (colliding.has(page.name) ? { ...page, label: `${page.app}/${page.name}` } : page));
}

/**
 * The project's hosted index, narrowed by kind, trust and text, a page at a
 * time. Over a set of apps (hooks/appSet.tsx) the console's app is every
 * member's index, each read page by page and merged in the index's order (by
 * name; mergedInfinite.ts), with the one-app page size and the same "load
 * more": the result has the one-app read's shape.
 */
export function useRunbookIndex(scope: RunbookScope, filters: RunbookListFilters, enabled = true) {
  const apps = useAppsOf(scope.projectId);
  const several = apps.length > 1;
  const one = useListPagesInfinite(listPagesRequest(scope.orgId ?? "", scope.projectId, filters), {
    ...READ,
    select: (data) => ({ pages: data.pages.flatMap((page) => toRunbookList(page).pages), nextPageToken: data.pages.at(-1)?.nextPageToken ?? "" }),
    enabled: !!scope.orgId && enabled && !several,
  });
  const requests = useMemo(() => (several ? apps.map((app) => ({ app, request: listPagesRequest(scope.orgId ?? "", app, filters) })) : []), [several, apps, scope.orgId, filters.kind, filters.trust, filters.text]); // eslint-disable-line react-hooks/exhaustive-deps
  const orgId = scope.orgId ?? "";
  const streams = useMemo<MergeStream<SetRunbook>[]>(
    () =>
      requests.map(({ app, request }) => ({
        id: app,
        fetch: async (pageToken, { client }) => {
          await whenOrgScopeReady();
          const list = toRunbookList(await client.fetchQuery(runbooksServiceQueries.listPages({ ...request, orgId, pageToken })));
          return { items: list.pages.map((page) => ({ ...page, app })), next: list.nextPageToken };
        },
      })),
    [requests, orgId]
  );
  const merged = useMergedInfinite({
    // Under the generated listPages prefix, so a write's invalidation of every RunbooksService read re-reads it.
    queryKey: [...runbooksServiceKeys.listPages.all, "app-set", requests.map(({ request }) => request)],
    streams,
    size: RUNBOOK_LIST_PAGE_SIZE,
    before: (a, b) => a.name < b.name,
    idOf: (page) => `${page.app}:${page.name}`,
    enabled: !!scope.orgId && enabled && several,
    ...READ,
    page: (items: SetRunbook[]) => items,
  });
  const data = useMemo(() => (merged.data ? { pages: labelled(merged.data.pages.flat()), nextPageToken: "" } : undefined), [merged.data]);
  if (!several) return one;
  return { ...merged, data } as unknown as typeof one;
}

/** A set's listed pages with a name two members both use shown qualified. */
function labelled(pages: SetRunbook[]): SetRunbook[] {
  const colliding = collidingNames(pages, (page) => page.app, (page) => page.name);
  return pages.map((page) => (colliding.has(page.name) ? { ...page, label: `${page.app}/${page.name}` } : page));
}

/**
 * The live pages bound to an alert, a service or an issue, narrowed by env:
 * reviewed first (the server's order), then by how many of the keys a page
 * binds. Each carries its current content. Over a set of apps, every
 * member's, each member's in its order.
 */
export function useResolvedRunbooks(scope: RunbookScope, keys: RunbookResolveKeys, enabled = true) {
  const apps = useAppsOf(scope.projectId);
  return useOneOrSet(
    apps,
    (app) =>
      runbooksServiceQueries.resolvePages(resolvePagesRequest(scope.orgId ?? "", app, keys), {
        ...READ,
        select: toResolvedRunbooks,
        enabled: !!scope.orgId && hasResolveKey(keys) && enabled,
      }) as unknown as UseQueryOptions<Runbook[], Error, Runbook[], QueryKey>,
    mergeRunbookPages
  );
}

/** One page with its current revision's content, or an earlier revision's. */
export function useRunbook(scope: RunbookScope, name: string, revisionId?: string) {
  return useGetPage(getPageRequest(scope.orgId ?? "", scope.projectId, name, revisionId), {
    ...READ,
    select: (res) => (res.page ? mapPage(res.page) : null),
    enabled: !!scope.orgId && !!name,
  });
}

/** A page's history, newest first, with each revision's content. */
export function useRunbookRevisions(scope: RunbookScope, name: string, enabled = true) {
  return useListRevisionsInfinite(listRevisionsRequest(scope.orgId ?? "", scope.projectId, name), {
    ...READ,
    select: (data) => data.pages.flatMap(toRunbookRevisions),
    enabled: !!scope.orgId && !!name && enabled,
  });
}

/** The permission a review needs. */
export const RUNBOOKS_REVIEW_SCOPE = "runbooks:review";

/**
 * Whether the reader may review: "yes" or "no" when the org's permission list
 * says (its `grantable` is the caller's own org-wide set), "unknown" when the
 * reader may not read that list (it needs token:read) or it has not answered.
 * Unknown leaves Review enabled: the server is the check, and a refusal
 * (scope_missing) turns it off with the reason. This is a courtesy, never the
 * control.
 */
export type ReviewAccess = "yes" | "no" | "unknown";

export function useRunbookReviewAccess(orgId: string | null): ReviewAccess {
  const grants = useListOrgMemberGrants(
    { orgId: orgId ?? undefined },
    {
      enabled: !!orgId,
      staleTime: 5 * 60_000,
      retry: false,
      select: (res) => res.grantable.includes(RUNBOOKS_REVIEW_SCOPE),
      // A member without token:read is refused this list: that says nothing about review.
      meta: { silenceErrorToast: true },
    }
  );
  if (grants.data === undefined) return "unknown";
  return grants.data ? "yes" : "no";
}
