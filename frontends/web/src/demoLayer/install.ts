// Copyright (c) 2026 Reliant Labs

/**
 * THE PUBLIC DEMO's layer over the production build in fixture mode
 * (lib/demoLayer.ts says what turns it on and where the app consults it).
 * lib/fixturesBoot.ts imports this lazily, beside the fixture pack, only when
 * config.js asks for both; a page without DEMO_LAYER never loads a byte of
 * src/demoLayer (vite-plugin-fixture-entry-guard.ts fails the build if one
 * reaches an app entry chunk).
 *
 * What it adds, all in the real shell:
 *   - the welcome at the home (Welcome.tsx): "Take the tour", "Explore on your own";
 *   - How it was built, a page at DEMO_BUILT_PATH with a nav row (BuiltPage.tsx, nav.ts);
 *   - a persistent "Try Reliant" card in the corner (TryReliantCard.tsx);
 *   - the whole-product tour (tour.tsx), which the welcome and the card start;
 *   - the old demo host's links (`/forge/demo?section=…&view=…&tour=…`, `/demo`)
 *     resolved in place, on the page each showed (legacyLinks.ts);
 *   - no way to sign up, sign in, onboard, pay or change an account's
 *     settings: every such route and dialog is a call to action that leaves
 *     for the real app instead (accountRoutes.ts, LeaveForApp.tsx), and so is
 *     a write the visitor makes, which fixture mode refuses anyway (state.ts).
 * Its telemetry (page views, tour events, masked replay, to the page's own
 * ingest and nowhere else) is lib/telemetry.ts's and fixtures/outside.ts's,
 * switched by the same key.
 */

import { createElement, lazy, Suspense, type ComponentType } from "react";

import { registerJourney } from "@/components/Onboarding/journeys/registry";
import { memoryTourStorage, setTourStorage } from "@/components/Onboarding/tourShell";
import { DEMO_BUILT_PATH, installDemoLayer, type DemoLayer, type RouteComponentLike } from "@/lib/demoLayer";

import { demoRouteRole } from "./accountRoutes";
import { legacyDemoHref } from "./legacyLinks";
import { DemoLayerOverlay, LeaveForAppDialog, leaveForAppRoute } from "./LeaveForApp";
import { demoLayerNav } from "./nav";
import { onWriteRefused } from "./state";
import { useDemoLayerState } from "./state";
import { demoJourney } from "./tour";
import { TryReliantCard } from "./TryReliantCard";
import { demoHomeRoute } from "./Welcome";

/** The recorded run is large: its page loads when it is opened, not with the layer. */
const LazyBuiltPage = lazy(() => import("./BuiltPage"));

function BuiltPage() {
  return createElement(Suspense, { fallback: null }, createElement(LazyBuiltPage));
}

export function routeComponent(routeId: string, own: RouteComponentLike | undefined): ComponentType | undefined {
  const role = demoRouteRole(routeId);
  if (!role) return undefined;
  return role.kind === "home" ? demoHomeRoute(own) : leaveForAppRoute(role.entry);
}

/** The home, in either tree: `/`, or an org's `/o/<org>`. */
const isHome = (pathname: string) => pathname === "/" || /^\/o\/[^/]+\/?$/.test(pathname);

/**
 * The demo's pages a phone keeps on the shell: they have no phone twin. The
 * welcome until the visitor has chosen (it holds the way into the tour), and
 * How it was built, where the tour ends.
 */
export function holdsPhoneHandoff(pathname: string): boolean {
  if (pathname === DEMO_BUILT_PATH) return true;
  return isHome(pathname) && !useDemoLayerState.getState().welcomed;
}

export const publicDemoLayer: DemoLayer = {
  routeComponent,
  nav: demoLayerNav,
  guide: TryReliantCard,
  Overlay: DemoLayerOverlay,
  BuiltPage,
  AccountDialog: LeaveForAppDialog,
  holdsPhoneHandoff,
  legacyHref: legacyDemoHref,
};

/**
 * Install the layer (lib/fixturesBoot.ts, before the pack) and its tour,
 * which replaces the app's two journeys here (tour.tsx). The tour remembers
 * nothing (memoryTourStorage, as the forge demo did): its progress would be
 * settings writes the read-only fixture transport refuses, and every visit
 * is a first one. Returns what the pack's install needs from it.
 */
export function installPublicDemoLayer(): { onWriteRefused: (rpc: string) => void } {
  installDemoLayer(publicDemoLayer);
  registerJourney(demoJourney);
  setTourStorage(memoryTourStorage());
  return { onWriteRefused };
}
