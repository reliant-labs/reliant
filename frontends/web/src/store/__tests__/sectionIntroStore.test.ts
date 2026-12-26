/**
 * What an account has put away: read only once its settings load answered,
 * sticky across a lost write, per account, and one switch with the coachmarks.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";

const backend = vi.hoisted(() => ({
  fetchSettings: vi.fn(),
  batchUpsertSettings: vi.fn(),
}));

vi.mock("@/hooks/settings-queries", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  fetchSettings: backend.fetchSettings,
  batchUpsertSettings: backend.batchUpsertSettings,
}));
vi.mock("@/api/authProvider", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  getAuthTokenProvider: () => ({ getToken: async () => "opaque-token" }),
}));

const { resetSessionOwnerForTests, setSessionOwner } = await import("@/lib/auth/sessionOwner");
const { queryClient } = await import("@/lib/query-client");
const { settingsSync } = await import("@/services/settingsSync");
const { useContextualTipsStore } = await import("@/store/contextualTipsStore");
const { isSectionIntroWanted, readSectionIntroState, SECTION_INTROS_SETTING_KEY, SECTION_INTROS_SINCE_MS, useSectionIntroStore } =
  await import("@/store/sectionIntroStore");

const TIPS_DISABLED = "contextual_tips.disabled";

/** What the server holds for the account signed in. */
let server: Record<string, string> = {};

async function signIn(userId: string, { createdAtMs = SECTION_INTROS_SINCE_MS + 1 } = {}) {
  settingsSync.reset();
  setSessionOwner(userId);
  queryClient.setQueryData(["onboarding", "currentUser"], { id: userId, onboardingCompleted: true, createdAtMs });
  await settingsSync.initialize();
}

const { dismiss, hideAll, showAgain } = useSectionIntroStore.getState();

beforeEach(() => {
  server = {};
  localStorage.clear();
  queryClient.clear();
  settingsSync.reset();
  resetSessionOwnerForTests();
  useContextualTipsStore.getState().reset();
  backend.fetchSettings.mockReset().mockImplementation(async () => ({
    settings: Object.entries(server).map(([key, value]) => ({ key, value, valueType: "string" })),
  }));
  backend.batchUpsertSettings.mockReset().mockImplementation(async (settings: { key: string; value: string }[]) => {
    for (const { key, value } of settings) server[key] = value;
  });
});

describe("section intro state", () => {
  it("wants nothing until the settings load has answered", async () => {
    setSessionOwner("ada");
    queryClient.setQueryData(["onboarding", "currentUser"], { createdAtMs: SECTION_INTROS_SINCE_MS + 1 });
    expect(readSectionIntroState()).toBeNull();
    expect(isSectionIntroWanted("domains")).toBe(false);

    await settingsSync.initialize();
    expect(isSectionIntroWanted("domains")).toBe(true);
  });

  it("wants nothing when the read failed", async () => {
    backend.fetchSettings.mockRejectedValue(new Error("denied"));
    await signIn("ada");

    expect(settingsSync.isInitialized()).toBe(true);
    expect(readSectionIntroState()).toBeNull();
    expect(isSectionIntroWanted("domains")).toBe(false);
  });

  it("wants nothing for an account older than the intros, or of unknown age", async () => {
    await signIn("old", { createdAtMs: SECTION_INTROS_SINCE_MS - 1 });
    expect(isSectionIntroWanted("domains")).toBe(false);

    queryClient.setQueryData(["onboarding", "currentUser"], { id: "old" });
    expect(isSectionIntroWanted("domains")).toBe(false);
  });

  it("puts one section away for good, on every device", async () => {
    await signIn("ada");
    dismiss("domains");

    expect(isSectionIntroWanted("domains")).toBe(false);
    expect(isSectionIntroWanted("data")).toBe(true);
    await vi.waitFor(() => expect(server[SECTION_INTROS_SETTING_KEY]).toContain("domains"));

    localStorage.clear();
    await signIn("ada");
    expect(isSectionIntroWanted("domains")).toBe(false);
  });

  it("stays put away here when the write never landed", async () => {
    backend.batchUpsertSettings.mockRejectedValue(new Error("offline"));
    await signIn("ada");
    dismiss("domains");

    await signIn("ada");
    expect(isSectionIntroWanted("domains")).toBe(false);
  });

  it("hides every intro and the chat coachmarks with one switch", async () => {
    await signIn("ada");
    hideAll();

    expect(isSectionIntroWanted("data")).toBe(false);
    await vi.waitFor(() => expect(server[TIPS_DISABLED]).toBe("true"));
    await vi.waitFor(() => expect(useContextualTipsStore.getState().tipsDisabled).toBe(true));
  });

  it("shows none to someone who already stopped the coachmarks", async () => {
    server[TIPS_DISABLED] = "true";
    await signIn("ada");
    expect(isSectionIntroWanted("data")).toBe(false);
  });

  it("keeps each account's answers to itself", async () => {
    await signIn("ada");
    dismiss("domains");
    await vi.waitFor(() => expect(server[SECTION_INTROS_SETTING_KEY]).toContain("domains"));

    server = {};
    await signIn("bo");
    expect(isSectionIntroWanted("domains")).toBe(true);
  });

  it("brings every intro back when asked, for an old account and past another device's mirror", async () => {
    await signIn("old", { createdAtMs: SECTION_INTROS_SINCE_MS - 1 });
    // This device put a section away and hid the tips, before they were asked for again elsewhere.
    localStorage.setItem("reliant.sectionIntros.old", JSON.stringify({ dismissed: ["data"], hidden: true }));
    showAgain();
    localStorage.setItem("reliant.sectionIntros.old", JSON.stringify({ dismissed: ["data"], hidden: true }));

    expect(isSectionIntroWanted("data")).toBe(true);
    await vi.waitFor(() => expect(server[TIPS_DISABLED]).toBe("false"));
    await signIn("old", { createdAtMs: SECTION_INTROS_SINCE_MS - 1 });
    expect(isSectionIntroWanted("data")).toBe(true);
  });
});
