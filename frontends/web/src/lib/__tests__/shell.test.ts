import { afterEach, describe, expect, it } from "vitest";

import { setRuntimeConfig } from "@/test/runtimeConfig";
import { getAppURL } from "@/lib/constants";
import { FORGE_TOUR_STORAGE_KEY } from "@/lib/forgeJourney";
import {
  DEFAULT_DEMO_APP_HOST,
  SHELL_OVERRIDE_KEY,
  demoAppOrigin,
  DEFAULT_APP_ORIGIN,
  appOrigin,
  forgeAppHost,
  normalizeHost,
  isForgeShell,
  resetShellForTests,
  resolveShell,
  resolveShellEntry,
  onForgeHost,
  type ShellInputs,
} from "@/lib/shell";

/**
 * One bundle, two shells: the visitor's JOURNEY picks Reliant or the forge
 * brand (never the hostname), with a remembered `?shell=` override.
 * The public demo uses the demo layer, not a separate shell.
 */

function memoryStorage(initial: Record<string, string> = {}) {
  const data = new Map(Object.entries(initial));
  return {
    data,
    getItem: (k: string) => data.get(k) ?? null,
    setItem: (k: string, v: string) => void data.set(k, v),
    removeItem: (k: string) => void data.delete(k),
  };
}

const base = (over: Partial<ShellInputs> = {}): ShellInputs => ({
  search: "",
  pathname: "/",
  electron: false,
  storage: memoryStorage(),
  session: memoryStorage(),
  ...over,
});

afterEach(() => resetShellForTests());

describe("resolveShell", () => {
  it("is Reliant with no journey", () => {
    expect(resolveShellEntry(base())).toEqual({ shell: "reliant", entry: "none" });
  });

  it("?journey=forge is the forge brand, on any host", () => {
    expect(resolveShellEntry(base({ search: "?journey=forge" }))).toEqual({ shell: "forge", entry: "journey_param" });
    expect(resolveShell(base({ search: "?rid=visitor_12345678&journey=forge&utm_source=landing" }))).toBe("forge");
  });

  it("does not take the hostname into account: the inputs have none", () => {
    expect("hostname" in base()).toBe(false);
    expect(resolveShell(base({ pathname: "/forge/p/demo" }))).toBe("reliant");
  });

  it("?journey=workflows is not the forge journey", () => {
    expect(resolveShellEntry(base({ search: "?journey=workflows" }))).toEqual({ shell: "reliant", entry: "none" });
    expect(resolveShell(base({ search: "?journey=nonsense" }))).toBe("reliant");
  });

  it("a held landing journey of forge is the forge brand; workflows is not", () => {
    expect(resolveShellEntry(base({ heldJourney: "forge" }))).toEqual({ shell: "forge", entry: "held_journey" });
    expect(resolveShell(base({ heldJourney: "workflows" }))).toBe("reliant");
  });

  it("a /claim entry with no ?journey is the forge journey, and the tab keeps it across the sign-in return", () => {
    const session = memoryStorage();
    expect(resolveShellEntry(base({ pathname: "/claim", session }))).toEqual({ shell: "forge", entry: "claim" });
    // The sign-in round trip is a new page load of the same tab, on another path, with no journey.
    expect(resolveShellEntry(base({ pathname: "/auth/callback", search: "?code=abc", session }))).toEqual({ shell: "forge", entry: "session" });
    expect(resolveShellEntry(base({ pathname: "/projects", session }))).toEqual({ shell: "forge", entry: "session" });
  });

  it("a claim link does not permanently re-brand a Reliant user: another tab starts with none", () => {
    expect(resolveShell(base({ pathname: "/claim", session: memoryStorage() }))).toBe("forge");
    expect(resolveShell(base({ pathname: "/projects", session: memoryStorage() }))).toBe("reliant");
  });

  it("?journey=workflows ends this tab's forge journey", () => {
    const session = memoryStorage();
    expect(resolveShell(base({ search: "?journey=forge", session }))).toBe("forge");
    expect(resolveShell(base({ search: "?journey=workflows", session }))).toBe("reliant");
    expect(resolveShell(base({ session }))).toBe("reliant");
  });

  it("an unfinished forge tour in this origin's localStorage is the forge brand; a finished one is not", () => {
    const inProgress = memoryStorage({ [FORGE_TOUR_STORAGE_KEY]: JSON.stringify({ "onboarding.journey": "forge" }) });
    expect(resolveShellEntry(base({ storage: inProgress }))).toEqual({ shell: "forge", entry: "tour" });
    const resuming = memoryStorage({ [FORGE_TOUR_STORAGE_KEY]: JSON.stringify({ "onboarding.journey_resume": "forge:overview" }) });
    expect(resolveShell(base({ storage: resuming }))).toBe("forge");
    const finished = memoryStorage({
      [FORGE_TOUR_STORAGE_KEY]: JSON.stringify({ "onboarding.journey": "forge", "onboarding.tour.forge.v2.completed": "completed" }),
    });
    expect(resolveShell(base({ storage: finished }))).toBe("reliant");
    const done = memoryStorage({ [FORGE_TOUR_STORAGE_KEY]: JSON.stringify({ "onboarding.journey": "forge", "onboarding.completed": "true" }) });
    expect(resolveShell(base({ storage: done }))).toBe("reliant");
    expect(resolveShell(base({ storage: memoryStorage({ [FORGE_TOUR_STORAGE_KEY]: "not json" }) }))).toBe("reliant");
  });

  it("?shell=forge picks the forge shell anywhere and remembers it; ?shell=auto forgets it", () => {
    const storage = memoryStorage();
    expect(resolveShellEntry(base({ search: "?shell=forge", storage }))).toEqual({ shell: "forge", entry: "override" });
    expect(storage.data.get(SHELL_OVERRIDE_KEY)).toBe("forge");
    // The query string is gone on the next load (a sign-in redirect); the override is not.
    expect(resolveShell(base({ storage }))).toBe("forge");
    expect(resolveShell(base({ search: "?shell=auto", storage }))).toBe("reliant");
    expect(storage.data.has(SHELL_OVERRIDE_KEY)).toBe(false);
  });

  it("?shell= wins over the journey: ?shell=reliant beats ?journey=forge and a /claim entry", () => {
    expect(resolveShell(base({ search: "?shell=reliant&journey=forge" }))).toBe("reliant");
    expect(resolveShell(base({ search: "?shell=reliant", pathname: "/claim", heldJourney: "forge" }))).toBe("reliant");
    expect(resolveShell(base({ storage: memoryStorage({ [SHELL_OVERRIDE_KEY]: "reliant" }), heldJourney: "forge" }))).toBe("reliant");
  });

  it("ignores an unknown override value and survives storage that throws", () => {
    const throwing = {
      getItem: () => {
        throw new Error("denied");
      },
      setItem: () => {
        throw new Error("denied");
      },
      removeItem: () => {
        throw new Error("denied");
      },
    };
    expect(resolveShell(base({ search: "?shell=nonsense" }))).toBe("reliant");
    expect(resolveShell(base({ search: "?shell=forge", storage: throwing }))).toBe("forge");
    expect(resolveShell(base({ search: "?journey=forge", storage: throwing, session: throwing }))).toBe("forge");
    expect(resolveShell(base({ storage: throwing, session: throwing }))).toBe("reliant");
  });

  it("is always Reliant in the desktop app, override or journey or not", () => {
    expect(resolveShell(base({ search: "?shell=forge", electron: true }))).toBe("reliant");
    expect(resolveShell(base({ search: "?shell=demo", electron: true }))).toBe("reliant");
    expect(resolveShell(base({ search: "?journey=forge", pathname: "/claim", heldJourney: "forge", electron: true }))).toBe("reliant");
  });

  it("ignores ?shell=demo and a remembered demo: the separate demo bundle's shell is gone", () => {
    const storage = memoryStorage();
    expect(resolveShell(base({ search: "?shell=demo", storage }))).toBe("reliant");
    expect(storage.data.has(SHELL_OVERRIDE_KEY)).toBe(false);
    storage.setItem(SHELL_OVERRIDE_KEY, "demo");
    expect(resolveShell(base({ storage }))).toBe("reliant");
    expect(resolveShell(base({ search: "?shell=demo&journey=forge", storage }))).toBe("forge");
  });
});

