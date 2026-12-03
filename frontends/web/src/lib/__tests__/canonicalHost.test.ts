import { beforeEach, describe, expect, it, vi } from "vitest";
import { setRuntimeConfig } from "@/test/runtimeConfig";
import { bootCanonicalHost } from "@/lib/canonicalHostBoot";
import {
  CANONICAL_EXEMPT_EXACT,
  CANONICAL_EXEMPT_PREFIXES,
  canonicalHopUrl,
  canonicalRedirectUrl,
  isCanonicalExempt,
  type CanonicalHopInputs,
  type CanonicalRedirectInputs,
} from "@/lib/canonicalHost";

const on = (over: Partial<CanonicalRedirectInputs> = {}): CanonicalRedirectInputs => ({
  canonicalHost: "app.reliantlabs.io",
  forgeHost: "second.example.test",
  hostname: "second.example.test",
  electron: false,
  demoBuild: false,
  pathname: "/projects",
  search: "",
  hash: "",
  ...over,
});

describe("canonicalRedirectUrl", () => {
  it("sends the forge host to the canonical host, path, query and hash byte for byte", () => {
    expect(canonicalRedirectUrl(on())).toBe("https://app.reliantlabs.io/projects");
    expect(canonicalRedirectUrl(on({ pathname: "/", search: "?journey=forge&rid=visitor_12345678&utm_source=x%20y", hash: "" }))).toBe(
      "https://app.reliantlabs.io/?journey=forge&rid=visitor_12345678&utm_source=x%20y",
    );
    expect(canonicalRedirectUrl(on({ pathname: "/o/Acme%20Co/forge/p/shop", search: "?a=1&a=2&b=%2F", hash: "#frag?x" }))).toBe(
      "https://app.reliantlabs.io/o/Acme%20Co/forge/p/shop?a=1&a=2&b=%2F#frag?x",
    );
  });

  it("keeps a claim link's token in the fragment", () => {
    expect(canonicalRedirectUrl(on({ pathname: "/claim", hash: "#rcl_9f3KQeAbCdEfGhIjKlMnOp" }))).toBe(
      "https://app.reliantlabs.io/claim#rcl_9f3KQeAbCdEfGhIjKlMnOp",
    );
  });

  it("accepts the canonical host however it is written, case-insensitively", () => {
    expect(canonicalRedirectUrl(on({ canonicalHost: "https://APP.reliantlabs.io/" }))).toBe("https://app.reliantlabs.io/projects");
    expect(canonicalRedirectUrl(on({ hostname: "SECOND.example.test" }))).toBe("https://app.reliantlabs.io/projects");
  });

  it("is off while CANONICAL_APP_HOST is unset, empty or invalid", () => {
    expect(canonicalRedirectUrl(on({ canonicalHost: undefined }))).toBeNull();
    expect(canonicalRedirectUrl(on({ canonicalHost: "" }))).toBeNull();
    expect(canonicalRedirectUrl(on({ canonicalHost: "   " }))).toBeNull();
    expect(canonicalRedirectUrl(on({ canonicalHost: "http://" }))).toBeNull();
    expect(canonicalRedirectUrl(on({ canonicalHost: "not a host" }))).toBeNull();
  });

  it("leaves every host but the forge host alone", () => {
    for (const hostname of ["app.reliantlabs.io", "localhost", "127.0.0.1", "abc123.workspaces.reliantapi.com", "demo.reliantlabs.io", "second.example.test.evil.test", "app.second.example.test"]) {
      expect(canonicalRedirectUrl(on({ hostname }))).toBeNull();
    }
  });

  it("follows a configured forge host", () => {
    expect(canonicalRedirectUrl(on({ forgeHost: "console.example.test", hostname: "console.example.test" }))).toBe("https://app.reliantlabs.io/projects");
    expect(canonicalRedirectUrl(on({ forgeHost: "console.example.test" }))).toBeNull();
  });

  it("is off in the desktop app and in the demo's build", () => {
    expect(canonicalRedirectUrl(on({ electron: true }))).toBeNull();
    expect(canonicalRedirectUrl(on({ demoBuild: true }))).toBeNull();
  });

  it("is off while the forge host is explicitly disabled", () => {
    expect(canonicalRedirectUrl(on({ forgeHost: "" }))).toBeNull();
    expect(canonicalRedirectUrl(on({ forgeHost: "", hostname: "" }))).toBeNull();
  });

  it("is off when the canonical host IS the forge host (no loop)", () => {
    expect(canonicalRedirectUrl(on({ canonicalHost: "second.example.test" }))).toBeNull();
    expect(canonicalRedirectUrl(on({ canonicalHost: "https://Second.example.test:443/" }))).toBeNull();
  });
});

