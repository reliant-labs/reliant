/**
 * The floating Setup Guide: a "Get started · n/8" pill on every shell page
 * that opens into a panel of the app's first steps, in two groups.
 *
 * Pinned here:
 *   - who sees it: signed in, Reliant's settings storage, not dismissed, and
 *     work left (it floated over the login form once, and a finished guide sat
 *     at full progress forever);
 *   - the pill opens the panel; Escape, a press outside, or running an item
 *     puts it back; ✕ dismisses (Help › Show setup guide revives it);
 *   - each item goes somewhere of its own, and clicking one is not completing it;
 *   - with no machine, Add your repository goes to connecting one first;
 *   - a custom domain goes to a deployed app's Domains page, or to deploying one;
 *   - beside the first-run welcome it waits as the pill, and is still open after it;
 *   - where it sits: above the composer, never over it (guideBottom).
 */
import { describe, it, expect, vi, beforeEach } from "vitest";
import React from "react";
import { act, fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

const authState = vi.hoisted(() => ({ current: { user: { id: "user-1" } as unknown } }));
vi.mock("../../../store/authStore", () => ({
  useAuthStore: Object.assign((selector?: any) => (selector ? selector(authState.current) : authState.current), {
    getState: () => authState.current,
  }),
}));

const setPanelState = vi.fn(async (panelState: string) => {
  checklistState.current = { ...checklistState.current, panelState };
});
const markComplete = vi.fn(async () => undefined);
const checklistState = vi.hoisted(() => ({ current: {} as any }));
vi.mock("../../../store/onboardingChecklistStore", () => ({
  useOnboardingChecklistStore: Object.assign(
    (selector?: any) => (selector ? selector(checklistState.current) : checklistState.current),
    { getState: () => checklistState.current, setState: vi.fn(), subscribe: vi.fn(() => () => undefined) },
  ),
}));

const openModal = vi.fn();
vi.mock("../../../store/apiKeySetupStore", () => ({
  useApiKeySetupStore: { getState: () => ({ openModal }) },
}));

const openAddProject = vi.fn();
vi.mock("../../../store/addProjectDialogStore", () => ({ openAddProject: (...args: unknown[]) => openAddProject(...args) }));

const storage = vi.hoisted(() => ({ kind: "settings" as "settings" | "local" }));
vi.mock("../tourShell", () => ({ getTourStorage: () => ({ kind: storage.kind }) }));

const chatSetup = vi.hoisted(() => ({ current: "ready" as string }));
vi.mock("../../OnboardingFlow/useChatSetup", () => ({ useChatSetup: () => chatSetup.current }));

vi.mock("../../../lib/mobileRedirect", () => ({ isPhoneViewport: () => false }));
vi.mock("../../../lib/analytics", () => ({ trackEvent: vi.fn() }));
// The org's items apply: a deployment with a control plane.
vi.mock("../../../services/controlPlane/members", () => ({ orgMembershipAvailable: true }));

import { create } from "@bufbuild/protobuf";
import { trackEvent } from "../../../lib/analytics";
import { homePath, projectsHref, sandboxesPath, settingsPath } from "@/lib/paths";
import { queryClient } from "../../../lib/query-client";
import { projectServiceKeys } from "../../../hooks/project-service-hooks_gen";
import { HostedAppSchema, HostedAppsState, ListProjectsWithAppsResponseSchema } from "../../../gen/reliant/v1/project_pb";
import { consolePath } from "../../Forge/Console/paths";
import { activeChecklistItems, CHECKLIST_GROUPS } from "../checklistItems";
import { toastTop } from "../guideClearance";
import { guideBottom, OnboardingChecklist } from "../OnboardingChecklist";
import { useWelcomeOnScreen } from "../welcomeOnScreen";

function setChecklistState(overrides: Record<string, unknown> = {}) {
  checklistState.current = {
    isInitialized: true,
    completedItems: new Set<string>(),
    panelState: "collapsed",
    setPanelState,
    markComplete,
    ...overrides,
  };
}

const onNavigate = vi.fn();
const onOpenTours = vi.fn();
const renderGuide = () => render(React.createElement(OnboardingChecklist, { onNavigate, onOpenTours }));

/** The project catalog the shell read, holding these apps. */
function cacheApps(apps: { name: string; lastDeployedAt?: string }[]) {
  queryClient.setQueryData(
    projectServiceKeys.listProjectsWithApps({}),
    create(ListProjectsWithAppsResponseSchema, {
      hostedAppsState: HostedAppsState.OK,
      unlinkedApps: apps.map((app) => create(HostedAppSchema, app)),
    }),
  );
}

describe("the floating Setup Guide", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    authState.current = { user: { id: "user-1" } };
    storage.kind = "settings";
    chatSetup.current = "ready";
    queryClient.clear();
    useWelcomeOnScreen.setState({ onScreen: false });
    setChecklistState();
  });

  it("is a small pill, Get started with its count, until opened", () => {
    setChecklistState({ completedItems: new Set(["connect-machine", "add-api-key", "start-chat"]) });
    renderGuide();
    const toggle = screen.getByTestId("setup-guide-toggle");
    expect(toggle).toHaveTextContent(`Get started· 3/${activeChecklistItems().length}`);
    expect(screen.getByTestId("setup-guide")).toHaveAttribute("data-state", "collapsed");
    expect(screen.queryByRole("region", { name: "Setup guide" })).toBeNull();
  });

  it("opens into a panel listing every item that applies, in order", async () => {
    renderGuide();
    await userEvent.click(screen.getByTestId("setup-guide-toggle"));
    expect(setPanelState).toHaveBeenCalledWith("expanded");

    setChecklistState({ panelState: "expanded" });
    const { container } = renderGuide();
    const rows = container.querySelectorAll("[data-testid^='setup-guide-item-']");
    expect([...rows].map((row) => row.getAttribute("data-testid")!.replace("setup-guide-item-", ""))).toEqual(
      activeChecklistItems().map((item) => item.id),
    );
  });

  it("groups them: getting set up, then shipping on Reliant Cloud", () => {
    setChecklistState({ panelState: "expanded" });
    renderGuide();
    const listed = CHECKLIST_GROUPS.map((group) => [
      group.title,
      [...screen.getByRole("list", { name: group.title }).querySelectorAll("[data-testid^='setup-guide-item-']")].map(
        (row) => row.getAttribute("data-testid")!.replace("setup-guide-item-", ""),
      ),
    ]);
    expect(listed).toEqual([
      ["Get set up", ["connect-machine", "add-api-key", "start-chat", "add-repo", "take-product-tour"]],
      ["Ship it on Reliant Cloud", ["deploy-app", "add-domain", "invite-teammate"]],
    ]);
  });

  it("spells out the first open item of each group, so Reliant Cloud is explained from the start", () => {
    setChecklistState({ panelState: "expanded" });
    renderGuide();
    const description = (id: string) => activeChecklistItems().find((item) => item.id === id)!.description;
    expect(screen.getByText(description("connect-machine"))).toBeVisible();
    expect(screen.getByText(description("deploy-app"))).toBeVisible();
    expect(screen.queryByText(description("start-chat"))).toBeNull();
  });

  it("opens a deployed app's Domains page for a custom domain", async () => {
    cacheApps([{ name: "draft" }, { name: "shop", lastDeployedAt: "2026-11-20T10:00:00Z" }]);
    setChecklistState({ panelState: "expanded" });
    renderGuide();
    expect(screen.getByTestId("setup-guide-item-add-domain")).not.toHaveTextContent("Deploy an app first");
    await userEvent.click(screen.getByTestId("setup-guide-item-add-domain"));
    expect(onNavigate).toHaveBeenCalledWith(consolePath("shop", { kind: "domains" }));
  });

  it("says to deploy first with no deployed app, and goes there", async () => {
    cacheApps([{ name: "draft" }]);
    setChecklistState({ panelState: "expanded" });
    renderGuide();
    expect(screen.getByTestId("setup-guide-item-add-domain")).toHaveTextContent("Deploy an app first.");
    await userEvent.click(screen.getByTestId("setup-guide-item-add-domain"));
    expect(onNavigate).toHaveBeenCalledWith(`${homePath()}?start=app`);
  });

  it("goes to the person's apps when one was deployed but the catalog is not read", async () => {
    setChecklistState({ panelState: "expanded", completedItems: new Set(["deploy-app"]) });
    renderGuide();
    await userEvent.click(screen.getByTestId("setup-guide-item-add-domain"));
    expect(onNavigate).toHaveBeenCalledWith(projectsHref("apps"));
  });

  it("links Book a demo to the team's live booking page", () => {
    setChecklistState({ panelState: "expanded" });
    renderGuide();
    // cal.com/team/reliant is a 404: the team's address is reliant-labs.
    expect(screen.getByRole("link", { name: "Book a demo" })).toHaveAttribute(
      "href",
      "https://cal.com/team/reliant-labs/onboarding",
    );
  });

  it("goes back to the pill on Escape and on a press outside it", () => {
    setChecklistState({ panelState: "expanded" });
    renderGuide();
    fireEvent.keyDown(window, { key: "Escape" });
    expect(setPanelState).toHaveBeenLastCalledWith("collapsed");

    setPanelState.mockClear();
    setChecklistState({ panelState: "expanded" });
    renderGuide();
    fireEvent.pointerDown(document.body);
    expect(setPanelState).toHaveBeenCalledWith("collapsed");
  });

  it("waits as the pill beside the welcome, and opens once the welcome is gone", () => {
    useWelcomeOnScreen.setState({ onScreen: true });
    setChecklistState({ panelState: "expanded" });
    renderGuide();
    expect(screen.getByTestId("setup-guide")).toHaveAttribute("data-state", "collapsed");

    // A click on the welcome does not use up the open state.
    fireEvent.pointerDown(document.body);
    expect(setPanelState).not.toHaveBeenCalled();

    act(() => useWelcomeOnScreen.setState({ onScreen: false }));
    expect(screen.getByTestId("setup-guide")).toHaveAttribute("data-state", "expanded");
  });

  it("opens beside the welcome when the person asks for it", async () => {
    useWelcomeOnScreen.setState({ onScreen: true });
    setChecklistState({ panelState: "expanded" });
    renderGuide();
    await userEvent.click(screen.getByTestId("setup-guide-toggle"));
    expect(screen.getByTestId("setup-guide")).toHaveAttribute("data-state", "expanded");
  });

  it("dismisses with ✕, from the pill as from the panel", async () => {
    renderGuide();
    await userEvent.click(screen.getByRole("button", { name: /dismiss setup guide/i }));
    expect(setPanelState).toHaveBeenCalledWith("dismissed");
  });

  it.each([
    ["dismissed", () => setChecklistState({ panelState: "dismissed" })],
    ["every item done", () => setChecklistState({ completedItems: new Set(activeChecklistItems().map((i) => i.id)) })],
    ["signed out", () => (authState.current = { user: null })],
    ["its state not loaded yet", () => setChecklistState({ isInitialized: false })],
    ["the forge shell (local tour storage)", () => (storage.kind = "local")],
  ])("draws nothing when %s", (_why, arrange) => {
    arrange();
    const { container } = renderGuide();
    expect(container).toBeEmptyDOMElement();
  });

  it("sends each item somewhere of its own, and a click completes nothing", async () => {
    cacheApps([{ name: "shop", lastDeployedAt: "2026-11-20T10:00:00Z" }]);
    const ids = activeChecklistItems().map((item) => item.id);
    for (const id of ids) {
      setChecklistState({ panelState: "expanded" });
      const { unmount } = renderGuide();
      await userEvent.click(screen.getByTestId(`setup-guide-item-${id}`));
      unmount();
    }
    const hrefs = onNavigate.mock.calls.map(([href]) => href);
    expect(new Set(hrefs).size).toBe(hrefs.length);
    expect(hrefs).toEqual(
      expect.arrayContaining([
        sandboxesPath(),
        homePath(),
        `${homePath()}?start=app`,
        consolePath("shop", { kind: "domains" }),
        settingsPath("member-permissions"),
      ]),
    );
    expect(openModal).toHaveBeenCalledTimes(1);
    expect(openAddProject).toHaveBeenCalledWith("clone");
    expect(onOpenTours).toHaveBeenCalledTimes(1);
    expect(markComplete).not.toHaveBeenCalled();
    expect(trackEvent).not.toHaveBeenCalledWith("checklist_step_completed", expect.anything());
    expect(trackEvent).toHaveBeenCalledWith("checklist_step_clicked", expect.objectContaining({ stepId: "connect-machine" }));
  });

  it.each([
    ["connect-machine", "/settings/machines"],
    ["onboard", "/onboarding"],
  ])("sends Add your repository to connecting a machine first for %s (%s)", async (setup, href) => {
    chatSetup.current = setup;
    setChecklistState({ panelState: "expanded" });
    renderGuide();
    await userEvent.click(screen.getByTestId("setup-guide-item-add-repo"));
    expect(onNavigate).toHaveBeenCalledWith(href);
    expect(openAddProject).not.toHaveBeenCalled();
  });

  it.each(["ready", "checking", "unknown"])("opens Add project on Clone for Add your repository when %s", async (setup) => {
    chatSetup.current = setup;
    setChecklistState({ panelState: "expanded" });
    renderGuide();
    await userEvent.click(screen.getByTestId("setup-guide-item-add-repo"));
    expect(openAddProject).toHaveBeenCalledWith("clone");
    expect(onNavigate).not.toHaveBeenCalled();
  });

  it("shows a done item as done, with no action", () => {
    setChecklistState({ panelState: "expanded", completedItems: new Set(["add-api-key"]) });
    renderGuide();
    const done = screen.getByTestId("setup-guide-item-add-api-key");
    expect(done).toHaveAttribute("data-complete", "true");
    expect(done.tagName).toBe("LI");
  });
});

