// Part of @reliantlabs/forge-web-runtime — the web twin of forge/pkg.
//
// Client-side navigations as page views: one `routeChange` span per route
// the user moves to without a page load, so an SPA's in-app navigations are
// counted beside the SDK's `documentLoad`.
//
// ── Why ──────────────────────────────────────────────────────────────────
//
// Release health, the browser dashboards and a session's page count read a
// page view as a `documentLoad` span (a full page load) or a `routeChange`
// span (a client-side one): forge pkg/obsquery, browserViewExpr. The SDK's
// own routeChange comes from its interaction instrumentation, which the
// runtime keeps off (telemetry.ts, "One click, one span"), so without this an
// SPA reported one page view per page load however far the visitor went.
// `page_viewed` does not stand in for it: it is a product event, waits for
// the app's analytics tier and is off unless asked, while a navigation span
// is performance telemetry, recorded like documentLoad in every tier.
//
// ── What is recorded ─────────────────────────────────────────────────────
//
// The route watch (page-views.ts) sees each new route; a CHANGE is recorded.
// The route at install is the page load itself, which documentLoad already
// counts, so it records nothing, and consecutive identical routes are one
// view (a replaceState that only moves the query, an id-only move from
// `/orders/12` to `/orders/13`). Each span is started and ended at the
// moment of the change, with:
//
//   component         "route-change"
//   forge.route       the new route, as page_viewed names it: the pathname
//                     only, basePath stripped, every id segment `:id`
//                     (normalizeRoute, or the app's `routeName`)
//   forge.route.from  the route before it
//
// No URL and no query string: the SDK stamps `location.href` on every span,
// this one included, and the runtime's exporter cuts its query and fragment
// like any other (url-scrub.ts).
//
// ── Before the SDK runs ──────────────────────────────────────────────────
//
// The route watch starts when the page is first seen, before the SDK loads.
// Changes in between are held, at most MAX_HELD_ROUTE_CHANGES, and recorded
// once it runs at their own times (the SDK stamps the `location.href` of the
// moment it records them).
//
// Dependency-free: nothing here imports the SDK; telemetry.ts records the
// spans.

/** The span name of a client-side navigation, as the SDK named its own. */
export const ROUTE_CHANGE_SPAN_NAME = "routeChange";

/** The tracer route changes are recorded on. */
export const ROUTE_CHANGE_SCOPE = "@reliantlabs/forge-web-runtime/routes";

/** Most route changes held while the SDK is still loading. Later ones are dropped. */
export const MAX_HELD_ROUTE_CHANGES = 50;

/** One client-side navigation. */
export interface RouteChange {
  /** ms since the time origin, as performance.now(). */
  at: number;
  /** The new route (already scrubbed by the route watch). */
  route: string;
  /** The route before it. */
  from: string;
}

/** The watch initBrowserTelemetry holds for the page. */
export interface RouteChangeWatch {
  /**
   * The route watch's callback: a route and the one before it (null for the
   * route at install, which is the page load and records nothing).
   */
  note(route: string, previous: string | null): void;
  /** Hands every held change, in order, and every later one to `emit`. */
  attach(emit: (change: RouteChange) => void): void;
  /** Stops recording and drops anything held. */
  stop(): void;
}

/**
 * Starts holding route changes until attach(). `enabled` is asked before a
 * change is handed on.
 */
export function holdRouteChanges(enabled: () => boolean): RouteChangeWatch {
  let held: RouteChange[] = [];
  let emit: ((change: RouteChange) => void) | null = null;
  let stopped = false;

  const hand = (change: RouteChange) => {
    if (!emit || !enabled()) {
      return;
    }
    try {
      emit(change);
    } catch {
      // Telemetry must never break the app.
    }
  };

  return {
    note(route, previous) {
      if (stopped || previous === null || route === previous) {
        return;
      }
      const change = { at: now(), route, from: previous };
      if (emit) {
        hand(change);
      } else if (held.length < MAX_HELD_ROUTE_CHANGES) {
        held.push(change);
      }
    },
    attach(next) {
      if (stopped) {
        return;
      }
      emit = next;
      const pending = held;
      held = [];
      for (const change of pending) {
        hand(change);
      }
    },
    stop() {
      stopped = true;
      emit = null;
      held = [];
    },
  };
}

/** The span attributes of one route change (see the header). */
export function routeChangeAttributes(
  change: RouteChange,
): Record<string, string> {
  return {
    component: "route-change",
    "forge.route": change.route,
    "forge.route.from": change.from,
  };
}

function now(): number {
  return typeof performance !== "undefined" &&
    typeof performance.now === "function"
    ? performance.now()
    : Date.now();
}
