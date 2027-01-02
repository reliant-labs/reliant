// Copyright (c) 2026 Reliant Labs

/**
 * The person's own projects in an org, the ones they can share or stop
 * sharing: what Settings › Members › Shared and a folder's Share dialog read.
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
