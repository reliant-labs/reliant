// Copyright (c) 2026 Reliant Labs

/**
 * The aggregate Environments (EnvironmentsAggregatePage): a projects ×
 * environments grid from ONE ListEnvironments read (ListEnvironments.projects,
 * or the org's for every project), held to the projects in scope; each cell
 * opens that environment in its project alone; the hint; and the model's
 * column order and cell states.
 */

import type { ReactNode } from "react";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient } from "@tanstack/react-query";
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, describe, expect, it, vi } from "vitest";

const nav = vi.hoisted(() => ({ navigateWithShellScope: vi.fn(), setLastPick: vi.fn() }));

vi.mock("../../../Layout/shellScopeNav", () => ({ navigateWithShellScope: nav.navigateWithShellScope }));
vi.mock("../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: (select: (state: { set: (key: string) => void }) => unknown) => select({ set: nav.setLastPick }),
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));
vi.mock("@/lib/orgScope", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/orgScope")>()),
  useOrgScope: () => ({ ready: true, orgId: "org-1", error: null, retry: () => {} }),
}));

import { DeployEnvironmentLifetime, DeployEnvironmentSchema, DeployHoldKind } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import type { ListDeployEnvironmentsRequest } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { mockTransport } from "@/lib/test-utils";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";

import type { SeveralApp } from "../../Console/severalProjects";
import { EnvironmentsAggregatePage } from "../EnvironmentsAggregatePage";
import { envCellState, environmentsGrid, orderEnvironmentNames } from "../environmentsGridModel";

const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
  { key: "p3", name: "Docs", app: "docs", deployed: false },
];

const ENVS = {
  environments: [
    { id: "e1", name: "prod", project: "shop", currentPromotionId: "pr-1", protected: true },
    { id: "e2", name: "staging", project: "shop", currentPromotionId: "pr-2" },
    { id: "e3", name: "dev", project: "blog" },
    { id: "e4", name: "prod", project: "blog", currentPromotionId: "pr-3", holds: [{ kind: DeployHoldKind.UNSPECIFIED, reason: "awaiting approval" }] },
    { id: "e5", name: "preview-pr-12", project: "blog", lifetime: DeployEnvironmentLifetime.PREVIEW, expiresAt: timestampFromMs(Date.UTC(2026, 10, 18, 16, 30)) },
    // Another project of the org, outside the shell's selection.
    { id: "e6", name: "qa", project: "other", currentPromotionId: "pr-9" },
  ],
};

function renderPage(list: (req: ListDeployEnvironmentsRequest) => unknown, mode: "many" | "all" = "many", apps: readonly SeveralApp[] = APPS) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const scope = createTransportScope({ id: "environments-aggregate-test", queryClient: client, transport: mockTransport({ "DeployService.ListEnvironments": list as never }) });
  const wrapper = ({ children }: { children: ReactNode }) => <TransportScopeProvider scope={scope}>{children}</TransportScopeProvider>;
  return render(<EnvironmentsAggregatePage page={{ kind: "environments" }} apps={apps} mode={mode} />, { wrapper });
}

afterEach(() => {
  cleanup();
  nav.navigateWithShellScope.mockClear();
  nav.setLastPick.mockClear();
});

