// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Overview's first-run guide: steps 1–3 tick themselves from the reads,
 * step 4 asks the agent for the two workflows (drafts only), and the guide
 * hides only once 1–3 are done and the person hides it.
 */

import { cleanup, fireEvent, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { FIRST_WORKFLOWS_PROMPT, FirstRunGuide, showFirstRunGuide } from "../FirstRunGuide";

vi.mock("@/lib/toast-manager", () => ({ toast: { warning: vi.fn(), error: vi.fn(), info: vi.fn(), success: vi.fn() } }));

afterEach(() => {
  cleanup();
  window.localStorage.clear();
});

const reads = ({ positioning = 0, sources = 0, campaigns = 0 } = {}) => ({
  "GtmService.GetPositioning": { response: { positioning: { orgId: TEST_ORG, revision: positioning } } },
  "GtmService.GetFirstPartySources": { response: { sources: { orgId: TEST_ORG, revision: sources } } },
  "GtmService.ListCampaigns": { response: { campaigns: Array.from({ length: campaigns }, (_, i) => ({ id: `c${i}`, orgId: TEST_ORG, name: "Launch" })) } },
});

describe("showFirstRunGuide", () => {
  it("shows until the first three steps are done and the person hides it", () => {
    expect(showFirstRunGuide({ positioning: false, sources: true, campaign: true }, true)).toBe(true);
    expect(showFirstRunGuide({ positioning: true, sources: true, campaign: true }, false)).toBe(true);
    expect(showFirstRunGuide({ positioning: true, sources: true, campaign: true }, true)).toBe(false);
  });
});

describe("FirstRunGuide", () => {
  it("lists the four steps for a new org, with step 4 an ask for drafts only", async () => {
    renderGtm(<FirstRunGuide orgId={TEST_ORG} />, reads(), { path: "/gtm" });
    const guide = await screen.findByTestId("gtm-first-run");
    expect(within(guide).getByText(/no repository, machine or Slack/)).toBeInTheDocument();
    expect(within(screen.getByTestId("gtm-first-run-step-1")).getByRole("link", { name: "Positioning" })).toHaveAttribute("href", "/gtm/positioning");
    expect(within(screen.getByTestId("gtm-first-run-step-3")).getByRole("link", { name: "Campaigns" })).toHaveAttribute("href", "/gtm/campaigns");
    expect(within(screen.getByTestId("gtm-first-run-step-4")).getByRole("button", { name: "Set up these workflows" })).toBeInTheDocument();
    expect(screen.queryByTestId("gtm-first-run-hide")).not.toBeInTheDocument();
    expect(FIRST_WORKFLOWS_PROMPT).toContain("get_gtm_workflow_template (keys drafter and founder-reminders)");
    expect(FIRST_WORKFLOWS_PROMPT).toContain("never enable them");
  });

  it("ticks the steps the reads show done, and once 1–3 are, can be hidden for this org", async () => {
    const { unmount } = renderGtm(<FirstRunGuide orgId={TEST_ORG} />, reads({ positioning: 2, sources: 1, campaigns: 1 }), { path: "/gtm" });
    await screen.findByTestId("gtm-first-run");
    for (const n of [1, 2, 3]) expect(screen.getByTestId(`gtm-first-run-step-${n}`)).toHaveAttribute("data-done", "true");
    expect(screen.getByTestId("gtm-first-run-step-4")).not.toHaveAttribute("data-done");
    fireEvent.click(screen.getByTestId("gtm-first-run-hide"));
    expect(screen.queryByTestId("gtm-first-run")).not.toBeInTheDocument();
    unmount();
    renderGtm(<FirstRunGuide orgId={TEST_ORG} />, reads({ positioning: 2, sources: 1, campaigns: 1 }), { path: "/gtm" });
    // Every read answers, and the guide stays hidden.
    await new Promise((r) => setTimeout(r, 50));
    expect(screen.queryByTestId("gtm-first-run")).not.toBeInTheDocument();
  });

  it("shows nothing when a read fails, rather than claim a step is still to do", async () => {
    const { "GtmService.GetFirstPartySources": _, ...partial } = reads();
    renderGtm(<FirstRunGuide orgId={TEST_ORG} />, partial, { path: "/gtm" });
    await new Promise((r) => setTimeout(r, 50));
    expect(screen.queryByTestId("gtm-first-run")).not.toBeInTheDocument();
  });
});