describe("where the guide sits (guideBottom)", () => {
  const viewport = { width: 1440, height: 900 };
  const box = (left: number, top: number, right: number, bottom: number) => ({
    left,
    top,
    right,
    bottom,
    width: right - left,
    height: bottom - top,
  });

  it("is 16px off the bottom with nothing to clear", () => {
    expect(guideBottom([], viewport)).toBe(16);
  });

  it("sits 12px above the composer when the composer reaches its column", () => {
    expect(guideBottom([box(286, 805, 1410, 896)], viewport)).toBe(900 - 805 + 12);
  });

  it("follows the composer up as it grows", () => {
    expect(guideBottom([box(286, 600, 1410, 896)], viewport)).toBe(900 - 600 + 12);
  });

  it("ignores a composer that stops short of its column, and a bar that is not on the bottom edge", () => {
    expect(guideBottom([box(286, 805, 900, 896)], viewport)).toBe(16);
    expect(guideBottom([box(286, 300, 1410, 400)], viewport)).toBe(16);
  });

  it("puts what is not in the corner above a bar anywhere along the bottom, from its own edge", () => {
    const card = box(510, 827, 930, 888);
    expect(guideBottom([card], viewport)).toBe(16);
    expect(guideBottom([card], viewport, { edge: 24, width: Infinity })).toBe(900 - 827 + 12);
    expect(guideBottom([], viewport, { edge: 24, width: Infinity })).toBe(24);
  });

  it("starts toasts under a row at the top, not for an empty one or a bar further down", () => {
    expect(toastTop([box(0, 0, 390, 53)])).toBe(65);
    expect(toastTop([box(0, 0, 390, 53), box(0, 106, 390, 164)])).toBe(176);
    expect(toastTop([box(0, 0, 390, 0), box(0, 790, 390, 844)])).toBe(0);
  });
});
