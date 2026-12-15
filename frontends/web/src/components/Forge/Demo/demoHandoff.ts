// Copyright (c) 2025 Reliant Labs

/**
 * The app's `/forge/demo` and `/demo` (routes.tsx, both brands): the demo has
 * one home, the demo host (demoAppOrigin), so both leave for its
 * `/forge/demo`, query kept. There the demo layer resolves the old link in
 * place (src/demoLayer/legacyLinks.ts): a `?tour=` link (the forge journey's
 * steps, the landing page's handoff) opens the page and the tour stop it names.
 *
 * The desktop app opens the demo in the browser and stays on its home.
 *
 * That is the signed-out path. Signed in, the app's tree sends both to the
 * sample app inside the shell instead (Forge/Sample/ForgeDemoEntry.ts).
 */

import { createRoute, redirect, type AnyRoute } from "@tanstack/react-router";

import { isElectron } from "@/lib/constants";
import { openExternalLink } from "@/lib/open-link";
import { homePath } from "@/lib/paths";
import { demoAppOrigin } from "@/lib/shell";

import { FORGE_DEMO_PATH } from "./demoPath";

/** The demo host's `/forge/demo` with this query (`?…`, or empty). */
export function forgeDemoHref(searchStr: string): string {
  return `${demoAppOrigin()}${FORGE_DEMO_PATH}${searchStr}`;
}

/** Leaves for the demo host; always throws the router's redirect. */
export function leaveForDemo({ location }: { location: { searchStr: string } }): never {
  const href = forgeDemoHref(location.searchStr);
  if (isElectron()) {
    void openExternalLink(href);
    throw redirect({ href: homePath({ org: null }), replace: true });
  }
  // An absolute href is a document navigation (router-core's reloadDocument).
  throw redirect({ href, replace: true });
}

type Entry = (ctx: { location: { search: unknown; searchStr: string } }) => unknown;

/**
 * `/forge/demo` and `/demo` on `getParentRoute`, each running `enter`: by
 * default it leaves for the demo host; the app's tree passes
 * Forge/Sample/ForgeDemoEntry.ts, which first sends a signed-in person to the
 * sample app in the shell.
 */
export function createForgeDemoHandoffRoutes<TParent extends AnyRoute>(getParentRoute: () => TParent, enter: Entry = leaveForDemo) {
  return [
    createRoute({ getParentRoute, path: FORGE_DEMO_PATH, beforeLoad: enter }),
    createRoute({ getParentRoute, path: "/demo", beforeLoad: enter }),
  ] as const;
}
