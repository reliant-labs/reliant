/**
 * The org a product event names: the one it happened in, and none when the
 * person objects, on anything but the event itself.
 *
 * The real trackEvent, org stores, privacy setting, telemetry start and web
 * runtime run; only the SDK and the tracer under the runtime are stubbed. Each
 * test is one page load (vi.resetModules).
 */

import { create } from "@bufbuild/protobuf";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { setRuntimeConfig } from "@/test/runtimeConfig";

vi.mock("../constants", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../constants")>()),
  isDev: false,
}));
vi.mock("../appFirstLaunch", () => ({ reportFirstLaunch: async () => {} }));

const CONFIG = {
  OTEL_ENDPOINT: "https://ingest.example.dev/k/rbk_x",
  CONTROL_PLANE_API_URL: "https://cp.example.dev",
};
const PRODUCT_SCOPE = "custom-action";

type Attributes = Record<string, unknown>;

const closePages: (() => void)[] = [];

async function loadPage(config: Record<string, string> = CONFIG) {
  setRuntimeConfig(config);
  vi.resetModules();
  const { Rum } = await import("@hyperdx/otel-web");
  const { trace } = await import("@opentelemetry/api");

  const globals: Attributes = {};
  /** Each product event sent: its name and the org it names, "" for none. */
  const events: [string, unknown][] = [];
  const record = (name: string, attributes?: Attributes) => {
    if (name.startsWith("product.")) events.push([name.slice("product.".length), attributes?.orgId ?? ""]);
  };
  vi.spyOn(Rum, "init").mockImplementation(() => {});
  vi.spyOn(Rum, "setGlobalAttributes").mockImplementation((next) => {
    Object.assign(globals, next);
  });
  vi.spyOn(Rum, "addAction").mockImplementation((name, attributes) => record(name, attributes as Attributes));
  vi.spyOn(Rum, "recordException").mockImplementation(async () => {});
  // Events held while the SDK loads are recorded on its tracer directly.
  trace.disable();
  trace.setGlobalTracerProvider({
    getTracer: (scope: string) => ({
      startSpan: (name: string, options?: { attributes?: Attributes }) => {
        if (scope === PRODUCT_SCOPE) record(name, options?.attributes);
        return { setAttribute() {}, setAttributes() {}, addEvent() {}, setStatus() {}, updateName() {}, end() {}, recordException() {}, isRecording: () => false, spanContext: () => ({ traceId: "", spanId: "", traceFlags: 0 }) };
      },
    }),
  } as never);

  const telemetry = await import("../telemetry");
  const { trackEvent } = await import("../analytics");
  const { privacySettingsKey } = await import("@/hooks/privacy-queries");
  const { queryClient } = await import("../query-client");
  const { GetPrivacySettingsResponseSchema } = await import("@/gen/reliant/v1/settings_pb");
  const orgs = await import("@/store/activeOrgStore");
  const { commitRouteOrgScope } = await import("../routeOrg");

  closePages.push(() => telemetry.resetTelemetryForTests());

  const page = {
    telemetry,
    trackEvent,
    globals,
    orgs,
    settings(analyticsEnabled: boolean, crashReportingEnabled = true) {
      queryClient.setQueryData(
        privacySettingsKey(),
        create(GetPrivacySettingsResponseSchema, { crashReportingEnabled, analyticsEnabled }),
      );
    },
    signIn(id: string, analyticsEnabled = true) {
      orgs.bindActiveOrgUser(id);
      telemetry.setTelemetryUserId({ id });
      page.settings(analyticsEnabled);
    },
    signOut() {
      queryClient.clear();
      orgs.bindActiveOrgUser(null);
      telemetry.setTelemetryUserId(null);
    },
    /** An org page of `id` commits. */
    orgPage(id: string) {
      commitRouteOrgScope({ kind: "member", org: { id, slug: id } });
    },
    /** A switch whose page is still loading past the router's pending time. */
    pendingOrgPage() {
      commitRouteOrgScope({ kind: "pending" });
    },
    /** Record an event and say what was sent. */
    record(name = "tip_shown"): [string, unknown][] {
      trackEvent(name);
      return events.splice(0);
    },
    sent(): [string, unknown][] {
      return events.splice(0);
    },
  };
  return page;
}

/** Signed in, analytics on, telemetry running. */
async function running(config?: Record<string, string>) {
  const page = await loadPage(config);
  page.signIn("u_a");
  await page.telemetry.initTelemetry();
  page.sent();
  return page;
}

function setNavigator(values: Record<string, unknown>) {
  for (const [key, value] of Object.entries(values)) {
    Object.defineProperty(window.navigator, key, { configurable: true, value });
  }
}

beforeEach(() => {
  vi.restoreAllMocks();
  localStorage.clear();
  sessionStorage.clear();
  setNavigator({ globalPrivacyControl: false, doNotTrack: null });
  window.history.replaceState(null, "", "/");
  delete (window as { electronAPI?: unknown }).electronAPI;
});

afterEach(() => {
  closePages.splice(0).forEach((close) => close());
  vi.unstubAllGlobals();
});

