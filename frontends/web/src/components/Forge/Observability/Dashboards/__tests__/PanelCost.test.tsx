// Copyright (c) 2025 Reliant Labs
import { describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { PanelReadCost } from "@/services/controlPlane/observability/types";
import { costVerdict, HEAVY_PANEL_BYTES, HEAVY_PANEL_ROWS, refreshIntervalOf, SLOW_PANEL_MS } from "@/services/controlPlane/observability/panelCost";
import { createFixtureApi, FIXTURE_ENVS, FIXTURE_PROJECT } from "../../__fixtures__/fixtureApi";
import { renderWithApi } from "../../__tests__/obsTestUtils";
import { DashboardView, type DashboardHrefs } from "../DashboardView";
import { PanelCostBadge, PanelCostLine } from "../PanelCost";

vi.mock("uplot", async () => (await import("../../__tests__/obsMocks")).obsMocks.uplot());

const GiB = 1024 ** 3;
const cheap: PanelReadCost = { readRows: 12_000, readBytes: 3 * 1024 ** 2, elapsedMs: 420, statements: 1, cached: false, computedAtMs: 0 };
// The 2026-12-17 product-errors panel: ordinary rows, a map lookup per row, cancelled near the 14s budget.
const incident: PanelReadCost = { readRows: 31_000_000, readBytes: 4.5 * GiB, elapsedMs: 21_000, statements: 1, cached: false, computedAtMs: 0 };
// A Speed Insights panel: 125M rows, fast enough not to be slow.
const wide: PanelReadCost = { readRows: 125_000_000, readBytes: 3.9 * GiB, elapsedMs: 2_400, statements: 1, cached: false, computedAtMs: 0 };

describe("a panel read's cost verdict", () => {
  it("is slow past 3s, heavy past 100M rows or 10 GiB, and nothing otherwise or when unknown", () => {
    expect(costVerdict(undefined)).toBeNull();
    expect(costVerdict(cheap)).toBeNull();
    expect(costVerdict({ ...cheap, elapsedMs: SLOW_PANEL_MS })).toBeNull();
    expect(costVerdict({ ...cheap, elapsedMs: SLOW_PANEL_MS + 1 })).toEqual({ slow: true, heavy: false });
    expect(costVerdict({ ...cheap, readRows: HEAVY_PANEL_ROWS + 1 })).toEqual({ slow: false, heavy: true });
    expect(costVerdict({ ...cheap, readBytes: HEAVY_PANEL_BYTES + 1 })).toEqual({ slow: false, heavy: true });
    // ClickHouse#124553 inflates a map lookup's bytes up to 35x: a few GiB from an ordinary panel is not heavy.
    expect(costVerdict({ ...cheap, readRows: 25_000_000, readBytes: 8 * GiB })).toBeNull();
    expect(costVerdict(incident)).toEqual({ slow: true, heavy: false });
    expect(costVerdict({ ...wide, elapsedMs: 6_000, readBytes: 12 * GiB })).toEqual({ slow: true, heavy: true });
  });

  it("stops a costly panel's auto-refresh, and only a costly one's", () => {
    expect(refreshIntervalOf(cheap, 60_000)).toBe(60_000);
    expect(refreshIntervalOf(undefined, 60_000)).toBe(60_000);
    expect(refreshIntervalOf(incident, 60_000)).toBe(false);
    // A cached answer reports the read that filled the cache: still costly.
    expect(refreshIntervalOf({ ...incident, cached: true }, 60_000)).toBe(false);
  });
});

describe("PanelCostBadge", () => {
  it("says nothing about a cheap read", () => {
    render(<PanelCostBadge cost={cheap} title="Errors" onRefresh={vi.fn()} refreshing={false} testId="cost" />);
    expect(screen.queryByTestId("cost")).not.toBeInTheDocument();
  });

  it("marks a slow panel with what it read, what to do, and an on-demand refresh", async () => {
    const onRefresh = vi.fn();
    render(<PanelCostBadge cost={incident} title="Errors" onRefresh={onRefresh} refreshing={false} testId="cost" />);
    const badge = screen.getByTestId("cost");
    expect(badge).toHaveTextContent("Slow panel");
    expect(badge.getAttribute("title")).toMatch(/31M rows \(4\.5 GB\) in 21s: it took over 3s\. Narrow the range or rewrite the query/);
    await userEvent.click(screen.getByRole("button", { name: "Refresh Errors" }));
    expect(onRefresh).toHaveBeenCalledOnce();
  });

  it("calls a fast but heavy read a heavy panel, and says which limit it passed", () => {
    render(<PanelCostBadge cost={wide} title="Speed" onRefresh={vi.fn()} refreshing={false} testId="cost" />);
    const badge = screen.getByTestId("cost");
    expect(badge).toHaveTextContent("Heavy panel");
    expect(badge.getAttribute("title")).toMatch(/125M rows \(3\.9 GB\) in 2\.4s: it read over 100M rows\./);
  });
});

describe("PanelCostLine (the editor's preview)", () => {
  it("always says what the read cost, and warns when it was costly", () => {
    const { rerender } = render(<PanelCostLine cost={{ ...cheap, cached: true }} />);
    expect(screen.getByTestId("panel-drawer-preview-cost")).toHaveTextContent("Read 12k rows (3 MB) in 420ms · cached");
    rerender(<PanelCostLine cost={incident} />);
    expect(screen.getByTestId("panel-drawer-preview-cost")).toHaveTextContent(/Slow panel: .*Narrow the range/);
    rerender(<PanelCostLine cost={undefined} />);
    expect(screen.queryByTestId("panel-drawer-preview-cost")).not.toBeInTheDocument();
  });
});

describe("a dashboard with a costly panel", () => {
  const hrefs: DashboardHrefs = {
    logs: () => "/logs",
    traces: () => "/traces",
    workload: (name) => `/workloads/${name}`,
    list: "/dashboards",
    release: (v) => `/releases/${v}`,
    trace: (id) => `/trace/${id}`,
    dashboard: (ref) => `/d/${ref.kind}/${ref.key}`,
  };

  it("refreshes a costly panel exactly once per badge click with comparison off and no trend or subtitle", async () => {
    const base = createFixtureApi();
    const queried = vi.fn();
    let costly = "";
    const api = {
      ...base,
      queryPanel: async (req: Parameters<typeof base.queryPanel>[0]) => {
        expect(req.panel.trendSql).toBeFalsy();
        expect(req.panel.subtitleSql).toBeFalsy();
        queried(req.panel.id);
        costly ||= req.panel.id;
        const result = await base.queryPanel(req);
        return req.panel.id === costly ? { ...result, cost: incident } : { ...result, cost: cheap };
      },
    };
    renderWithApi(
      api,
      <DashboardView project={FIXTURE_PROJECT} dashRef={{ kind: "release", projectId: FIXTURE_PROJECT, key: "checkout" }} env="prod" environments={FIXTURE_ENVS} search={{ compare: "off" }} onSearch={vi.fn()}
        onEnvChange={vi.fn()} hrefs={hrefs} navigateTo={vi.fn()} />
    );
    await waitFor(() => expect(costly).not.toBe(""));
    const badge = await screen.findByTestId(`dashboard-panel-cost-${costly}`);
    expect(badge).toHaveTextContent("Slow panel");
    expect(screen.getAllByText(/Slow panel|Heavy panel/)).toHaveLength(1);
    const refresh = screen.getByTestId(`dashboard-panel-cost-${costly}-refresh`);
    for (let click = 0; click < 2; click++) {
      const before = queried.mock.calls.filter(([id]) => id === costly).length;
      await userEvent.click(refresh);
      await waitFor(() => expect(refresh).toBeEnabled());
      expect(queried.mock.calls.filter(([id]) => id === costly)).toHaveLength(before + 1);
    }
  });
});
