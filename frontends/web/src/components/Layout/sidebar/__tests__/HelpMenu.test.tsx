/**
 * The nav footer's Help row: Take a tour (the journey picker), Docs, System
 * status only where there is a status page, Keyboard shortcuts, "Show setup
 * guide" only while a dismissed guide has work left, and Send feedback, last,
 * only where a control plane takes it and someone is signed in.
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

const feedback = vi.hoisted(() => ({ available: true }));
vi.mock("@/services/controlPlane/feedback", () => ({
  feedbackService: {
    get available() {
      return feedback.available;
    },
    sendFeedback: vi.fn(),
  },
}));

const auth = vi.hoisted(() => ({ identity: { id: "user-1" } as { id: string } | null }));
vi.mock("@/lib/auth/use-auth", () => ({ useAuthIdentity: () => auth.identity }));

import { useFeedbackStore } from "@/components/Feedback/feedbackStore";
import { resetAccountScopedStateSync } from "@/lib/auth/accountScopedState";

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
    feedback.available = true;
    auth.identity = { id: "user-1" };
    resetAccountScopedStateSync();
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

  it("offers Send feedback as the last item, under the others, and opens the feedback window", async () => {
    revivable.current = true;
    await openMenu();
    const items = screen.getAllByRole("menuitem").map((item) => item.textContent);
    expect(items[items.length - 1]).toBe("Send feedback");
    expect(items.slice(0, 3)).toEqual(["Take a tour", "Docs", "Keyboard shortcuts"]);
    await userEvent.click(screen.getByTestId("help-menu-feedback"));
    expect(useFeedbackStore.getState().open).toBe(true);
  });

  it("offers no Send feedback without a control plane (self-hosted)", async () => {
    feedback.available = false;
    await openMenu();
    expect(screen.getByTestId("help-menu-docs")).toBeInTheDocument();
    expect(screen.queryByTestId("help-menu-feedback")).toBeNull();
  });

  it("offers no Send feedback while nobody is signed in", async () => {
    auth.identity = null;
    await openMenu();
    expect(screen.getByTestId("help-menu-docs")).toBeInTheDocument();
    expect(screen.queryByTestId("help-menu-feedback")).toBeNull();
  });
});