describe("the org a product event names", () => {
  it("is none until the membership list confirms the tab's org, then that org", async () => {
    sessionStorage.setItem("reliant.activeOrg.u_a", "org_saved");
    const page = await running();

    expect(page.record()).toEqual([["tip_shown", ""]]);

    page.orgs.setEffectiveOrg("org_1");
    expect(page.record()).toEqual([["tip_shown", "org_1"]]);
  });

  it("is the new one at once after a switch outside the org tree", async () => {
    const page = await running();
    page.orgs.setEffectiveOrg("org_1");
    expect(page.record()).toEqual([["tip_shown", "org_1"]]);

    page.orgs.chooseActiveOrg("org_2");

    expect(page.record()).toEqual([["tip_shown", "org_2"]]);
  });

  it("is an org page's own, over the tab's, and follows the page on screen", async () => {
    const page = await running();
    page.orgs.setEffectiveOrg("org_1");
    page.orgPage("org_2");
    expect(page.record()).toEqual([["tip_shown", "org_2"]]);

    page.pendingOrgPage();
    expect(page.record()).toEqual([["tip_shown", ""]]);

    page.orgPage("org_3");
    expect(page.record()).toEqual([["tip_shown", "org_3"]]);
  });

  it("is none once signed out, and never the previous account's", async () => {
    const page = await running();
    page.orgs.setEffectiveOrg("org_1");

    page.signOut();
    expect(page.record()).toEqual([]);
    page.signIn("u_b");

    expect(page.record()).toEqual([["tip_shown", ""]]);
  });

  it("is none for a machine credential", async () => {
    const { API_KEY_USER_ID } = await import("../auth/apiKeyUser");
    const page = await loadPage();
    page.signIn(API_KEY_USER_ID);
    await page.telemetry.initTelemetry();
    page.sent();

    expect(page.record()).toEqual([["tip_shown", ""]]);
  });

  it("is none on the public demo, whose org is the sample user's", async () => {
    // The demo asks the host which country the visitor is in before it starts.
    vi.stubGlobal("fetch", async () => new Response(JSON.stringify({ country: "US" })));
    const page = await loadPage({ ...CONFIG, FIXTURES_SCENARIO: "shop", FIXTURES_READ_ONLY: "true", DEMO_LAYER: "true", OTEL_REPLAY_SAMPLE_RATE: "0" });
    page.orgs.bindActiveOrgUser("user-acme");
    page.orgs.setEffectiveOrg("org_sample");
    await page.telemetry.initTelemetry();
    page.sent();

    expect(page.record()).toEqual([["tip_shown", ""]]);
  });

  it("goes with no event at all once analytics is switched off", async () => {
    const page = await running();
    page.orgs.setEffectiveOrg("org_1");

    page.settings(false);

    expect(page.record()).toEqual([]);
  });

  it("goes with no event at all once crash reporting is switched off", async () => {
    const page = await running();
    page.telemetry.setReloadForTests(() => {});
    page.orgs.setEffectiveOrg("org_1");

    page.settings(true, false);

    expect(page.record()).toEqual([]);
  });

  it.each([
    ["analytics", false, true],
    ["crash reporting", true, false],
  ])("is on no held event once %s is found to be off", async (_switch, analytics, crash) => {
    const page = await loadPage();
    page.telemetry.setReloadForTests(() => {});
    page.orgs.bindActiveOrgUser("u_a");
    page.telemetry.setTelemetryUserId({ id: "u_a" });
    page.orgs.setEffectiveOrg("org_1");
    page.trackEvent("held");
    page.settings(analytics, crash);

    await page.telemetry.initTelemetry();

    expect(page.sent()).toEqual([]);
  });

  it.each([
    ["Do Not Track", { doNotTrack: "1" }],
    ["Global Privacy Control", { globalPrivacyControl: true }],
  ])("is dropped from events once %s is on", async (_signal, values) => {
    const page = await running();
    page.orgs.setEffectiveOrg("org_1");

    setNavigator(values);

    expect(page.record()).toEqual([["tip_shown", ""]]);
  });

  it.each(["web", "desktop"])("is kept by an event held for the SDK, across a switch (%s)", async (shell) => {
    if (shell === "desktop") {
      (window as { electronAPI?: unknown }).electronAPI = { getVersion: async () => "1.8.7" };
    }
    const page = await loadPage();
    page.signIn("u_a");
    page.orgs.setEffectiveOrg("org_1");
    page.trackEvent("before_switch");
    page.orgs.chooseActiveOrg("org_2");
    page.trackEvent("after_switch");

    await page.telemetry.initTelemetry();

    expect(page.sent()).toEqual([
      ["before_switch", "org_1"],
      ["after_switch", "org_2"],
    ]);
  });

  it("is dropped from a held event once Do Not Track is on as the SDK starts", async () => {
    const page = await loadPage();
    page.signIn("u_a");
    page.orgs.setEffectiveOrg("org_1");
    page.trackEvent("held");
    setNavigator({ doNotTrack: "1" });

    await page.telemetry.initTelemetry();

    expect(page.sent()).toEqual([["held", ""]]);
  });

  it("is never stamped on the page, so error reports and spans name none", async () => {
    const page = await running();
    page.orgs.setEffectiveOrg("org_1");
    page.record();

    page.telemetry.reportErrorToTelemetry(new Error("later"));

    expect(page.globals).not.toHaveProperty("orgId");
  });
});
