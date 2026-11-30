// Copyright (c) 2026 Reliant Labs

/**
 * The name a project shows on a page across several projects: its own, and
 * for two projects of one name (two checkouts of the same app) its path
 * beside it, so the rows can be told apart.
 */

import type { SeveralApp } from "../severalProjects";

/** "~/work/taskapp" for a path under a home directory; the path as it is otherwise. */
export function shortPath(path: string): string {
  return path.replace(/^\/(?:home|Users)\/[^/]+(?=\/|$)/, "~");
}

/** Each project's display name, by its key. */
export function displayNames(projects: readonly SeveralApp[]): Map<string, string> {
  const counts = new Map<string, number>();
  for (const project of projects) counts.set(project.name, (counts.get(project.name) ?? 0) + 1);
  return new Map(
    projects.map((project) => {
      const twin = (counts.get(project.name) ?? 0) > 1 && project.path;
      return [project.key, twin ? `${project.name} (${shortPath(project.path!)})` : project.name];
    }),
  );
}
