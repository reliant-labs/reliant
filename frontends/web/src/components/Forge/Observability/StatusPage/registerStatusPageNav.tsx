// Copyright (c) 2026 Reliant Labs

/**
 * Observability › Uptime & Status page's row: the page registers into the
 * nav's Observability drill-in (consoleNavRegistry.ts, `group:
 * "observability"`), after its own rows. The row opens the built-in console
 * page `{ kind: "status-page" }` (`target`), so its href is consolePath's
 * (`/forge/p/<app>/observability/status-page`) and it lights wherever
 * consolePageOf reads that page back.
 *
 * forgeConsoleRoutes.tsx calls registerStatusPageNav() at module load, beside
 * the page's route, so the row is in place before the nav first renders and
 * is never there without the route it links to.
 */

import { Activity } from "lucide-react";

import { registerConsoleNavEntry, type ConsoleNavEntry } from "../../Console/consoleNavRegistry";

export const STATUS_PAGE_NAV_ENTRY: ConsoleNavEntry = {
  id: "status-page",
  label: "Uptime & Status page",
  icon: <Activity className="h-4 w-4" aria-hidden="true" />,
  segment: "observability",
  // Where the row sits in a nav that draws no Observability group.
  after: "more-tools",
  group: "observability",
  target: { kind: "status-page" },
};

/** Register the row; returns its removal (for tests). */
export function registerStatusPageNav(): () => void {
  return registerConsoleNavEntry(STATUS_PAGE_NAV_ENTRY);
}
