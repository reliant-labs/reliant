// Scaffolded by forge. Yours to own — forge will not overwrite this file.
// The redirect choice, the route guard, the per-origin secure storage and the
// session epoch, with expo-secure-store replaced by an in-memory mockKeychain.
import { beforeEach, describe, expect, it, jest } from "@jest/globals";

import { guardDecision } from "../src/lib/auth/guard";
import { chooseRedirect } from "../src/lib/auth/redirect";
import {
  getIdentityEpoch,
  getSessionToken,
  onSessionTokenChange,
  setSessionToken,
} from "../src/lib/auth/session-token";

const mockKeychain = new Map<string, string>();
let mockKeychainLocked = false;
jest.mock("expo-secure-store", () => ({
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 6,
  getItemAsync: async (k: string) => {
    if (mockKeychainLocked) throw new Error("Keychain unavailable");
    return mockKeychain.get(k) ?? null;
  },
  setItemAsync: async (k: string, v: string) => void mockKeychain.set(k, v),
  deleteItemAsync: async (k: string) => void mockKeychain.delete(k),
}));

/* eslint-disable @typescript-eslint/no-require-imports -- after jest.mock */
const store =
  require("../src/lib/auth/session-store") as typeof import("../src/lib/auth/session-store");
/* eslint-enable @typescript-eslint/no-require-imports */

const SESSION = "fs_" + "b".repeat(43);

describe("chooseRedirect", () => {
  const base = { scheme: "com.demo.mobile", os: "ios", osVersion: "18.0" };
  it("uses the app's scheme unless a universal link can be delivered", () => {
    expect(chooseRedirect(base)).toBe("com.demo.mobile:/auth/handoff/callback");
    const link = "https://links.demo.dev/auth/handoff/callback";
    expect(chooseRedirect({ ...base, universalLink: link })).toBe(link);
    expect(chooseRedirect({ ...base, universalLink: link, osVersion: "17.4" })).toBe(link);
    expect(chooseRedirect({ ...base, universalLink: link, osVersion: "17.3" })).toBe(
      "com.demo.mobile:/auth/handoff/callback",
    );
    expect(chooseRedirect({ ...base, universalLink: link, os: "android", osVersion: 34 })).toBe(
      link,
    );
    expect(chooseRedirect({ ...base, universalLink: link, os: "web" })).toBe(
      "com.demo.mobile:/auth/handoff/callback",
    );
  });
  it("lets forge env up's explicit redirect win, and needs a scheme otherwise", () => {
    expect(
      chooseRedirect({
        ...base,
        explicit: "http://127.0.0.1:9/cb",
        universalLink: "https://x.dev/cb",
        os: "android",
      }),
    ).toBe("http://127.0.0.1:9/cb");
    expect(() => chooseRedirect({ ...base, scheme: undefined })).toThrow(/expo\.scheme/);
  });
});

describe("guardDecision", () => {
  it("waits while loading, then sends each person to the side they belong on", () => {
    expect(guardDecision([], { isLoading: true, isAuthenticated: false })).toBe("stay");
    expect(guardDecision([], { isLoading: false, isAuthenticated: false })).toBe("to-sign-in");
    expect(guardDecision(["index"], { isLoading: false, isAuthenticated: false })).toBe(
      "to-sign-in",
    );
    expect(guardDecision(["sign-in"], { isLoading: false, isAuthenticated: false })).toBe("stay");
    expect(guardDecision(["sign-in"], { isLoading: false, isAuthenticated: true })).toBe("to-home");
    expect(guardDecision(["index"], { isLoading: false, isAuthenticated: true })).toBe("stay");
  });
});