describe("the aggregate Environments", () => {
  it("refuses an oversized selection without reading the org", () => {
    const list = vi.fn(() => ENVS);
    const apps = Array.from({ length: 51 }, (_, i) => ({ key: `p${i}`, name: `App ${i}`, app: `app-${i}` }));
    renderPage(list, "many", apps);
    expect(screen.getByTestId("aggregate-too-many")).toHaveTextContent("at most 50 projects");
    expect(list).not.toHaveBeenCalled();
    expect(screen.queryByTestId("environments-grid")).toBeNull();
  });

  it("reads one ListEnvironments for the projects and lays them out as projects × environments", async () => {
    const list = vi.fn((_req: ListDeployEnvironmentsRequest) => ENVS);
    renderPage(list);
    const grid = await screen.findByTestId("environments-grid");
    expect(list).toHaveBeenCalledTimes(1);
    expect(list.mock.calls[0]![0].projects).toEqual(["blog", "docs", "shop"]);
    // Columns in lifecycle order; the other project's qa is not in scope; previews share a column.
    const heads = within(grid).getAllByRole("columnheader").map((head) => head.textContent);
    expect(heads).toEqual(["Project", "dev", "staging", "prod", "Previews", ""]);

    // The pinned row counts, per column, the projects a release was promoted to there.
    const total = within(grid).getByTestId("aggregate-total");
    expect(within(total).getByTestId("environments-grid-total-prod")).toHaveTextContent("1 of 2 deployed");
    expect(within(total).getByTestId("environments-grid-total-prod")).toHaveTextContent("1 on hold");
    expect(within(total).getByTestId("environments-grid-total-dev")).toHaveTextContent("0 of 1 deployed");

    // The whole row opens the project's Environments page.
    const shop = screen.getByTestId("environments-grid-row-p1");
    expect(shop).toHaveAttribute("href", "/forge/p/shop/environments");
    expect(within(shop).getByTestId("environments-grid-cell-p1-prod")).toHaveTextContent("Deployed");
    expect(within(shop).getByTestId("environments-grid-cell-p1-prod")).toHaveAccessibleName("Shop prod: Deployed, protected");

    const blog = screen.getByTestId("environments-grid-row-p2");
    expect(within(blog).getByTestId("environments-grid-cell-p2-dev")).toHaveTextContent("Not deployed");
    expect(within(blog).getByTestId("environments-grid-cell-p2-prod")).toHaveTextContent("On hold");
    expect(within(blog).getByTestId("environments-grid-previews-p2")).toHaveTextContent("1 preview");
    // Docs has none: folded into one row that names it.
    expect(screen.queryByTestId("environments-grid-row-p3")).toBeNull();
    expect(screen.getByTestId("aggregate-idle-toggle")).toHaveTextContent("1 project with no environments yet");
    expect(screen.getByTestId("aggregate-idle-toggle")).toHaveTextContent("Docs");
    // What one project's page adds is a line of the subtitle, not a banner.
    expect(screen.queryByRole("note")).toBeNull();
    expect(screen.getByTestId("aggregate-more")).toHaveTextContent("One project's page shows each environment's health, its last deploy and whether its release proved good.");
  });

  it("reads the org's environments for every project, still held to the projects in scope", async () => {
    const list = vi.fn((_req: ListDeployEnvironmentsRequest) => ENVS);
    renderPage(list, "all");
    const grid = await screen.findByTestId("environments-grid");
    expect(list.mock.calls[0]![0].projects).toEqual([]);
    expect(within(grid).queryByText("qa")).toBeNull();
  });

  it("opens a project's Environments page in that project alone", async () => {
    const user = userEvent.setup();
    renderPage(() => ENVS);
    await user.click(await screen.findByTestId("environments-grid-cell-p2-dev"));
    expect(nav.setLastPick).toHaveBeenCalledWith("p2");
    expect(nav.navigateWithShellScope).toHaveBeenCalledWith(undefined, { to: "/forge/p/blog/environments" });
  });

  it("says when the reader may not read these environments", async () => {
    renderPage(() => {
      throw new ConnectError("denied", Code.PermissionDenied);
    });
    expect(await screen.findByTestId("environments-aggregate-failed-denied")).toHaveTextContent("You can't read these projects' environments");
  });
});

describe("the grid's model", () => {
  it("orders environment names along the path to production", () => {
    expect(orderEnvironmentNames(["prod", "zeta", "staging", "dev", "alpha", "prod"])).toEqual(["dev", "staging", "alpha", "zeta", "prod"]);
  });

  it("reads a hold before a promotion", () => {
    expect(envCellState({ holds: [], currentPromotionId: "" })).toBe("not-deployed");
    expect(envCellState({ holds: [], currentPromotionId: "pr" })).toBe("deployed");
    expect(envCellState({ holds: [{} as never], currentPromotionId: "pr" })).toBe("on-hold");
  });

  it("keeps only the projects in scope", () => {
    const grid = environmentsGrid([create(DeployEnvironmentSchema, { id: "x", name: "prod", project: "other" })], APPS);
    expect(grid.columns).toEqual([]);
    expect(grid.previews).toBe(false);
  });
});
