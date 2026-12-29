// Scaffolded by forge. Yours to own — forge will not overwrite this file.
//
// Which route group a signed-in or signed-out person belongs in. The root
// layout applies it with expo-router's useSegments(): a signed-out person is
// sent to /sign-in, a signed-in one away from it. Pure, so it is unit-tested
// without a router.
export const SIGN_IN_ROUTE = "sign-in";

/** The route group holding the sign-in handoff's return path (/auth/handoff/callback). */
export const AUTH_ROUTE = "auth";

/**
 * Routes a signed-out person may see. Everything else needs a session. The
 * auth group is public so the guard leaves a returning sign-in alone and the
 * callback route (app/auth/handoff/callback.tsx) decides where it goes.
 */
const PUBLIC_ROUTES = new Set<string>([SIGN_IN_ROUTE, AUTH_ROUTE]);

export type GuardDecision = "stay" | "to-sign-in" | "to-home";

export function guardDecision(
  segments: readonly string[],
  opts: { isLoading: boolean; isAuthenticated: boolean },
): GuardDecision {
  if (opts.isLoading) return "stay";
  const onPublic = segments.length > 0 && PUBLIC_ROUTES.has(segments[0]);
  if (!opts.isAuthenticated && !onPublic) return "to-sign-in";
  if (opts.isAuthenticated && segments[0] === SIGN_IN_ROUTE) return "to-home";
  return "stay";
}

export type CallbackDestination = "wait" | "back" | "/" | "/sign-in";

/**
 * Where a link to the sign-in callback (<scheme>:///auth/handoff/callback)
 * lands. The code in it is for the sign-in session that is waiting on it, and
 * that session reads it from the browser's own result: this route never does.
 * So the route only gets out of the way. During a live sign-in it goes back to
 * the screen underneath (the sign-in screen, still showing its spinner); with
 * nothing to go back to (a link that opened the app cold) it goes home or to
 * sign-in.
 */
export function callbackDestination(opts: {
  isLoading: boolean;
  isAuthenticated: boolean;
  canGoBack: boolean;
}): CallbackDestination {
  if (opts.canGoBack) return "back";
  if (opts.isLoading) return "wait";
  return opts.isAuthenticated ? "/" : "/sign-in";
}
