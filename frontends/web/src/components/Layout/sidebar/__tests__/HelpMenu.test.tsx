/**
 * The nav footer's Help row: Take a tour (the journey picker), Docs, System
 * status only where there is a status page, Keyboard shortcuts, and "Show
 * setup guide" only while a dismissed guide has work left, and "Show page tips
 * again" only where the account's page notes can be read.
 */
import { beforeEach, describe, expect, it, vi } from "vitest";
import React from "react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

const revivable = vi.hoisted(() => ({ current: false }));
vi.mock("@/components/Onboarding/OnboardingChecklist", () => ({ useSetupGuideRevivable: () => revivable.current }));

const revive = vi.fn(async () => undefined);
vi.mock("@/store/onboardingChecklistStore", () => ({
  useOnboardingChecklistStore: { getState: () => ({ revive }) },
}));

const tips = vi.hoisted(() => ({ readable: true, showAgain: vi.fn() }));
vi.mock("@/store/sectionIntroStore", () => ({
  readSectionIntroState: () => (tips.readable ? { dismissed: new Set(), hidden: false, requestedAt: 0 } : null),
  useSectionIntroStore: { getState: () => ({ showAgain: tips.showAgain }) },
}));

const toastSuccess = vi.hoisted(() => vi.fn());
vi.mock("@/lib/toast-manager", () => ({ toast: { success: toastSuccess } }));

const statusLinks = vi.hoisted(() => ({ current: null as { pageUrl: string; summaryUrl: string } | null }));
vi.mock("@/services/controlPlane/systemStatus", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/systemStatus")>()),
  systemStatusLinks: () => statusLinks.current,
}));

import { HelpMenu } from "../HelpMenu";

const onNavigate = vi.fn();
const onOpenTours = vi.fn();

async function openMenu() {
  render(React.createElement(HelpMenu, { onNavigate, onOpenTours }));
  await userEvent.click(screen.getByTestId("nav-help"));
}

describe("Help in the nav footer", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    revivable.current = false;
    statusLinks.current = null;
    tips.readable = true;
  });

  it("opens the journey picker", async () => {
    await openMenu();
    await userEvent.click(screen.getByTestId("help-menu-tour"));
    expect(onOpenTours).toHaveBeenCalledTimes(1);
  });

  it("opens the docs in a new tab", async () => {
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    await openMenu();
    await userEvent.click(screen.getByTestId("help-menu-docs"));
    expect(open).toHaveBeenCalledWith("https://docs.reliantlabs.io/", "_blank", "noopener,noreferrer");
    open.mockRestore();
  });

  it("opens the status page in a new tab, where there is one", async () => {
    statusLinks.current = { pageUrl: "https://status.reliantlabs.io/", summaryUrl: "https://admin.reliantapi.com/status/v1/summary.json" };
    const open = vi.spyOn(window, "open").mockReturnValue(null);
    await openMenu();
    await userEvent.click(screen.getByTestId("help-menu-status"));
    expect(open).toHaveBeenCalledWith("https://status.reliantlabs.io/", "_blank", "noopener,noreferrer");
    open.mockRestore();
  });

  it("offers no System status without a status page (self-hosted)", async () => {
    await openMenu();
    expect(screen.queryByTestId("help-menu-status")).toBeNull();
  });

  it("opens Settings › Keyboard shortcuts through the nav's navigate", async () => {
    await openMenu();
    await userEvent.click(screen.getByTestId("help-menu-shortcuts"));
    expect(onNavigate).toHaveBeenCalledWith("/settings/shortcuts");
  });

  it("offers Show setup guide only while a dismissed guide can come back", async () => {
    await openMenu();
    expect(screen.queryByTestId("help-menu-setup-guide")).toBeNull();
  });

  it("brings a dismissed guide back", async () => {
    revivable.current = true;
    await openMenu();
    await userEvent.click(screen.getByTestId("help-menu-setup-guide"));
    expect(revive).toHaveBeenCalledTimes(1);
  });

  it("shows the page tips again, and says so", async () => {
    await openMenu();
    await userEvent.click(screen.getByTestId("help-menu-page-tips"));
    expect(tips.showAgain).toHaveBeenCalledTimes(1);
    expect(toastSuccess).toHaveBeenCalledWith("Page tips are back on");
  });

  it("offers no page tips where they cannot show (signed out, settings unread)", async () => {
    tips.readable = false;
    await openMenu();
    expect(screen.queryByTestId("help-menu-page-tips")).toBeNull();
  });
});
