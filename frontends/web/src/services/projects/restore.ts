// Copyright (c) 2026 Reliant Labs

/**
 * RESTORING a deleted project on the Projects page: which of the deleted
 * projects a search shows, and what a restore's answer says came back and
 * what didn't. Pure: no React, no RPCs.
 *
 * Who may restore is not decided here or anywhere in the web: ListDeletedProjects
 * lists what the server will let this person restore, and RestoreProject decides
 * again and refuses in words the page shows.
 */

import { ProjectAppDeletionStatus } from "@/gen/reliant/v1/project_pb";

/** How long a deleted project can be restored (reliant core.ProjectDeleteWindow). */
export const PROJECT_RESTORE_DAYS = 7;

/**
 * The server refuses to add the folder or repository of a project the person
 * deleted in a sentence that names CLI commands, which the CLI prints. The web
 * shows this instead (hooks/project-queries.ts).
 */
export const DELETED_PROJECT_HOLDS_IT = `You deleted a project that uses this folder or repository. Restore it from Recently deleted on the Projects page, or add it again once it is deleted for good, ${PROJECT_RESTORE_DAYS} days after you deleted it.`;

/** The deleted projects every whitespace-separated term of `query` appears in: name, folder, remote or description. */
export function deletedProjectsMatching<T extends { name: string; path: string; remoteUrl?: string; description?: string }>(
  projects: readonly T[],
  query: string,
): T[] {
  const terms = query.toLowerCase().split(/\s+/).filter(Boolean);
  return projects.filter((project) => {
    const haystack = [project.name, project.path, project.remoteUrl ?? "", project.description ?? ""].join("\n").toLowerCase();
    return terms.every((term) => haystack.includes(term));
  });
}

/** One hosted app's part in a restore (RestoreProjectResponse.app_deletions). */
export interface RestoredApp {
  app: string;
  status: ProjectAppDeletionStatus;
  message: string;
}

export interface RestoreReport {
  /** "Restored shop". */
  title: string;
  /** What else happened, a sentence each. */
  lines: string[];
  /** False when an app did not come back, or not yet. */
  complete: boolean;
}

function listOf(names: readonly string[]): string {
  return names.length < 3 ? names.join(" and ") : `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`;
}

/**
 * What a restore did. An app counts as back only when its deletion was
 * cancelled; every other app in the answer is named with why. Cancelling starts
 * nothing, so it says the environments the delete stopped are still stopped.
 * The server leaves an app that is already purged out of its answer, so a
 * report that names apps does not pass for the full list.
 */
export function restoreReport(name: string, triggersResumed: number, apps: readonly RestoredApp[]): RestoreReport {
  const lines: string[] = ["Its chats and automations are back."];
  if (triggersResumed > 0) {
    lines.push(triggersResumed === 1 ? "1 automation the delete paused is on again." : `${triggersResumed} automations the delete paused are on again.`);
  }
  const back = apps.filter((a) => a.status === ProjectAppDeletionStatus.CANCELLED).map((a) => a.app);
  if (back.length > 0) {
    const one = back.length === 1;
    lines.push(
      `${one ? "The deletion" : "The deletions"} of ${listOf(back)} that came with the project ${one ? "is" : "are"} cancelled. Restoring doesn’t restart environments the delete stopped: start them from ${one ? "the app’s page" : "each app’s page"}.`,
    );
  }
  const missing = apps.filter((a) => a.status !== ProjectAppDeletionStatus.CANCELLED);
  for (const a of missing) {
    switch (a.status) {
      case ProjectAppDeletionStatus.PURGE_STARTED:
        lines.push(`${a.app} can’t come back: its purge has already started.`);
        break;
      case ProjectAppDeletionStatus.PENDING:
        lines.push(`${a.app} is not back yet: Reliant couldn’t reach the control plane, and keeps trying.`);
        break;
      default:
        lines.push(a.message ? `${a.app} did not come back: ${a.message}` : `${a.app} did not come back.`);
    }
  }
  if (apps.length > 0) {
    lines.push("An app that was already purged is gone for good, and isn’t named here.");
  }
  return { title: `Restored ${name}`, lines, complete: missing.length === 0 };
}