describe("exempt paths", () => {
  const exempt = [
    "/auth/callback",
    "/auth/confirm",
    "/auth/social/callback",
    "/auth/account/email/confirm",
    "/auth/magic",
    "/auth/reset",
    "/auth/verify",
    "/auth/handoff",
    "/auth/github/callback",
    "/connections/oauth/callback",
    "/oauth/consent",
    "/oauth/cli",
    "/oauth/device",
    "/oauth/anything/else",
  ];

  it.each(exempt)("%s finishes where it started", (pathname) => {
    expect(isCanonicalExempt(pathname)).toBe(true);
    expect(canonicalRedirectUrl(on({ pathname, search: "?code=abc&state=x", hash: "#access_token=t" }))).toBeNull();
  });

  it("treats a trailing slash as the same page", () => {
    expect(isCanonicalExempt("/auth/callback/")).toBe(true);
    expect(isCanonicalExempt("/oauth/")).toBe(true);
  });

  it.each(["/auth/callbackx", "/auth/callback/x", "/oauthx", "/oauth", "/auth/magicx", "/connections/oauth/callbackx", "/connections/oauth", "/auth", "/auth/sign-in", "/auth/proxy", "/x/oauth/cli", "/o/acme/auth/callback"])(
    "%s is a lookalike or a plain page: it is redirected",
    (pathname) => {
      expect(isCanonicalExempt(pathname)).toBe(false);
      expect(canonicalRedirectUrl(on({ pathname }))).toBe(`https://app.reliantlabs.io${pathname}`);
    },
  );

  it("lists only unprefixed absolute paths, once each", () => {
    expect(new Set(CANONICAL_EXEMPT_EXACT).size).toBe(CANONICAL_EXEMPT_EXACT.length);
    for (const path of CANONICAL_EXEMPT_EXACT) expect(path).toMatch(/^\/[a-z/-]+$/);
    for (const prefix of CANONICAL_EXEMPT_PREFIXES) expect(prefix.endsWith("/")).toBe(true);
  });
});

describe("canonicalHopUrl", () => {
  const hop = (over: Partial<CanonicalHopInputs> = {}): CanonicalHopInputs => ({
    canonicalHost: "app.reliantlabs.io",
    forgeHost: "second.example.test",
    hostname: "second.example.test",
    electron: false,
    demoBuild: false,
    pathname: "/auth/callback",
    sharedSession: true,
    target: "/projects?show=apps",
    ...over,
  });

  it("lands a finished sign-in on the canonical host when the session is shared", () => {
    expect(canonicalHopUrl(hop())).toBe("https://app.reliantlabs.io/projects?show=apps");
    for (const pathname of ["/auth/social/callback", "/auth/magic", "/auth/verify", "/auth/reset"]) {
      expect(canonicalHopUrl(hop({ pathname }))).toBe("https://app.reliantlabs.io/projects?show=apps");
    }
  });

  it("stays on the forge host when the session is per-origin: the canonical host would be signed out", () => {
    expect(canonicalHopUrl(hop({ sharedSession: false }))).toBeNull();
  });

  it("never hops from /oauth/*, the connection callback or a token landing that is not a sign-in", () => {
    for (const pathname of ["/oauth/cli", "/oauth/consent", "/oauth/device", "/connections/oauth/callback", "/auth/handoff", "/auth/github/callback", "/auth/account/email/confirm", "/projects"]) {
      expect(canonicalHopUrl(hop({ pathname }))).toBeNull();
    }
  });

  it("is off wherever the shim is off", () => {
    expect(canonicalHopUrl(hop({ canonicalHost: "" }))).toBeNull();
    expect(canonicalHopUrl(hop({ hostname: "app.reliantlabs.io" }))).toBeNull();
    expect(canonicalHopUrl(hop({ electron: true }))).toBeNull();
    expect(canonicalHopUrl(hop({ demoBuild: true }))).toBeNull();
    expect(canonicalHopUrl(hop({ canonicalHost: "second.example.test" }))).toBeNull();
  });

  it("refuses a target that is not a same-origin path", () => {
    expect(canonicalHopUrl(hop({ target: "//evil.test/x" }))).toBeNull();
    expect(canonicalHopUrl(hop({ target: "https://evil.test/" }))).toBeNull();
  });
});

