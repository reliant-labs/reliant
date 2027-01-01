import { afterEach, describe, expect, it, jest } from "@jest/globals";

const LOCAL = "http://127.0.0.1:55321";
const dev = globalThis as typeof globalThis & { __DEV__: boolean };

// The origins are module constants, so each case loads the modules afresh.
function load(isDev: boolean, origin?: string) {
  dev.__DEV__ = isDev;
  if (origin === undefined) delete process.env.EXPO_PUBLIC_RELIANT_TEST_LOOPBACK;
  else process.env.EXPO_PUBLIC_RELIANT_TEST_LOOPBACK = origin;
  let loaded!: {
    cloud: typeof import("../src/lib/auth/cloud");
    readiness: typeof import("../src/lib/auth/readiness");
    person: typeof import("../src/lib/auth/person");
  };
  jest.isolateModules(() => {
    /* eslint-disable @typescript-eslint/no-require-imports -- a fresh copy per case */
    loaded = {
      cloud: require("../src/lib/auth/cloud"),
      readiness: require("../src/lib/auth/readiness"),
      person: require("../src/lib/auth/person"),
      /* eslint-enable @typescript-eslint/no-require-imports */
    };
  });
  return loaded;
}

async function bearerTarget(readiness: typeof import("../src/lib/auth/readiness")) {
  const request = jest.fn<typeof fetch>().mockResolvedValue(new Response("", { status: 503 }));
  await readiness.checkReadiness("secret", request);
  return request.mock.calls[0][0];
}

const wasDev = dev.__DEV__;
const env = { ...process.env };
afterEach(() => {
  dev.__DEV__ = wasDev;
  process.env = { ...env };
});

const PRODUCTION_USER = "https://admin.reliantapi.com/controlplane.v1.UserService/GetCurrentUser";

describe("test-only loopback origin", () => {
  it("replaces every fixed origin in a Debug bundle", async () => {
    const { cloud, readiness } = load(true, LOCAL);
    expect([cloud.CLOUD_API, cloud.CLOUD_ISSUER]).toEqual([LOCAL, LOCAL]);
    expect(await bearerTarget(readiness)).toBe(
      `${LOCAL}/controlplane.v1.UserService/GetCurrentUser`,
    );
  });

  it("is refused by a release bundle", async () => {
    const { cloud, readiness } = load(false, LOCAL);
    expect(cloud.LOOPBACK).toBeUndefined();
    expect(cloud.CLOUD_API).toBe("https://api.reliantapi.com");
    expect(cloud.CLOUD_ISSUER).toBe("https://admin.reliantapi.com");
    expect(await bearerTarget(readiness)).toBe(PRODUCTION_USER);
  });

  it("does not let a release bundle sign in against a plain-HTTP issuer", () => {
    process.env.EXPO_PUBLIC_SUPABASE_URL = LOCAL;
    process.env.EXPO_PUBLIC_SUPABASE_PUBLISHABLE_KEY = "sb_publishable_test";
    expect(load(true, LOCAL).person.personConfig().issuer).toBe(LOCAL);
    expect(() => load(false, LOCAL).person.personConfig()).toThrow("HTTPS");
    // Nor any other HTTP issuer in a Debug bundle.
    process.env.EXPO_PUBLIC_SUPABASE_URL = "http://auth.example.test";
    expect(() => load(true, LOCAL).person.personConfig()).toThrow("HTTPS");
  });

  it("signs a test build in at the loopback origin only, so it never holds a real token", () => {
    process.env.EXPO_PUBLIC_SUPABASE_URL = "https://project.supabase.co";
    process.env.EXPO_PUBLIC_SUPABASE_PUBLISHABLE_KEY = "sb_publishable_test";
    expect(() => load(true, LOCAL).person.personConfig()).toThrow("HTTPS");
    expect(load(false, LOCAL).person.personConfig().issuer).toBe("https://project.supabase.co");
  });

  it.each([
    undefined,
    "",
    "https://evil.example.test",
    "http://evil.example.test:80",
    "http://localhost:55321",
    "http://127.0.0.1",
    "http://127.0.0.1:55321/",
    "http://127.0.0.1:55321@evil.example.test",
    "http://127.0.0.1.evil.example.test:80",
    "http://evil.example.test/?http://127.0.0.1:1",
    "http://127.0.0.1:55321\nhttps://evil.example.test",
  ])("ignores %p, even in a Debug bundle", async (origin) => {
    const { cloud, readiness } = load(true, origin);
    expect(cloud.LOOPBACK).toBeUndefined();
    expect(await bearerTarget(readiness)).toBe(PRODUCTION_USER);
  });
});
