// Copyright (c) 2026 Reliant Labs

/**
 * The project a GTM chat starts in when the person has none to offer: their
 * own "GTM" project with no checkout (Project.no_checkout), which lives in
 * Reliant only, so its chats and automations run with no machine, repository
 * or folder (research/gtm/phase4/design-repo-free-gtm.md §2.2, D2).
 *
 * It is a normal project: listed, renamable, deletable. It is made once, the
 * first time "Ask the agent" or "Create this workflow" finds no project, and
 * found again by its kind and name after that rather than made twice.
 */

import { createProjectWithResult, type Project } from "@/hooks/project-queries";

/** The name GTM gives the project it makes. */
export const GTM_PROJECT_NAME = "GTM";

export const GTM_PROJECT_DESCRIPTION = "Go-to-market chats and automations. Lives in Reliant only: no repository or machine.";

/** Said once the project is made. */
export const GTM_PROJECT_CREATED = "Created your GTM project. It lives in Reliant only: no repository or machine needed.";

/** The person's own GTM project with no checkout among projects, if there is one. */
export function findGtmProject(projects: readonly Project[]): Project | undefined {
  return projects.find((p) => p.no_checkout && !p.viewer_access && p.name === GTM_PROJECT_NAME);
}

/**
 * The project an ask starts in: the one on screen, else the person's GTM
 * project, else their most recent one (`fallback`). Undefined when they have
 * none; the caller then makes the GTM project (createGtmProject).
 */
export function pickAskProject(current: Project | undefined, projects: readonly Project[], fallback: (projects: readonly Project[]) => Project | undefined): Project | undefined {
  return current ?? findGtmProject(projects) ?? fallback(projects);
}

/** Makes the person's GTM project (no checkout): no machine is asked anything. */
export async function createGtmProject(): Promise<Project> {
  const created = await createProjectWithResult({ name: GTM_PROJECT_NAME, path: "", description: GTM_PROJECT_DESCRIPTION, no_checkout: true });
  return created.project;
}
