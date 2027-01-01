// Copyright (c) 2026 Reliant Labs

/**
 * The filter Now, List and Board share, held in the URL. Its keys are Tasks'
 * own: `tag` and `focus` belong to the shell's scope and follow every page.
 */

import { useCallback, useMemo } from "react";

import { assigneeFromKey } from "./pickers";
import { useWorkSearch } from "./search";

export const FILTER_KEYS = { goalId: "goal", tagId: "taskTag", assignee: "assignee", projectId: "taskProject" } as const;

export type TaskFilterValues = { -readonly [K in keyof typeof FILTER_KEYS]: string };

/** `assignee` in the URL: `person:<id>`, `agent:<ref>`, or this. */
export const UNASSIGNED = "none";

export function useTaskFilter() {
  const { text, set } = useWorkSearch();
  const goalId = text(FILTER_KEYS.goalId);
  const tagId = text(FILTER_KEYS.tagId);
  const assignee = text(FILTER_KEYS.assignee);
  const projectId = text(FILTER_KEYS.projectId);
  const filter = useMemo(() => ({ goalId, tagId, assignee, projectId }), [goalId, tagId, assignee, projectId]);
  const change = useCallback(
    (patch: Partial<TaskFilterValues>) =>
      set(Object.fromEntries(Object.entries(patch).map(([key, value]) => [FILTER_KEYS[key as keyof TaskFilterValues], value || undefined]))),
    [set],
  );
  const clear = useCallback(() => change({ goalId: "", tagId: "", assignee: "", projectId: "" }), [change]);
  return { filter, count: Object.values(filter).filter(Boolean).length, change, clear };
}

/** The filter as ListWorkTasks fields; a project narrows the shell's scope. */
export function filterRequest({ goalId, tagId, assignee, projectId }: TaskFilterValues) {
  return {
    ...(goalId ? { goalId } : {}),
    ...(tagId ? { tagId } : {}),
    ...(assignee === UNASSIGNED ? { unassigned: true } : assignee ? { assignee: assigneeFromKey(assignee) } : {}),
    ...(projectId ? { projectIds: [projectId] } : {}),
  };
}

/** `path` carrying the filter, for a link from one view to another. */
export function withFilter(path: string, filter: TaskFilterValues): string {
  const query = new URLSearchParams();
  for (const [key, value] of Object.entries(filter)) if (value) query.set(FILTER_KEYS[key as keyof TaskFilterValues], value);
  return query.size ? `${path}?${query}` : path;
}
