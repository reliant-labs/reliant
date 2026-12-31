// The contract of track(), setTelemetryUser() and disableTelemetry() with no
// SDK behind them: bounds, redaction, the queue before init, and the no-op
// cases. Their wiring to the SDK is pinned in telemetry.test.ts.
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  disableTelemetry,
  KIND_PROP,
  KIND_STATE,
  isTelemetryDisabled,
  MAX_EVENT_NAME_CHARS,
  MAX_PROP_KEYS,
  MAX_PROP_VALUE_CHARS,
  MAX_QUEUED_EVENTS,
  MAX_USER_ID_CHARS,
  redactSecrets,
  resetTrackState,
  sanitizeProps,
  setTelemetrySink,
  setTelemetryUser,
  track,
  recordProductEvent,
  eraseAnalyticsDeviceState,
  optOutOfAnalytics,
  setAnalyticsMode,
  setTelemetryOrg,
  type TelemetrySink,
} from "./track.js";
import {
  AD_CLICKS_STORAGE_KEY,
  ATTRIBUTION_STORAGE_KEY,
  IDENTIFIED_USER_STORAGE_KEY,
  VISITOR_ID_STORAGE_KEY,
} from "./attribution.js";
import { AUTH_SEEN_STORAGE_KEY } from "./auth-events.js";
import { RUM_SESSION_STORAGE_KEY } from "./session-cookie-fallback.js";

function sink() {
  const track = vi.fn<TelemetrySink["track"]>();
  const setUser = vi.fn<TelemetrySink["setUser"]>();
  const disable = vi.fn<TelemetrySink["disable"]>();
  return { track, setUser, disable };
}

beforeEach(() => {
  resetTrackState();
  vi.stubGlobal("window", {});
});

afterEach(() => {
  resetTrackState();
  vi.unstubAllGlobals();
});

describe("sanitizeProps", () => {
  it("keeps strings, finite numbers and booleans, and drops everything else", () => {
    expect(
      sanitizeProps({
        s: "x",
        n: 3,
        b: false,
        nan: Number.NaN,
        inf: Number.POSITIVE_INFINITY,
        o: { a: 1 },
        a: [1],
        u: undefined,
        nul: null,
        fn: () => 1,
      }),
    ).toEqual({ s: "x", n: 3, b: false });
  });

  it("accepts only [a-z0-9_.]{1,64} keys", () => {
    const longKey = "k".repeat(65);
    expect(
      sanitizeProps({
        ok_key: 1,
        "dotted.key": 2,
        Upper: 3,
        "has space": 4,
        "dash-key": 5,
        "": 6,
        [longKey]: 7,
        [`${"k".repeat(64)}`]: 8,
      }),
    ).toEqual({ ok_key: 1, "dotted.key": 2, ["k".repeat(64)]: 8 });
  });

  it("keeps at most MAX_PROP_KEYS keys, in insertion order", () => {
    const props: Record<string, number> = {};
    for (let i = 0; i < MAX_PROP_KEYS + 10; i++) props[`k${i}`] = i;

    const out = sanitizeProps(props);

    expect(Object.keys(out)).toHaveLength(MAX_PROP_KEYS);
    expect(Object.keys(out)[0]).toBe("k0");
    expect(out).not.toHaveProperty(`k${MAX_PROP_KEYS}`);
  });

  it("does not spend the key budget on dropped entries", () => {
    const props: Record<string, unknown> = {};
    for (let i = 0; i < 30; i++) props[`Bad${i}`] = 1;
    props["good"] = 1;

    expect(sanitizeProps(props)).toEqual({ good: 1 });
  });

  it("truncates string values to MAX_PROP_VALUE_CHARS", () => {
    const out = sanitizeProps({ v: "word ".repeat(MAX_PROP_VALUE_CHARS) });

    expect((out.v as string).length).toBe(MAX_PROP_VALUE_CHARS);
  });

  it("returns {} for a non-object", () => {
    expect(sanitizeProps(undefined)).toEqual({});
    expect(sanitizeProps(null as never)).toEqual({});
    expect(sanitizeProps("str" as never)).toEqual({});
  });
});

