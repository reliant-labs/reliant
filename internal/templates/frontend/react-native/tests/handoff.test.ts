// Scaffolded by forge. Yours to own — forge will not overwrite this file.
// The handoff protocol against a fake broker: no device, no native module.
import { describe, expect, it, jest } from "@jest/globals";

import {
  fetchSessionIdentity,
  HandoffError,
  parseCallback,
  signInWithHandoff,
  signOutOfBroker,
  type HandoffDeps,
} from "../src/lib/auth/handoff";

const API = "http://192.168.1.20:8080";
const REDIRECT = "com.demo.mobile:/auth/handoff/callback";
const VERIFIER = "v".repeat(43);
// The handoff client treats the challenge as an opaque string the broker
// checks; the real S256 derivation is src/lib/auth/pkce.ts over expo-crypto.
const CHALLENGE = "c".repeat(43);
const SESSION = "fs_" + "a".repeat(43);

type Handler = (
  url: string,
  init: RequestInit | undefined,
) => { status?: number; body?: unknown } | Promise<never>;

function fakeFetch(routes: Record<string, Handler>) {
  const calls: { url: string; init?: RequestInit }[] = [];
  const impl = jest.fn(async (input: string | URL | Request, init?: RequestInit) => {
    const url = String(input);
    calls.push({ url, init });
    const route = routes[new URL(url).pathname];
    if (!route) return new Response("{}", { status: 404 });
    const out = await route(url, init);
    return new Response(JSON.stringify(out.body ?? {}), { status: out.status ?? 200 });
  });
  return { impl: impl as unknown as typeof globalThis.fetch, calls };
}

function deps(over: Partial<HandoffDeps> & { fetch: typeof globalThis.fetch }): HandoffDeps {
  return {
    apiUrl: API,
    redirectUri: REDIRECT,
    openAuthSession: async () => ({ type: "cancel" }),
    newPkce: async () => ({ verifier: VERIFIER, challenge: CHALLENGE }),
    newState: async () => "state-1",
    ...over,
  };
}

const startOK: Handler = () => ({ body: { authorize_url: `${API}/auth/handoff?req=fhr_x` } });

describe("signInWithHandoff", () => {
  it("starts with an S256 challenge, opens the browser, checks state and redeems the code", async () => {
    let redeemBody: Record<string, string> = {};
    const net = fakeFetch({
      "/auth/handoff/start": startOK,
      "/auth/handoff/redeem": (_u, init) => {
        redeemBody = JSON.parse(String(init?.body));
        return {
          body: {
            kind: "native",
            session: SESSION,
            token_type: "Bearer",
            expires_at: "2027-01-01T00:00:00Z",
          },
        };
      },
    });
    const opened: string[] = [];
    const out = await signInWithHandoff(
      deps({
        fetch: net.impl,
        openAuthSession: async (url, redirect) => {
          opened.push(url, redirect);
          return { type: "success", url: `${REDIRECT}?code=fhc_code&state=state-1` };
        },
      }),
    );

    expect(out).toEqual({ session: SESSION, expiresAt: "2027-01-01T00:00:00Z" });
    expect(opened).toEqual([`${API}/auth/handoff?req=fhr_x`, REDIRECT]);
    expect(JSON.parse(String(net.calls[0].init?.body))).toEqual({
      code_challenge: CHALLENGE,
      code_challenge_method: "S256",
      redirect_uri: REDIRECT,
      state: "state-1",
    });
    // The verifier goes to the server only at redeem.
    expect(String(net.calls[0].init?.body)).not.toContain(VERIFIER);
    expect(redeemBody).toEqual({
      code: "fhc_code",
      code_verifier: VERIFIER,
      redirect_uri: REDIRECT,
    });
  });

  it("treats a closed browser as a cancel, and redeems nothing", async () => {
    const net = fakeFetch({ "/auth/handoff/start": startOK });
    for (const type of ["cancel", "dismiss"]) {
      await expect(
        signInWithHandoff(deps({ fetch: net.impl, openAuthSession: async () => ({ type }) })),
      ).rejects.toMatchObject({ code: "cancelled" });
    }
    expect(net.calls.every((c) => c.url.endsWith("/auth/handoff/start"))).toBe(true);
  });

  it("refuses a callback whose state is not this sign-in's, before redeeming", async () => {
    const net = fakeFetch({ "/auth/handoff/start": startOK });
    await expect(
      signInWithHandoff(
        deps({
          fetch: net.impl,
          openAuthSession: async () => ({ type: "success", url: `${REDIRECT}?code=c&state=other` }),
        }),
      ),
    ).rejects.toMatchObject({ code: "state_mismatch" });
    expect(net.calls.some((c) => c.url.endsWith("/redeem"))).toBe(false);
  });

  it("refuses a return to some other address, and a browser-reported error", async () => {
    const net = fakeFetch({ "/auth/handoff/start": startOK });
    await expect(
      signInWithHandoff(
        deps({
          fetch: net.impl,
          openAuthSession: async () => ({
            type: "success",
            url: "com.evil.app:/auth/handoff/callback?code=c&state=state-1",
          }),
        }),
      ),
    ).rejects.toMatchObject({ code: "state_mismatch" });
    await expect(
      signInWithHandoff(
        deps({
          fetch: net.impl,
          openAuthSession: async () => ({
            type: "success",
            url: `${REDIRECT}?error=access_denied&state=state-1`,
          }),
        }),
      ),
    ).rejects.toMatchObject({ code: "denied" });
  });

  it("explains a start the broker refuses (the redirect is not allowlisted)", async () => {
    const net = fakeFetch({
      "/auth/handoff/start": () => ({ status: 400, body: { code: "handoff_invalid" } }),
    });
    const err = await signInWithHandoff(deps({ fetch: net.impl })).catch((e) => e);
    expect(err).toBeInstanceOf(HandoffError);
    expect(err.code).toBe("invalid");
    expect(err.message).toContain("forge.ClientApp");
  });

  it("never accepts a cookie-style answer as a session", async () => {
    const net = fakeFetch({
      "/auth/handoff/start": startOK,
      "/auth/handoff/redeem": () => ({ body: { authenticated: true, kind: "web" } }),
    });
    await expect(
      signInWithHandoff(
        deps({
          fetch: net.impl,
          openAuthSession: async () => ({
            type: "success",
            url: `${REDIRECT}?code=c&state=state-1`,
          }),
        }),
      ),
    ).rejects.toMatchObject({ code: "invalid" });
  });

  it("maps reauth_required and an unreachable broker", async () => {
    const reauth = fakeFetch({
      "/auth/handoff/start": startOK,
      "/auth/handoff/redeem": () => ({ status: 401, body: { code: "reauth_required" } }),
    });
    await expect(
      signInWithHandoff(
        deps({
          fetch: reauth.impl,
          openAuthSession: async () => ({
            type: "success",
            url: `${REDIRECT}?code=c&state=state-1`,
          }),
        }),
      ),
    ).rejects.toMatchObject({ code: "reauth_required" });
    const down = (async () => {
      throw new TypeError("network request failed");
    }) as unknown as typeof globalThis.fetch;
    await expect(signInWithHandoff(deps({ fetch: down }))).rejects.toMatchObject({
      code: "unavailable",
    });
  });
});

