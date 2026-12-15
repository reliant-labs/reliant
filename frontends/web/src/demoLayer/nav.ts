// Copyright (c) 2026 Reliant Labs

/**
 * The public demo's nav: the app's own (Layout/sidebar/navConfig/hybrid.ts),
 * with "How it was built" added to the footer and the footer's account rows
 * (Usage & billing, Settings) and Settings' own section column taken out.
 * Their pages are the demo's "do this in your account" pages anyway
 * (accountRoutes.ts); a row leading only there would be a dead end in the nav.
 */

import { createElement } from "react";
import { Hammer } from "lucide-react";

import type { NavConfig, NavCtx, NavRow } from "@/components/Layout/sidebar/navConfig/types";
import { DEMO_BUILT_PATH } from "@/lib/demoLayer";

/** The footer rows the demo drops (navConfig/items.tsx ids). */
export const DEMO_DROPPED_FOOTER_ROWS: ReadonlySet<string> = new Set(["usage-billing", "settings"]);

/** "How it was built": the recorded forge run that built the sample app (BuiltPage.tsx). */
export const builtRow: NavRow = {
  kind: "row",
  id: "demo-built",
  label: "How it was built",
  icon: createElement(Hammer, { className: "size-4", "aria-hidden": true }),
  href: () => DEMO_BUILT_PATH,
  match: (ctx: NavCtx) => ctx.pathname === DEMO_BUILT_PATH,
  tour: "nav-built",
};

export function demoLayerNav(config: NavConfig): NavConfig {
  return {
    items: config.items,
    footer: [builtRow, ...config.footer.filter((item) => !DEMO_DROPPED_FOOTER_ROWS.has(item.id))],
  };
}
