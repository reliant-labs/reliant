/**
 * With "Analytics and usage data" off, no product event leaves the page,
 * whoever records it: the app (trackEvent) or forge's web runtime (a feature
 * test's flag_evaluated, user_identified, auth_*, anything else on track()).
 *
 * The real privacy setting, telemetry start and web runtime run; only what is
 * underneath them is stubbed: the SDK, and the tracer provider the runtime
 * records on directly. So whatever reaches `sent()` is what would be sent, and
 * a new emitter is caught without a new test.
 *
 * Each test is one page load (vi.resetModules), since the runtime keeps its
 * consent state for the life of the page.
 */

import { create } from "@bufbuild/protobuf";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { setRuntimeConfig } from "@/test/runtimeConfig";

vi.mock("../constants", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../constants")>()),
  isDev: false,
}));
vi.mock("../appFirstLaunch", () => ({ reportFirstLaunch: async () => {} }));

const HANDOFF = "?rid=v_landing_123456&utm_source=reddit";
/** Part of crash reporting: a count of the errors it filtered out. */
const CRASH_REPORTING_ACTIONS = ["forge.errors_filtered"];
const PRODUCT_SCOPE = "custom-action";

type Attributes = Record<string, unknown>;
interface Sent {
  name: string;
  userId: string;
  visitorId: string;
}

/** Unsubscribes each page's listeners: the test setup's query client outlives it. */
const closePages: (() => void)[] = [];

async function loadPage() {
  vi.resetModules();
  const { Rum } = await import("@hyperdx/otel-web");
  const { trace } = await import("@opentelemetry/api");

  const globals: Attributes = {};
  const events: Sent[] = [];
  const accounts: unknown[] = [];
  const record = (name: string) => {
    if (CRASH_REPORTING_ACTIONS.includes(name)) return;
    events.push({ name, userId: String(globals.userId ?? ""), visitorId: String(globals["visitor.id"] ?? "") });
  };
  vi.spyOn(Rum, "init").mockImplementation(() => {});
  vi.spyOn(Rum, "setGlobalAttributes").mockImplementation((next) => {
    Object.assign(globals, next);
  });
  vi.spyOn(Rum, "addAction").mockImplementation((name) => record(name));
  const errorUsers: string[] = [];
  vi.spyOn(Rum, "recordException").mockImplementation(async () => {
    errorUsers.push(String(globals.userId ?? ""));
  });
  // Events held while the SDK loads are recorded on its tracer directly.
  trace.disable();
  trace.setGlobalTracerProvider({
    getTracer: (scope: string) => ({
      startSpan: (name: string, options?: { attributes?: Attributes }) => {
        if (scope === PRODUCT_SCOPE) {
          record(name);
          if (options?.attributes?.account) accounts.push(options.attributes.account);
        }
        return { setAttribute() {}, setAttributes() {}, addEvent() {}, setStatus() {}, updateName() {}, end() {}, recordException() {}, isRecording: () => false, spanContext: () => ({ traceId: "", spanId: "", traceFlags: 0 }) };
      },
    }),
  } as never);

  const runtime = await import("@reliantlabs/forge-web-runtime");
  const telemetry = await import("../telemetry");
  const { trackEvent } = await import("../analytics");
  const { privacySettingsKey } = await import("@/hooks/privacy-queries");
  const { queryClient } = await import("../query-client");
  const { GetPrivacySettingsResponseSchema } = await import("@/gen/reliant/v1/settings_pb");
  const { holdLandingAttribution } = await import("../landingAttribution");

  /** A feature test's first exposure, as the app evaluates one. */
  const changes = await runtime.loadChanges({
    fetch: async () =>
      new Response(
        JSON.stringify({
          schema: "forge.changes/v1",
          revision: 1,
          changes: Object.fromEntries(
            Array.from({ length: 8 }, (_, i) => [
              `change-${i}`,
              {
                variants: { current: "current", next: "next" },
                default_variant: "current",
                delivery: { mode: "rollout", unit: "user", run: "r_test1", salt: "r_test1", percent_bp: 10000, rollout_variant: "next" },
              },
            ]),
          ),
        }),
      ),
  });
  let evaluated = 0;

  closePages.push(() => telemetry.resetTelemetryForTests());

  const page = {
    telemetry,
    globals,
    /** The user id on each crash report so far. */
    errorUsers,
    /** The `account` prop of events the SDK replayed. */
    accounts,
    holdLandingAttribution,
    /** The signed-in account's setting arrives from the server, or is switched. */
    settings(analyticsEnabled: boolean, crashReportingEnabled = true) {
      queryClient.setQueryData(
        privacySettingsKey(),
        create(GetPrivacySettingsResponseSchema, { crashReportingEnabled, analyticsEnabled }),
      );
    },
    signIn(id: string, analyticsEnabled: boolean) {
      telemetry.setTelemetryUserId({ id });
      page.settings(analyticsEnabled);
    },
    signOut() {
      queryClient.clear();
      telemetry.setTelemetryUserId(null);
    },
    /** Every way this app and its runtime record a product event. */
    useTheApp() {
      trackEvent("page_visited", { pageName: "/settings" });
      runtime.track("product.anything_else");
      const key = `change-${evaluated++}`;
      changes.evaluate(key, { targetingKey: "u" });
      runtime.trackExposure(`hand-${evaluated}`, "next");
      runtime.identifyUser(`identified-${evaluated}`);
      runtime.trackAuthEvent("signed_in", { userId: `auth-${evaluated}`, method: "password" });
    },
    /** What was sent since the last call. */
    sent(): Sent[] {
      return events.splice(0);
    },
  };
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
  delete (window as { electronAPI?: unknown }).electronAPI;
  setRuntimeConfig({ OTEL_ENDPOINT: "https://ingest.example.dev/k/rbk_x" });
});

