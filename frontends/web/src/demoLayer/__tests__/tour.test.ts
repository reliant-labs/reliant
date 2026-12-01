/**
 * The public demo's whole-product tour (demoLayer/tour.tsx): registered by the
 * layer alone and unavailable everywhere else; where it runs it replaces the
 * app's two journeys, whose old links open its matching stop; the story's
 * fourteen stops, on the shop world's own ids, ending on How it was built; and
 * what keeps a phone on the shell while it runs.
 */
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { tourKeepsShell } from "@/components/Onboarding/JourneyLiveWatch";
import "@/components/Onboarding/journeys/catalog";
import { allSteps, availableJourneys, isJourneyAvailable, JOURNEYS, resolveTour, supersededBy } from "@/components/Onboarding/journeys/registry";
import { otherJourney, parseTourParam } from "@/components/Onboarding/tourParam";
import { setTourShell } from "@/components/Onboarding/tourShell";
import { DEMO_TRACE_ID } from "@/components/Onboarding/journeys/forge";
import { DEMO_BUILT_PATH, installDemoLayer } from "@/lib/demoLayer";
import { journeyFromSearch } from "@/lib/landingAttribution";
import { CHAT_IDS } from "@/fixtures/shop/workspace";
import { DEMO_INCIDENT, DEMO_TOURED_TRACE } from "@/fixtures/shop/shopStory";
import { SHOP_TESTS } from "@/fixtures/shop/model/tests";

import { holdsPhoneHandoff, installPublicDemoLayer } from "../install";
import { useDemoLayerState } from "../state";
import { DEMO_TOUR_ALIASES, demoJourney, TOUR_ALERT, TOUR_CHAT_ID, TOUR_FLAKY_TEST } from "../tour";
import { WELCOME_TOUR } from "../Welcome";

const resolve = (raw: string) => resolveTour(parseTourParam(raw));

beforeEach(() => setTourShell("reliant"));
afterEach(() => {
  setTourShell(null);
  installDemoLayer(null);
  useDemoLayerState.setState({ welcomed: false });
});

describe("outside the demo layer (the signed-in app)", () => {
  it("has no demo tour: `?tour=demo` opens nothing, the picker never lists it, the app's journeys run as they did", () => {
    expect(resolve("demo")).toBeNull();
    expect(resolve("dm-built")).toBeNull();
    expect(availableJourneys().map((j) => j.id)).toEqual(["forge", "workflows"]);
    expect(resolve("forge:fg-logs")).toMatchObject({ journey: "forge", stepId: "fg-logs" });
    expect(resolve("workflows:wf-loop")).toMatchObject({ journey: "workflows", stepId: "wf-loop" });
  });

  it("is not a journey a landing page can carry", () => {
    expect(journeyFromSearch("?journey=demo")).toBeUndefined();
    expect(journeyFromSearch("?journey=forge")).toBe("forge");
  });
});

