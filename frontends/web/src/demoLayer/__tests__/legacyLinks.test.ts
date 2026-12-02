/**
 * The old demo host's links (the demo bundle's, demoShellRoutes.tsx), resolved
 * in place by the demo layer (legacyLinks.ts): every URL a bookmark, the
 * landing page, a forge journey step or a screenshot ever carried opens the
 * page it showed, on this host, its attribution kept; and nothing on the demo
 * links off to the old host (lib/shell.ts demoAppOrigin).
 */
import { defaultParseSearch } from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import "@/components/Onboarding/journeys/catalog";
import { setTourShell } from "@/components/Onboarding/tourShell";
import { forgeDemoHref } from "@/components/Forge/Demo/demoHandoff";
import { installDemoLayer } from "@/lib/demoLayer";
import { demoAppOrigin } from "@/lib/shell";
import { setRuntimeConfig } from "@/test/runtimeConfig";

import { installPublicDemoLayer, publicDemoLayer } from "../install";
import { legacyDemoHref } from "../legacyLinks";

const DEMO_CONFIG = { FIXTURES_SCENARIO: "shop", FIXTURES_READ_ONLY: "true", DEMO_LAYER: "true" };
const TRACE = "4bf92f3577b34da6a3ce929d0e0e4736";
/** What the landing page adds to every demo link (attribution.ts: journey, then campaign params with consent). */
const LANDING = "journey=forge&utm_campaign=forge_demo&utm_content=home_hero";
const LANDING_KEYS = { journey: "forge", utm_campaign: "forge_demo", utm_content: "home_hero" };

/** `url` (a path and query) through the layer, as a path and a parsed search; null when it is not an old link. */
function resolve(url: string): { path: string; search: Record<string, unknown> } | null {
  const at = url.indexOf("?");
  const [pathname, query] = at < 0 ? [url, ""] : [url.slice(0, at), url.slice(at)];
  const href = legacyDemoHref(pathname, defaultParseSearch(query));
  if (href === null) return null;
  const q = href.indexOf("?");
  return q < 0 ? { path: href, search: {} } : { path: href.slice(0, q), search: defaultParseSearch(href.slice(q)) };
}

beforeEach(() => {
  setRuntimeConfig(DEMO_CONFIG);
  setTourShell("reliant");
  installPublicDemoLayer();
});
afterEach(() => {
  installDemoLayer(null);
  setTourShell(null);
});

/** The prod environment every tour stop names (Forge/Console/envScope.ts DEFAULT_ENV). */
const PROD = { env: "prod" };

