// Copyright (c) 2025 Reliant Labs

/**
 * Whether this page load is the forge JOURNEY (and so wears the forge brand,
 * lib/shell.ts). The brand follows the person, never the hostname: the same
 * bundle on app.reliantlabs.io and on the forge host brands by what the
 * visitor came to do.
 *
 * The forge journey is chosen by the first of these that holds:
 *
 *   journey_param  `?journey=forge` on this page load's URL (the landing
 *                  site's picker sends it);
 *   claim          the page load is `/claim`: opening an agent's claim link
 *                  IS the forge journey, whatever the link carried;
 *   held_journey   the landing journey held through sign-in
 *                  (lib/landingAttribution.ts, 7 days, dropped when the user
 *                  picks one in the app);
 *   session        a forge journey THIS TAB already entered. It survives the
 *                  sign-in / OAuth round trip and SPA reloads of the tab,
 *                  and ends with it, so opening one claim link never
 *                  permanently re-brands a Reliant user;
 *   tour           a forge tour in progress in this origin's localStorage
 *                  (ForgeShell/forgeTourBoot.ts `forge.tour.v1`): unfinished
 *                  only, a completed or skipped one no longer brands.
 *
 * `?journey=workflows` is not the forge journey: it also ends a forge session
 * flag, so the next load of the tab is Reliant's. Nothing here reads the
 * hostname. Pure but for the session flag it records, and every input is
 * injected so it is unit-testable.
 */

import { TOUR_SETTINGS_KEYS } from "../components/Onboarding/constants";
import type { JourneyId } from "../components/Onboarding/tourParam";
import { journeyFromSearch } from "./landingAttribution";

/** What chose the brand of this page load (`brand_entry` on page_visited). `none`: Reliant, nothing chose forge. */
export type BrandEntry = "journey_param" | "claim" | "held_journey" | "session" | "tour" | "override" | "none";

/** sessionStorage key: this tab entered the forge journey. */
export const FORGE_JOURNEY_SESSION_KEY = "reliant.forge_journey";

/** The localStorage entry holding the forge tour's progress (ForgeShell/forgeTourBoot.ts). */
export const FORGE_TOUR_STORAGE_KEY = "forge.tour.v1";

type Store = Pick<Storage, "getItem" | "setItem" | "removeItem">;

export interface ForgeJourneyInputs {
  search: string;
  pathname: string;
  /** The held landing journey (readLandingJourney()). */
  heldJourney: JourneyId | undefined;
  /** This tab's sessionStorage. */
  session: Store | null;
  /** This origin's localStorage, where the forge tour keeps its progress. */
  local: Store | null;
}

/** A claim link's page: `/claim` (root-level, never org-prefixed). */
export function isClaimEntry(pathname: string): boolean {
  return pathname === "/claim" || pathname === "/claim/";
}

function parseList(value: unknown): string[] {
  if (typeof value !== "string") return [];
  try {
    const parsed: unknown = JSON.parse(value);
    return Array.isArray(parsed) ? parsed.filter((v): v is string => typeof v === "string") : [];
  } catch {
    return [];
  }
}

const FORGE_OUTCOME_KEY = /^onboarding\.tour\.forge\.v\d+\.completed$/;

/**
 * True when the forge tour's stored progress (the `forge.tour.v1` JSON) shows
 * a forge tour started and not finished: some journey was not completed or
 * skipped, and the forge journey was the last chosen, has a resume step, or
 * has steps taken.
 */
export function forgeTourInProgress(raw: string | null | undefined): boolean {
  if (!raw) return false;
  let data: unknown;
  try {
    data = JSON.parse(raw);
  } catch {
    return false;
  }
  if (!data || typeof data !== "object") return false;
  const d = data as Record<string, unknown>;
  if (d[TOUR_SETTINGS_KEYS.COMPLETED] === "true") return false;
  for (const [key, value] of Object.entries(d)) {
    if (FORGE_OUTCOME_KEY.test(key) && (value === "completed" || value === "skipped")) return false;
  }
  const resume = d[TOUR_SETTINGS_KEYS.RESUME];
  if (typeof resume === "string" && resume.startsWith("forge:")) return true;
  if (d[TOUR_SETTINGS_KEYS.LAST_JOURNEY] === "forge") return true;
  const steps = [...parseList(d[TOUR_SETTINGS_KEYS.COMPLETED_STEPS]), ...parseList(d[TOUR_SETTINGS_KEYS.SKIPPED_STEPS])];
  return steps.some((step) => step.startsWith("forge:"));
}

function read(store: Store | null, key: string): string | null {
  try {
    return store?.getItem(key) ?? null;
  } catch {
    return null;
  }
}

function remember(store: Store | null): void {
  try {
    store?.setItem(FORGE_JOURNEY_SESSION_KEY, "1");
  } catch {
    // Storage refused: the journey still holds for this load.
  }
}

function forget(store: Store | null): void {
  try {
    store?.removeItem(FORGE_JOURNEY_SESSION_KEY);
  } catch {
    // Best-effort.
  }
}

/** What chose the forge journey for this page load, or "none". Records an entry in the tab's session storage. */
export function forgeJourneyEntry({ search, pathname, heldJourney, session, local }: ForgeJourneyInputs): BrandEntry {
  const param = journeyFromSearch(search);
  if (param === "forge") {
    remember(session);
    return "journey_param";
  }
  if (isClaimEntry(pathname)) {
    remember(session);
    return "claim";
  }
  if (param !== undefined) {
    // An explicit other journey (workflows): the tab's earlier forge entry no longer holds.
    forget(session);
    return "none";
  }
  if (heldJourney === "forge") {
    remember(session);
    return "held_journey";
  }
  if (read(session, FORGE_JOURNEY_SESSION_KEY) === "1") return "session";
  if (forgeTourInProgress(read(local, FORGE_TOUR_STORAGE_KEY))) return "tour";
  return "none";
}
