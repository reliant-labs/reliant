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

import { useListOrgMemberGrants } from "@/hooks/controlplane/access-token-service-hooks_gen";
import { useGetPage, useListPagesInfinite, useListRevisionsInfinite, useResolvePages } from "@/hooks/controlplane/runbooks-service-hooks_gen";
import { obsRetry, obsRetryDelay } from "@/services/controlPlane/observability/errors";
import {
  getPageRequest,
  hasResolveKey,
  listPagesRequest,
  listRevisionsRequest,
  mapPage,
  resolvePagesRequest,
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

/** The project's hosted index, narrowed by kind, trust and text. */
export function useRunbookIndex(scope: RunbookScope, filters: RunbookListFilters, enabled = true) {
  return useListPagesInfinite(listPagesRequest(scope.orgId ?? "", scope.projectId, filters), {
    ...READ,
    select: (data) => ({ pages: data.pages.flatMap((page) => toRunbookList(page).pages), nextPageToken: data.pages.at(-1)?.nextPageToken ?? "" }),
    enabled: !!scope.orgId && enabled,
  });
}

/**
 * The live pages bound to an alert, a service or an issue, narrowed by env:
 * reviewed first (the server's order), then by how many of the keys a page
 * binds. Each carries its current content.
 */
export function useResolvedRunbooks(scope: RunbookScope, keys: RunbookResolveKeys, enabled = true) {
  return useResolvePages(resolvePagesRequest(scope.orgId ?? "", scope.projectId, keys), {
    ...READ,
    select: toResolvedRunbooks,
    enabled: !!scope.orgId && hasResolveKey(keys) && enabled,
  });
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
