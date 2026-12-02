// Copyright (c) 2025 Reliant Labs

/**
 * The forge shell's half of the journey engine's contract (Onboarding/tourShell.ts):
 * once at boot, before anything renders the tour, say which shell this is and
 * keep progress in this origin's localStorage. A forge-journey visitor may have
 * nobody signed in and has no settings service, so Reliant's settings-row
 * storage cannot hold it. Runs only when the page load IS the forge journey
 * (lib/forgeJourney.ts), on any host.
 */

import { localStorageTourStorage, setTourShell, setTourStorage } from "@/components/Onboarding/tourShell";

import { FORGE_TOUR_STORAGE_KEY } from "@/lib/forgeJourney";

/** The localStorage entry holding the forge shell's tour progress. */
export { FORGE_TOUR_STORAGE_KEY };

export function bootForgeTour(): void {
  setTourShell("forge");
  setTourStorage(localStorageTourStorage(FORGE_TOUR_STORAGE_KEY));
}
