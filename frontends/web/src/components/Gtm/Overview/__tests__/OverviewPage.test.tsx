// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Overview over GtmService (a mock transport): the counts from the list
 * reads alone, what awaits a person's decision (proposed strategies, items in
 * review), the next five dated posts and emails, and the first-run pointer.
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { cleanup, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { GtmCampaignSchema, GtmCampaignStatus, GtmItemFormat, GtmItemSchema, GtmItemStatus, GtmStrategySchema, GtmStrategySource, GtmStrategyStatus } from "@/gen/reliant/v1/gtm_pb";

import { renderGtm, TEST_ORG } from "../../shared/__tests__/gtmHarness";
import { nextItems, OverviewView, overviewCounts, startOfWeek } from "../OverviewPage";

vi.mock("@/lib/toast-manager", () => ({ toast: { warning: vi.fn(), error: vi.fn(), info: vi.fn(), success: vi.fn() } }));

afterEach(() => cleanup());

const DAY = 24 * 3_600_000;
const now = new Date(2026, 10, 25, 12, 0); // a Wednesday
const at = (offsetDays: number) => timestampFromDate(new Date(now.getTime() + offsetDays * DAY));
const strategy = (id: string, status: GtmStrategyStatus, name = id) => create(GtmStrategySchema, { id, orgId: TEST_ORG, name, status, source: GtmStrategySource.AGENT, revision: 1 });
const item = (id: string, status: GtmItemStatus, offsetDays?: number) =>
  create(GtmItemSchema, { id, orgId: TEST_ORG, title: `Item ${id}`, format: GtmItemFormat.SHORT_POST, status, revision: 1, ...(offsetDays === undefined ? {} : { scheduledAt: at(offsetDays) }) });

describe("the overview's model", () => {
  it("starts the week on Monday", () => {
    expect(startOfWeek(now)).toEqual(new Date(2026, 10, 23));
    expect(startOfWeek(new Date(2026, 10, 29, 23))).toEqual(new Date(2026, 10, 23)); // Sunday
  });

  it("counts strategies by status, active campaigns, items in review and this week's schedule", () => {
    const counts = overviewCounts(
      [strategy("a", GtmStrategyStatus.PROPOSED), strategy("b", GtmStrategyStatus.PROPOSED), strategy("c", GtmStrategyStatus.ACTIVE), strategy("d", GtmStrategyStatus.DONE), strategy("e", GtmStrategyStatus.REJECTED)],
      [create(GtmCampaignSchema, { id: "c1", status: GtmCampaignStatus.ACTIVE }), create(GtmCampaignSchema, { id: "c2", status: GtmCampaignStatus.DRAFT })],
      [item("r1", GtmItemStatus.REVIEW)],
      // Monday (past), today, Sunday, and next Monday.
      [item("w1", GtmItemStatus.SENT, -2), item("w2", GtmItemStatus.SCHEDULED, 0.1), item("w3", GtmItemStatus.DRAFT, 4.4), item("w4", GtmItemStatus.DRAFT, 5)],
      now,
    );
    expect(counts).toEqual({ proposed: 2, active: 1, done: 1, campaignsActive: 1, inReview: 1, scheduledThisWeek: 3 });
  });

  it("lists the next five dated items not yet out, soonest first", () => {
    const dated = [item("x", GtmItemStatus.DRAFT, 3), item("past", GtmItemStatus.DRAFT, -1), item("out", GtmItemStatus.PUBLISHED, 1), item("a", GtmItemStatus.REVIEW, 1), ...[2, 4, 5, 6, 7].map((d) => item(`d${d}`, GtmItemStatus.APPROVED, d))];
    expect(nextItems(dated, now).map((i) => i.id)).toEqual(["a", "d2", "x", "d4", "d5"]);
  });
});

describe("OverviewView", () => {
  const proposal = create(GtmStrategySchema, { ...strategy("s1", GtmStrategyStatus.PROPOSED, "Host a tasting night"), source: GtmStrategySource.HUMAN });
  const reads = (strategies = [proposal, strategy("s2", GtmStrategyStatus.ACTIVE, "Subscriber growth")]) => ({
    "GtmService.ListStrategies": { response: { strategies } },
    "GtmService.ListCampaigns": { response: { campaigns: [create(GtmCampaignSchema, { id: "c1", orgId: TEST_ORG, name: "Launch", status: GtmCampaignStatus.ACTIVE })] } },
    "GtmService.ListItems": (req: unknown) => {
      const r = req as { status?: GtmItemStatus };
      if (r.status === GtmItemStatus.REVIEW) return { items: [create(GtmItemSchema, { ...item("r1", GtmItemStatus.REVIEW), title: "Launch thread" })] };
      return { items: [create(GtmItemSchema, { ...item("n1", GtmItemStatus.SCHEDULED), title: "Monday newsletter", scheduledAt: timestampFromDate(new Date(Date.now() + DAY)) })] };
    },
    "GtmService.ListChannels": { response: { channels: [] } },
  });

  it("shows the counts, what awaits a decision, and what's next", async () => {
    renderGtm(<OverviewView />, reads(), { path: "/gtm" });
    const counts = await screen.findByTestId("gtm-overview-counts");
    expect(within(counts).getByRole("link", { name: "Active strategies: 1" })).toHaveAttribute("href", "/gtm/strategy?tab=active");
    expect(within(counts).getByRole("link", { name: "Active campaigns: 1" })).toBeInTheDocument();
    expect(within(counts).getByRole("link", { name: "In review: 1" })).toBeInTheDocument();
    expect(within(counts).getByText("1 proposed · 0 done")).toBeInTheDocument();
    const decisions = screen.getByTestId("gtm-overview-decisions");
    expect(within(decisions).getByRole("link", { name: "Host a tasting night" })).toHaveAttribute("href", "/gtm/strategy?strategy=s1");
    expect(within(decisions).getByText("Person")).toBeInTheDocument();
    expect(within(decisions).getByRole("button", { name: "Launch thread" })).toBeInTheDocument();
    expect(within(screen.getByTestId("gtm-overview-next")).getByRole("button", { name: "Monday newsletter" })).toBeInTheDocument();
    expect(screen.queryByTestId("gtm-overview-start")).not.toBeInTheDocument();
  });

  it("points a new org at Strategies", async () => {
    renderGtm(<OverviewView />, reads([]), { path: "/gtm" });
    const start = await screen.findByTestId("gtm-overview-start");
    expect(within(start).getByRole("link", { name: "Go to Strategies" })).toHaveAttribute("href", "/gtm/strategy");
  });
});
