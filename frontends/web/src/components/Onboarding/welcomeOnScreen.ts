// Copyright (c) 2026 Reliant Labs

/**
 * Whether the first-run welcome (WelcomePanel.tsx), or the first computer's
 * setup it leads to (Settings/cloud/machines.tsx), has the page or is about to.
 *
 * A new account's Setup Guide starts open, and a press outside it folds it for
 * good: beside the welcome it would cover the page, then be spent by the first
 * click on it. So the guide waits as its pill while this is true
 * (OnboardingChecklist.tsx) and opens once they are gone.
 */

import { useLayoutEffect } from "react";
import { create } from "zustand";

export const useWelcomeOnScreen = create<{ onScreen: boolean }>(() => ({ onScreen: false }));

/** The page that may show the welcome says so: while it shows, and while it is still finding out. */
export function useAnnounceWelcome(onScreen: boolean): void {
  // Before paint, so the guide never opens for a frame first.
  useLayoutEffect(() => {
    useWelcomeOnScreen.setState({ onScreen });
    return () => useWelcomeOnScreen.setState({ onScreen: false });
  }, [onScreen]);
}
