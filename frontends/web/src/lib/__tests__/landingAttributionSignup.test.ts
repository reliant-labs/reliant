import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import {
  HOLD_MS,
  SIGNUP_ATTRIBUTION_KEY,
  dropLandingAttribution,
  dropSignupAttribution,
  handoffQuery,
  holdLandingAttribution,
  readSignupAttribution,
  SIGNUP_HEADER_MAX,
} from "../landingAttribution";

beforeEach(() => localStorage.clear());

describe("signup attribution (the control plane's copy of the handoff)", () => {
  it("keeps the landing visit's referrer host and entry page, shaped", () => {
    expect(handoffQuery("?utm_source=hn&ref=News.YCombinator.com&lp=/products/forge")).toBe(
      "?utm_source=hn&ref=news.ycombinator.com&lp=%2Fproducts%2Fforge",
    );
    expect(handoffQuery("?ref=https://evil.example/x&lp=/a?b=c")).toBe("");
    expect(handoffQuery("?ref=localhost&lp=relative")).toBe("");
  });

  it("is held beside the runtime's copy and outlives it", () => {
    holdLandingAttribution("?rid=v_landing_123456&utm_source=reddit&ref=reddit.com&lp=/", 1_000);
    dropLandingAttribution(); // telemetry started with the runtime's copy, or consent is off
    expect(readSignupAttribution(2_000)).toBe("rid=v_landing_123456&utm_source=reddit&ref=reddit.com&lp=%2F");
    dropSignupAttribution();
    expect(readSignupAttribution(2_000)).toBeUndefined();
  });

  it("expires after HOLD_MS and removes a stale record", () => {
    holdLandingAttribution("?utm_source=hn", 1_000);
    expect(readSignupAttribution(1_000 + HOLD_MS + 1)).toBeUndefined();
    expect(localStorage.getItem(SIGNUP_ATTRIBUTION_KEY)).toBeNull();
  });
});

describe("ad click ids in the handoff", () => {
  const CLICKS = "gclid=Cj0KCQ-abc_1&gbraid=gb1&wbraid=wb1&fbc=fb.1.1765794600000.IwAR2x";

  afterEach(() => vi.unstubAllGlobals());

  it("keeps them only beside ads=1", () => {
    expect(handoffQuery(`?utm_source=google&${CLICKS}`)).toBe("?utm_source=google");
    expect(handoffQuery(`?utm_source=google&${CLICKS}&ads=1`)).toBe(
      "?utm_source=google&ads=1&gclid=Cj0KCQ-abc_1&gbraid=gb1&wbraid=wb1&fbc=fb.1.1765794600000.IwAR2x",
    );
    // A raw fbclid is the landing site's to convert; malformed ids are dropped.
    expect(handoffQuery("?ads=1&fbclid=IwAR2x&gclid=a%20b&fbc=fb.x.1.y")).toBe("?ads=1");
  });

  it("drops them under GPC or Do Not Track", () => {
    vi.stubGlobal("navigator", { ...navigator, globalPrivacyControl: true });
    expect(handoffQuery(`?utm_source=google&${CLICKS}&ads=1`)).toBe("?utm_source=google");
    vi.stubGlobal("navigator", { ...navigator, globalPrivacyControl: false, doNotTrack: "1" });
    expect(handoffQuery(`?${CLICKS}&ads=1`)).toBe("");
  });

  it("reach the signup header, which drops them before the campaign when it is too long", () => {
    holdLandingAttribution(`?utm_source=google&${CLICKS}&ads=1`, 1_000);
    expect(readSignupAttribution(2_000)).toContain("gclid=Cj0KCQ-abc_1");

    const long = "x".repeat(250);
    holdLandingAttribution(
      `?utm_source=google&utm_campaign=${"c".repeat(120)}&ads=1&gclid=${long}&gbraid=${long}&wbraid=${long}&fbc=fb.1.1765794600000.${long}`,
      1_000,
    );
    const header = readSignupAttribution(2_000)!;
    expect(header.length).toBeLessThanOrEqual(SIGNUP_HEADER_MAX);
    expect(header).toContain("utm_source=google");
    expect(header).toContain("ads=1");
    expect(header).not.toContain("gclid");
  });
});
