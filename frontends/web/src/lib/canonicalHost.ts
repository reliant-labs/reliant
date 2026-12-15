// Copyright (c) 2025 Reliant Labs

/**
 * The canonical app host: one sign-in host for every visitor.
 *
 * Runtime config CANONICAL_APP_HOST names it (app.reliantlabs.io). While it
 * or FORGE_APP_HOST is unset (the default; the forge host this was built for
 * was retired on 2026-12-03) nothing here does anything. Set, a page load on
 * the second host (FORGE_APP_HOST) is sent to the same path, query and
 * fragment on the canonical host before the app boots (canonicalHostBoot.ts),
 * so every link already issued for that host keeps working. Rollback is
 * unsetting the key.
 *
 * Pure: every input is passed in, so each decision is unit-testable.
 */

import { normalizeHost } from "./shell";

/**
 * Paths that finish where they started, never redirected. The PKCE verifier,
 * the broker's binding cookie and (with no shared session cookie) the signed-in
 * session all live on the ORIGIN that started the flow, so a return, token
 * landing or session-bound page must load there. A deliberate superset of the
 * owner's list (`/auth/callback`, `/auth/confirm`, `/oauth/*`); each entry is
 * checked against its route component.
 */
export const CANONICAL_EXEMPT_EXACT: readonly string[] = [
  // Supabase's OAuth / magic-link / email-confirm return: exchanges the PKCE code with this origin's verifier.
  "/auth/callback",
  // The owner's literal. No route is mounted here (the real email-change landing is below); harmless.
  "/auth/confirm",
  // The login broker's return from Google / GitHub: posts a handle the broker checks against THIS browser's binding cookie.
  "/auth/social/callback",
  // The link mailed to a changed address: posts the code with this origin's signed-in session.
  "/auth/account/email/confirm",
  // An emailed sign-in link's code, redeemed into this origin's session.
  "/auth/magic",
  // A password-reset link's code.
  "/auth/reset",
  // An address-confirmation link's code.
  "/auth/verify",
  // Desktop sign-in consent: follows the server's sign-in link itself and keeps `req` across it, like /oauth/cli.
  "/auth/handoff",
  // GitHub App / OAuth connect return: exchanges the code with this origin's session.
  "/auth/github/callback",
  // Where the API relays an integration connection's OAuth flow (Go: connections.AppCallbackPath): finishing as the
  // signed-in user of the ORIGIN that started it is its CSRF check, so it must load there and stay there.
  "/connections/oauth/callback",
];

/** Path prefixes exempt as a whole (the prefix includes its trailing slash, so `/oauthx` is not one). */
export const CANONICAL_EXEMPT_PREFIXES: readonly string[] = [
  // CLI login (/oauth/cli), OAuth consent (/oauth/consent), machine pairing (/oauth/device): each signs the
  // user in itself and must finish on the page the CLI / client opened.
  "/oauth/",
];

/** True when `pathname` is one the redirect leaves alone. A trailing slash is the same page. */
export function isCanonicalExempt(pathname: string): boolean {
  const path = pathname.length > 1 && pathname.endsWith("/") ? pathname.slice(0, -1) : pathname;
  return CANONICAL_EXEMPT_EXACT.includes(path) || CANONICAL_EXEMPT_PREFIXES.some((prefix) => pathname.startsWith(prefix));
}

/**
 * The exempt paths that are SIGN-IN returns: after one finishes on the forge
 * host (session established), the next navigation may hop to the canonical
 * host (canonicalHopUrl). Not `/oauth/*` (CLI login, consent and device pairing
 * finish on the page they are on), not `/connections/oauth/callback` (it needs
 * the session of the origin that started it), and not the token landings that
 * are not a sign-in (`/auth/account/email/confirm`, `/auth/github/callback`,
 * `/auth/handoff`).
 */
export const CANONICAL_SIGN_IN_RETURNS: readonly string[] = [
  "/auth/callback",
  "/auth/social/callback",
  "/auth/magic",
  "/auth/verify",
  "/auth/reset",
];

/** True when `pathname` is a sign-in return a finished sign-in may hop away from. */
export function isSignInReturn(pathname: string): boolean {
  const path = pathname.length > 1 && pathname.endsWith("/") ? pathname.slice(0, -1) : pathname;
  return CANONICAL_SIGN_IN_RETURNS.includes(path);
}

export interface CanonicalInputs {
  /** CANONICAL_APP_HOST as configured (any spelling normalizeHost accepts). */
  canonicalHost: string | undefined;
  /** The forge host (forgeAppHost()). */
  forgeHost: string;
  /** This document's hostname. */
  hostname: string;
  electron: boolean;
  /** This bundle is the public demo's own build. */
  demoBuild: boolean;
}

/**
 * The canonical host to send this document to, or "" when the shim is off for
 * it: nothing configured (or unusable), no forge host configured, the desktop app, the demo's build, any
 * host but the forge host, or the forge host being the canonical one.
 */
export function canonicalTargetHost({ canonicalHost, forgeHost, hostname, electron, demoBuild }: CanonicalInputs): string {
  const canonical = normalizeHost(canonicalHost);
  if (!canonical || !forgeHost || electron || demoBuild) return "";
  if (normalizeHost(hostname) !== forgeHost || forgeHost === canonical) return "";
  return canonical;
}

export interface CanonicalRedirectInputs extends CanonicalInputs {
  pathname: string;
  search: string;
  hash: string;
}

/** The URL to `location.replace` to, path, query and fragment untouched, or null to boot here. */
export function canonicalRedirectUrl(i: CanonicalRedirectInputs): string | null {
  const host = canonicalTargetHost(i);
  if (!host || isCanonicalExempt(i.pathname)) return null;
  return `https://${host}${i.pathname}${i.search}${i.hash}`;
}

export interface CanonicalHopInputs extends CanonicalInputs {
  /** The page the sign-in finished on; only a sign-in return (isSignInReturn) hops. */
  pathname: string;
  /** The active provider's session was successfully persisted in cross-host cookies. */
  sharedSession: boolean;
  /** A same-origin path (already isSafeReturnTo) the sign-in lands on. */
  target: string;
}

/**
 * Where a sign-in that just finished on an exempt path on the forge host
 * should land: the canonical host's copy of `target`. Null (stay put) unless
 * the shim is on for this document AND the session is shared across hosts:
 * without the shared cookie the canonical host has no session and the person
 * would arrive signed out.
 */
export function canonicalHopUrl(i: CanonicalHopInputs): string | null {
  const host = canonicalTargetHost(i);
  if (!host || !i.sharedSession || !isSignInReturn(i.pathname)) return null;
  if (!i.target.startsWith("/") || i.target.startsWith("//")) return null;
  return `https://${host}${i.target}`;
}
