// Copyright (c) 2025 Reliant Labs

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const config = vi.hoisted(() => ({ DEMO_TELEMETRY: "replay" }));
vi.mock("../config_gen", () => ({ loadConfig: () => config }));

import {
  anonymousOnly,
  DEMO_REPLAY_ON_PHONES,
  demoTelemetry,
  demoTelemetryNotice,
  isPhone,
  resetDemoRegionForTests,
  resolveDemoRegion,
  subscribeDemoRegion,
} from "../demoTelemetry";

/** The platform answers /_forge/geo with this body. */
const geo = (body: string, status = 200) => vi.stubGlobal("fetch", vi.fn(async () => new Response(body, { status })));

beforeEach(async () => {
  geo('{"country":"US","subdivision":"CA"}');
  await resolveDemoRegion();
});
afterEach(() => {
  config.DEMO_TELEMETRY = "replay";
  resetDemoRegionForTests();
  vi.unstubAllGlobals();
});

/** A window whose media queries answer as a device with this pointer and width would. */
const device = (pointer: "coarse" | "fine", width: number) => ({
  matchMedia: (query: string) => ({
    matches:
      query === `(pointer: ${pointer})` || (query.startsWith("(max-width: ") && width <= Number(/\d+/.exec(query)![0])),
  }),
});

describe("isPhone", () => {
  it("is a touch screen no wider than 768px", () => {
    expect(isPhone(device("coarse", 390))).toBe(true);
    expect(isPhone(device("coarse", 768))).toBe(true);
  });

  it("is not a tablet, a narrow desktop window, or a browser without media queries", () => {
    expect(isPhone(device("coarse", 1024))).toBe(false);
    expect(isPhone(device("fine", 390))).toBe(false);
    expect(isPhone({})).toBe(false);
    expect(isPhone(undefined)).toBe(false);
  });
});

describe("demoTelemetry on a phone", () => {
  it("records replay on phones by default", () => {
    expect(DEMO_REPLAY_ON_PHONES).toBe(true);
    config.DEMO_TELEMETRY = "replay";
    expect(demoTelemetry(false, true)).toBe("replay");
    expect(demoTelemetry(false, false)).toBe("replay");
  });

  it("the switch turns replay off on a phone only, and back on", () => {
    config.DEMO_TELEMETRY = "replay";
    expect(demoTelemetry(false, true, false)).toBe("analytics");
    expect(demoTelemetry(false, false, false)).toBe("replay");
    expect(demoTelemetry(false, true, true)).toBe("replay");
    expect(demoTelemetry(false, false, true)).toBe("replay");
  });

  it("leaves a lower configured level, and an opted-out browser, as they are", () => {
    for (const replayOnPhones of [true, false]) {
      config.DEMO_TELEMETRY = "analytics";
      expect(demoTelemetry(false, true, replayOnPhones)).toBe("analytics");
      config.DEMO_TELEMETRY = "off";
      expect(demoTelemetry(false, true, replayOnPhones)).toBe("off");
      config.DEMO_TELEMETRY = "replay";
      expect(demoTelemetry(true, true, replayOnPhones)).toBe("off");
      expect(demoTelemetry(true, false, replayOnPhones)).toBe("off");
    }
  });
});

describe("where the demo would have to ask first", () => {
  const visitFrom = async (body: string, status?: number) => {
    resetDemoRegionForTests();
    geo(body, status);
    await resolveDemoRegion();
    return demoTelemetry(false, false);
  };

  it.each(["DE", "FR", "NO", "GB", "CH", "GG", "RE"])("counts a visitor from %s anonymously", async (country) => {
    expect(await visitFrom(JSON.stringify({ country }))).toBe("anonymous");
  });

  it.each(["US", "CA", "IN", "BR"])("records a visitor from %s as configured", async (country) => {
    expect(await visitFrom(JSON.stringify({ country }))).toBe("replay");
  });

  it.each([
    ["an unknown country", '{"country":null,"subdivision":null}', 200],
    ["Tor", '{"country":"T1"}', 200],
    ["the SPA's HTML", "<!doctype html>", 200],
    ["an error", "", 503],
  ])("counts anonymously when the lookup answers %s", async (_name, body, status) => {
    expect(await visitFrom(body, status)).toBe("anonymous");
  });

  it("counts anonymously when the lookup fails, and before it has answered", async () => {
    resetDemoRegionForTests();
    vi.stubGlobal("fetch", vi.fn(async () => Promise.reject(new Error("offline"))));
    expect(demoTelemetry(false, false)).toBe("anonymous");
    await resolveDemoRegion();
    expect(demoTelemetry(false, false)).toBe("anonymous");
  });

  it("stays off for a browser that opted out and when the config says off, and analytics is anonymous too", async () => {
    await visitFrom('{"country":"DE"}');
    expect(demoTelemetry(true, false)).toBe("off");
    config.DEMO_TELEMETRY = "analytics";
    expect(demoTelemetry(false, false)).toBe("anonymous");
    config.DEMO_TELEMETRY = "off";
    expect(demoTelemetry(false, false)).toBe("off");
  });

  it("says no replay is recorded, and tells the notice when the country is known", async () => {
    expect(demoTelemetryNotice("anonymous", false)).not.toContain("replay");
    resetDemoRegionForTests();
    const heard = vi.fn();
    const unsubscribe = subscribeDemoRegion(heard);
    await resolveDemoRegion();
    unsubscribe();
    expect(heard).toHaveBeenCalledTimes(1);
  });

  it("asks the platform once per page load", async () => {
    await resolveDemoRegion();
    await resolveDemoRegion();
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(anonymousOnly(null)).toBe(true);
  });
});
