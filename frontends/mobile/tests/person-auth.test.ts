import { describe, expect, it, jest } from "@jest/globals";
import {
  PERSON_REDIRECT,
  personIdentity,
  refreshPerson,
  signInPerson,
} from "../src/lib/auth/person";
import { MOBILE_REDIRECT } from "../src/lib/auth/cloud";

type TestFetch = (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>;

const config = { issuer: "https://auth.example.test", key: "sb_publishable_test" };
const session = {
  accessToken: "person-jwt",
  refreshToken: "refresh-secret",
  expiresAt: Date.now() + 3600000,
};
const response = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

describe("first-party person session", () => {
  it("opens a PKCE authorization and exchanges only the callback code", async () => {
    const fetch = jest
      .fn<TestFetch>()
      .mockResolvedValue(
        response({ access_token: "person-jwt", refresh_token: "refresh-secret", expires_in: 3600 }),
      );
    const openAuthSession = jest.fn(async (_url: string, _redirect: string) => ({
      type: "success",
      url: `${PERSON_REDIRECT}?code=auth-code`,
    }));
    const result = await signInPerson(config, {
      fetch,
      openAuthSession,
      newPkce: async () => ({ verifier: "verifier", challenge: "challenge" }),
    });
    expect(openAuthSession.mock.calls[0][0]).toContain("code_challenge=challenge");
    expect(PERSON_REDIRECT).toBe("com.reliant.mobile://auth/oauth/callback");
    expect(new URL(openAuthSession.mock.calls[0][0]).searchParams.get("redirect_to")).toBe(
      PERSON_REDIRECT,
    );
    expect(openAuthSession.mock.calls[0][1]).toBe(PERSON_REDIRECT);
    expect(JSON.parse(fetch.mock.calls[0][1]?.body as string)).toEqual({
      auth_code: "auth-code",
      code_verifier: "verifier",
    });
    expect(result.refreshToken).toBe("refresh-secret");
  });
  it.each(["#", "#sb="])("accepts an inert callback suffix %s", async (suffix) => {
    const fetch = jest
      .fn<TestFetch>()
      .mockResolvedValue(
        response({ access_token: "person-jwt", refresh_token: "refresh-secret", expires_in: 3600 }),
      );
    const openAuthSession = jest.fn(async (_url: string, _redirect: string) => ({
      type: "success",
      url: `${PERSON_REDIRECT}?code=one-time-code${suffix}`,
    }));
    await signInPerson(
      config,
      { fetch, openAuthSession, newPkce: async () => ({ verifier: "v", challenge: "c" }) },
      { kind: "oauth", provider: "github" },
    );
    expect(new URL(openAuthSession.mock.calls[0][0]).searchParams.get("provider")).toBe("github");
    expect(JSON.parse(fetch.mock.calls[0][1]?.body as string).auth_code).toBe("one-time-code");
  });
  it("signs in with email and password directly without an OAuth callback", async () => {
    const fetch = jest
      .fn<TestFetch>()
      .mockResolvedValue(
        response({ access_token: "person-jwt", refresh_token: "refresh-secret", expires_in: 3600 }),
      );
    const openAuthSession = jest.fn<() => Promise<{ type: string }>>();
    await signInPerson(
      config,
      { fetch, openAuthSession, newPkce: async () => ({ verifier: "v", challenge: "c" }) },
      { kind: "password", email: " a@example.test ", password: "test password" },
    );
    expect(openAuthSession).not.toHaveBeenCalled();
    expect(fetch.mock.calls[0][0]).toBe(
      "https://auth.example.test/auth/v1/token?grant_type=password",
    );
    expect(JSON.parse(fetch.mock.calls[0][1]?.body as string)).toEqual({
      email: "a@example.test",
      password: "test password",
    });
  });
  it("exchanges the native Apple token and raw nonce without a browser", async () => {
    const fetch = jest
      .fn<TestFetch>()
      .mockResolvedValue(
        response({ access_token: "person-jwt", refresh_token: "refresh-secret", expires_in: 3600 }),
      );
    const openAuthSession = jest.fn<() => Promise<{ type: string }>>();
    const result = await signInPerson(
      config,
      {
        fetch,
        openAuthSession,
        newPkce: async () => ({ verifier: "v", challenge: "c" }),
        appleCredential: async () => ({ identityToken: "apple-jwt", nonce: "raw-nonce" }),
      },
      { kind: "apple" },
    );
    expect(openAuthSession).not.toHaveBeenCalled();
    expect(fetch.mock.calls[0][0]).toBe(
      "https://auth.example.test/auth/v1/token?grant_type=id_token",
    );
    expect(JSON.parse(fetch.mock.calls[0][1]?.body as string)).toEqual({
      provider: "apple",
      id_token: "apple-jwt",
      nonce: "raw-nonce",
    });
    expect(result.accessToken).toBe("person-jwt");
  });
  it("reports a refused Apple token and a platform without the sheet", async () => {
    const fetch = jest.fn<TestFetch>().mockResolvedValue(response({}, 400));
    const deps = {
      fetch,
      openAuthSession: async () => ({ type: "cancel" }),
      newPkce: async () => ({ verifier: "v", challenge: "c" }),
    };
    await expect(signInPerson(config, deps, { kind: "apple" })).rejects.toMatchObject({
      code: "unavailable",
    });
    expect(fetch).not.toHaveBeenCalled();
    await expect(
      signInPerson(
        config,
        { ...deps, appleCredential: async () => ({ identityToken: "t", nonce: "n" }) },
        { kind: "apple" },
      ),
    ).rejects.toMatchObject({ code: "invalid" });
  });
  it.each([
    `${PERSON_REDIRECT}?code=a&access_token=secret`,
    `${PERSON_REDIRECT}?code=a&code=b`,
    `${PERSON_REDIRECT}?code=a#access_token=secret`,
    `${PERSON_REDIRECT}-evil?code=a`,
    `${MOBILE_REDIRECT}?code=a`,
  ])("rejects unsafe callback %s", async (url) => {
    const fetch = jest.fn<TestFetch>();
    await expect(
      signInPerson(config, {
        fetch,
        openAuthSession: async () => ({ type: "success", url }),
        newPkce: async () => ({ verifier: "v", challenge: "c" }),
      }),
    ).rejects.toThrow();
    expect(fetch).not.toHaveBeenCalled();
  });
  it("distinguishes refresh rejection from an outage", async () => {
    expect(
      await refreshPerson(
        config,
        session,
        jest.fn<TestFetch>().mockResolvedValue(response({}, 400)),
      ),
    ).toBeNull();
    expect(
      await refreshPerson(
        config,
        session,
        jest.fn<TestFetch>().mockRejectedValue(new Error("offline")),
      ),
    ).toBeUndefined();
    expect(
      (
        await refreshPerson(
          config,
          session,
          jest
            .fn<TestFetch>()
            .mockResolvedValue(
              response({ access_token: "new", refresh_token: "rotated", expires_in: 3600 }),
            ),
        )
      )?.refreshToken,
    ).toBe("rotated");
  });
  it("times out a stalled refresh body after headers and permits a retry", async () => {
    jest.useFakeTimers();
    try {
      const reading = Promise.withResolvers<void>();
      const json = jest.fn(() => {
        reading.resolve();
        return new Promise<unknown>(() => {});
      });
      const fetch = jest
        .fn<TestFetch>()
        .mockResolvedValueOnce({
          ok: true,
          status: 200,
          redirected: false,
          json,
        } as unknown as Response)
        .mockResolvedValueOnce(
          response({ access_token: "new", refresh_token: "rotated", expires_in: 3600 }),
        );
      const pending = refreshPerson(config, session, fetch);
      await reading.promise;
      await jest.advanceTimersByTimeAsync(10_000);
      expect(await pending).toBeUndefined();
      expect(fetch.mock.calls[0][1]?.signal?.aborted).toBe(true);
      expect((await refreshPerson(config, session, fetch))?.refreshToken).toBe("rotated");
    } finally {
      jest.useRealTimers();
    }
  });
  it("times out a stalled sign-in body and allows another sign-in", async () => {
    jest.useFakeTimers();
    try {
      const reading = Promise.withResolvers<void>();
      const json = jest.fn(() => {
        reading.resolve();
        return new Promise<unknown>(() => {});
      });
      const fetch = jest
        .fn<TestFetch>()
        .mockResolvedValueOnce({
          ok: true,
          status: 200,
          redirected: false,
          json,
        } as unknown as Response)
        .mockResolvedValueOnce(
          response({ access_token: "new", refresh_token: "rotated", expires_in: 3600 }),
        );
      const deps = {
        fetch,
        openAuthSession: async () => ({ type: "cancel" }),
        newPkce: async () => ({ verifier: "v", challenge: "c" }),
      };
      const method = { kind: "password" as const, email: "a@example.test", password: "password" };
      const pending = signInPerson(config, deps, method);
      const rejected = expect(pending).rejects.toThrow("Request timed out");
      await reading.promise;
      await jest.advanceTimersByTimeAsync(10_000);
      await rejected;
      expect(fetch.mock.calls[0][1]?.signal?.aborted).toBe(true);
      expect((await signInPerson(config, deps, method)).refreshToken).toBe("rotated");
    } finally {
      jest.useRealTimers();
    }
  });
  it("requires a verified nonempty subject", async () => {
    expect(
      await personIdentity(
        config,
        session,
        jest.fn<TestFetch>().mockResolvedValue(response({ id: "" })),
      ),
    ).toBeUndefined();
    expect(
      await personIdentity(
        config,
        session,
        jest.fn<TestFetch>().mockResolvedValue(response({ id: "person" })),
      ),
    ).toEqual({ authenticated: true, subject: "person", email: undefined });
  });
});
