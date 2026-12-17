// Copyright (c) 2026 Reliant Labs

/** StatStrip: equal grid cells, one lead figure, deltas grey until they matter, real links. */

import { describe, expect, it } from "vitest";
import { render, screen, within } from "@testing-library/react";
import { createMemoryHistory, createRootRoute, createRouter, RouterProvider } from "@tanstack/react-router";

import StatStrip, { STAT_STRIP_GRID, type StatCell } from "../StatStrip";

function renderAt(ui: React.ReactNode) {
  const root = createRootRoute({ component: () => <>{ui}</> });
  render(<RouterProvider router={createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: ["/"] }) })} />);
}

const CELLS: StatCell[] = [
  { id: "requests", label: "Requests", hint: "Last 24 hours", figure: "1.2M", delta: { text: "+12% vs previous day", direction: "up" } },
  { id: "errors", label: "Error rate", figure: "0.31%", delta: { text: "+0.11pt vs previous day", direction: "up", significant: true } },
  { id: "p95", label: "p95 latency", figure: "182 ms", delta: { text: "+1.1ms vs previous day", direction: "up", significant: false } },
  { id: "alerts", label: "Alerts firing", figure: "1", status: "warning", statusLabel: "Firing", link: { label: "Open alerts", href: "/forge/alerts" } },
];

describe("StatStrip", () => {
  it("lays its cells out on an auto-fit grid of equal tracks, never a justify-between row", async () => {
    renderAt(<StatStrip cells={CELLS} lead testId="kpi" />);
    const strip = await screen.findByTestId("kpi");
    const grid = strip.querySelector("dl")!;
    for (const cls of STAT_STRIP_GRID.split(" ")) expect(grid.classList).toContain(cls);
    expect(STAT_STRIP_GRID).toContain("grid-cols-[repeat(auto-fit,minmax(12rem,1fr))]");
    expect(strip.innerHTML).not.toContain("justify-between");
    expect(grid.children).toHaveLength(4);
  });

  it("gives the lead cell the headline figure and the others the secondary size", async () => {
    renderAt(<StatStrip cells={CELLS} lead testId="kpi" />);
    expect((await screen.findByTestId("kpi-requests-figure")).className).toContain("text-figure");
    expect(screen.getByTestId("kpi-errors-figure").className).toContain("text-2xl");
    expect(screen.getByTestId("kpi-requests").dataset.lead).toBe("true");
    expect(screen.getByTestId("kpi-errors").dataset.lead).toBeUndefined();
  });

  it("without lead, no cell takes the headline size", async () => {
    renderAt(<StatStrip cells={CELLS} testId="kpi" />);
    expect((await screen.findByTestId("kpi-requests-figure")).className).not.toContain("text-figure");
  });

  it("colours a delta only when the caller marks it significant", async () => {
    renderAt(<StatStrip cells={CELLS} testId="kpi" />);
    const quiet = await screen.findByTestId("kpi-p95-delta");
    expect(quiet.className).toContain("text-ink-muted");
    expect(quiet.className).not.toMatch(/text-(danger|warning|success)-ink/);
    // No `significant` at all is grey too, whichever way it moved.
    expect(screen.getByTestId("kpi-requests-delta").className).toContain("text-ink-muted");
    const loud = screen.getByTestId("kpi-errors-delta");
    expect(loud.className).toContain("text-danger-ink");
    expect(loud.dataset.significant).toBe("true");
  });

  it("takes the caller's tone for a significant delta", async () => {
    renderAt(
      <StatStrip cells={[{ id: "p95", label: "p95", figure: "90 ms", delta: { text: "−40ms", direction: "down", significant: true, tone: "success" } }]} testId="kpi" />
    );
    expect((await screen.findByTestId("kpi-p95-delta")).className).toContain("text-success-ink");
  });

  it("renders a cell's link as a real link in the link ink", async () => {
    renderAt(<StatStrip cells={CELLS} testId="kpi" />);
    const link = within(await screen.findByTestId("kpi-alerts")).getByRole("link", { name: "Open alerts" });
    expect(link.getAttribute("href")).toBe("/forge/alerts");
    expect(link.className).toContain("text-primary-ink");
  });

  it("shows status as a dot beside an ink figure, never a tinted figure", async () => {
    renderAt(<StatStrip cells={CELLS} testId="kpi" />);
    const figure = await screen.findByTestId("kpi-alerts-figure");
    expect(figure.className).toContain("text-ink");
    expect(figure.className).not.toContain("warning");
    expect(within(screen.getByTestId("kpi-alerts")).getByText("Firing")).toBeTruthy();
  });

  it("holds a loading figure's place with a skeleton", async () => {
    renderAt(<StatStrip cells={[{ id: "requests", label: "Requests", figure: null }]} lead testId="kpi" />);
    expect((await screen.findByTestId("kpi-requests-loading")).getAttribute("aria-label")).toBe("Loading Requests");
    expect(screen.queryByTestId("kpi-requests-figure")).toBeNull();
  });

  it("draws a card by default and sets bare cells on the page with a fixed gap", async () => {
    renderAt(
      <>
        <StatStrip cells={CELLS} testId="card" />
        <StatStrip cells={CELLS} variant="bare" testId="bare">
          <p>chart</p>
        </StatStrip>
      </>
    );
    const card = await screen.findByTestId("card");
    expect(card.className).toContain("rounded-xl");
    expect(card.className).toContain("border-border");
    const bare = screen.getByTestId("bare");
    expect(bare.className).not.toContain("border");
    // The gap between cells is at most 2rem (gap-x-8): wide screens widen cells, not gaps.
    expect(bare.querySelector("dl")!.className).toContain("gap-x-8");
    expect(within(bare).getByText("chart")).toBeTruthy();
  });
});
