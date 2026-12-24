// Copyright (c) 2026 Reliant Labs

/**
 * Who sees the first-run welcome (WelcomePanel.tsx): a signed-in person with
 * nothing made yet who has not dismissed it.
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
import type { ProjectCatalog } from "@/services/projects/catalog";

export const WELCOME_DISMISSED_SETTING = "onboarding.welcome.dismissed";

export const welcomeDismissedLocalKey = (userId: string) => `reliant.welcome.dismissed.${userId}`;

/**
 * No project and no app, as far as the server could tell. Apps it could not
 * read ("unavailable": an outage, or a server with no control plane and so no
 * Reliant Cloud to offer) are not "no apps".
 */
export function nothingMadeYet(catalog: ProjectCatalog): boolean {
  return catalog.rows.length === 0 && !catalog.scheduled?.length && catalog.hostedAppsState !== "unavailable";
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
 * just landed). `hasMadeSomething`: the list holds a project or an app.
 */
export function useWelcome(firstRun: boolean, hasMadeSomething: boolean): { state: WelcomeState; dismiss: () => void } {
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
    if (hasMadeSomething && userId) rememberHere(userId);
  }, [hasMadeSomething, userId]);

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