describe("shell predicates", () => {
  it("isForgeShell is the forge shell", () => {
    resetShellForTests("reliant");
    expect(isForgeShell()).toBe(false);
    resetShellForTests("forge");
    expect(isForgeShell()).toBe(true);
  });
});

describe("hosts", () => {
  it("normalises a configured host however it is written", () => {
    expect(normalizeHost("https://Forge.Example.test/")).toBe("forge.example.test");
    expect(normalizeHost("forge.example.test:443")).toBe("forge.example.test");
    expect(normalizeHost("")).toBe("");
  });

  it("reads FORGE_APP_HOST from the runtime config, defaulting to no forge host (the forge host is retired)", () => {
    setRuntimeConfig({});
    expect(forgeAppHost()).toBe("");
    setRuntimeConfig({ FORGE_APP_HOST: "https://forge.staging.test" });
    expect(forgeAppHost()).toBe("forge.staging.test");
  });

  it("is on no forge host by default, not even the retired forge.reliantlabs.io", () => {
    setRuntimeConfig({});
    expect(onForgeHost()).toBe(false);
    // jsdom's document is on localhost, which is not the default either.
    expect(forgeAppHost()).not.toBe(normalizeHost(window.location.hostname));
  });

  it("links into the app at app.reliantlabs.io, or APP_URL's origin", () => {
    setRuntimeConfig({});
    expect(DEFAULT_APP_ORIGIN).toBe("https://app.reliantlabs.io");
    expect(appOrigin()).toBe("https://app.reliantlabs.io");
    setRuntimeConfig({ APP_URL: "https://app.staging.test/" });
    expect(appOrigin()).toBe("https://app.staging.test");
    setRuntimeConfig({ APP_URL: "not a url" });
    expect(appOrigin()).toBe("https://app.reliantlabs.io");
  });

  it("links to the public demo on its own host", () => {
    expect(DEFAULT_DEMO_APP_HOST).toBe("demo.reliantlabs.io");
    expect(demoAppOrigin()).toBe("https://demo.reliantlabs.io");
  });

});

describe("getAppURL on the forge host", () => {
  it("is this origin on the forge host even when APP_URL names Reliant's, so OAuth returns to the verifier's origin", () => {
    // jsdom's document is on localhost: name it the forge host.
    setRuntimeConfig({ APP_URL: "https://app.reliantlabs.io", FORGE_APP_HOST: window.location.hostname });
    expect(onForgeHost()).toBe(true);
    expect(getAppURL()).toBe(window.location.origin);
  });

  it("follows the HOST, not the brand: APP_URL wins off the forge host, whatever the shell", () => {
    setRuntimeConfig({ APP_URL: "https://app.reliantlabs.io" });
    expect(onForgeHost()).toBe(false);
    expect(getAppURL()).toBe("https://app.reliantlabs.io");
    resetShellForTests("forge");
    expect(getAppURL()).toBe("https://app.reliantlabs.io");
  });
});
