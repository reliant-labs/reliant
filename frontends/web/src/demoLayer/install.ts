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
 *   - no way to sign up, sign in, onboard, pay or change an account's
 *     settings: every such route and dialog is a call to action that leaves
 *     for the real app instead (accountRoutes.ts, LeaveForApp.tsx), and so is
 *     a write the visitor makes, which fixture mode refuses anyway (state.ts).
 * Its telemetry (page views, tour events, masked replay, to the page's own
 * ingest and nowhere else) is lib/telemetry.ts's and fixtures/outside.ts's,
 * switched by the same key.
 */

import { createElement, lazy, Suspense, type ComponentType } from "react";

import { installDemoLayer, type DemoLayer, type RouteComponentLike } from "@/lib/demoLayer";

import { demoRouteRole } from "./accountRoutes";
import { DemoLayerOverlay, LeaveForAppDialog, leaveForAppRoute } from "./LeaveForApp";
import { demoLayerNav } from "./nav";
import { onWriteRefused } from "./state";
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

export const publicDemoLayer: DemoLayer = {
  routeComponent,
  nav: demoLayerNav,
  guide: TryReliantCard,
  Overlay: DemoLayerOverlay,
  BuiltPage,
  AccountDialog: LeaveForAppDialog,
};

/** Install the layer (lib/fixturesBoot.ts, before the pack). Returns what the pack's install needs from it. */
export function installPublicDemoLayer(): { onWriteRefused: (rpc: string) => void } {
  installDemoLayer(publicDemoLayer);
  return { onWriteRefused };
}
