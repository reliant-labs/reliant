/**
 * The nav footer's Help row: Take a tour (the journey picker), Docs, System
 * status only where there is a status page, Keyboard shortcuts, and "Show
 * setup guide" only while a dismissed guide has work left.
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
});
