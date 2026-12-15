// Copyright (c) 2025 Reliant Labs

/**
 * How long the forge tour is on a demo host: runtime config DEMO_TOUR. Owner
 * default (2026-11-05) `short`: at most ten steps, an auto-started tour having
 * to earn every step. `full` is every forge step. The Reliant and forge shells
 * are not affected.
 *
 * A demo host is one whose boot installs the demo's tour hooks
 * (Onboarding/tourShell.ts setDemoTourHooks). The separate demo bundle did;
 * since it was deleted nothing does, and the public demo (the production build
 * under the demo layer) runs its own tour (demoLayer/tour.tsx), which
 * supersedes the forge journey.
 */

import { getDemoTourHooks } from "../components/Onboarding/tourShell";
import { loadConfig } from "./config_gen";

const onDemoHost = (): boolean => getDemoTourHooks() !== null;

export type DemoTour = "short" | "full";

export function demoTour(): DemoTour {
  try {
    return loadConfig().DEMO_TOUR === "full" ? "full" : "short";
  } catch {
    return "short";
  }
}

/** On the demo host. */
export const onDemo = (): boolean => onDemoHost();

/** On the demo host with the full tour. */
export const onDemoFull = (): boolean => onDemoHost() && demoTour() === "full";

/** Everywhere but the demo host's short tour: the steps the short tour leaves out. */
export const notOnShortDemo = (): boolean => !onDemoHost() || demoTour() === "full";