describe("parseCallback", () => {
  it("reads code and state, decoding them", () => {
    expect(parseCallback(`${REDIRECT}?code=a%2Bb&state=s%20t`, REDIRECT)).toEqual({
      code: "a+b",
      state: "s t",
    });
  });
  it("drops a fragment and requires the exact redirect", () => {
    expect(parseCallback(`${REDIRECT}?code=c&state=s#frag`, REDIRECT)).toEqual({
      code: "c",
      state: "s",
    });
    expect(() => parseCallback(`${REDIRECT}/x?code=c&state=s`, REDIRECT)).toThrow(HandoffError);
  });
});

describe("signOutOfBroker and fetchSessionIdentity", () => {
  it("signs out with the bearer session, and reports whether the server was reached", async () => {
    const net = fakeFetch({ "/auth/logout": () => ({ body: { authenticated: false } }) });
    expect(await signOutOfBroker(API, SESSION, net.impl)).toBe(true);
    expect((net.calls[0].init?.headers as Record<string, string>).Authorization).toBe(
      `Bearer ${SESSION}`,
    );
    const down = (async () => {
      throw new TypeError("offline");
    }) as unknown as typeof globalThis.fetch;
    expect(await signOutOfBroker(API, SESSION, down)).toBe(false);
  });

  it("tells a session the server ended (null) from one it could not ask about (undefined)", async () => {
    const ok = fakeFetch({
      "/auth/session": () => ({ body: { authenticated: true, email: "a@b.c", subject: "u1" } }),
    });
    expect(await fetchSessionIdentity(API, SESSION, ok.impl)).toMatchObject({ email: "a@b.c" });
    const out = fakeFetch({ "/auth/session": () => ({ body: { authenticated: false } }) });
    expect(await fetchSessionIdentity(API, SESSION, out.impl)).toBeNull();
    const gone = fakeFetch({ "/auth/session": () => ({ status: 401, body: {} }) });
    expect(await fetchSessionIdentity(API, SESSION, gone.impl)).toBeNull();
    const broken = fakeFetch({ "/auth/session": () => ({ status: 503, body: {} }) });
    expect(await fetchSessionIdentity(API, SESSION, broken.impl)).toBeUndefined();
    const down = (async () => {
      throw new TypeError("offline");
    }) as unknown as typeof globalThis.fetch;
    expect(await fetchSessionIdentity(API, SESSION, down)).toBeUndefined();
  });
});
