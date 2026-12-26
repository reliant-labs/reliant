import { describe, expect, it, vi } from "vitest";

const config = vi.hoisted(() => ({ hasControlPlane: true }));

vi.mock("@/services/controlPlane/config", () => ({
  get hasControlPlane() {
    return config.hasControlPlane;
  },
}));

import { getReachableSettingsSectionIds, getVisibleSettingsNavEntries, getVisibleSettingsSectionIds, settingsNavGroups } from "../SettingsNavigation";
import { SETTINGS_SECTION_IDS } from "../../../routeSchemas";
import { settingsSections } from "../../Layout/sidebar/navConfig/settings";
import type { NavCtx, NavItem } from "../../Layout/sidebar/navConfig/types";

describe("SettingsNavigation order", () => {
  // Vitest runs with import.meta.env.DEV true, so Developer is listed here;
  // the production case is the test below.
  it("groups the nav as Account · AI · Connections · Machines & projects · Preferences · Advanced, with About last as the footer", () => {
    expect(getVisibleSettingsSectionIds()).toEqual([
      "account",
      "billing",
      "member-permissions",
      "policies",
      "org-ai-usage",
      "privacy",
      "ai",
      "org-ai-accounts",
      "memory",
      "integrations",
      "git-connections",
      "org-github",
      "mcp",
      "machines",
      "projects",
      "appearance",
      "navigation",
      "chat-editor",
      "notifications",
      "daily-brief",
      "shortcuts",
      "prompts",
      "presets",
      "automations",
      "branches",
      "tokens",
      "browser",
      "developer",
      "about",
    ]);
  });

  it("lists Settings → AI twice, once per entry, and every other section once", () => {
    const ai = getVisibleSettingsNavEntries().filter((e) => e.section === "ai" || e.section === "org-ai-accounts");
    expect(ai).toEqual([{ section: "ai" }, { section: "org-ai-accounts" }, { section: "ai", tab: "models" }]);
  });

  it("keeps every section reachable: the same ids as before, regrouped", () => {
    expect([...getReachableSettingsSectionIds()].sort()).toEqual([...SETTINGS_SECTION_IDS].sort());
  });

  it("lists Engine apps after Members only once the server says the viewer may manage them", () => {
    expect(getVisibleSettingsSectionIds()).not.toContain("engine-apps");
    expect(getVisibleSettingsSectionIds({ engineApps: false })).not.toContain("engine-apps");
    const ids = getVisibleSettingsSectionIds({ engineApps: true });
    expect(ids.slice(ids.indexOf("member-permissions"), ids.indexOf("member-permissions") + 2)).toEqual(["member-permissions", "engine-apps"]);
    const account = settingsNavGroups({ engineApps: true }).groups.find((g) => g.label === "Account");
    expect(account?.items.map((i) => i.id)).toContain("engine-apps");
    expect(settingsNavGroups().groups.flatMap((g) => g.items.map((i) => i.id))).not.toContain("engine-apps");
  });

  it("gives the shell nav an Engine apps row only when its context says the server allows it", () => {
    const rowIds = (features?: NavCtx["features"]) => {
      const ctx = { pathname: "/settings/engine-apps", search: {}, features } as NavCtx;
      const children = settingsSections.children;
      const items: readonly NavItem[] = typeof children === "function" ? children(ctx) : children;
      return items.map((item) => item.id);
    };
    expect(rowIds()).not.toContain("settings-engine-apps");
    expect(rowIds({ gtm: true })).not.toContain("settings-engine-apps");
    expect(rowIds({ engineApps: true })).toContain("settings-engine-apps");
  });

  it("lists Developer only in a dev build", async () => {
    vi.stubEnv("DEV", false);
    try {
      vi.resetModules();
      const prod = await import("../SettingsNavigation");
      expect(prod.getVisibleSettingsSectionIds()).not.toContain("developer");
      expect(prod.showDeveloperSettings()).toBe(false);

      // An unpackaged Electron app says so in its runtime config.
      window.RELIANT_CONFIG = { ...window.RELIANT_CONFIG, isDev: true } as typeof window.RELIANT_CONFIG;
      expect(prod.getVisibleSettingsSectionIds()).toContain("developer");
    } finally {
      vi.unstubAllEnvs();
      if (window.RELIANT_CONFIG) delete (window.RELIANT_CONFIG as { isDev?: boolean }).isDev;
    }
  });

  it("drops the cloud-only sections without a control plane", async () => {
    config.hasControlPlane = false;
    vi.resetModules();
    const mod = await import("../SettingsNavigation");
    expect(mod.getVisibleSettingsSectionIds()).not.toContain("billing");
    expect(mod.getVisibleSettingsSectionIds()).not.toContain("member-permissions");
    expect(mod.getVisibleSettingsSectionIds()).not.toContain("policies");
    expect(mod.getVisibleSettingsSectionIds()).not.toContain("org-ai-accounts");
    expect(mod.getVisibleSettingsSectionIds()).not.toContain("org-ai-usage");
    expect(mod.getVisibleSettingsSectionIds()).not.toContain("org-github");
    expect(mod.getVisibleSettingsSectionIds({ engineApps: true })).not.toContain("engine-apps");
    expect(mod.getVisibleSettingsSectionIds()[0]).toBe("account");
    config.hasControlPlane = true;
  });
});