afterEach(() => {
  closePages.splice(0).forEach((close) => close());
});

describe.each(["web", "desktop"])("analytics off, crash reporting on (%s)", (shell) => {
  beforeEach(() => {
    if (shell === "desktop") {
      (window as { electronAPI?: unknown }).electronAPI = { getVersion: async () => "1.8.7" };
    }
  });

  it("sends no product event", async () => {
    const page = await loadPage();
    page.signIn("u_1", false);
    expect(await page.telemetry.initTelemetry()).toBe(true);

    page.useTheApp();

    expect(page.sent()).toEqual([]);
  });

  it("drops what was recorded before the SDK started", async () => {
    const page = await loadPage();
    page.telemetry.setTelemetryUserId({ id: "u_1" });
    page.useTheApp();
    page.settings(false);
    page.useTheApp();

    await page.telemetry.initTelemetry();

    expect(page.sent()).toEqual([]);
  });

  it("does not send what was recorded while off, once switched on before the SDK started", async () => {
    const page = await loadPage();
    page.signIn("u_1", false);
    page.useTheApp();
    page.settings(true);

    await page.telemetry.initTelemetry();

    expect(page.sent()).toEqual([]);
  });

  it("stops when switched off mid-session, and starts again when switched on", async () => {
    const page = await loadPage();
    page.signIn("u_1", true);
    await page.telemetry.initTelemetry();
    page.useTheApp();
    // The control: with the switch on, each way of recording does reach the SDK.
    expect(page.sent().map((event) => event.name)).toEqual(
      expect.arrayContaining(["product.page_visited", "product.anything_else", "flag_evaluated", "auth_signed_in"]),
    );

    page.settings(false);
    page.useTheApp();
    expect(page.sent()).toEqual([]);

    page.settings(true);
    page.useTheApp();
    const sent = page.sent();
    expect(sent).not.toEqual([]);
    expect(sent.map((event) => event.userId)).not.toContain("");
  });
});

