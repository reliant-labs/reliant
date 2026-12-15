import { describe, expect, it, vi } from "vitest";

// "second.example.test" stands for a second host serving the bundle
// (FORGE_APP_HOST). There is none by default: the forge host was retired
// on 2026-12-03.
const shell = vi.hoisted(() => ({ forge: false, forgeHost: "second.example.test" }));
vi.mock("@/lib/shell", () => ({
  forgeAppHost: () => shell.forgeHost,
  onForgeHost: () => shell.forge,
}));

import { crossShellReturnTo, forgeShellReturnUrl, sameHostReturnTo, FORGE_SHELL_RETURN_PREFIX } from "@/lib/crossShellReturn";

describe("crossShellReturnTo", () => {
  it("marks a path on the forge HOST (not the brand), and leaves every other host's alone", () => {
    shell.forge = true;
    expect(crossShellReturnTo("/onboarding?plan=x")).toBe(`${FORGE_SHELL_RETURN_PREFIX}/onboarding?plan=x`);
    shell.forge = false;
    expect(crossShellReturnTo("/onboarding?plan=x")).toBe("/onboarding?plan=x");
  });
});

describe("forgeShellReturnUrl", () => {
  it.each([
    ["/__forge/onboarding?plan=x", "https://second.example.test/onboarding?plan=x"],
    ["/__forge/apps", "https://second.example.test/apps"],
    ["/onboarding", null],
    ["/__forgex/apps", null],
    ["/__forge//evil.com/x", null],
    ["/__forge/\\evil.com", null],
    [undefined, null],
  ])("%s → %s", (returnTo, expected) => {
    shell.forgeHost = "second.example.test";
    expect(forgeShellReturnUrl(returnTo)?.toString() ?? null).toBe(expected);
  });

  it("names no host while none is configured (the default)", () => {
    shell.forgeHost = "";
    expect(forgeShellReturnUrl("/__forge/apps")).toBeNull();
  });
});

describe("sameHostReturnTo", () => {
  it("drops the prefix of a flow started before the forge host was retired, when no forge host is configured", () => {
    shell.forgeHost = "";
    expect(sameHostReturnTo("/__forge/onboarding?plan=x")).toBe("/onboarding?plan=x");
    expect(sameHostReturnTo("/onboarding")).toBe("/onboarding");
    expect(sameHostReturnTo("/__forgex/apps")).toBe("/__forgex/apps");
    expect(sameHostReturnTo(undefined)).toBeUndefined();
  });

  it("leaves a prefixed returnTo to forgeShellReturnUrl while a forge host is configured", () => {
    shell.forgeHost = "second.example.test";
    expect(sameHostReturnTo("/__forge/apps")).toBe("/__forge/apps");
  });
});
