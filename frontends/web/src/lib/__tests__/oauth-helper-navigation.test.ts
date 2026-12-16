/**
 * Provider sign-in through the localhost helper in Safari.
 *
 * Safari blocks this https page's fetch to http://127.0.0.1 as mixed content,
 * so `reliant auth serve` was unreachable from it: the probe never succeeded
 * and Login stayed disabled. There the sign-in runs as navigations in a tab of
 * its own (lib/oauth-helper-navigation.ts), and its result comes back over a
 * BroadcastChannel from the static relay page.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import {
  OAUTH_HELPER_CHANNEL,
  OAUTH_HELPER_CLOSED_GRACE_MS,
  OAUTH_HELPER_RESULT_TYPE,
  OAUTH_HELPER_RETURN_PATH,
  loopbackFetchBlocked,
  openOAuthHelperWindow,
  startOAuthViaNavigation,
  type OAuthHelperWindow,
} from "../oauth-helper-navigation";

const UA = {
  safariMac:
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.2 Safari/605.1.15",
  safariIPhone:
    "Mozilla/5.0 (iPhone; CPU iPhone OS 18_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.2 Mobile/15E148 Safari/604.1",
  chromeIPhone:
    "Mozilla/5.0 (iPhone; CPU iPhone OS 18_2 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/131.0.6778.73 Mobile/15E148 Safari/604.1",
  chromeMac:
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
  edgeWin:
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0",
  firefoxMac: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:133.0) Gecko/20100101 Firefox/133.0",
  jsdom: "Mozilla/5.0 (linux) AppleWebKit/537.36 (KHTML, like Gecko) jsdom/26.0.0",
};

describe("loopbackFetchBlocked", () => {
  it.each([
    ["Safari on macOS", UA.safariMac, true],
    ["Safari on iPhone", UA.safariIPhone, true],
    // Every iOS browser is WebKit underneath, with WebKit's mixed-content rules.
    ["Chrome on iPhone", UA.chromeIPhone, true],
    ["Chrome on macOS", UA.chromeMac, false],
    ["Edge on Windows", UA.edgeWin, false],
    ["Firefox on macOS", UA.firefoxMac, false],
    ["jsdom", UA.jsdom, false],
  ])("%s on an https page: %s", (_name, ua, want) => {
    expect(loopbackFetchBlocked(ua, "https:")).toBe(want);
  });

  it("an http page (the dev server) can fetch http loopback in every browser", () => {
    expect(loopbackFetchBlocked(UA.safariMac, "http:")).toBe(false);
  });

  it("opens no window where the fetch transport works", () => {
    const open = vi.spyOn(window, "open");
    expect(openOAuthHelperWindow()).toBeNull();
    expect(open).not.toHaveBeenCalled();
    open.mockRestore();
  });
});

describe("startOAuthViaNavigation", () => {
  const HELPER = "http://127.0.0.1:19284";
  // BroadcastChannel reaches every vitest worker, so each test's flow has a
  // state no other suite posts.
  let s1: string;
  let TEMPLATE: string;

  let tab: { closed: boolean; close: () => void; location: { href: string } };
  let helperWindow: OAuthHelperWindow;
  let relay: BroadcastChannel;

  beforeEach(() => {
    s1 = `nav-${crypto.randomUUID()}`;
    TEMPLATE = `https://claude.ai/oauth/authorize?client_id=x&redirect_uri={redirect_uri}&state=${s1}`;
    tab = { closed: false, close: vi.fn(() => { tab.closed = true; }), location: { href: "" } };
    helperWindow = { window: tab as unknown as Window, close: () => tab.close() };
    relay = new BroadcastChannel(OAUTH_HELPER_CHANNEL);
  });
  afterEach(() => {
    relay.close();
    vi.useRealTimers();
  });

  /** What the relay page posts once the callback sent the tab back. */
  const post = (fields: Record<string, string>) =>
    relay.postMessage({ type: OAUTH_HELPER_RESULT_TYPE, ...fields });

  it("sends the tab to the helper with the authorize template and this origin's relay page", () => {
    void startOAuthViaNavigation(HELPER, TEMPLATE, helperWindow).catch(() => {});

    const target = new URL(tab.location.href);
    expect(target.origin + target.pathname).toBe(`${HELPER}/oauth/authorize`);
    expect(target.searchParams.get("authorize_url_template")).toBe(TEMPLATE);
    expect(target.searchParams.get("return_to")).toBe(window.location.origin + OAUTH_HELPER_RETURN_PATH);
  });

  it("resolves with the relayed code for ITS state, ignoring answers for other flows", async () => {
    const result = startOAuthViaNavigation(HELPER, TEMPLATE, helperWindow);
    post({ code: "not-mine", state: "someone-else", redirect_uri: "http://localhost:1/callback" });
    post({ code: "the-code", state: s1, redirect_uri: "http://localhost:54545/callback" });

    await expect(result).resolves.toEqual({
      code: "the-code",
      state: s1,
      redirectUri: "http://localhost:54545/callback",
    });
    expect(tab.close).toHaveBeenCalled();
  });

  it("rejects with the provider's or the helper's own error", async () => {
    const result = startOAuthViaNavigation(HELPER, TEMPLATE, helperWindow);
    post({ state: s1, error: "access_denied", error_description: "The user denied access" });
    await expect(result).rejects.toThrow("The user denied access");
  });

  it("an abort (Cancel, or a second Connect) closes the tab and rejects as an abort", async () => {
    const controller = new AbortController();
    const result = startOAuthViaNavigation(HELPER, TEMPLATE, helperWindow, controller.signal);
    controller.abort();
    await expect(result).rejects.toMatchObject({ name: "AbortError" });
    expect(tab.close).toHaveBeenCalled();
  });

  it("a blocked pop-up says so instead of waiting forever", async () => {
    await expect(
      startOAuthViaNavigation(HELPER, TEMPLATE, { window: null, close: () => {} }),
    ).rejects.toThrow(/blocked the sign-in window/i);
  });

  it("a tab the user closed without an answer fails, after a grace for a late answer", async () => {
    vi.useFakeTimers();
    const result = startOAuthViaNavigation(HELPER, TEMPLATE, helperWindow);
    const settled = vi.fn();
    result.then(settled, settled);

    tab.closed = true;
    await vi.advanceTimersByTimeAsync(500);
    expect(settled).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(OAUTH_HELPER_CLOSED_GRACE_MS);
    await expect(result).rejects.toThrow(/helper is not running/i);
  });
});
