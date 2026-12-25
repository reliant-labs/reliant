// Copyright (c) 2026 Reliant Labs

/**
 * The tab's org's project groups and tags, for the scope switcher, the
 * breadcrumb and the group editor (lib/projectGroups.ts).
 *
 * One ListProjectGroups read per org, shared by every reader. A server that
 * cannot answer it (one older than groups, or whose handler is still forge's
 * Unimplemented placeholder) is a list of no groups: the shell keeps working
 * on projects, tags and All, and the switcher offers no groups. It is never
 * retried, and never an error toast.
 */

import { useMemo } from "react";
import { useQuery, type QueryClient } from "@tanstack/react-query";
import { create } from "@bufbuild/protobuf";

import { ListProjectGroupsRequestSchema } from "@/gen/reliant/v1/project_group_pb";
import { ListProjectTagsRequestSchema } from "@/gen/reliant/v1/project_pb";
import { useActiveOrg } from "@/hooks/useOrgs";
import { orgQueryEnabled, useOrgScope, withOrgFailure } from "@/lib/orgScope";
import { scopeGroupFromProto, type ScopeGroup } from "@/lib/projectGroups";
import { canAdministerMembers } from "@/services/controlPlane/members";

import { useHasSession } from "./project-queries";
import { projectGroupServiceQueries } from "./project-group-service-hooks_gen";
import { projectServiceQueries } from "./project-service-hooks_gen";

const NO_GROUPS: ScopeGroup[] = [];

export interface ProjectGroupsView {
  /** The groups the viewer sees, by name; undefined while loading. [] where the server has none to give. */
  groups: ScopeGroup[] | undefined;
  /** Whether this server answers groups at all (false: hide New group and edit). */
  available: boolean;
}

function listGroupsRequest(orgId: string | null) {
  return create(ListProjectGroupsRequestSchema, { orgId: orgId ?? undefined });
}

/**
 * The groups useProjectGroups last read for `orgId` (imperative,
 * non-reactive: the navigation store's), unsorted; undefined until read.
 */
export function cachedProjectGroups(qc: QueryClient, orgId: string | null): ScopeGroup[] | undefined {
  const data = qc.getQueryData(projectGroupServiceQueries.listProjectGroups(listGroupsRequest(orgId)).queryKey);
  return data?.groups.map(scopeGroupFromProto);
}

export function useProjectGroups(): ProjectGroupsView {
  const hasSession = useHasSession();
  const org = useOrgScope();
  const query = useQuery(
    withOrgFailure(
      projectGroupServiceQueries.listProjectGroups(listGroupsRequest(org.orgId), {
        enabled: hasSession && orgQueryEnabled(org),
        staleTime: 30_000,
        retry: false,
        meta: { silenceErrorToast: true },
      }),
      org,
    ),
  );
  return useMemo(() => {
    if (query.isError) return { groups: NO_GROUPS, available: false };
    if (!query.data) return { groups: undefined, available: true };
    return { groups: query.data.groups.map(scopeGroupFromProto).sort((a, b) => a.name.localeCompare(b.name)), available: true };
  }, [query.data, query.isError]);
}

/** The org's tags with how many projects carry each (ListProjectTags); undefined while loading or where the server cannot answer. */
export function useProjectTagCounts(): { tag: string; count: number }[] | undefined {
  const hasSession = useHasSession();
  const org = useOrgScope();
  const query = useQuery(
    withOrgFailure(
      projectServiceQueries.listProjectTags(create(ListProjectTagsRequestSchema, { orgId: org.orgId ?? undefined }), {
        enabled: hasSession && orgQueryEnabled(org),
        staleTime: 30_000,
        retry: false,
        meta: { silenceErrorToast: true },
      }),
      org,
    ),
  );
  return useMemo(() => query.data?.tags.map((t) => ({ tag: t.tag, count: t.projectCount })), [query.data]);
}

/** Whether the viewer is an owner or admin of the tab's org: who may share a group with everyone. */
export function useIsOrgAdmin(): boolean {
  const { active } = useActiveOrg();
  return canAdministerMembers(active?.role);
}
