// Copyright (c) 2026 Reliant Labs

/**
 * Which routes the public demo replaces, and with what: every route that is
 * an account's (signing in or up, onboarding, billing, settings, invitations,
 * connecting an outside account) shows the demo's "do this in your own
 * account" page (LeaveForApp), and the home shows the welcome first.
 *
 * Keyed by the route's PATH as the visitor sees it, derived from its TanStack
 * id: the org tree's `/o/$org` and the pathless layouts (`_app`,
 * `_authenticated`, `_mobile`) dropped, so `/o/$org/_authenticated/usage` and
 * `/_authenticated/usage` are both `/usage`. A layout route itself is never
 * replaced (its page children are). Pure; routes.tsx asks once per route.
 */

import type { AccountEntry } from "@/lib/demoLayer";
import { orgFreeRouteId } from "@/lib/paths/org";

/** The path a route serves, or null for the root and the pathless layouts. */
export function routePathOf(routeId: string): string | null {
  if (routeId === "__root__") return null;
  const id = orgFreeRouteId(routeId);
  const last = id.split("/").pop() ?? "";
  if (last.startsWith("_")) return null;
  return `/${id.split("/").filter((segment) => segment && !segment.startsWith("_")).join("/")}`;
}

/** Exact paths, then prefixes (a prefix covers its own path and everything beneath it). */
const EXACT: Readonly<Record<string, AccountEntry>> = {
  "/reset-password": "sign-in",
  "/verify-email": "sign-in",
  "/upgrade": "sign-in",
  "/claim": "sign-in",
  "/connections/oauth/callback": "connectors",
  "/accept-invite": "invite",
  "/onboarding": "onboarding",
  "/usage": "billing",
  "/connectors": "connectors",
  "/projects/$projectId/settings": "settings",
  "/m/account": "settings",
  "/m/settings": "settings",
  "/m/github": "connectors",
};

const PREFIXES: ReadonlyArray<readonly [string, AccountEntry]> = [
  ["/auth", "sign-in"],
  ["/oauth", "sign-in"],
  ["/settings", "settings"],
];

/** The account surface a route path is, or null for every other page. */
export function accountEntryOfPath(path: string): AccountEntry | null {
  if (Object.prototype.hasOwnProperty.call(EXACT, path)) return EXACT[path];
  for (const [prefix, entry] of PREFIXES) {
    if (path === prefix || path.startsWith(`${prefix}/`)) return entry;
  }
  return null;
}

/** What the demo renders on a route: an account surface's call to action, the welcome, or the page itself. */
export type DemoRouteRole = { kind: "account"; entry: AccountEntry } | { kind: "home" } | null;

export function demoRouteRole(routeId: string): DemoRouteRole {
  const path = routePathOf(routeId);
  if (path === null) return null;
  if (path === "/") return { kind: "home" };
  const entry = accountEntryOfPath(path);
  return entry ? { kind: "account", entry } : null;
}