describe("redactSecrets", () => {
  const cases: Array<[string, string]> = [
    [
      "postgres://user:hunter2@db:5432/app",
      "postgres://[redacted]@db:5432/app",
    ],
    ["Authorization: Bearer abc.def.ghi", "Authorization: [redacted]"],
    ["password=hunter2&next=/home", "password=[redacted]&next=/home"],
    ["bearer abcDEF123456", "bearer [redacted]"],
    [
      "jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.sig",
      "jwt [redacted]",
    ],
    ["key sk-ant-api03-abcdefghij", "key [redacted]"],
    ["gh ghp_abcdefghij1234", "gh [redacted]"],
    ["blob " + "A".repeat(48), "blob [redacted]"],
  ];

  it.each(cases)("redacts %s", (input, want) => {
    expect(redactSecrets(input)).toBe(want);
  });

  it("leaves ordinary values alone", () => {
    for (const v of [
      "onboarding",
      "3fa85f64-5717-4562-b3fc-2c963f66afa6",
      "/settings/billing",
      "Create project",
    ]) {
      expect(redactSecrets(v)).toBe(v);
    }
  });

  it("is applied to prop values", () => {
    expect(sanitizeProps({ note: "token=abc123" })).toEqual({
      note: "token=[redacted]",
    });
  });
});

describe("track", () => {
  it("forwards a sanitized event to the installed sink", () => {
    const s = sink();
    setTelemetrySink(s);

    track("  onboarding_step ", { step: 2, Bad: 1 });

    expect(s.track).toHaveBeenCalledWith("onboarding_step", { step: 2 });
  });

  it.each([
    ["the person's own activity by default", undefined, false],
    ["the person's own activity when state is false", { state: false }, false],
    ["a state event when marked", { state: true }, true],
  ] as const)("records an event as %s", (_, options, marked) => {
    const s = sink();
    setTelemetrySink(s);
    // A full set of props: the marker is never the one the key cap drops.
    const props = Object.fromEntries(
      Array.from({ length: MAX_PROP_KEYS }, (_, i) => [`k${i}`, i]),
    );

    track("billing_refreshed", props, options);

    const sent = s.track.mock.calls[0]![1];
    expect(sent[KIND_PROP]).toBe(marked ? KIND_STATE : undefined);
    expect(Object.keys(sent)).toHaveLength(MAX_PROP_KEYS + (marked ? 1 : 0));
  });

  it("keeps the marker on an event held until the sink is installed", () => {
    track("sync_completed", {}, { state: true });
    const s = sink();
    setTelemetrySink(s);
    expect(s.track.mock.calls).toEqual([
      ["sync_completed", { [KIND_PROP]: KIND_STATE }, expect.any(Number)],
    ]);
  });

  it("bounds the event name and ignores blank or non-string names", () => {
    const s = sink();
    setTelemetrySink(s);

    track("n".repeat(MAX_EVENT_NAME_CHARS + 40));
    track("   ");
    track(undefined as never);
    track(42 as never);

    expect(s.track).toHaveBeenCalledTimes(1);
    expect(s.track.mock.calls[0]![0]).toHaveLength(MAX_EVENT_NAME_CHARS);
  });

  it("holds calls until a sink is installed, then replays them in order, each with when it was made", () => {
    vi.useFakeTimers({ now: 1_000 });
    try {
      track("one");
      vi.setSystemTime(1_250);
      track("two", { a: 1 });
      vi.setSystemTime(9_000);
    } finally {
      vi.useRealTimers();
    }
    const s = sink();

    setTelemetrySink(s);

    expect(s.track.mock.calls).toEqual([
      ["one", {}, 1_000],
      ["two", { a: 1 }, 1_250],
    ]);
    // Replayed once: a second install has nothing left to replay.
    const again = sink();
    setTelemetrySink(again);
    expect(again.track).not.toHaveBeenCalled();
  });

  it("tells an emitter its event reached the sink, and never one that was dropped", () => {
    const delivered: string[] = [];
    const s = sink();
    setTelemetrySink(s);
    recordProductEvent("now", {}, () => delivered.push("now"));
    expect(delivered).toEqual(["now"]);

    // Held while the SDK loads: told on replay, after the sink has it.
    setTelemetrySink(null);
    recordProductEvent("held", {}, () => {
      expect(s.track).toHaveBeenCalledWith("held", {}, expect.any(Number));
      delivered.push("held");
    });
    expect(delivered).toEqual(["now"]);
    setTelemetrySink(s);
    expect(delivered).toEqual(["now", "held"]);

    // A start that failed drops what was held: never told.
    setTelemetrySink(null);
    recordProductEvent("lost", {}, () => delivered.push("lost"));
    setTelemetrySink(null);
    setTelemetrySink(s);
    // A throwing callback never breaks the app.
    recordProductEvent("throws", {}, () => {
      throw new Error("boom");
    });
    expect(delivered).toEqual(["now", "held"]);
    expect(s.track).toHaveBeenCalledWith("throws", {});
  });

  it("holds at most MAX_QUEUED_EVENTS and drops the rest", () => {
    for (let i = 0; i < MAX_QUEUED_EVENTS + 25; i++) track(`e${i}`);
    const s = sink();

    setTelemetrySink(s);

    expect(s.track).toHaveBeenCalledTimes(MAX_QUEUED_EVENTS);
    expect(s.track.mock.calls[0]![0]).toBe("e0");
    expect(s.track.mock.calls.at(-1)![0]).toBe(`e${MAX_QUEUED_EVENTS - 1}`);
  });

  it("drops what was held when the sink is cleared, so a failed start leaves no queue", () => {
    track("lost");
    setTelemetrySink(null);
    const s = sink();

    setTelemetrySink(s);

    expect(s.track).not.toHaveBeenCalled();
  });

  it("is a no-op on the server", () => {
    vi.unstubAllGlobals(); // vitest runs in node: no window
    const s = sink();
    setTelemetrySink(s);

    track("ssr");
    setTelemetryUser("u");

    expect(s.track).not.toHaveBeenCalled();
    expect(s.setUser).not.toHaveBeenCalled();
  });

  it("never throws when the sink does", () => {
    const s = sink();
    s.track.mockImplementation(() => {
      throw new Error("boom");
    });
    setTelemetrySink(s);

    expect(() => track("x")).not.toThrow();
  });
});

