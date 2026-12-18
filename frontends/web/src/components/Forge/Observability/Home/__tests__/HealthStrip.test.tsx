// Copyright (c) 2026 Reliant Labs

/** The Overview health band: one StatStrip grid led by Requests, the chart under it, deltas grey until they cross a threshold. */

import { describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";

import type { PanelResult } from "@/services/controlPlane/observability/types";

import { STAT_STRIP_GRID } from "../../../Console/parts/StatStrip";
import { DELTA_THRESHOLDS, errorRateRiseMatters, HealthStripView, p95RiseMatters } from "../HealthStrip";

// uPlot measures the screen on import; the chart itself is not under test here.
vi.mock("../../charts/UPlotChart", () => ({ UPlotChart: ({ label }: { label: string }) => <figure aria-label={label} /> }));

function totals(requests: number, errors: number, p95: number): PanelResult {
  const series = [
    { label: "requests", value: requests },
    { label: "errors", value: errors },
    { label: "p95", value: p95 },
  ].map((s) => ({ ...s, group: {}, timestamps: [], values: [] }));
  return { series, rows: [], columns: [], funnelSteps: [], issues: [], sessions: [] } as unknown as PanelResult;
}

function renderStrip(now: PanelResult, before: PanelResult, firing = 0, beside?: React.ReactNode) {
  const root = createRootRoute({
    component: () => (
      <HealthStripView
        totals={{ data: now, isLoading: false, error: null }}
        previous={before}
        trend={{ data: undefined, isLoading: false, error: null }}
        markers={[]}
        firing={firing}
        firingDetail={firing ? "HighErrorRate · 26m" : null}
        firingCounts={() => []}
        range="24h"
        alertsHref="/forge/p/shop/alerts"
        beside={beside}
      />
    ),
  });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);
}

describe("DELTA_THRESHOLDS", () => {
  it("colours an error rate's rise of 0.5pt, or a doubling past a 0.05pt floor", () => {
    expect(DELTA_THRESHOLDS.errorRate).toMatchObject({ points: 0.005, ratio: 2, minPoints: 0.0005 });
    expect(errorRateRiseMatters(0.01, 0.015)).toBe(true); // +0.5pt
    expect(errorRateRiseMatters(0.01, 0.014)).toBe(false); // +0.4pt, ×1.4
    expect(errorRateRiseMatters(0.0009, 0.002)).toBe(true); // +0.11pt on a 0.2% rate: more than doubled
    expect(errorRateRiseMatters(0.003, 0.0032)).toBe(false); // +0.02pt
    expect(errorRateRiseMatters(0, 0.0001)).toBe(false); // one stray error doubles nothing that matters
  });

  it("colours a p95 rise only when it is both 10% and 50ms", () => {
    expect(DELTA_THRESHOLDS.p95).toMatchObject({ ratio: 0.1, ms: 50 });
    expect(p95RiseMatters(180, 181.1)).toBe(false); // +1.1ms
    expect(p95RiseMatters(100, 140)).toBe(false); // +40%, but 40ms
    expect(p95RiseMatters(600, 655)).toBe(false); // +55ms, but 9%
    expect(p95RiseMatters(180, 240)).toBe(true);
  });
});

describe("HealthStripView", () => {
  it("lays the four figures on one StatStrip grid, Requests leading, the chart under the whole strip", async () => {
    renderStrip(totals(10_000, 20, 181.1), totals(10_000, 9, 180));
    const strip = await screen.findByTestId("observability-strip");
    const grid = strip.querySelector("dl")!;
    for (const cls of STAT_STRIP_GRID.split(" ")) expect(grid.classList).toContain(cls);
    expect([...grid.children].map((cell) => (cell as HTMLElement).dataset.testid)).toEqual([
      "observability-strip-requests",
      "observability-strip-error-rate",
      "observability-strip-p95",
      "observability-strip-alerts",
    ]);
    expect(screen.getByTestId("observability-strip-requests").dataset.lead).toBe("true");
    expect(screen.getByTestId("observability-strip-requests-figure").className).toContain("text-figure");
    expect(screen.getByTestId("observability-strip-p95-figure").className).toContain("text-2xl");
    // The chart is the strip's own child, after the grid: nothing sits between them.
    const chart = within(strip).getByTestId("observability-strip-chart");
    expect(grid.compareDocumentPosition(chart) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("puts `beside` next to the chart on the Overview's 12 columns, and the chart alone takes the row without it", async () => {
    renderStrip(totals(10_000, 20, 180), totals(10_000, 20, 180), 0, <section data-testid="by-app" />);
    const split = await screen.findByTestId("observability-strip-split");
    expect(split).toHaveClass("xl:grid-cols-12");
    const [chartCell, besideCell] = [...split.children] as HTMLElement[];
    expect(chartCell).toContainElement(screen.getByTestId("observability-strip-chart"));
    expect(chartCell).toHaveClass("xl:col-span-8", "@min-[1760px]:col-span-9");
    expect(besideCell).toContainElement(screen.getByTestId("by-app"));
    expect(besideCell).toHaveClass("xl:col-span-4", "@min-[1760px]:col-span-3");
  });

  it("draws no split without `beside`", async () => {
    renderStrip(totals(10_000, 20, 180), totals(10_000, 20, 180));
    await screen.findByTestId("observability-strip-chart");
    expect(screen.queryByTestId("observability-strip-split")).toBeNull();
  });

  it("keeps a +1.1ms p95 grey and colours a doubled error rate", async () => {
    renderStrip(totals(10_000, 20, 181.1), totals(10_000, 9, 180));
    const p95 = await screen.findByTestId("observability-strip-p95-delta");
    expect(p95.textContent).toContain("+1.1ms vs previous day");
    expect(p95.className).toContain("text-ink-muted");
    expect(p95.dataset.significant).toBeUndefined();
    const errors = screen.getByTestId("observability-strip-error-rate-delta");
    expect(errors.textContent).toContain("+0.11pt vs previous day");
    expect(errors.className).toContain("text-danger-ink");
  });

  it("colours a fall past the same bar as good news, and never colours requests", async () => {
    renderStrip(totals(20_000, 100, 120), totals(10_000, 200, 300));
    expect((await screen.findByTestId("observability-strip-error-rate-delta")).className).toContain("text-success-ink");
    expect(screen.getByTestId("observability-strip-p95-delta").className).toContain("text-success-ink");
    const requests = screen.getByTestId("observability-strip-requests-delta");
    expect(requests.textContent).toContain("+100% vs previous day");
    expect(requests.className).toContain("text-ink-muted");
  });

  it("shows firing alerts as a dot beside an ink figure, with a real link to the alerts", async () => {
    renderStrip(totals(10_000, 20, 180), totals(10_000, 20, 180), 2);
    const alerts = await screen.findByTestId("observability-strip-alerts");
    expect(screen.getByTestId("observability-strip-alerts-figure").className).not.toContain("warning");
    expect(within(alerts).getByText("HighErrorRate · 26m")).toBeTruthy();
    expect(within(alerts).getByRole("link", { name: "Open alerts" }).getAttribute("href")).toBe("/forge/p/shop/alerts");
  });
});
