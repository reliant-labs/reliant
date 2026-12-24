// Copyright (c) 2026 Reliant Labs

/**
 * The phone's nav is the shell's nav column (U6e, owner: "the mobile left
 * nav, on chats, is the old nav"): the same header, rows and route-derived
 * drill-ins with their "‹ Area" header, read from the phone's own screens.
 * The header's live controls are stand-ins here (the drawer's own test,
 * Mobile/__tests__/MobileNavDrawer.test.tsx, draws them for real).
 */

import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import {
  chatPath,
  homePath,
  inboxPath,
  mobileChatPath,
  mobileChatsPath,
  mobileChatWorkflowPath,
  mobileInboxPath,
  mobileRunsPath,
  mobileSearchPath,
  mobileSettingsPath,
  mobileWorkflowPath,
  mobileWorkflowsPath,
  runPath,
  runsPath,
  settingsPath,
  workflowDetailPath,
  workflowLibraryPath,
} from "@/lib/paths";

import { consolePath, obsOverviewPath } from "../../../Forge/Console/paths";

vi.mock("../shellProject", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../shellProject")>()),
  useShellProject: () => ({ mode: "one", ids: ["p1"], key: "p1", name: "shopfront", projectId: "p1", app: "shopfront", deployed: true, row: undefined, catalog: undefined }),
  // One project: no scope for the marks to share (ProjectMark.tsx).
  useScopeMarkPeers: () => null,
}));
vi.mock("../../../Forge/Console/useConsoleNavModel", () => ({
  useConsoleNavModel: () => ({ project: "shopfront", page: { kind: "overview" }, env: "prod", envs: [], alertsFiring: 0, starred: [], customDashboards: [] }),
}));
vi.mock("../../../inbox/InboxNavItem", () => ({
  InboxNavItem: ({ href, current, onOpen }: { href: string; current?: boolean; onOpen?: () => void }) => (
    <a href={href} aria-current={current ? "page" : undefined} data-testid="sidebar-inbox-button" onClick={(e) => (e.preventDefault(), onOpen?.())}>
      Inbox
    </a>
  ),
  SandboxesHousekeepingDot: () => null,
}));

vi.mock("../ProjectSwitcher", () => ({
  // The nav's top bar: `Org / Scope`, one chip (ShellScopeHeaderRow).
  ShellScopeHeaderRow: ({ onOrgSwitched, onPicked }: { onOrgSwitched?: (orgId: string) => void; onPicked?: () => void }) => (
    <div>
      <button type="button" data-testid="org-row" onClick={() => onOrgSwitched?.("org-2")}>
        Org
      </button>
      <button type="button" data-testid="shell-switcher" onClick={() => onPicked?.()}>
        Project
      </button>
    </div>
  ),
}));
vi.mock("../../scope/ScopeNavSection", () => ({ ScopeNavSection: () => null }));
vi.mock("../../../Mobile/MobileNavChatList", () => ({
  MobileNavChatList: ({ place, onOpen }: { place: string; onOpen: (href: string) => void }) => (
    <button type="button" data-testid="mobile-nav-chat-list" data-place={place} onClick={() => onOpen("/m/chats/c9")}>
      Chats
    </button>
  ),
}));

// Send feedback: offered where a control plane takes it and someone is signed in.
const feedback = vi.hoisted(() => ({ available: true, identity: { id: "user-1" } as { id: string } | null }));
vi.mock("@/services/controlPlane/feedback", () => ({
  feedbackService: {
    get available() {
      return feedback.available;
    },
    sendFeedback: vi.fn(),
  },
}));
vi.mock("@/lib/auth/use-auth", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/auth/use-auth")>()),
  useAuthIdentity: () => feedback.identity,
}));

const { MobileHybridNav, desktopPathOfMobile } = await import("../MobileHybridNav");
const { useFeedbackStore } = await import("../../../Feedback/feedbackStore");
const { resetAccountScopedStateSync } = await import("@/lib/auth/accountScopedState");

const renderAt = (pathname: string, onNavigate = vi.fn(), onClose = vi.fn()) => {
  render(<MobileHybridNav pathname={pathname} search={{}} onNavigate={onNavigate} onClose={onClose} />);
  return onNavigate;
};

