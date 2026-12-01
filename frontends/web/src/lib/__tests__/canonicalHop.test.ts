// @vitest-environment-options {"url":"https://forge.reliantlabs.io/auth/callback"}
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Session } from "@supabase/supabase-js";
import { setRuntimeConfig } from "@/test/runtimeConfig";

vi.unmock("@/lib/supabase");
const cookie = vi.hoisted(() => ({ writable: true, migration: "none", value: null as string | null, complete: true }));
vi.mock("@/lib/auth/sharedSession", async (original) => ({
  ...await original<typeof import("@/lib/auth/sharedSession")>(),
  cookiesWritable: () => cookie.writable,
  migrateLocalSession: () => cookie.migration,
  createSessionCookieStore: () => ({
    read: () => cookie.value,
    readComplete: () => cookie.complete ? cookie.value : null,
    write: (value: string) => { cookie.value = value; },
    clear: () => { cookie.value = null; },
  }),
}));

beforeEach(() => {
  vi.resetModules();
  window.history.replaceState(null, "", "/auth/callback");
  setRuntimeConfig({
    CANONICAL_APP_HOST: "app.reliantlabs.io",
    AUTH_COOKIE_DOMAIN: "reliantlabs.io",
    AUTH_MODE: "cloud",
    API_URL: "https://api.example.test",
    CONTROL_PLANE_API_URL: "https://cp.example.test",
    SUPABASE_URL: "https://auth.example.test",
    SUPABASE_ANON_KEY: "test-key",
  });
  window.localStorage.clear();
  cookie.writable = true;
  cookie.migration = "none";
  cookie.value = null;
  cookie.complete = true;
});

async function signedIn() {
  const storage = await import("@/lib/supabase");
  await storage.writeStoredSessionForDevSignIn({ access_token: "test-session" } as Session);
  return import("@/lib/canonicalHop");
}

describe("canonicalHop with the actual selected storage", () => {
  it("hops only once a shared Supabase session is persisted", async () => {
    const { canonicalHop } = await import("@/lib/canonicalHop");
    expect(canonicalHop("/projects")).toBeNull();
    await signedIn();
    expect(canonicalHop("/projects")).toBe("https://app.reliantlabs.io/projects");
    cookie.complete = false;
    expect(canonicalHop("/projects")).toBeNull();
  });

  it.each(["refused cookies", "failed migration"])("keeps sign-in on its origin after %s", async (failure) => {
    cookie.writable = failure !== "refused cookies";
    cookie.migration = failure === "failed migration" ? "failed" : "none";
    const { canonicalHop } = await signedIn();
    const { authStorageMode } = await import("@/lib/supabase");
    expect(authStorageMode()).toBe("shared-cookie");
    expect(window.localStorage.getItem("supabase-auth")).toContain("test-session");
    expect(canonicalHop("/projects")).toBeNull();
  });

  it("never hops native host-only sessions, even with a leftover shared Supabase cookie", async () => {
    const { canonicalHop } = await signedIn();
    setRuntimeConfig({ CANONICAL_APP_HOST: "app.reliantlabs.io", AUTH_COOKIE_DOMAIN: "reliantlabs.io", AUTH_PROVIDER: "forge" });
    const { resetConfigForTests } = await import("@/lib/config_gen");
    resetConfigForTests();
    for (const pathname of ["/auth/social/callback", "/auth/magic", "/auth/reset"]) {
      window.history.replaceState(null, "", pathname);
      expect(canonicalHop("/projects")).toBeNull();
    }
  });

  it("keeps an old-host pending claim through callback and the subsequent full navigation", async () => {
    const { canonicalHop } = await signedIn();
    const { readPendingClaim, clearPendingClaim } = await import("@/lib/claimLink");
    window.localStorage.setItem("reliant:claim", JSON.stringify({ token: "rcl_abcdefghijklmnopqrst", savedAt: Date.now(), anonUserId: "claim-user" }));
    expect(canonicalHop("/claim")).toBeNull();
    expect(canonicalHop("/upgrade")).toBeNull();
    const { bootCanonicalHost } = await import("@/lib/canonicalHostBoot");
    const replace = vi.fn();
    bootCanonicalHost({ hostname: "forge.reliantlabs.io", pathname: "/claim", search: "", hash: "", replace });
    expect(replace).not.toHaveBeenCalled();
    expect(readPendingClaim()?.anonUserId).toBe("claim-user");
    clearPendingClaim();
    expect(canonicalHop("/projects")).toBe("https://app.reliantlabs.io/projects");
  });
});
