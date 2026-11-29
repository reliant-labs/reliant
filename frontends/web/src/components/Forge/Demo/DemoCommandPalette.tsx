// Copyright (c) 2026 Reliant Labs

/**
 * The public demo's command palette (Find in the nav, F, the palette's
 * chord): the app's own (Layout/CommandPalette.tsx), every command listed,
 * with the ones that open the signed-in account's pages (which the demo has
 * none of) DISABLED: grayed out with "Not available in the demo", skipped by
 * the highlight and Enter, never run. The nav disables the same pages
 * (demoNavConfig.ts DEMO_DISABLED_IDS). DemoShellFrame loads it on first
 * open, as the app loads its palette.
 */

import type { ComponentProps } from "react";

import { CommandPalette } from "@/components/Layout/CommandPalette";

import { DEMO_UNAVAILABLE } from "./demoPath";

/** The palette's commands for Usage & billing and Settings and its sections. */
export const DEMO_PALETTE_DISABLED: readonly string[] = [
  "usage-billing",
  "settings",
  "shortcuts",
  "appearance",
  "providers",
  "privacy",
  "developer",
  "about",
];

const DISABLED = { ids: DEMO_PALETTE_DISABLED, reason: DEMO_UNAVAILABLE };

export function DemoCommandPalette(props: Omit<ComponentProps<typeof CommandPalette>, "disabledCommands">) {
  return <CommandPalette {...props} disabledCommands={DISABLED} />;
}