describe("before the account's setting has loaded", () => {
  it("sends nothing, though telemetry has started", async () => {
    const page = await loadPage();
    page.telemetry.setTelemetryUserId({ id: "u_1" });
    expect(await page.telemetry.initTelemetry()).toBe(true);

    page.useTheApp();
    expect(page.sent()).toEqual([]);

    page.settings(true);
    page.useTheApp();
    expect(page.sent()).not.toEqual([]);
  });

  it("holds what comes first, and sends it under its user once the answer is on", async () => {
    const page = await loadPage();
    page.telemetry.setTelemetryUserId({ id: "u_1" });
    const { trackEvent } = await import("../analytics");
    trackEvent("sign_in_completed");
    page.settings(true);

    await page.telemetry.initTelemetry();

    expect(page.sent()).toContainEqual(expect.objectContaining({ name: "product.sign_in_completed", userId: "u_1" }));
  });

  // The runtime names a held event after the user it had been told of by then.
  it("names nobody on an event held from before the sign-in", async () => {
    const page = await loadPage();
    const { trackEvent } = await import("../analytics");
    trackEvent("login_attempted");
    page.signIn("u_1", true);

    await page.telemetry.initTelemetry();

    expect(page.sent()).toContainEqual(expect.objectContaining({ name: "product.login_attempted", userId: "" }));
  });

  it("keeps the account a feature test names on an exposure held until the answer", async () => {
    const page = await loadPage();
    page.telemetry.setTelemetryUserId({ id: "u_1" });
    const runtime = await import("@reliantlabs/forge-web-runtime");
    runtime.trackExposure("by-account", "next", { unit: "account", account: "org_a" });
    page.settings(true);

    await page.telemetry.initTelemetry();

    expect(page.accounts).toEqual(["org_a"]);
    expect(page.sent()).toEqual([expect.objectContaining({ name: "flag_evaluated", userId: "u_1" })]);
  });

  it("keeps a landing handoff held rather than granting or dropping it", async () => {
    const page = await loadPage();
    const { LANDING_ATTRIBUTION_KEY } = await import("../landingAttribution");
    page.holdLandingAttribution(HANDOFF);
    page.telemetry.setTelemetryUserId({ id: "u_1" });

    await page.telemetry.initTelemetry();

    expect(localStorage.getItem(LANDING_ATTRIBUTION_KEY)).not.toBeNull();
    expect(page.sent()).toEqual([]);
  });

  it("sends what another subscriber records the moment the setting arrives", async () => {
    const page = await loadPage();
    const { subscribePrivacyConsent } = await import("@/hooks/privacy-queries");
    const { trackEvent } = await import("../analytics");
    closePages.push(subscribePrivacyConsent(() => trackEvent("page_visited")));
    page.telemetry.setTelemetryUserId({ id: "u_1" });
    await page.telemetry.initTelemetry();

    page.settings(true);

    expect(page.sent()).toEqual([expect.objectContaining({ name: "product.page_visited", userId: "u_1" })]);
  });
});

describe("sign-out and the next account on the same page", () => {
  it("sends nothing while signed out", async () => {
    const page = await loadPage();
    page.signIn("u_a", true);
    await page.telemetry.initTelemetry();
    page.sent();

    page.signOut();
    page.useTheApp();

    expect(page.sent()).toEqual([]);
  });

  it("A off, then B on: B's events are sent and B inherits no objection", async () => {
    const page = await loadPage();
    const { ANALYTICS_OPT_OUT_STORAGE_KEY } = await import("@reliantlabs/forge-web-runtime");
    page.signIn("u_a", false);
    await page.telemetry.initTelemetry();
    page.useTheApp();
    expect(localStorage.getItem(ANALYTICS_OPT_OUT_STORAGE_KEY)).toBeNull();

    page.signOut();
    page.signIn("u_b", true);
    const { trackEvent } = await import("../analytics");
    trackEvent("project_opened");

    expect(page.sent()).toEqual([{ name: "product.project_opened", userId: "u_b", visitorId: "" }]);
  });

  it("A on, then B off: nothing of B's is sent", async () => {
    const page = await loadPage();
    page.signIn("u_a", true);
    await page.telemetry.initTelemetry();
    page.signOut();
    page.sent();

    page.signIn("u_b", false);
    page.useTheApp();

    expect(page.sent()).toEqual([]);
  });

  it("does not send what A left held before the SDK started under B's consent", async () => {
    const page = await loadPage();
    // A turned crash reporting off too, so the SDK never started for A.
    page.telemetry.setTelemetryUserId({ id: "u_a" });
    page.settings(false, false);
    expect(await page.telemetry.initTelemetry()).toBe(false);
    page.useTheApp();
    page.signOut();
    page.signIn("u_b", true);

    await page.telemetry.initTelemetry();

    expect(page.sent()).toEqual([]);
  });

  it("does not send it either when A's setting never loaded", async () => {
    const page = await loadPage();
    page.telemetry.setTelemetryUserId({ id: "u_a" });
    page.useTheApp();
    page.signOut();
    page.signIn("u_b", true);

    await page.telemetry.initTelemetry();

    expect(page.sent()).toEqual([]);
  });
});

