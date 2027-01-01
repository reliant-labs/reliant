// setCrashReportUser over the runtime's real start path: initBrowserTelemetry,
// the held queue, the held errors and the tier. Only the SDK client is faked.
// It stamps what a span would carry: the `userId` in force as it is recorded.
import {
  afterEach,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from "vitest";

const sdk = vi.hoisted(() => ({
  globals: {} as Record<string, string>,
  // Every `userId` the SDK was ever given.
  stamps: [] as string[],
  // The `userId` on each recorded exception, and on each action.
  errors: [] as string[],
  actions: [] as Array<{ name: string; userId: string }>,
}));

vi.mock("./sdk-client.js", () => ({
  loadSdkClient: async () => ({
    init() {},
    recordException() {
      sdk.errors.push(sdk.globals.userId ?? "");
    },
    addAction(name: string, attributes?: Record<string, unknown>) {
      sdk.actions.push({
        name,
        userId: String(attributes?.userId ?? sdk.globals.userId ?? ""),
      });
    },
    setGlobalAttributes(attributes: Record<string, string>) {
      Object.assign(sdk.globals, attributes);
      if ("userId" in attributes) sdk.stamps.push(attributes.userId!);
    },
  }),
}));

async function load() {
  vi.resetModules();
  return {
    t: await import("./telemetry.js"),
    r: await import("./error-reporter.js"),
    k: await import("./track.js"),
  };
}

type Loaded = Awaited<ReturnType<typeof load>>;

const listeners = new Map<string, Array<(e: unknown) => void>>();
const nav: { globalPrivacyControl?: boolean; doNotTrack?: string } = {};
// Runs at each yield to the main thread, where a browser preference can change
// under a startup that is under way.
let onYield = () => {};

const signals: Array<[string, () => void]> = [
  ["Global Privacy Control", () => (nav.globalPrivacyControl = true)],
  ["Do Not Track", () => (nav.doNotTrack = "1")],
];

beforeAll(() => load(), 60_000);

beforeEach(() => {
  sdk.globals = {};
  sdk.stamps = [];
  sdk.errors = [];
  sdk.actions = [];
  listeners.clear();
  delete nav.globalPrivacyControl;
  delete nav.doNotTrack;
  onYield = () => {};
  vi.stubGlobal("navigator", nav);
  vi.stubGlobal("scheduler", {
    yield: async () => onYield(),
  });
  vi.stubGlobal("window", {
    location: { origin: "http://localhost:3000" },
    addEventListener: (type: string, fn: (e: unknown) => void) =>
      listeners.set(type, [...(listeners.get(type) ?? []), fn]),
    removeEventListener: (type: string, fn: (e: unknown) => void) =>
      listeners.set(
        type,
        (listeners.get(type) ?? []).filter((l) => l !== fn),
      ),
  });
});

afterEach(() => {
  vi.unstubAllGlobals();
});

const start = (
  { t }: Loaded,
  analytics: "off" | "identified" | "full" = "off",
) =>
  t.initBrowserTelemetry({
    serviceName: "web",
    endpoint: "/_otel",
    analytics,
  });

/** `count` errors, held until the SDK runs when it does not yet. */
function report({ r }: Loaded, count = 1) {
  for (let i = 0; i < count; i++) {
    r.reportException(new Error(`boom ${i}`));
  }
}

/** Starts with `count` errors held, and waits for them to be recorded. */
async function startHolding(
  runtime: Loaded,
  count: number,
  ...args: [("off" | "identified" | "full")?]
) {
  const started = start(runtime, ...args);
  report(runtime, count);
  await expect(started).resolves.toBe(true);
  expect(sdk.errors).toHaveLength(count);
}

describe("setCrashReportUser", () => {
  it("names the user on held and later errors with analytics off", async () => {
    const runtime = await load();
    runtime.t.setCrashReportUser(" u-1 ");

    await startHolding(runtime, 7);
    report(runtime);

    expect(sdk.errors).toEqual(Array(8).fill("u-1"));
  });

  it("can be called after startup", async () => {
    const runtime = await load();
    await start(runtime);

    runtime.t.setCrashReportUser("u-1");
    report(runtime);

    expect(sdk.errors).toEqual(["u-1"]);
  });

  it("keeps the id when analytics is switched off during startup", async () => {
    const runtime = await load();
    runtime.k.setTelemetryUser("u-analytics");
    runtime.t.setCrashReportUser("u-1");
    const started = start(runtime, "identified");
    report(runtime);

    runtime.k.optOutOfAnalytics();
    await started;

    expect(sdk.errors).toEqual(["u-1"]);
  });

  it.each(signals)(
    "never hands the SDK the id when %s comes on before it runs",
    async (_, signal) => {
      const runtime = await load();
      runtime.t.setCrashReportUser("u-1");
      const started = start(runtime);
      report(runtime, 7);

      signal();
      await started;

      expect(sdk.errors).toEqual(Array(7).fill(""));
      // Not stamped and then cleared: a span between the two would carry it.
      expect(sdk.stamps).not.toContain("u-1");
    },
  );

  it.each(signals)(
    "sends no id on an error after %s comes on in a running page",
    async (_, signal) => {
      const runtime = await load();
      runtime.t.setCrashReportUser("u-1");
      await start(runtime);
      report(runtime);

      signal();
      report(runtime);

      expect(sdk.errors).toEqual(["u-1", ""]);
      expect(sdk.globals.userId).toBe("");
    },
  );

  it("returns to analytics' identity policy on null", async () => {
    const runtime = await load();
    runtime.t.setCrashReportUser("u-1");
    await start(runtime);

    runtime.t.setCrashReportUser(null);
    report(runtime);

    expect(sdk.errors).toEqual([""]);
  });

  it("clears on sign-out before startup", async () => {
    const runtime = await load();
    runtime.t.setCrashReportUser("u-1");
    runtime.t.setCrashReportUser(null);

    await startHolding(runtime, 1);

    expect(sdk.errors).toEqual([""]);
    expect(sdk.stamps).not.toContain("u-1");
  });

  it("takes the last user named before startup", async () => {
    const runtime = await load();
    runtime.t.setCrashReportUser("u-1");
    runtime.k.setTelemetryUser("u-2");
    runtime.t.setCrashReportUser("u-2");

    await startHolding(runtime, 1);

    expect(sdk.errors).toEqual(["u-2"]);
    expect(sdk.stamps).not.toContain("u-1");
  });

  it("is not replaced by the analytics user, held or live", async () => {
    const runtime = await load();
    runtime.t.setCrashReportUser("u-1");
    runtime.k.setTelemetryUser("u-analytics");

    await startHolding(runtime, 1);
    runtime.k.setTelemetryUser(null);
    report(runtime);

    expect(sdk.errors).toEqual(["u-1", "u-1"]);
    expect(sdk.stamps).not.toContain("u-analytics");
  });

  it("gives way to analytics when the tier leaves off, and returns", async () => {
    const runtime = await load();
    runtime.t.setCrashReportUser("u-crash");
    runtime.k.setTelemetryUser("u-analytics");
    await start(runtime, "full");

    runtime.k.grantAnalyticsConsent();
    report(runtime);
    runtime.k.track("on");
    runtime.k.optOutOfAnalytics();
    report(runtime);
    runtime.k.track("off");
    runtime.k.grantAnalyticsConsent();
    report(runtime);

    expect(sdk.errors).toEqual(["u-analytics", "u-crash", "u-analytics"]);
    // No product event and no user_identified ever carries the crash user.
    expect(sdk.actions).toContainEqual({ name: "on", userId: "u-analytics" });
    expect(sdk.actions.map((a) => a.name)).not.toContain("off");
    expect(sdk.actions.filter((a) => a.userId === "u-crash")).toEqual([]);
  });

  it("is not sent in the aggregate tier of a running analytics mode", async () => {
    const runtime = await load();
    runtime.t.setCrashReportUser("u-1");

    await startHolding(runtime, 1, "identified");

    expect(sdk.errors).toEqual([""]);
    expect(sdk.stamps).not.toContain("u-1");
  });

  it("stays off the runtime's count of filtered errors", async () => {
    const runtime = await load();
    runtime.t.setCrashReportUser("u-1");
    await start(runtime);

    runtime.r.reportException(new DOMException("x", "AbortError"));
    for (const fn of listeners.get("pagehide") ?? []) fn({});

    expect(sdk.actions).toEqual([
      { name: "forge.errors_filtered", userId: "" },
    ]);
  });

  it.each([
    ["an email", "someone@example.com"],
    ["blank", "  "],
    ["not a string", 7],
  ])("names nobody when the id is %s", async (_, id) => {
    const runtime = await load();
    runtime.t.setCrashReportUser(id as string);

    await startHolding(runtime, 1);

    expect(sdk.errors).toEqual([""]);
  });

  it("bounds the id", async () => {
    const runtime = await load();
    runtime.t.setCrashReportUser("u".repeat(500));

    await startHolding(runtime, 1);

    expect(sdk.errors).toEqual(["u".repeat(runtime.k.MAX_USER_ID_CHARS)]);
  });

  it("changes nothing when it is never called", async () => {
    const runtime = await load();
    runtime.k.setTelemetryUser("u-analytics");

    await startHolding(runtime, 1);

    expect(sdk.errors).toEqual([""]);
    expect(sdk.stamps).toEqual([""]);
  });

  it("leaves an app's own userId attribute alone when never called", async () => {
    const runtime = await load();
    runtime.t.setTelemetryAttributes({ userId: "u-app" });

    await startHolding(runtime, 1);

    expect(sdk.errors).toEqual(["u-app"]);
  });
});

// The browser raises no event when GPC or DNT comes on, and startup yields
// between batches of held errors, so the signals are read before each batch.
describe("a privacy signal that comes on while held errors are recorded", () => {
  const sources: Array<[string, (runtime: Loaded) => void]> = [
    ["setCrashReportUser", ({ t }) => t.setCrashReportUser("u-1")],
    ["setTelemetryUser", ({ k }) => k.setTelemetryUser("u-1")],
  ];
  const cases = sources.flatMap(([source, name]) =>
    signals.map(([signalName, signal]) => ({
      source,
      name,
      signalName,
      signal,
      mode: source === "setTelemetryUser" ? "identified" : "off",
    })),
  ) as Array<{
    source: string;
    name: (runtime: Loaded) => void;
    signalName: string;
    signal: () => void;
    mode: "off" | "identified";
  }>;

  it.each(cases)(
    "$signalName before the first batch: no $source id on any",
    async ({ name, signal, mode }) => {
      const runtime = await load();
      name(runtime);
      // The yield after the user is stamped and before any error is recorded.
      onYield = () => {
        if (sdk.globals.userId === "u-1" && sdk.errors.length === 0) signal();
      };

      await startHolding(runtime, 12, mode);

      expect(sdk.errors).toEqual(Array(12).fill(""));
    },
  );

  it.each(cases)(
    "$signalName between batches: no $source id on what follows",
    async ({ name, signal, mode }) => {
      const runtime = await load();
      name(runtime);
      onYield = () => {
        if (sdk.errors.length === 5) signal();
      };

      await startHolding(runtime, 12, mode);

      expect(sdk.errors).toEqual([
        ...Array(5).fill("u-1"),
        ...Array(7).fill(""),
      ]);
    },
  );
});
