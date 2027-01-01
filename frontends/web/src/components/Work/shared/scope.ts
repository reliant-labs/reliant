// Copyright (c) 2026 Reliant Labs

/**
 * Which projects the Tasks views show: the shell's scope, the one the left nav
 * names. In a project (or several) they show the tasks naming one of them; at
 * All projects, every task of the org. Goals are the org's in every scope.
 */

import { useMemo } from "react";

import { useProjects } from "@/hooks/project-queries";
import { idsOfScope } from "@/lib/urlState/shellScope";
import { useShellScope } from "@/lib/urlState/shellScopeStore";

export interface WorkScope {
  /** Empty: every project. */
  projectIds: string[];
  /** False while the person's projects are still being read for a narrowed scope. */
  ready: boolean;
  narrowed: boolean;
}

export function useWorkScope(): WorkScope {
  const shell = useShellScope();
  const { projects, isLoading, failed } = useProjects();
  return useMemo(() => {
    const wanted = idsOfScope(shell);
    if (!wanted.length) return { projectIds: [], ready: true, narrowed: false };
    if (isLoading) return { projectIds: [], ready: false, narrowed: true };
    // Only the person's own: the server refuses a list naming one they cannot read.
    const known = new Set(projects.map((project) => project.id));
    const projectIds = failed ? wanted : wanted.filter((id) => known.has(id));
    return { projectIds, ready: true, narrowed: projectIds.length > 0 };
  }, [shell, projects, isLoading, failed]);
}
