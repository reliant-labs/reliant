// Copyright (c) 2025 Reliant Labs

import { useQueryClient, type InfiniteData } from "@tanstack/react-query";

import type { ListActivityResponse } from "@/gen/controlplane/services/activity/v1/activity_pb";
import type { ListMembersResponse } from "@/gen/controlplane/services/organization/v1/organization_pb";
import { useListMembershipActivityInfinite } from "@/hooks/controlplane/activity-service-hooks_gen";
import {
  useListInvitations,
  useListMembersInfinite,
} from "@/hooks/controlplane/organization-service-hooks_gen";
import { isActivitySearchUnsupported, useActivityFacets } from "@/hooks/observability-queries";
import { keyNamesOrg } from "@/lib/orgScope";
import {
  ORG_MEMBER_READS,
  toInvitations,
  toMemberPage,
} from "@/services/controlPlane/members";
import { membershipActivityRequest, toActivityList, type ActivityWindow } from "@/services/controlPlane/observability/activityApi";

const memberPages = (data: InfiniteData<ListMembersResponse, string>) => ({
  ...data,
  pages: data.pages.map(toMemberPage),
});

/** The roster, a page at a time (oldest member first); page one carries the seat count. */
export function useMembers(orgId: string) {
  return useListMembersInfinite({ orgId, pageSize: 200 }, { enabled: !!orgId, select: memberPages });
}

export type MembersQuery = ReturnType<typeof useMembers>;

/** Pending invitations, newest first. Admin/owner only: pass enabled=false otherwise. */
export function useInvitations(orgId: string, enabled = true) {
  return useListInvitations({ orgId, pageSize: 200 }, { enabled: !!orgId && enabled, select: toInvitations });
}

const activityPages = (data: InfiniteData<ListActivityResponse, string>) => ({
  ...data,
  pages: data.pages.map(toActivityList),
});

/**
 * The membership audit trail, newest first, optionally searched (free text,
 * as the audit log's) and windowed. Admin/owner. A control plane from before
 * search ignores both: the caller says so (useMembershipSearchSupport).
 */
export function useMembershipActivity(orgId: string, search: { query?: string; window?: ActivityWindow; enabled?: boolean } = {}) {
  return useListMembershipActivityInfinite(membershipActivityRequest({ orgId, pageSize: 50, query: search.query, window: search.window }), {
    enabled: !!orgId && (search.enabled ?? true),
    select: activityPages,
  });
}

/** A minute of the org's activity: the smallest read that says whether the control plane has search. */
const SUPPORT_PROBE = { lastMs: 60_000 };

/**
 * Search is supported only after a successful probe. Unimplemented selects
 * the legacy fallback; pending and failed probes must not enable searches.
 */
export function useMembershipSearchSupport(orgId: string) {
  const probe = useActivityFacets(orgId ? { orgId, envIds: [] } : null, { window: SUPPORT_PROBE });
  if (isActivitySearchUnsupported(probe.error)) return "legacy";
  if (probe.data !== undefined) return "full";
  return probe.isError ? "error" : "pending";
}

/** Re-read everything the members page shows for `orgId` after a change. */
export function useRefreshMembers(orgId: string): () => Promise<void> {
  const qc = useQueryClient();
  return async () => {
    await Promise.all(
      ORG_MEMBER_READS.map((queryKey) =>
        qc.invalidateQueries({ queryKey, predicate: (query) => keyNamesOrg(query.queryKey, orgId) }),
      ),
    );
  };
}