describe("the runtime's full tier, which a landing handoff raises", () => {
  async function arrivedByCampaign() {
    const page = await loadPage();
    page.holdLandingAttribution(HANDOFF);
    page.signIn("u_a", true);
    await page.telemetry.initTelemetry();
    const runtime = await import("@reliantlabs/forge-web-runtime");
    expect(runtime.analyticsTier()).toBe("full");
    // The one event that joins the landing visitor to the account.
    expect(page.sent()).toContainEqual(expect.objectContaining({ name: "user_identified", userId: "u_a" }));
    return { page, runtime };
  }

  it("does not pass to the next person", async () => {
    const { page, runtime } = await arrivedByCampaign();

    page.signOut();
    page.signIn("u_b", true);
    page.useTheApp();

    expect(runtime.analyticsTier()).toBe("identified");
    expect(page.globals["visitor.id"]).toBe("");
    expect(page.sent().filter((event) => event.name === "user_identified")).toEqual([]);
    expect(localStorage.getItem("forge.visitor_id")).toBeNull();
    expect(localStorage.getItem("forge.attribution")).toBeNull();
    expect(document.cookie).not.toContain("__rum_sid");
  });

  it("is not restored by switching analytics off and on again", async () => {
    const { page, runtime } = await arrivedByCampaign();

    page.settings(false);
    page.useTheApp();
    expect(page.sent()).toEqual([]);
    page.settings(true);

    expect(runtime.analyticsTier()).toBe("identified");
    expect(localStorage.getItem("forge.visitor_id")).toBeNull();
  });
});

