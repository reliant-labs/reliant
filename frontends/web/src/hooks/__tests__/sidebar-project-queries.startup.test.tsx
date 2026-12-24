/**
 * The app reads every setting as it starts (settingsSync); the sidebar's
 * project choices show from that read instead of asking again. Before a change
 * the document is still read afresh, so another tab's change is not erased.
 */
import { QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://cp.test", hasControlPlane: true }));
vi.mock("@/api/authProvider", () => ({ getAuthTokenProvider: () => ({ getToken: async () => "opaque-key" }) }));

import { resetSessionOwnerForTests, setSessionOwner } from "@/lib/auth/sessionOwner";
import { setTransport } from "@/lib/connect";
import { queryClient } from "@/lib/query-client";
import { mockTransport } from "@/lib/test-utils";
import { settingsSync } from "@/services/settingsSync";
import { bindActiveOrgUser, setEffectiveOrg, useActiveOrgStore } from "@/store/activeOrgStore";
import { useSidebarProjectPrefs } from "../sidebar-project-queries";

let stored: Array<{ key: string; value: string; projectId?: string }>;
const listSettings = vi.fn(() => ({ settings: stored }));
const batchUpsertSettings = vi.fn((input: unknown) => {
  const { settings } = input as { settings: Array<{ key: string; value: string }> };
  stored = settings.map(({ key, value }) => ({ key, value }));
  return { settings: [] };
});
const wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
);
const show = () => renderHook(() => useSidebarProjectPrefs(), { wrapper });
const settle = () => act(async () => { for (let i = 0; i < 5; i++) await new Promise((r) => setTimeout(r, 0)); });

describe("the sidebar's project choices at startup", () => {
  beforeEach(() => {
    vi.useRealTimers();
    queryClient.clear();
    settingsSync.reset();
    resetSessionOwnerForTests();
    setSessionOwner("alice");
    useActiveOrgStore.setState(useActiveOrgStore.getInitialState(), true);
    bindActiveOrgUser("alice");
    act(() => setEffectiveOrg("org-a"));
    stored = [
      { key: "sidebar.projects", value: '{"org-a":{"pinned":["wrong"]}}', projectId: "p" },
      { key: "sidebar.projects", value: '{"org-a":{"pinned":["p1"]}}' },
    ];
    listSettings.mockClear();
    batchUpsertSettings.mockClear();
    setTransport(mockTransport({ "SettingsService.ListSettings": listSettings, "SettingsService.BatchUpsertSettings": batchUpsertSettings }));
  });
  afterEach(cleanup);

  it("show from the app's own read, with no second one", async () => {
    await settingsSync.initialize();
    const { result } = show();
    expect([...result.current.prefs.pinned]).toEqual(["p1"]);
    expect(result.current.writable).toBe(true);
    await settle();
    expect(listSettings).toHaveBeenCalledTimes(1);
  });

  it("are read afresh before a change, which keeps what another tab saved since", async () => {
    await settingsSync.initialize();
    const { result } = show();
    stored = [{ key: "sidebar.projects", value: '{"org-a":{"pinned":["p1"]},"org-b":{"pinned":["other-tab"]}}' }];
    act(() => result.current.setPinned("p2", true));
    await waitFor(() => expect(batchUpsertSettings).toHaveBeenCalledTimes(1));
    expect(listSettings).toHaveBeenCalledTimes(2);
    const written = JSON.parse(stored[0]!.value);
    expect(written["org-b"].pinned).toEqual(["other-tab"]);
    expect([...written["org-a"].pinned].sort()).toEqual(["p1", "p2"]);
  });

  it("are read by the sidebar itself when the app's read failed", async () => {
    listSettings.mockImplementationOnce(() => { throw new Error("refused"); });
    await settingsSync.initialize();
    const { result } = show();
    expect(result.current.writable).toBe(false);
    await waitFor(() => expect([...result.current.prefs.pinned]).toEqual(["p1"]));
    expect(listSettings).toHaveBeenCalledTimes(2);
  });

  it("are read again once the app's read is older than 30 seconds", async () => {
    await settingsSync.initialize();
    const later = Date.now() + 31_000;
    vi.spyOn(Date, "now").mockReturnValue(later);
    show();
    await waitFor(() => expect(listSettings).toHaveBeenCalledTimes(2));
    vi.restoreAllMocks();
  });

  it("never show another account's", async () => {
    await settingsSync.initialize();
    setSessionOwner("bob");
    expect(settingsSync.userSettingAtStartup("sidebar.projects")).toBeNull();
  });
});
