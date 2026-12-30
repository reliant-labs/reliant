// Copyright (c) 2026 Reliant Labs

/**
 * The person's own projects in an org, the ones they can share or stop
 * sharing, and which of a group's members are still private: what Settings ›
 * Members › Shared and a group's page read.
 */

import { useMemo } from "react";

import { useProjects } from "@/hooks/project-queries";
import type { Project } from "@/store/projectStore";

import { canShareProject } from "./shareTargets";

export function useOwnOrgProjects(orgId: string | null | undefined) {
  const view = useProjects();
  const projects = useMemo(
    () =>
      view.projects
        .filter((project) => canShareProject(project) && project.org_id === orgId)
        .sort((a, b) => a.name.localeCompare(b.name)),
    [view.projects, orgId],
  );
  return { projects, isLoading: view.isLoading, error: view.error, refetch: view.refetch };
}

/** Of `own`, the group's members its org cannot see: what sharing the group's projects would share. */
export function privateGroupProjects(group: { memberIds: readonly string[] }, own: readonly Project[]): Project[] {
  return group.memberIds.flatMap((id) => own.find((project) => project.id === id && project.visibility !== "org") ?? []);
}