describe("desktopPathOfMobile", () => {
  it.each([
    [mobileChatsPath(), homePath()],
    [mobileChatPath("c1"), chatPath("c1")],
    [mobileInboxPath(), inboxPath()],
    [mobileRunsPath(), runsPath()],
    [mobileSettingsPath(), settingsPath()],
    ["/forge/p/shopfront", "/forge/p/shopfront"],
    // The detail screens: one workflow, and a workflow chat's run.
    [mobileWorkflowsPath(), workflowLibraryPath()],
    [mobileWorkflowPath("deploy"), workflowDetailPath("deploy")],
    [mobileWorkflowPath("builtin://get-it-right"), workflowDetailPath("builtin://get-it-right")],
    [mobileChatWorkflowPath("c1"), runPath("c1")],
  ])("%s reads as %s", (phone, desktop) => {
    expect(desktopPathOfMobile(phone)).toBe(desktop);
  });
});

describe("the phone's nav", () => {
  it("is the shell's column, in its header's order: the org, the scope, Find, then the rows", () => {
    renderAt(mobileInboxPath());
    const column = document.querySelector('[data-onboarding="left-sidebar"]');
    expect(column).not.toBeNull();
    const order = ["org-row", "shell-switcher", "nav-find", "nav-top"].map((id) => screen.getByTestId(id));
    for (let i = 1; i < order.length; i++) {
      expect(column!.contains(order[i])).toBe(true);
      expect(order[i - 1].compareDocumentPosition(order[i]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    }
  });

  it("opens the phone's Search screen from Find (there is no command palette on /m/*)", () => {
    const onNavigate = renderAt(mobileInboxPath());
    fireEvent.click(screen.getByTestId("nav-find"));
    expect(onNavigate).toHaveBeenLastCalledWith(mobileSearchPath());
  });

  it("closes the drawer on a project pick, which may leave the route as it is", () => {
    const onClose = vi.fn();
    const onNavigate = renderAt(mobileInboxPath(), vi.fn(), onClose);
    fireEvent.click(screen.getByTestId("shell-switcher"));
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(onNavigate).not.toHaveBeenCalled();
  });

  it("leaves the old org's chat for the new org's chat list on an org switch", () => {
    const onNavigate = renderAt(mobileChatPath("c1"));
    fireEvent.click(screen.getByTestId("org-row"));
    expect(onNavigate).toHaveBeenLastCalledWith(mobileChatsPath());
  });

  it("is the hybrid top level off an area, Inbox lit on the phone's Inbox", () => {
    renderAt(mobileInboxPath());
    expect(screen.getByTestId("nav-top")).toBeInTheDocument();
    expect(screen.getByTestId("sidebar-inbox-button")).toHaveAttribute("aria-current", "page");
    for (const id of ["agents", "services", "observability", "tests", "data", "insights", "security", "configure"]) {
      expect(screen.getByTestId(`nav-${id}`)).toBeInTheDocument();
    }
    expect(screen.getByTestId("nav-usage-billing")).toBeInTheDocument();
  });

  it("drills into Agents on the phone's chats with the chats inline, as the shell's drawer does", () => {
    const onNavigate = renderAt(mobileChatPath("c1"));
    expect(screen.getByTestId("nav-drill-in")).toHaveAttribute("data-area", "agents");
    expect(screen.queryByTestId("nav-ai-providers")).toBeNull();
    expect(screen.getByTestId("mobile-nav-new-chat")).toBeInTheDocument();
    // The list fills the drill-in's column (no single "Chats" row to a screen of its own).
    expect(screen.getByTestId("mobile-nav-chat-list")).toHaveAttribute("data-place", "fill");
    fireEvent.click(screen.getByTestId("mobile-nav-chat-list"));
    expect(onNavigate).toHaveBeenLastCalledWith("/m/chats/c9");
  });

  // reliant #3264: Back navigated to backHref, a desktop page (the Overview),
  // which on a phone left the phone shell and closed the drawer.
  it("shows the top level in place on Back from a drill-in, without navigating", () => {
    const onNavigate = renderAt(mobileChatsPath());
    expect(screen.getByTestId("nav-drill-in")).toHaveAttribute("data-area", "agents");
    // The link still names the desktop page, for a new tab.
    expect(screen.getByTestId("nav-back")).toHaveAttribute("href", consolePath("shopfront", { kind: "overview" }));
    fireEvent.click(screen.getByTestId("nav-back"));
    expect(onNavigate).not.toHaveBeenCalled();
    expect(screen.queryByTestId("nav-drill-in")).toBeNull();
    expect(screen.getByTestId("nav-top")).toBeInTheDocument();
    // The top-level areas are reachable from the chat list now, the Inbox included.
    expect(screen.getByTestId("sidebar-inbox-button")).toBeInTheDocument();
    expect(screen.getByTestId("nav-observability")).toBeInTheDocument();
  });

  it("drills into Agents again from the top level Back showed", () => {
    const onNavigate = renderAt(mobileChatsPath());
    fireEvent.click(screen.getByTestId("nav-back"));
    fireEvent.click(screen.getByTestId("nav-agents"));
    expect(onNavigate).toHaveBeenLastCalledWith(expect.any(String), { drill: true });
    // The screen did not change (the chat list is Agents' page), and the drill-in is back.
    expect(screen.getByTestId("nav-drill-in")).toHaveAttribute("data-area", "agents");
  });

  it("lists the Inbox in Agents' drill-in on the phone's chats, a destination that closes the drawer", () => {
    const onNavigate = renderAt(mobileChatPath("c1"));
    const inbox = screen.getByTestId("sidebar-inbox-button");
    expect(screen.getByTestId("nav-slot-agents-inbox")).toContainElement(inbox);
    expect(screen.queryByTestId("nav-slot-inbox")).toBeNull();
    expect(inbox).toHaveAttribute("href", inboxPath());
    expect(inbox).not.toHaveAttribute("aria-current");
    fireEvent.click(inbox);
    // Not a drill: the Inbox is the top level's page, so the drawer closes on it.
    expect(onNavigate).toHaveBeenLastCalledWith(inboxPath());
  });

  it.each([
    ["a workflow's screen", mobileWorkflowPath("deploy"), "nav-workflows-library"],
    ["a workflow chat's run", mobileChatWorkflowPath("c1"), "nav-workflows-runs"],
  ])("drills into Agents on %s, its Workflows tab lit", (_, phone, row) => {
    renderAt(phone);
    expect(screen.getByTestId("nav-drill-in")).toHaveAttribute("data-area", "agents");
    expect(screen.getByTestId(row)).toHaveAttribute("aria-current", "page");
  });

  it("opens Observability's Overview from its label, a destination, not a drill", () => {
    const onNavigate = renderAt(inboxPath());
    fireEvent.click(screen.getByTestId("nav-observability"));
    expect(onNavigate).toHaveBeenLastCalledWith(expect.stringContaining(obsOverviewPath("shopfront")));
    expect(onNavigate.mock.calls.at(-1)).toHaveLength(1);
  });

  it("follows the desktop's tree: Observability open in place on one of its pages, its rows drawn flat with icons", () => {
    const onNavigate = renderAt(consolePath("shopfront", { kind: "obs-view", view: "logs" }));
    expect(screen.queryByTestId("nav-drill-in")).toBeNull();
    expect(screen.getByTestId("nav-observability-toggle")).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("nav-obs-logs")).toHaveAttribute("aria-current", "page");
    expect(screen.getByTestId("nav-obs-logs").querySelector("svg")).not.toBeNull();
    expect(screen.getByTestId("nav-obs-more")).toBeInTheDocument();
    fireEvent.click(screen.getByTestId("nav-obs-errors"));
    expect(onNavigate.mock.calls.at(-1)).toHaveLength(1);
  });

  it("puts Secrets and Activity under Security on the phone too", () => {
    renderAt(consolePath("shopfront", { kind: "activity" }));
    const security = screen.getByTestId("nav-security-group");
    expect(security).toContainElement(screen.getByTestId("nav-secrets"));
    expect(security).toContainElement(screen.getByRole("link", { name: "Activity (audit log)" }));
  });

  describe("Send feedback, the phone's row where Help sits on a computer", () => {
    beforeEach(() => {
      feedback.available = true;
      feedback.identity = { id: "user-1" };
      resetAccountScopedStateSync();
    });

    it("sits between Usage & billing and Settings, closes the drawer and opens the window", () => {
      const onClose = vi.fn();
      renderAt(mobileChatsPath(), vi.fn(), onClose);
      fireEvent.click(screen.getByTestId("nav-back"));
      const row = screen.getByTestId("mobile-nav-feedback");
      expect(row).toHaveTextContent("Send feedback");
      const follows = (a: Element, b: Element) => !!(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);
      expect(follows(screen.getByTestId("nav-usage-billing"), row)).toBe(true);
      expect(follows(row, screen.getByTestId("sidebar-settings-button"))).toBe(true);
      fireEvent.click(row);
      expect(onClose).toHaveBeenCalled();
      expect(useFeedbackStore.getState().open).toBe(true);
    });

    it("is not there without a control plane (self-hosted)", () => {
      feedback.available = false;
      renderAt(mobileInboxPath());
      expect(screen.getByTestId("nav-usage-billing")).toBeInTheDocument();
      expect(screen.queryByTestId("mobile-nav-feedback")).toBeNull();
    });

    it("is not there while nobody is signed in", () => {
      feedback.identity = null;
      renderAt(mobileInboxPath());
      expect(screen.queryByTestId("mobile-nav-feedback")).toBeNull();
    });
  });
});