describe("the user id on crash reports, which analytics does not govern", () => {
  it("stays with analytics off, follows the account and clears on sign-out", async () => {
    const page = await loadPage();
    page.signIn("u_a", false);
    await page.telemetry.initTelemetry();
    expect(page.globals.userId).toBe("u_a");

    page.signOut();
    expect(page.globals.userId).toBe("");
    page.signIn("u_b", false);
    expect(page.globals.userId).toBe("u_b");

    page.settings(true);
    expect(page.globals.userId).toBe("u_b");
    page.settings(false);
    expect(page.globals.userId).toBe("u_b");
  });

  /** An error at page load, held until the SDK runs. */
  function bootError() {
    window.dispatchEvent(new ErrorEvent("error", { error: new Error("boot"), message: "boot" }));
  }

  /** `change` runs as the SDK starts: what the runtime holds is not yet replayed. */
  async function whileTheSdkStarts(change: () => void) {
    const { Rum } = await import("@hyperdx/otel-web");
    vi.mocked(Rum.init).mockImplementation(change);
  }

  it.each<[string, boolean | undefined, string]>([
    ["on", true, "u_a"],
    ["off", false, "u_a"],
    ["not loaded", undefined, "u_a"],
  ])("on an error from before the SDK ran, with analytics %s", async (_setting, analyticsEnabled, held) => {
    const page = await loadPage();
    page.telemetry.setTelemetryUserId({ id: "u_a" });
    if (analyticsEnabled !== undefined) page.settings(analyticsEnabled);

    const starting = page.telemetry.initTelemetry();
    bootError();
    await starting;
    await vi.waitFor(() => expect(page.errorUsers).toEqual([held]));

    // Once it runs, crash reports name the user whatever analytics says.
    page.telemetry.reportErrorToTelemetry(new Error("later"));
    await vi.waitFor(() => expect(page.errorUsers).toEqual([held, "u_a"]));
  });

  it.each<[string, Record<string, unknown>, boolean]>([
    ["Do Not Track", { doNotTrack: "1" }, true],
    ["Do Not Track", { doNotTrack: "1" }, false],
    ["Global Privacy Control", { globalPrivacyControl: true }, true],
    ["Global Privacy Control", { globalPrivacyControl: true }, false],
  ])("is on no error once %s is turned on while the SDK starts (analytics %s)", async (_signal, values, analyticsEnabled) => {
    const page = await loadPage();
    page.signIn("u_a", analyticsEnabled);
    await whileTheSdkStarts(() => setNavigator(values));

    const starting = page.telemetry.initTelemetry();
    bootError();
    await starting;
    await vi.waitFor(() => expect(page.errorUsers).toEqual([""]));
    page.telemetry.reportErrorToTelemetry(new Error("later"));
    await vi.waitFor(() => expect(page.errorUsers).toEqual(["", ""]));

    expect(page.globals.userId ?? "").toBe("");
  });

  it("is on the held errors when the setting loads, on, while the SDK starts", async () => {
    const page = await loadPage();
    page.telemetry.setTelemetryUserId({ id: "u_a" });
    await whileTheSdkStarts(() => page.settings(true));

    const starting = page.telemetry.initTelemetry();
    bootError();
    await starting;

    await vi.waitFor(() => expect(page.errorUsers).toEqual(["u_a"]));
  });

  it.each<[string, string]>([
    ["off", "u_a"],
    ["replace", "u_b"],
    ["sign-out", ""],
    ["DNT", ""],
  ])("follows the account, and no event is sent, after a switch off while the SDK starts (%s)", async (transition, current) => {
    const page = await loadPage();
    const { trackEvent } = await import("../analytics");
    page.signIn("u_a", true);
    trackEvent("page_visited");
    await whileTheSdkStarts(() => {
      if (transition === "DNT") setNavigator({ doNotTrack: "1" });
      page.settings(false);
      if (transition === "replace") page.signIn("u_b", false);
      if (transition === "sign-out") page.signOut();
    });

    const starting = page.telemetry.initTelemetry();
    bootError();
    await starting;

    await vi.waitFor(() => expect(page.errorUsers).toEqual([current]));
    expect(page.sent()).toEqual([]);
    expect(page.globals.userId ?? "").toBe(current);
  });

  // Once the switch has been off, the gate stays shut until the SDK has
  // started, and crash reports name the user all the same.
  it.each<[string, boolean[]]>([
    ["off", [false]],
    ["off and on again", [false, true]],
  ])("is on the held errors with analytics switched %s before the SDK is asked to start", async (_when, changes) => {
    const page = await loadPage();
    page.signIn("u_a", true);
    changes.forEach((enabled) => page.settings(enabled));

    const starting = page.telemetry.initTelemetry();
    bootError();
    await starting;

    await vi.waitFor(() => expect(page.errorUsers).toEqual(["u_a"]));
    expect(page.globals.userId).toBe("u_a");
  });

  it.each<[string, string, "before" | "while"]>([
    ["signed out", "", "before"],
    ["signed out", "", "while"],
    ["replaced by B", "u_b", "before"],
    ["replaced by B", "u_b", "while"],
  ])("is not brought back once A is %s (%s the SDK starts)", async (_change, next, when) => {
    const page = await loadPage();
    const { trackEvent } = await import("../analytics");
    page.signIn("u_a", true);
    trackEvent("page_visited");
    const change = () => {
      page.signOut();
      if (next) page.signIn(next, true);
    };
    if (when === "before") change();
    else await whileTheSdkStarts(change);

    const starting = page.telemetry.initTelemetry();
    bootError();
    await starting;
    await vi.waitFor(() => expect(page.errorUsers).toEqual([next]));
    page.telemetry.reportErrorToTelemetry(new Error("later"));
    await vi.waitFor(() => expect(page.errorUsers).toEqual([next, next]));
    trackEvent("project_opened");

    expect(page.sent().map((event) => event.userId)).not.toContain("u_a");
    expect(page.globals.userId).toBe(next);
  });

  it.each([true, false])("is on no error once Do Not Track is turned on in a running page (analytics %s)", async (analyticsEnabled) => {
    const page = await loadPage();
    page.signIn("u_a", analyticsEnabled);
    await page.telemetry.initTelemetry();
    expect(page.globals.userId).toBe("u_a");

    setNavigator({ doNotTrack: "1" });
    page.telemetry.reportErrorToTelemetry(new Error("later"));

    await vi.waitFor(() => expect(page.errorUsers).toEqual([""]));
  });

  // The runtime yields between naming the user and recording what it held.
  it.each([true, false])("is on no held error once Do Not Track is turned on after the user is named (analytics %s)", async (analyticsEnabled) => {
    const page = await loadPage();
    const { Rum } = await import("@hyperdx/otel-web");
    page.signIn("u_a", analyticsEnabled);
    const stamp = vi.mocked(Rum.setGlobalAttributes).getMockImplementation()!;
    let named = false;
    vi.mocked(Rum.setGlobalAttributes).mockImplementation((next) => {
      stamp(next);
      if ((next as Attributes).userId !== "u_a") return;
      named = true;
      setNavigator({ doNotTrack: "1" });
    });

    const starting = page.telemetry.initTelemetry();
    bootError();
    await starting;

    await vi.waitFor(() => expect(page.errorUsers).toEqual([""]));
    expect(named).toBe(true);
  });

  // Only an error makes the runtime read the signals again by itself.
  it.each([true, false])("is withdrawn once the SDK runs though no error asked (analytics %s)", async (analyticsEnabled) => {
    const page = await loadPage();
    const { Rum } = await import("@hyperdx/otel-web");
    page.signIn("u_a", analyticsEnabled);
    const stamp = vi.mocked(Rum.setGlobalAttributes).getMockImplementation()!;
    vi.mocked(Rum.setGlobalAttributes).mockImplementation((next) => {
      stamp(next);
      if ((next as Attributes).userId === "u_a") setNavigator({ doNotTrack: "1" });
    });

    await page.telemetry.initTelemetry();

    expect(page.globals.userId).toBe("");
  });

  it("is cleared when crash reporting is switched off, before telemetry stops listening", async () => {
    const page = await loadPage();
    page.telemetry.setReloadForTests(() => {});
    page.signIn("u_a", false);
    await page.telemetry.initTelemetry();
    expect(page.globals.userId).toBe("u_a");

    page.settings(false, false);

    expect(page.globals.userId).toBe("");
  });

  it("is on no held error when crash reporting is switched off while the SDK starts", async () => {
    const page = await loadPage();
    page.telemetry.setReloadForTests(() => {});
    page.signIn("u_a", false);
    await whileTheSdkStarts(() => page.settings(false, false));

    const starting = page.telemetry.initTelemetry();
    bootError();
    await starting;

    await vi.waitFor(() => expect(page.errorUsers).toEqual([""]));
  });

  it("is named again once crash reporting is switched back on before telemetry starts", async () => {
    const page = await loadPage();
    page.telemetry.setTelemetryUserId({ id: "u_a" });
    page.settings(false, false);
    page.settings(false, true);

    const starting = page.telemetry.initTelemetry();
    bootError();
    await starting;

    await vi.waitFor(() => expect(page.errorUsers).toEqual(["u_a"]));
  });

  it("stays when the switch is turned off mid-session", async () => {
    const page = await loadPage();
    page.signIn("u_a", true);
    await page.telemetry.initTelemetry();

    page.settings(false);

    expect(page.globals.userId).toBe("u_a");
  });

  it.each([
    ["Do Not Track", { doNotTrack: "1" }],
    ["Global Privacy Control", { globalPrivacyControl: true }],
  ])("is still withheld under %s", async (_signal, values) => {
    setNavigator(values);
    const page = await loadPage();
    page.signIn("u_a", false);
    await page.telemetry.initTelemetry();
    expect(page.globals.userId ?? "").toBe("");

    page.settings(true);
    page.settings(false);

    expect(page.globals.userId ?? "").toBe("");
  });
});