describe("session storage", () => {
  beforeEach(() => {
    mockKeychain.clear();
    mockKeychainLocked = false;
  });

  it("distinguishes a locked Keychain from a missing first-party login", async () => {
    const api = "https://api.test";
    const issuer = "https://issuer.test";
    const person = { accessToken: "old-access", refreshToken: "refresh", expiresAt: 1 };
    expect(await store.loadPersonSession(api, issuer)).toBeNull();
    await store.savePersonSession(api, issuer, person);
    mockKeychainLocked = true;
    expect(await store.loadPersonSession(api, issuer)).toBeUndefined();
    mockKeychainLocked = false;
    expect(await store.loadPersonSession(api, issuer)).toEqual(person);
  });

  it("keeps one session per API origin", async () => {
    await store.saveSession("http://a.test:8080", { session: SESSION, expiresAt: "" });
    expect(await store.loadSession("http://a.test:8080")).toEqual({
      session: SESSION,
      expiresAt: "",
    });
    expect(await store.loadSession("http://b.test:8080")).toBeNull();
    expect(store.sessionKey("http://a.test:8080/")).toBe(store.sessionKey("http://a.test:8080"));
    expect(store.sessionKey("http://a.test:8080")).toMatch(/^[A-Za-z0-9._-]+$/);
  });

  it("isolates the cloud bearer from Forge and from other issuer/API pairs, and drops expired records", async () => {
    const api = "https://api.test";
    const issuer = "https://issuer.test";
    const cloud = {
      session: `rlat_${"a".repeat(32)}`,
      expiresAt: "2099-01-01T00:00:00Z",
      orgId: "org-a",
    };
    await store.saveSession(api, { session: SESSION, expiresAt: "" });
    await store.saveCloudSession(api, issuer, cloud);
    expect(await store.loadCloudSession(api, issuer)).toEqual(cloud);
    expect(await store.loadCloudSession(api, "https://other-issuer.test")).toBeNull();
    expect(await store.loadCloudSession("https://other-api.test", issuer)).toBeNull();
    await store.saveCloudSession(api, issuer, { ...cloud, expiresAt: "2020-01-01T00:00:00Z" });
    expect(await store.loadCloudSession(api, issuer)).toBeNull();
    expect(mockKeychain.size).toBe(1);
    expect((await store.loadSession(api))?.session).toBe(SESSION);
  });

  it("never aliases ports, paths or escaped punctuation", async () => {
    const urls = [
      "https://api.test:8443",
      "https://api.test/8443",
      "https://api.test_8443",
      "https://api.test/%8443",
    ];
    expect(new Set(urls.map(store.sessionKey)).size).toBe(urls.length);
    for (const url of urls) {
      mockKeychain.clear();
      await store.saveSession(url, { session: SESSION, expiresAt: "" });
      for (const other of urls.filter((candidate) => candidate !== url)) {
        expect(await store.loadSession(other)).toBeNull();
        await store.clearSession(other);
      }
      expect((await store.loadSession(url))?.session).toBe(SESSION);
    }
    mockKeychain.clear();
    mockKeychain.set(
      "forge.session.https___api.test_8443",
      JSON.stringify({ session: SESSION, expiresAt: "" }),
    );
    expect(await store.loadSession(urls[0])).toBeNull();
    expect(await store.loadSession(urls[1])).toBeNull();
  });

  it("drops a session that is expired, malformed or not an fs_ session", async () => {
    const key = store.sessionKey("http://a.test");
    for (const raw of [
      JSON.stringify({ session: SESSION, expiresAt: "2020-01-01T00:00:00Z" }),
      JSON.stringify({ session: "eyJhbGciOi.jwt.token", expiresAt: "" }),
      "not json",
    ]) {
      mockKeychain.set(key, raw);
      expect(await store.loadSession("http://a.test", new Date("2026-06-01T00:00:00Z"))).toBeNull();
      expect(mockKeychain.has(key)).toBe(false);
    }
  });

  it("clears a session", async () => {
    await store.saveSession("http://a.test", { session: SESSION, expiresAt: "" });
    await store.clearSession("http://a.test");
    expect(await store.loadSession("http://a.test")).toBeNull();
  });
});

describe("session token and identity epoch", () => {
  it("bumps the epoch on every change, and notifies", () => {
    setSessionToken(null);
    const start = getIdentityEpoch();
    const seen = jest.fn();
    const off = onSessionTokenChange(seen);
    setSessionToken(SESSION);
    setSessionToken(SESSION); // unchanged: no new account
    expect(getSessionToken()).toBe(SESSION);
    expect(getIdentityEpoch()).toBe(start + 1);
    setSessionToken(null);
    expect(getIdentityEpoch()).toBe(start + 2);
    expect(seen).toHaveBeenCalledTimes(2);
    off();
  });
});