describe("track's org option", () => {
  // The attributes each event reached the sink with, and every global stamp.
  function orgSink() {
    const s = sink();
    return { ...s, setOrg: vi.fn<NonNullable<TelemetrySink["setOrg"]>>() };
  }
  const attributesOf = (s: ReturnType<typeof sink>) =>
    s.track.mock.calls.map((call) => call[1]);

  it("names the org on that event alone, live", () => {
    const s = orgSink();
    setTelemetrySink(s);

    track("invited", { n: 1 }, { org: " org-1 " });
    track("next");

    expect(attributesOf(s)).toStrictEqual([{ n: 1, orgId: "org-1" }, {}]);
    expect(s.setOrg).not.toHaveBeenCalled();
  });

  it("wins over setTelemetryOrg's org without replacing it", () => {
    const s = orgSink();
    setTelemetrySink(s);
    setTelemetryOrg("org-current");

    track("invited", {}, { org: "org-other" });
    track("next");

    // The next event names none: the SDK's global stamp is all it carries.
    expect(attributesOf(s)).toStrictEqual([{ orgId: "org-other" }, {}]);
    expect(s.setOrg.mock.calls).toEqual([["org-current"]]);
  });

  it("is kept by a held event, whatever org is named afterwards", () => {
    setTelemetryOrg("org-a");
    track("first", {}, { org: "org-1" });
    setTelemetryOrg("org-b");
    track("second", {}, { org: "org-2" });
    track("third");
    setTelemetryOrg("org-c");
    const s = orgSink();

    setTelemetrySink(s);

    expect(attributesOf(s)).toStrictEqual([
      { orgId: "org-1" },
      { orgId: "org-2" },
      {},
    ]);
    expect(s.setOrg.mock.calls).toEqual([["org-c"]]);
  });

  it("is never dropped by the prop cap, and a prop cannot set it", () => {
    const s = sink();
    setTelemetrySink(s);
    const props = Object.fromEntries(
      Array.from({ length: MAX_PROP_KEYS }, (_, i) => [`k${i}`, i]),
    );

    track("full", props, { org: "org-1", state: true });
    track("prop_only", { orgId: "org-2" });

    const [full, propOnly] = attributesOf(s);
    expect(full!.orgId).toBe("org-1");
    expect(full![KIND_PROP]).toBe(KIND_STATE);
    expect(Object.keys(full!)).toHaveLength(MAX_PROP_KEYS + 2);
    expect(propOnly).toStrictEqual({});
  });

  it("bounds the id", () => {
    const s = sink();
    setTelemetrySink(s);

    track("e", {}, { org: "o".repeat(MAX_USER_ID_CHARS + 50) });

    expect(attributesOf(s)[0]!.orgId).toBe("o".repeat(MAX_USER_ID_CHARS));
  });

  it.each([
    ["an email", "someone@example.com"],
    ["empty", ""],
    ["blank", "   "],
    ["a number", 7],
    ["an object", { id: "org-1" }],
    ["null", null],
    ["undefined", undefined],
  ])("sends the event without it when it is %s", (_, org) => {
    const s = sink();
    setTelemetrySink(s);

    expect(() => track("e", { n: 1 }, { org: org as string })).not.toThrow();

    expect(attributesOf(s)).toStrictEqual([{ n: 1 }]);
  });

  const withoutIds: [string, () => void][] = [
    ["mode aggregate", () => setAnalyticsMode("aggregate")],
    [
      "Global Privacy Control",
      () => vi.stubGlobal("navigator", { globalPrivacyControl: true }),
    ],
    ["Do Not Track", () => vi.stubGlobal("navigator", { doNotTrack: "1" })],
  ];

  it.each(withoutIds)("is not sent under %s", (_, lower) => {
    lower();
    const s = sink();
    setTelemetrySink(s);

    track("e", {}, { org: "org-1" });

    expect(attributesOf(s)).toStrictEqual([{}]);
  });

  it.each(withoutIds)(
    "is removed from a held event when %s applies by replay",
    (_, lower) => {
      track("e", { n: 1 }, { org: "org-1" });
      lower();
      const s = sink();

      setTelemetrySink(s);

      expect(attributesOf(s)).toStrictEqual([{ n: 1 }]);
    },
  );

  it.each([
    ["mode off", () => setAnalyticsMode("off")],
    ["optOutOfAnalytics()", () => optOutOfAnalytics()],
  ])("sends no event at all under %s, live or held", (_, lower) => {
    track("held", {}, { org: "org-1" });
    lower();
    const s = sink();
    setTelemetrySink(s);

    track("live", {}, { org: "org-1" });

    expect(s.track).not.toHaveBeenCalled();
  });
});