describe("an old demo URL opens the page it showed", () => {
  const TABLE: ReadonlyArray<readonly [url: string, path: string, search: Record<string, unknown>]> = [
    // The panel's sections.
    ["/forge/demo", "/", {}],
    ["/forge/demo?section=home", "/", {}],
    ["/forge/demo?section=built", "/how-it-was-built", {}],
    ["/forge/demo?section=releases", "/forge/p/shop/releases", {}],
    ["/forge/demo?section=agents", "/workflows/library", {}],
    ["/forge/demo?section=nope", "/", {}],
    ["/forge/demo/", "/", {}],
    // The panel's Observability views, with what they had open.
    ["/forge/demo?view=traces", "/forge/p/shop/observability/traces", {}],
    [`/forge/demo?view=traces&trace=${TRACE}`, "/forge/p/shop/observability/traces", { trace: TRACE }],
    ["/forge/demo?view=errors&issue=iss-orders-deadline", "/forge/p/shop/observability/errors", { issue: "iss-orders-deadline" }],
    ["/forge/demo?view=logs", "/forge/p/shop/observability/logs", {}],
    ["/forge/demo?view=alerts&browser=grafana", "/forge/p/shop/observability/alerts", {}],
    [`/forge/demo?trace=${TRACE}`, "/forge/p/shop/observability/traces", { trace: TRACE }],
    ["/forge/demo?issue=iss-orders-deadline", "/forge/p/shop/observability/errors", { issue: "iss-orders-deadline" }],
    // A view the console no longer has: the console's Overview.
    ["/forge/demo?view=workloads", "/forge/p/shop", {}],
    // The old `/demo` alias: the same, query kept.
    ["/demo", "/", {}],
    ["/demo?section=built", "/how-it-was-built", {}],
    ["/demo?view=traces", "/forge/p/shop/observability/traces", {}],
    // The old host's `/` sent these on to the panel (demoEntry.ts).
    ["/?section=built", "/how-it-was-built", {}],
    ["/?section=home", "/", {}],
    [`/?view=traces&trace=${TRACE}`, "/forge/p/shop/observability/traces", { trace: TRACE }],
    // The landing page's links (landing-page src/lib/forgeConsole.ts DEMO_PAGES), with its attribution.
    [`/forge/demo?section=built&${LANDING}`, "/how-it-was-built", LANDING_KEYS],
    [`/forge/demo?view=traces&trace=${TRACE}&${LANDING}`, "/forge/p/shop/observability/traces", { trace: TRACE, ...LANDING_KEYS }],
    [`/forge/demo?view=errors&issue=iss-orders-deadline&${LANDING}`, "/forge/p/shop/observability/errors", { issue: "iss-orders-deadline", ...LANDING_KEYS }],
    // The signed-in shell's name for the sample app: shop's same page.
    ["/forge/p/sample_shop", "/forge/p/shop", {}],
    ["/forge/p/sample_shop/releases?env=prod", "/forge/p/shop/releases", { env: "prod" }],
    ["/forge/p/sample_shop/observability/traces?tour=forge:fg-trace", "/forge/p/shop/observability/traces", { tour: "forge:fg-trace" }],
  ];

  it.each(TABLE)("%s → %s", (url, path, search) => {
    const got = resolve(url);
    expect(got).not.toBeNull();
    expect(got!.path).toBe(path);
    // The tour's stops name an environment; a page link does not.
    const { env, ...rest } = got!.search;
    expect(rest).toEqual(Object.fromEntries(Object.entries(search).filter(([key]) => key !== "env")));
    if ("env" in search) expect(env).toBe(search.env);
  });

  it("opens an old tour link on its stop's page, the link's `tour` as it was", () => {
    // The forge journey's step links (`/forge/demo?view=…&tour=forge:<step>`), the workflows journey's, bare journeys.
    const TOURS: ReadonlyArray<readonly [url: string, path: string, extra?: Record<string, unknown>]> = [
      ["/forge/demo?tour=forge:fg-intro", "/forge/p/shop"],
      ["/forge/demo?view=traces&tour=forge:fg-trace", "/forge/p/shop/observability/traces"],
      [`/forge/demo?view=traces&trace=${TRACE}&tour=forge:fg-hops`, "/forge/p/shop/observability/traces", { trace: TRACE }],
      ["/forge/demo?view=logs&tour=forge:fg-logs", "/forge/p/shop/observability/logs"],
      ["/forge/demo?view=alerts&tour=forge:fg-oncall", "/forge/p/shop/observability/alerts"],
      ["/forge/demo?tour=forge:fg-deployments", "/forge/p/shop/releases"],
      ["/forge/demo?tour=forge:fg-tests", "/forge/p/shop/tests/flaky"],
      ["/forge/demo?section=built&tour=forge:fg-built", "/how-it-was-built"],
      ["/demo?tour=workflows:wf-loop", "/workflows/library"],
      [`/forge/demo?tour=forge:fg-intro&${LANDING}`, "/forge/p/shop", LANDING_KEYS],
    ];
    for (const [url, path, extra = {}] of TOURS) {
      const got = resolve(url);
      const tour = new URLSearchParams(url.slice(url.indexOf("?"))).get("tour");
      expect(got?.path, url).toBe(path);
      expect(got?.search, url).toMatchObject({ tour, ...extra });
      // The panel's keys are gone: the stop's page is the one the tour points at.
      expect(got?.search, url).not.toHaveProperty("view");
      expect(got?.search, url).not.toHaveProperty("section");
      if (path.startsWith("/forge/p/shop")) expect(got?.search, url).toMatchObject(PROD);
    }
  });

  it("keeps a tour it cannot place on the page the rest of the link names", () => {
    expect(resolve("/forge/demo?section=built&tour=nope")).toEqual({ path: "/how-it-was-built", search: { tour: "nope" } });
  });
});

describe("what is not an old link is the app's", () => {
  it.each([
    "/",
    "/?journey=forge&utm_campaign=forge_demo",
    // The tour keeps `?tour=` across the visitor's clicks: the home mid-tour is where they went.
    "/?tour=forge:fg-logs",
    "/?tour=demo:dm-trace",
    "/forge/p/shop",
    "/forge/p/shop/releases",
    "/forge/p/shop?tour=forge:fg-intro",
    "/forge/p/sample_shopper",
    "/how-it-was-built",
    "/forge/demos",
    "/auth",
    "/inbox",
  ])("%s", (url) => {
    expect(resolve(url)).toBeNull();
  });

  it("never sends a resolved link on again", () => {
    for (const url of ["/forge/demo", "/forge/demo?section=built&utm_content=x", `/forge/demo?view=traces&trace=${TRACE}`, "/forge/demo?tour=forge:fg-logs", "/demo?section=agents"]) {
      const first = legacyDemoHref(url.split("?")[0], defaultParseSearch(url.includes("?") ? url.slice(url.indexOf("?")) : ""))!;
      const at = first.indexOf("?");
      const again = legacyDemoHref(at < 0 ? first : first.slice(0, at), at < 0 ? {} : defaultParseSearch(first.slice(at)));
      expect(again, `${url} → ${first}`).toBeNull();
    }
  });

  it("is the layer's: the root asks publicDemoLayer.legacyHref", () => {
    expect(publicDemoLayer.legacyHref).toBe(legacyDemoHref);
  });
});

describe("the demo's own origin (lib/shell.ts demoAppOrigin)", () => {
  it("is the page's origin with the layer on, so no link leaves for the old host", () => {
    expect(demoAppOrigin()).toBe(window.location.origin);
    expect(forgeDemoHref("?section=built")).toBe(`${window.location.origin}/forge/demo?section=built`);
  });

  it("is demo.reliantlabs.io without it (the app's handoff)", () => {
    installDemoLayer(null);
    expect(demoAppOrigin()).toBe("https://demo.reliantlabs.io");
  });
});
