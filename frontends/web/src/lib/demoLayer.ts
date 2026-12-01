// Copyright (c) 2026 Reliant Labs

/**
 * THE PUBLIC DEMO's switch, and the one seam the app consults for it.
 *
 * The public demo is the production build in fixture mode (lib/fixturesConfig.ts:
 * FIXTURES_SCENARIO in config.js) plus a DEMO LAYER, turned on by one more
 * config.js key:
 *
 *   DEMO_LAYER = "true"   honoured ONLY in fixture mode. A live page with the
 *                         key loads nothing and changes nothing.
 *   DEMO_SIGNUP_URL       where every call to action leads (the real app's
 *                         sign-up); a link the page never fetches.
 *   DEMO_TELEMETRY        what the demo records about its anonymous visitors
 *                         (lib/demoTelemetry.ts), sent only to the page's own
 *                         OTLP ingest (OTEL_ENDPOINT = "/_otel").
 *
 * Only deploy/kcl/preview sets DEMO_LAYER (internal/forgetest/fixtures_env_test.go),
 * and deploy/kcl/fixtures_guard.k holds what it may name.
 *
 * The layer's code is the lazy chunk src/demoLayer/ (vite-plugin-fixture-entry-guard.ts
 * keeps it out of the app's entry chunks): lib/fixturesBoot.ts loads it beside
 * the fixture pack and it installs itself here before the first render, so
 * everything that renders reads a settled `demoLayer()`. Read it at render or
 * navigation time, never at module scope: the route tree's chunk starts
 * loading during the boot (components/App.tsx) and may evaluate before the
 * layer is installed. The app consults it at these places, and nowhere else:
 *
 *   the router       the components of the account routes (sign-in, onboarding,
 *                    billing, settings, …) and of the home (the welcome): one
 *                    loop over its routes (applyDemoLayerToRouter, from
 *                    components/App.tsx once the boot has settled).
 *   routes.tsx       the How it was built route, the shell's floating card
 *                    (the frame's guide slot), the layer's overlay, and the
 *                    pages a phone keeps on the shell (holdsPhoneHandoff);
 *                    and the root's beforeLoad, which resolves the old demo
 *                    host's links in place (legacyHref).
 *   lib/shell.ts     demoAppOrigin(): the page's own origin, so nothing leaves
 *                    for the old demo host.
 *   the tour         the whole-product journey `demo` (src/demoLayer/tour.tsx),
 *                    registered by install.ts; it replaces the app's two
 *                    journeys on the demo (Onboarding/journeys/registry.ts).
 *   Sidebar.tsx      the nav (How it was built in, Usage & billing and Settings out).
 *   dialog hosts     Add project, New workspace, Create organization: the
 *                    layer's "sign up for this" dialog instead (demoAccountDialog).
 *   install.ts       a write the read-only fixture transport refused, after a
 *                    user gesture, opens the same dialog.
 *
 * It imports only fixturesConfig and lib/paths, so the entry chunk can carry it.
 */

import type { ComponentType } from "react";

import type { ShellGuideProps } from "@/components/Layout/shell/AppShell";
import type { NavConfig } from "@/components/Layout/sidebar/navConfig/types";

import { runtimeFixtures } from "./fixturesConfig";
import { demoBuiltPath } from "./paths";

/** The How it was built page: the recorded forge run that made the sample app (demo only). */
export const DEMO_BUILT_PATH = demoBuiltPath();

/** The account surfaces the demo replaces with a call to action. */
export type AccountEntry =
  | "sign-in"
  | "onboarding"
  | "billing"
  | "settings"
  | "connectors"
  | "invite"
  | "add-project"
  | "new-workspace"
  | "create-org"
  | "write";

/** What a replaced dialog is handed: the same open/close its own host held. */
export interface AccountDialogProps {
  entry: AccountEntry;
  open: boolean;
  onClose: () => void;
}

/** A route's component, as the router holds it. */
export type RouteComponentLike = ComponentType<any>;

export interface DemoLayer {
  /**
   * The component the route `routeId` renders instead of `own`, or undefined
   * to keep its own. routes.tsx asks once per route, after the router is built.
   */
  routeComponent(routeId: string, own: RouteComponentLike | undefined): RouteComponentLike | undefined;
  /** The nav the app's sidebar draws, from the app's own. */
  nav(config: NavConfig): NavConfig;
  /** The shell's floating card (AppShellFrame's guide slot): the demo's "Try Reliant". */
  guide: ComponentType<ShellGuideProps>;
  /** Mounted once at the root, beside the app's modal layer. */
  Overlay: ComponentType;
  /** The page at DEMO_BUILT_PATH. */
  BuiltPage: ComponentType;
  /** Rendered in place of an account dialog. */
  AccountDialog: ComponentType<AccountDialogProps>;
  /**
   * Whether a phone stays on the shell at `pathname` rather than handing off
   * to the phone surface (routes.tsx): the demo's pages with no phone twin,
   * its welcome and How it was built.
   */
  holdsPhoneHandoff(pathname: string): boolean;
  /**
   * Where an old link of the demo host (the demo bundle's `/forge/demo?…`,
   * `/demo`, …) resolves here, or null when `pathname` + `search` is not one.
   * The root route asks on every navigation, before any route sees it
   * (src/demoLayer/legacyLinks.ts).
   */
  legacyHref(pathname: string, search: Record<string, unknown>): string | null;
}

/**
 * Whether this document asks for the demo layer: fixture mode on AND
 * DEMO_LAYER exactly "true". Pure over the config document.
 */
export function demoLayerRequested(
  doc: Record<string, unknown> | undefined = typeof window !== "undefined" ? window.__FORGE_CONFIG__ : undefined,
): boolean {
  return runtimeFixtures(doc, "") !== null && doc?.DEMO_LAYER === "true";
}

let installed: DemoLayer | null = null;

/** Called once by src/demoLayer/install.ts, before the first render. */
export function installDemoLayer(layer: DemoLayer | null): void {
  installed = layer;
}

/** The installed demo layer, or null: every live page, and fixture mode without the key. */
export function demoLayer(): DemoLayer | null {
  return installed;
}

/** The structural shape of the router's routes that applyDemoLayerToRouter rewrites. */
interface LayerableRoute {
  id: string;
  options: { component?: unknown };
  update: (options: { component: RouteComponentLike }) => unknown;
}

const applied = new WeakSet<object>();

/**
 * Give every route the layer replaces its replacement component, once per
 * router. A no-op without a layer. Called with the app's router after the
 * boot has settled (components/App.tsx), before it renders.
 */
export function applyDemoLayerToRouter(router: { routesById: Record<string, unknown> }): void {
  const layer = installed;
  if (!layer || applied.has(router)) return;
  applied.add(router);
  for (const route of Object.values(router.routesById) as LayerableRoute[]) {
    const replacement = layer.routeComponent(route.id, route.options.component as RouteComponentLike | undefined);
    if (replacement) route.update({ component: replacement });
  }
}

/** The dialog an account surface renders instead of its own, on the demo; null elsewhere. */
export function demoAccountDialog(): ComponentType<AccountDialogProps> | null {
  return installed?.AccountDialog ?? null;
}
