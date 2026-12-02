// Copyright (c) 2026 Reliant Labs

/**
 * THE PUBLIC DEMO's old links, resolved in place.
 *
 * demo.reliantlabs.io used to serve the demo bundle (demoShellRoutes.tsx),
 * whose URLs live on in bookmarks, the landing page (its FORGE_DEMO_URL deep
 * links, each with `?journey=forge` and campaign params), the forge journey's
 * step links and screenshots. Once the host serves the production build with
 * the demo layer, the app's `/forge/demo` and `/demo` would hand off to the
 * demo host (Forge/Demo/demoHandoff.ts), that is to themselves. The layer
 * answers them here instead, from the root route's beforeLoad (routes.tsx),
 * before any route of the app sees them:
 *
 *   /forge/demo, /demo        (always old: the app has no page there)
 *     ?tour=<an old step>     the demo tour's stop covering the same ground
 *                             (DEMO_TOUR_ALIASES), on that stop's page; the
 *                             link's `tour` is kept as it was
 *     ?section=home or none   the welcome, `/`
 *     ?section=built          How it was built
 *     ?section=releases       shop's Releases
 *     ?section=agents         the workflow library (the agents section's
 *                             "put an agent on it" workflows)
 *     ?view=<obs view>        that view of shop's console
 *                             (sampleTargetForDemo), `trace`/`issue` kept;
 *                             a retired view, shop's Overview
 *     ?trace=… / ?issue=…     the Traces / Errors view with it open
 *   /?section=…|view=…|trace=…|issue=…
 *                             the old host's `/` sent these on (demoEntry.ts):
 *                             the same as /forge/demo with that query
 *   /forge/p/sample_shop/…    the same page of shop: the signed-in shell's
 *                             name for the sample (sampleApp.ts)
 *
 * Every other key a link carries (attribution: `journey`, `rid`, `utm_*`)
 * rides along. Anything else is not an old link: null, and the app routes it.
 * `/` with only a `tour` is not old either: the tour keeps `?tour=` across
 * the visitor's own clicks (retainTourParam), so the home with a tour is
 * where a visitor mid-tour went, never to be sent back to the stop. A link
 * that STARTS the tour there (`/?tour=forge`, opening the document) is sent
 * to its stop's page by the tour itself (Onboarding/tourStart.ts), in every
 * shell, not by this table.
 */

import { consoleBase, consolePath, isObsNavView, withSearch } from "@/components/Forge/Console/paths";
import { sampleTargetForDemo } from "@/components/Forge/Sample/ForgeDemoEntry";
import { FIXTURE_APP, SAMPLE_APP } from "@/components/Forge/Sample/sampleApp";
import { resolveTour } from "@/components/Onboarding/journeys/registry";
import { parseTourParam } from "@/components/Onboarding/tourParam";
import { routeTarget, targetPath } from "@/components/Onboarding/useTourNavigation";
import { DEMO_BUILT_PATH } from "@/lib/demoLayer";
import { forgeDemoPath, homePath, workflowLibraryPath } from "@/lib/paths";

/** The old demo panel's own keys: what it showed, never attribution. */
const PANEL_KEYS = ["section", "view", "browser", "trace", "span", "issue"] as const;

/** What marks `/` as an old link (demoEntry.ts sent these on from the old host's home). */
const OLD_HOME_KEYS = ["section", "view", "trace", "issue"] as const;

/** The old demo's sections (Forge/Demo/demoPath.ts DEMO_SECTIONS), as the page each is now. */
const SECTION_PAGES: Readonly<Record<string, () => string>> = {
  home: () => homePath({ org: null }),
  built: () => DEMO_BUILT_PATH,
  releases: () => consolePath(FIXTURE_APP, { kind: "releases" }),
  agents: () => workflowLibraryPath({ org: null }),
};

const without = (search: Record<string, unknown>, keys: readonly string[]) =>
  Object.fromEntries(Object.entries(search).filter(([key]) => !keys.includes(key)));

/** The page the demo tour's stop named by `tour` is on, with the link's other keys over the stop's; null when it names no stop. */
function tourStopHref(tour: unknown, search: Record<string, unknown>): string | null {
  const resolved = resolveTour(parseTourParam(tour));
  if (resolved?.kind !== "step" || !resolved.step.route) return null;
  const target = routeTarget(resolved.step.route, resolved.journey);
  if (!target) return null;
  return withSearch(targetPath(target), { ...(target.search ?? {}), ...without(search, ["section", "view", "browser"]), tour });
}

/** An old demo panel URL's search (`/forge/demo?…`) as the page that shows the same here. */
export function legacyPanelHref(search: Record<string, unknown>): string {
  if (search.tour !== undefined) {
    const stop = tourStopHref(search.tour, search);
    if (stop) return stop;
  }
  const section = typeof search.section === "string" ? SECTION_PAGES[search.section] : undefined;
  if (section) return withSearch(section(), without(search, PANEL_KEYS));
  if (search.view !== undefined || search.trace !== undefined || search.issue !== undefined) {
    // A view the console no longer has (`view=workloads`) is its Overview, where that is now.
    const view = typeof search.view === "string" && isObsNavView(search.view) ? search.view : search.trace ? "traces" : search.issue ? "errors" : undefined;
    const target = sampleTargetForDemo({ ...search, view });
    return withSearch(target.to, target.search);
  }
  return withSearch(homePath({ org: null }), without(search, PANEL_KEYS));
}

/** Where an old demo link at `pathname` + `search` resolves on this host; null when it is not one. */
export function legacyDemoHref(pathname: string, search: Record<string, unknown>): string | null {
  const path = pathname.length > 1 ? pathname.replace(/\/+$/, "") : pathname;
  if (path === forgeDemoPath() || path === "/demo") return legacyPanelHref(search);
  if (path === "/" && OLD_HOME_KEYS.some((key) => search[key] !== undefined)) return legacyPanelHref(search);
  const sample = consoleBase(SAMPLE_APP, { org: null });
  if (path === sample || path.startsWith(`${sample}/`)) return withSearch(`${consolePath(FIXTURE_APP, { kind: "overview" })}${path.slice(sample.length)}`, search);
  return null;
}
