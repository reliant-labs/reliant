import { forgeDemoPath } from "@/lib/paths";

import type { ConsolePage } from "../Console/paths";
// Copyright (c) 2025 Reliant Labs

/** The forge demo console's path, the same in both shells (Reliant and forge.reliantlabs.io). */
export const FORGE_DEMO_PATH = forgeDemoPath();

/**
 * The old demo console's `?section=` values (the separate demo bundle, since
 * deleted). Links carrying them still resolve on the public demo
 * (src/demoLayer/legacyLinks.ts). `built`: "How this app was built".
 */
export const DEMO_SECTION_BUILT = "built";

/** The old demo console's plain-language pages: the home, releases explained, the agents' workflows. */
export const DEMO_SECTION_HOME = "home";
export const DEMO_SECTION_RELEASES = "releases";
export const DEMO_SECTION_AGENTS = "agents";

export const DEMO_SECTIONS = [DEMO_SECTION_BUILT, DEMO_SECTION_HOME, DEMO_SECTION_RELEASES, DEMO_SECTION_AGENTS] as const;
export type DemoSection = (typeof DEMO_SECTIONS)[number];

/**
 * Why a control the app shows is disabled in the demo (its `title`): the
 * account's pages and anything that needs one stay on screen, grayed out
 * (a nav config's `disabled`; the palette's disabled commands).
 */
export const DEMO_UNAVAILABLE = "Not available in the demo";

/**
 * Console pages the demo does not serve, because the sample shop has nothing
 * to show on them: it has no hosting bill, so Usage would only say its costs
 * cannot be read. (The separate demo bundle, since deleted, drew their rows
 * disabled and sent their URLs to the Overview.) Site
 * insights is served: the shop pack measures its routes' page loads
 * (fixtures/shop/handlers/speedInsights.ts).
 */
export const DEMO_HIDDEN_PAGES: readonly ConsolePage["kind"][] = ["usage"];