describe("bootCanonicalHost", () => {
  const replace = vi.fn();
  const at = (url: string) => {
    const u = new URL(url);
    return { hostname: u.hostname, pathname: u.pathname, search: u.search, hash: u.hash, replace };
  };

  beforeEach(() => replace.mockReset());

  it("replaces the location with the canonical URL and stops the boot (it throws)", () => {
    setRuntimeConfig({ CANONICAL_APP_HOST: "app.reliantlabs.io", FORGE_APP_HOST: "second.example.test" });
    expect(() => bootCanonicalHost(at("https://second.example.test/claim?x=1#rcl_abcdefghijklmnopqrst"))).toThrow(/canonical/);
    expect(replace).toHaveBeenCalledExactlyOnceWith("https://app.reliantlabs.io/claim?x=1#rcl_abcdefghijklmnopqrst");
  });

  it("does nothing while CANONICAL_APP_HOST is unset (the default), on the app host, or on an exempt path", () => {
    setRuntimeConfig({ FORGE_APP_HOST: "second.example.test" });
    bootCanonicalHost(at("https://second.example.test/claim#rcl_abcdefghijklmnopqrst"));
    setRuntimeConfig({ CANONICAL_APP_HOST: "app.reliantlabs.io", FORGE_APP_HOST: "second.example.test" });
    bootCanonicalHost(at("https://app.reliantlabs.io/claim"));
    bootCanonicalHost(at("https://localhost:5173/claim"));
    bootCanonicalHost(at("https://second.example.test/auth/callback?code=c"));
    bootCanonicalHost(at("https://second.example.test/connections/oauth/callback?code=c&state=s"));
    expect(replace).not.toHaveBeenCalled();
  });

  it("preserves canonical redirects for the default second host", () => {
    setRuntimeConfig({ CANONICAL_APP_HOST: "app.reliantlabs.io" });
    expect(() => bootCanonicalHost(at("https://forge.reliantlabs.io/projects"))).toThrow();
    expect(replace).toHaveBeenCalledWith("https://app.reliantlabs.io/projects");
  });

  it("redirects no host while FORGE_APP_HOST is explicitly disabled", () => {
    setRuntimeConfig({ CANONICAL_APP_HOST: "app.reliantlabs.io", FORGE_APP_HOST: "" });
    bootCanonicalHost(at("https://forge.reliantlabs.io/claim#rcl_abcdefghijklmnopqrst"));
    bootCanonicalHost(at("https://forge.reliantlabs.io/projects"));
    expect(replace).not.toHaveBeenCalled();
  });

  it("follows FORGE_APP_HOST", () => {
    setRuntimeConfig({ CANONICAL_APP_HOST: "app.example.test", FORGE_APP_HOST: "console.example.test" });
    bootCanonicalHost(at("https://second.example.test/projects"));
    expect(replace).not.toHaveBeenCalled();
    expect(() => bootCanonicalHost(at("https://console.example.test/projects"))).toThrow();
    expect(replace).toHaveBeenCalledWith("https://app.example.test/projects");
  });
});
