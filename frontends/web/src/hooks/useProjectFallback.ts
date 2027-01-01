// Copyright (c) 2026 Reliant Labs

/**
 * With projects but none in context (the last one was removed in another
 * window, a restore that found nothing), open the most recent one: the window
 * never stops on a project picker.
 */

import { useEffect } from "react";
import { mostRecentProject, useProjectStore, type Project } from "../store/projectStore";

export function useProjectFallback({
  ready,
  currentProject,
  projects,
}: {
  /** No restore is running or still to come, and this window resolves its own project. */
  ready: boolean;
  currentProject: Project | null;
  projects: readonly Project[];
}): void {
  useEffect(() => {
    if (!ready || currentProject) return;
    const next = mostRecentProject(projects);
    if (next) void useProjectStore.getState().selectProject(next);
  }, [ready, currentProject, projects]);
}
