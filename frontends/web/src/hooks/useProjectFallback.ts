// Copyright (c) 2026 Reliant Labs

/**
 * With projects but none in context (the current one was removed in another
 * window, a restore that found nothing), give the window one: it never stops
 * on a project picker.
 *
 * It picks as a restore does (projectStore.restoreLastProject): the last one
 * used, else the most recently used, yielding to anything the person opens
 * meanwhile, and never remembering a default as their choice.
 */

import { useEffect } from "react";
import { useProjectStore, type Project } from "../store/projectStore";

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
    if (!ready || currentProject || projects.length === 0) return;
    void useProjectStore.getState().restoreLastProject();
  }, [ready, currentProject, projects]);
}
