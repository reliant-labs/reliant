/**
 * A tour that STARTS from a link opens on its step's page.
 *
 * `?tour=` is kept across the visitor's own navigations (retainTourParam), so
 * a page carrying a tour whose step lives elsewhere means one of two things:
 *
 *   - the visitor, mid-tour, clicked somewhere else (the home, the Inbox):
 *     they stay where they went, and the step offers its page with the
 *     "Open the page" card (JourneyTour's OpenPageCard);
 *   - the tour is starting: a shared or landing link (`/?tour=forge`,
 *     `/?tour=demo:dm-trace`) opened the document. Nothing was "left", so
 *     the card would only cost a click: the document goes straight to the
 *     step's page instead.
 *
 * Which one it is is the router's own record, not a guess: the root route
 * is matched once per document, so its match's `cause` is "enter" only for
 * the navigation that opened the document (and any redirect it took before
 * it settled); every later navigation finds the root already matched and
 * says "stay". The root's beforeLoad (routes.tsx) asks tourStartHref with
 * it. A journey started in the app (the welcome's "Take the tour", the
 * picker) goes to its first step's page itself (useTourNavigation's
 * startJourney → goToStep).
 */

import { withSearch } from "@/lib/paths";
import { inOrgOfPath } from "@/lib/paths/org";
import { resolveTour } from "./journeys/registry";
import { parseTourParam } from "./tourParam";
import { isOnRoute, routeTarget, targetPath } from "./useTourNavigation";

/** Why the router resolved a route: TanStack's match `cause` ("enter", "stay", "preload"). */
export type MatchCause = string;

/**
 * Where a navigation that starts a tour should land: its step's page, with
 * the link's search on top of the step's own (attribution such as `utm_*`
 * rides along) and `tour` kept. Null when the navigation is not a start
 * (`cause` is not "enter"), the link opens no step, the step has no page or
 * it is already the page, or its page can't be built yet (a route that
 * needs journey context the tour has not loaded) or is not the step's page.
 */
export function tourStartHref(cause: MatchCause, pathname: string, search: Record<string, unknown>): string | null {
  if (cause !== "enter") return null;
  const tour = resolveTour(parseTourParam(search.tour));
  if (tour?.kind !== "step" || !tour.step.route) return null;
  if (isOnRoute(tour.step.route, pathname)) return null;
  const target = routeTarget(tour.step.route, tour.journey);
  // A target off its own step's page would be sent on again from there: never a loop, the card instead.
  if (!target || !isOnRoute(tour.step.route, targetPath(target))) return null;
  return withSearch(inOrgOfPath(pathname, targetPath(target)), { ...(target.search ?? {}), ...search, tour: search.tour });
}