describe("setTelemetryUser", () => {
  it("passes the id through, bounded and trimmed", () => {
    const s = sink();
    setTelemetrySink(s);

    setTelemetryUser(" u-1 ");
    setTelemetryUser("x".repeat(MAX_USER_ID_CHARS + 50));

    expect(s.setUser.mock.calls[0]![0]).toBe("u-1");
    expect(s.setUser.mock.calls[1]![0]).toHaveLength(MAX_USER_ID_CHARS);
  });

  it("clears with an empty id for null, undefined or a non-string", () => {
    const s = sink();
    setTelemetrySink(s);

    setTelemetryUser(null);
    setTelemetryUser(undefined);
    setTelemetryUser(7 as never);

    expect(s.setUser.mock.calls).toEqual([[""], [""], [""]]);
  });

  it("replays each held event under the user it was recorded with, then the last user", () => {
    track("before");
    setTelemetryUser("first");
    track("e");
    setTelemetryUser("second");
    track("f");
    setTelemetryUser(null);
    const s = sink();
    const order: string[] = [];
    s.setUser.mockImplementation((id) => void order.push(`user:${id}`));
    s.track.mockImplementation((name) => void order.push(name));

    setTelemetrySink(s);

    // "e" is first's, not re-attributed to second; "f" is second's; the
    // sign-out that came last is what later events carry.
    expect(order).toEqual([
      "before",
      "user:first",
      "e",
      "user:second",
      "f",
      "user:",
    ]);
  });

  it("stamps the last user once when held events already carry it", () => {
    setTelemetryUser("first");
    setTelemetryUser("second");
    track("e");
    const s = sink();

    setTelemetrySink(s);

    expect(s.setUser.mock.calls).toEqual([["second"]]);
    expect(s.track).toHaveBeenCalledTimes(1);
  });
});

