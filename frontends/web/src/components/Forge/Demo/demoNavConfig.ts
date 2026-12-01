// Copyright (c) 2026 Reliant Labs

/**
 * The public demo's nav: the app's own nav (Layout/sidebar/navConfig/hybrid.ts),
 * row for row and in its order, drawn from the SAME item objects, plus the
 * demo's own items (DEMO_OWN_ITEMS):
 *
 *   Home (the demo's) · Overview · Inbox · Agents › · Dashboards ▾ ·
 *   Observability › · Analytics ▾ · Deployments ▾ · Tests · Data · Storage ·
 *   Auth · Security ▾ · Configure ▾
 *   footer: the phone's actions (the demo's) · How it was built (the demo's) ·
 *           Usage & billing · Help · Settings
 *
 * Nothing the app shows is left out. What the demo cannot serve is drawn
 * DISABLED where the app draws it (NavConfig `disabled`: grayed, inert, "Not
 * available in the demo" as its tooltip):
 *  - by id, DEMO_DISABLED_IDS, the account's rows: Usage & billing (the org's
 *    bill; nobody pays for the demo), Help (its menu revives the app's Setup
 *    Guide and opens Settings › Keyboard shortcuts; the demo's own tour is in
 *    the page's action row) and Settings (the signed-in account's);
 *  - by page, DEMO_HIDDEN_PAGES: Configure › Usage, whose URL the demo's
 *    routes still send to the Overview (demoShellRoutes.tsx).
 * A disabled row is drawn from its label and icon only, so no Settings or
 * Billing code enters the bundle (vite-plugin-demo-bundle.ts).
 *
 * demoNavConfig.test pins it: demoNav is hybridNav with only the demo's own
 * items added, so an item the app adds, moves or renames arrives in the demo
 * too, or the test fails.
 *
 * Home is the story-led page a visitor lands on and "How it was built" the
 * recorded forge run (both `?section=` pages of /forge/demo, DemoConsole); on
 * a phone the drawer ends with the tour, Install Forge and the telemetry
 * notice (the `host-actions` slot, DemoNav). The live slots (the chat list,
 * New chat, the Inbox count, the Workflows pill) are the app's own, drawn by
 * the same code (Layout/ChatShellNav.tsx).
 *
 * It imports the items, never hybrid.ts: the app's config carries Settings'
 * sections (`sectionPages`), which must stay out of the demo bundle
 * (vite-plugin-demo-bundle.ts).
 */

import { createElement } from "react";
import { Hammer, Home } from "lucide-react";

import {
  agentsArea,
  analyticsGroup,
  auth,
  configureGroup,
  dashboards,
  data,
  deploymentsGroup,
  footer,
  inbox,
  mlArea,
  observabilityArea,
  overview,
  securityGroup,
  slot,
  storage,
} from "@/components/Layout/sidebar/navConfig/items";
import { testsGroup } from "@/components/Layout/sidebar/navConfig/tests";
import type { NavConfig, NavCtx, NavItem, NavRow } from "@/components/Layout/sidebar/navConfig/types";

import { DEMO_HIDDEN_PAGES, DEMO_SECTION_BUILT, DEMO_SECTION_HOME, DEMO_UNAVAILABLE, demoSectionHref, FORGE_DEMO_PATH, type DemoSection } from "./demoPath";

const sectionRow = (id: string, label: string, section: DemoSection, Icon: typeof Home): NavRow => ({
  kind: "row",
  id,
  label,
  icon: createElement(Icon, { className: "size-4", "aria-hidden": true }),
  href: () => demoSectionHref(section),
  match: (ctx: NavCtx) => ctx.pathname === FORGE_DEMO_PATH && ctx.search.section === section,
});

/** Home: the story-led page a visitor lands on (sections/DemoHome). */
export const demoHomeRow = sectionRow("demo-home", "Home", DEMO_SECTION_HOME, Home);
/** "How it was built": the recorded forge run that built the sample shop (howBuilt/). */
export const demoBuiltRow = sectionRow("demo-built", "How it was built", DEMO_SECTION_BUILT, Hammer);
/** On a phone, the demo's actions above the footer's rows (DemoNav fills it; elsewhere it draws nothing). */
export const demoActionsSlot = slot("host-actions");

/** The items that are the demo's own, not the app's. */
export const DEMO_OWN_ITEMS: readonly NavItem[] = [demoHomeRow, demoBuiltRow, demoActionsSlot];

/** The app's items the demo draws disabled, by id: the account's, every one (see above). */
export const DEMO_DISABLED_IDS: readonly string[] = ["usage-billing", "slot-help", "settings"];

export const demoNav: NavConfig = {
  items: [
    demoHomeRow,
    overview,
    inbox,
    agentsArea,
    dashboards,
    observabilityArea,
    mlArea,
    analyticsGroup,
    deploymentsGroup,
    testsGroup,
    data,
    storage,
    auth,
    securityGroup,
    configureGroup,
  ],
  footer: [demoActionsSlot, demoBuiltRow, ...footer],
  disabled: { ids: DEMO_DISABLED_IDS, pages: DEMO_HIDDEN_PAGES, reason: DEMO_UNAVAILABLE },
};