describe("on the demo (the layer installed)", () => {
  beforeEach(() => installPublicDemoLayer());

  it("is the one tour: the welcome and the card start it, and it replaces both app journeys", () => {
    expect(WELCOME_TOUR).toBe("demo");
    expect(JOURNEYS.demo).toBe(demoJourney);
    expect(availableJourneys().map((j) => j.id)).toEqual(["demo"]);
    expect(supersededBy("forge")).toBe("demo");
    expect(supersededBy("workflows")).toBe("demo");
    expect(isJourneyAvailable("forge")).toBe(false);
    // The whole product: there is no other journey to offer at the end.
    expect(otherJourney("demo")).toBeNull();
    expect(resolve("demo")).toMatchObject({ journey: "demo", stepId: "dm-intro" });
  });

  it("opens an old forge or workflows link at the stop covering the same ground (v1 links keep working)", () => {
    expect(resolve("forge:fg-logs")).toMatchObject({ journey: "demo", stepId: "dm-logs" });
    expect(resolve("forge:fg-deployments")).toMatchObject({ journey: "demo", stepId: "dm-releases" });
    expect(resolve("forge:fg-built")).toMatchObject({ journey: "demo", stepId: "dm-built" });
    expect(resolve("fg-trace")).toMatchObject({ journey: "demo", stepId: "dm-trace" });
    expect(resolve("forge")).toMatchObject({ journey: "demo", stepId: "dm-intro" });
    expect(resolve("workflows:wf-trigger")).toMatchObject({ journey: "demo", stepId: "dm-workflows" });
    expect(resolve("workflows")).toMatchObject({ journey: "demo", stepId: "dm-intro" });
    // The retired single tour's ids follow their successor journey here too.
    expect(resolve("chat-and-sidebars")).toMatchObject({ journey: "demo", stepId: "dm-intro" });
  });

  it("names a stop for every step of the journeys it replaces", () => {
    const replaced = [...allSteps("forge"), ...allSteps("workflows")].map((step) => step.id);
    expect(replaced.filter((id) => !(id in DEMO_TOUR_ALIASES))).toEqual([]);
    const own = new Set(demoJourney.steps.map((step) => step.id));
    expect(Object.values(DEMO_TOUR_ALIASES).filter((id) => !own.has(id))).toEqual([]);
  });

  it("tells the story in fourteen stops, each on a page of its own, ending on How it was built", () => {
    expect(demoJourney.steps.map((step) => step.id)).toEqual([
      "dm-intro",
      "dm-chat",
      "dm-approval",
      "dm-workflows",
      "dm-inbox",
      "dm-overview",
      "dm-incident",
      "dm-trace",
      "dm-logs",
      "dm-ask",
      "dm-releases",
      "dm-tests",
      "dm-guardrails",
      "dm-built",
    ]);
    for (const step of demoJourney.steps) {
      expect(step.route, step.id).toBeDefined();
      // Next always moves on: no stop waits on an action a phone, or a visitor elsewhere, might not take.
      expect(step.advanceOn, step.id).toBeUndefined();
    }
    const last = demoJourney.steps.at(-1)!;
    expect(last.route?.path).toBe(DEMO_BUILT_PATH);
    expect(demoJourney.closeInPlace).toBe(true);
  });

  it("walks the shop world's own records, in prod", () => {
    expect(TOUR_CHAT_ID).toBe(CHAT_IDS.cartTotals);
    expect(TOUR_ALERT).toBe(DEMO_INCIDENT.alert);
    expect(TOUR_FLAKY_TEST).toBe(SHOP_TESTS.retryOnTimeout.name);
    expect(DEMO_TRACE_ID).toBe(DEMO_TOURED_TRACE.traceId);
    const open = (id: string) => {
      const route = demoJourney.steps.find((step) => step.id === id)!.route!;
      return typeof route.open === "function" ? route.open({}) : route.open;
    };
    expect(open("dm-chat")).toMatchObject({ to: `/c/${CHAT_IDS.cartTotals}` });
    expect(open("dm-trace")).toMatchObject({ to: "/forge/p/shop/observability/traces", search: { env: "prod", trace: DEMO_TRACE_ID } });
    expect(open("dm-logs")).toMatchObject({ to: "/forge/p/shop/observability/logs", search: { env: "prod", trace: DEMO_TRACE_ID } });
    expect(open("dm-releases")).toMatchObject({ to: "/forge/p/shop/releases", search: { env: "prod" } });
    expect(open("dm-tests")).toMatchObject({ to: "/forge/p/shop/tests/flaky" });
  });

  it("keeps a phone on the shell while it runs, and on the welcome and How it was built", () => {
    expect(tourKeepsShell("demo:dm-chat")).toBe(true);
    expect(tourKeepsShell("forge:fg-logs")).toBe(true);
    expect(tourKeepsShell(undefined)).toBe(false);
    expect(holdsPhoneHandoff("/")).toBe(true);
    expect(holdsPhoneHandoff(DEMO_BUILT_PATH)).toBe(true);
    expect(holdsPhoneHandoff("/inbox")).toBe(false);
    useDemoLayerState.setState({ welcomed: true });
    expect(holdsPhoneHandoff("/")).toBe(false);
  });
});
