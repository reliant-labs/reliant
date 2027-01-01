// Copyright (c) 2025 Reliant Labs

/**
 * Selects a project on a page load for routes that sit under the bare
 * `_authenticated` layout — the Workflows area and the workflow builder.
 * ModernApp is the only other thing that selects a project on a page load,
 * and it never mounts on these routes, so without this a hard refresh (or a
 * pasted link) had no project: the Library could not load, `/workflow/new`
 * sat on its loading screen forever, and `/workflow/<name>` bounced to `/`.
 *
 *   a. currentProject is set       → reflect it into `?project=`.
 *   b. none                        → restoreLastProject(), as the app shell
 *                                    does, preferring a listed `?project=`.
 *   c. still nothing               → `resolved` with no project; the page
 *                                    renders its own no-project state.
 *
 * Both are defaults. A run's page (`/workflows/runs/<id>`) selects the run's
 * project while this runs: that project stays, and `?project=` follows it.
 *
 * The URL is reflected with `replace`, so it never adds a history entry.
 */

import { useCallback, useEffect, useRef, useState } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";

import { useProjectStore } from "@/store/projectStore";

export function useRouteProjectResolution({ reflectInUrl }: { reflectInUrl: boolean }): { resolved: boolean } {
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as { project?: string };
  const projectParam = search.project;

  const currentProject = useProjectStore((state) => state.currentProject);
  const restoreLastProject = useProjectStore((state) => state.restoreLastProject);
  const attempted = useRef(false);
  const [resolved, setResolved] = useState(() => !!useProjectStore.getState().currentProject);

  const syncProjectParam = useCallback(
    (projectId: string) => {
      if (!reflectInUrl) return;
      void navigate({
        to: ".",
        search: (prev: Record<string, unknown>) => ({ ...prev, project: projectId }),
        // Only the URL changes: the entry's history state (e.g. where the
        // builder's Back returns to) stays.
        state: true,
        replace: true,
      } as never);
    },
    [navigate, reflectInUrl],
  );

  useEffect(() => {
    if (attempted.current) return;
    attempted.current = true;
    void (async () => {
      try {
        if (currentProject) {
          if (projectParam !== currentProject.id) syncProjectParam(currentProject.id);
          return;
        }
        if (await restoreLastProject({ projectId: projectParam })) {
          const restoredId = useProjectStore.getState().currentProject?.id;
          if (restoredId) syncProjectParam(restoredId);
        }
      } catch {
        // Resolution is best-effort: the page renders its no-project state.
      } finally {
        setResolved(true);
      }
    })();
  }, [currentProject, projectParam, restoreLastProject, syncProjectParam]);

  // Keep the URL honest after the first resolution: a project selected later
  // must follow into the param, or a refresh would resolve back to the old one.
  useEffect(() => {
    if (!currentProject || projectParam === currentProject.id) return;
    syncProjectParam(currentProject.id);
  }, [currentProject, projectParam, syncProjectParam]);

  return { resolved: resolved || !!currentProject };
}
