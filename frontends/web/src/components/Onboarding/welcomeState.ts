// Copyright (c) 2026 Reliant Labs

/**
 * Who sees the first-run welcome (WelcomePanel.tsx): a signed-in person with
 * nothing made yet who has not dismissed it. The project the wizard makes for
 * them is not theirs yet: until a chat, a repository or an app is in it, a
 * person who finished the wizard is as new as one who skipped it.
 *
 * The dismissal is the person's own, in the settings table, mirrored to
 * localStorage under their account's id: a settings read that fails or is slow
 * never re-shows what was dismissed on this device, and another account on the
 * same browser still gets its own welcome. Having had a project or an app
 * here counts the same on this device: an empty second org, or a deleted last
 * project, does not greet an existing person as new.
 */

import { useCallback, useEffect, useState } from "react";

import { useAuthIdentity } from "@/lib/auth/use-auth";
import { readSetting, upsertStringSetting } from "@/lib/settingsPersistence";
import { DEFAULT_PROJECT_NAME } from "@/lib/starterProject";
import type { ProjectCatalog } from "@/services/projects/catalog";

export const WELCOME_DISMISSED_SETTING = "onboarding.welcome.dismissed";

export const welcomeDismissedLocalKey = (userId: string) => `reliant.welcome.dismissed.${userId}`;

/**
 * No project (or only the wizard's, with no chat had) and no app, as far as the
 * server could tell. `chatted`: undefined until it is known. Apps it could not
 * read ("unavailable": an outage, or a server with no control plane and so no
 * Reliant Cloud to offer) are not "no apps".
 */
export function nothingMadeYet(catalog: ProjectCatalog, chatted: boolean | undefined): boolean {
  if (catalog.scheduled?.length || catalog.hostedAppsState === "unavailable") return false;
  return catalog.rows.length === 0 || (chatted === false && onlyStarterProject(catalog));
}

/** The list holds a project or an app of the person's making, not just the wizard's. False while that is not known. */
export function hasMadeSomething(catalog: ProjectCatalog, chatted: boolean | undefined): boolean {
  return catalog.rows.length > 0 && (chatted === true || !onlyStarterProject(catalog));
}

/** The one project is the wizard's, as it made it: its name, and nothing in it. */
export function onlyStarterProject({ rows }: ProjectCatalog): boolean {
  const [row] = rows;
  return (
    rows.length === 1 &&
    row?.kind === "project" &&
    row.project.name === DEFAULT_PROJECT_NAME &&
    !row.shared &&
    !row.partial &&
    !row.remoteKey &&
    row.repos.every((repo) => !repo.remote) &&
    row.apps.length === 0
  );
}

function dismissedHere(userId: string): boolean {
  try {
    return localStorage.getItem(welcomeDismissedLocalKey(userId)) === "true";
  } catch {
    return false;
  }
}

function rememberHere(userId: string): void {
  try {
    localStorage.setItem(welcomeDismissedLocalKey(userId), "true");
  } catch {
    // Private mode or quota: the settings write still goes.
  }
}

/** "pending": the person's dismissal has not been read yet. */
export type WelcomeState = "pending" | "show" | "hidden";

/**
 * `firstRun`: this person has nothing made yet (nothingMadeYet, and no claim
 * just landed). `madeSomething`: hasMadeSomething.
 */
export function useWelcome(firstRun: boolean, madeSomething: boolean): { state: WelcomeState; dismiss: () => void } {
  const userId = useAuthIdentity()?.id ?? null;
  // The answer for one account, so a switched account is read again.
  const [answer, setAnswer] = useState<{ userId: string; dismissed: boolean } | null>(null);
  const local = !!userId && dismissedHere(userId);

  useEffect(() => {
    if (!firstRun || !userId || local) return;
    let stale = false;
    void readSetting(WELCOME_DISMISSED_SETTING).then((read) => {
      if (stale) return;
      const dismissed = read.status === "found" && read.value === "true";
      if (dismissed) rememberHere(userId);
      setAnswer({ userId, dismissed });
    });
    return () => {
      stale = true;
    };
  }, [firstRun, userId, local]);

  useEffect(() => {
    if (madeSomething && userId) rememberHere(userId);
  }, [madeSomething, userId]);

  const dismiss = useCallback(() => {
    if (!userId) return;
    rememberHere(userId);
    setAnswer({ userId, dismissed: true });
    void upsertStringSetting(WELCOME_DISMISSED_SETTING, "true");
  }, [userId]);

  let state: WelcomeState = "hidden";
  if (firstRun && userId && !local) {
    if (answer?.userId !== userId) state = "pending";
    else if (!answer.dismissed) state = "show";
  }
  return { state, dismiss };
}
