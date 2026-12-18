// Copyright (c) 2025 Reliant Labs
import { describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { PanelReadCost } from "@/services/controlPlane/observability/types";
import { costVerdict, HEAVY_PANEL_BYTES, refreshIntervalOf, SLOW_PANEL_MS } from "@/services/controlPlane/observability/panelCost";
import { createFixtureApi, FIXTURE_ENVS, FIXTURE_PROJECT } from "../../__fixtures__/fixtureApi";
import { renderWithApi } from "../../__tests__/obsTestUtils";
import { DashboardView, type DashboardHrefs } from "../DashboardView";
import { PanelCostBadge, PanelCostLine } from "../PanelCost";

vi.mock("uplot", async () => (await import("../../__tests__/obsMocks")).obsMocks.uplot());

const GiB = 1024 ** 3;
const cheap: PanelReadCost = { readRows: 12_000, readBytes: 3 * 1024 ** 2, elapsedMs: 420, statements: 1, cached: false, computedAtMs: 0 };
const incident: PanelReadCost = { readRows: 31_000_000, readBytes: 4.5 * GiB, elapsedMs: 21_000, statements: 1, cached: false, computedAtMs: 0 };

describe("a panel read's cost verdict", () => {
  it("is slow past 3s, heavy past 1 GiB, and nothing otherwise or when unknown", () => {
    expect(costVerdict(undefined)).toBeNull();
    expect(costVerdict(cheap)).toBeNull();
    expect(costVerdict({ ...cheap, elapsedMs: SLOW_PANEL_MS })).toBeNull();
    expect(costVerdict({ ...cheap, elapsedMs: SLOW_PANEL_MS + 1 })).toEqual({ slow: true, heavy: false });
    expect(costVerdict({ ...cheap, readBytes: HEAVY_PANEL_BYTES + 1 })).toEqual({ slow: false, heavy: true });
    expect(costVerdict(incident)).toEqual({ slow: true, heavy: true });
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
    expect(badge.getAttribute("title")).toMatch(/4\.5 GB \(31M rows\) in 21s.*took over 3s and read over 1 GB.*Narrow the range or rewrite the query/);
    await userEvent.click(screen.getByRole("button", { name: "Refresh Errors" }));
    expect(onRefresh).toHaveBeenCalledOnce();
  });

  it("calls a fast but heavy read a heavy panel", () => {
    render(<PanelCostBadge cost={{ ...incident, elapsedMs: 900 }} title="Errors" onRefresh={vi.fn()} refreshing={false} testId="cost" />);
    expect(screen.getByTestId("cost")).toHaveTextContent("Heavy panel");
  });
});

describe("PanelCostLine (the editor's preview)", () => {
  it("always says what the read cost, and warns when it was costly", () => {
    const { rerender } = render(<PanelCostLine cost={{ ...cheap, cached: true }} />);
    expect(screen.getByTestId("panel-drawer-preview-cost")).toHaveTextContent("Read 3 MB (12k rows) in 420ms · cached");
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

  it("badges the panel and re-reads it on demand", async () => {
    const base = createFixtureApi();
    const queried = vi.fn();
    let costly = "";
    const api = {
      ...base,
      queryPanel: async (req: Parameters<typeof base.queryPanel>[0]) => {
        queried(req.panel.id);
        costly ||= req.panel.id;
        const result = await base.queryPanel(req);
        return req.panel.id === costly ? { ...result, cost: incident } : { ...result, cost: cheap };
      },
    };
    renderWithApi(
      api,
      <DashboardView project={FIXTURE_PROJECT} dashRef={{ kind: "release", projectId: FIXTURE_PROJECT, key: "checkout" }} env="prod" environments={FIXTURE_ENVS} search={{}} onSearch={vi.fn()}
        onEnvChange={vi.fn()} hrefs={hrefs} navigateTo={vi.fn()} />
    );
    await waitFor(() => expect(costly).not.toBe(""));
    const badge = await screen.findByTestId(`dashboard-panel-cost-${costly}`);
    expect(badge).toHaveTextContent("Slow panel");
    expect(screen.getAllByText(/Slow panel|Heavy panel/)).toHaveLength(1);
    const before = queried.mock.calls.filter(([id]) => id === costly).length;
    await userEvent.click(screen.getByTestId(`dashboard-panel-cost-${costly}-refresh`));
    await waitFor(() => expect(queried.mock.calls.filter(([id]) => id === costly).length).toBeGreaterThan(before));
  });
});