describe("disableTelemetry", () => {
  it("stops the sink, drops held events and silences later calls", () => {
    track("held");
    const s = sink();
    setTelemetrySink(s);
    s.track.mockClear();

    disableTelemetry();
    track("after");
    setTelemetryUser("u");

    expect(isTelemetryDisabled()).toBe(true);
    expect(s.disable).toHaveBeenCalledTimes(1);
    expect(s.track).not.toHaveBeenCalled();
    expect(s.setUser).not.toHaveBeenCalled();
  });

  it("discards events held before a sink arrives, and replays none to a late sink", () => {
    track("held");
    disableTelemetry();
    const s = sink();

    setTelemetrySink(s);
    track("later");

    expect(s.track).not.toHaveBeenCalled();
  });

  it("is safe with no sink and when called twice", () => {
    expect(() => {
      disableTelemetry();
      disableTelemetry();
    }).not.toThrow();
  });

  it("never throws when the sink's disable does", () => {
    const s = sink();
    s.disable.mockImplementation(() => {
      throw new Error("boom");
    });
    setTelemetrySink(s);

    expect(() => disableTelemetry()).not.toThrow();
  });
});

describe("reserved event names", () => {
  it("track() sends an app event with a reserved prefix, and warns once", () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    const s = sink();
    setTelemetrySink(s);
    track("page_scrolled");
    track("auth_custom");
    expect(s.track.mock.calls.map(([name]) => name)).toEqual([
      "page_scrolled",
      "auth_custom",
    ]);
    expect(warn).toHaveBeenCalledTimes(1);
    warn.mockRestore();
  });

  it("the runtime's own emitters record them without a warning", () => {
    const warn = vi.spyOn(console, "warn").mockImplementation(() => {});
    setTelemetrySink(sink());
    recordProductEvent("page_viewed", { route: "/" });
    expect(warn).not.toHaveBeenCalled();
    warn.mockRestore();
  });
});

describe("eraseAnalyticsDeviceState", () => {
  it("erases every key the full tier writes, by each module's own constant", () => {
    const local = new Map<string, string>();
    const session = new Map<string, string>();
    const storage = (m: Map<string, string>) => ({
      getItem: (k: string) => m.get(k) ?? null,
      setItem: (k: string, v: string) => void m.set(k, v),
      removeItem: (k: string) => void m.delete(k),
    });
    vi.stubGlobal("window", {
      localStorage: storage(local),
      sessionStorage: storage(session),
    });
    for (const key of [
      ATTRIBUTION_STORAGE_KEY,
      AD_CLICKS_STORAGE_KEY,
      VISITOR_ID_STORAGE_KEY,
      IDENTIFIED_USER_STORAGE_KEY,
      AUTH_SEEN_STORAGE_KEY,
      RUM_SESSION_STORAGE_KEY,
      "forge.analytics_opt_out",
    ]) {
      local.set(key, "x");
    }
    // REPLAY_SAMPLE_KEY lives in telemetry.ts, which imports the SDK types.
    session.set("forge.replay.sampled", "1");

    eraseAnalyticsDeviceState();

    expect([...local.keys()]).toEqual(["forge.analytics_opt_out"]);
    expect(session.size).toBe(0);
  });
});
