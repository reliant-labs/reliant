// Copyright (c) 2026 Reliant Labs

/**
 * The aggregate Experiments (ExperimentsAggregatePage): one ListChanges
 * listing over ListChanges.projects, in the server's order, each row naming
 * its project (Change.project) and its environment (from the one
 * ListEnvironments read), what one project's page adds, and the not-available and
 * no-access states.
 */

import type { ReactNode } from "react";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient } from "@tanstack/react-query";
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
  useRouteOrgIdOverride: () => "org-1",
}));

import type { ListChangesRequest } from "@/gen/controlplane/services/changes/v1/changes_pb";
import type { ListDeployEnvironmentsRequest } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { mockTransport } from "@/lib/test-utils";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";

import { ExperimentsAggregatePage } from "../ExperimentsAggregatePage";

const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
];

const ENVS = {
  environments: [
    { id: "env-shop-prod", name: "prod", project: "shop" },
    { id: "env-blog-staging", name: "staging", project: "blog" },
  ],
};

const CHANGES = {
  changes: [
    { id: "chg-2", orgId: "org-1", environmentId: "env-blog-staging", key: "new-feed", description: "The new feed", project: "blog" },
    { id: "chg-1", orgId: "org-1", environmentId: "env-shop-prod", key: "fast-checkout", description: "", project: "shop" },
  ],
  nextPageToken: "",
};

function renderPage({ list, envs = () => ENVS, mode = "many" }: { list: (req: ListChangesRequest) => unknown; envs?: (req: ListDeployEnvironmentsRequest) => unknown; mode?: "many" | "all" }) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const transport = mockTransport({ "ChangesService.ListChanges": list as never, "DeployService.ListEnvironments": envs as never });
  const scope = createTransportScope({ id: "experiments-aggregate-test", queryClient: client, transport });
  const wrapper = ({ children }: { children: ReactNode }) => <TransportScopeProvider scope={scope}>{children}</TransportScopeProvider>;
  return render(<ExperimentsAggregatePage page={{ kind: "experiments" }} apps={APPS} mode={mode} />, { wrapper });
}

afterEach(() => {
  cleanup();
  nav.navigateWithShellScope.mockClear();
  nav.setLastPick.mockClear();
});

describe("the aggregate Experiments", () => {
  it("lists every project's changes in the server's order, with project and environment, each opening its change", async () => {
    const list = vi.fn((_req: ListChangesRequest) => CHANGES);
    renderPage({ list });
    const table = await screen.findByTestId("experiments-aggregate-list");
    expect(list.mock.calls[0]![0].projects).toEqual(["blog", "shop"]);
    expect(list.mock.calls[0]![0].project).toBeUndefined();
    const rows = within(table).getAllByRole("listitem");
    expect(rows.map((row) => within(row).getByTestId("merged-row-project").textContent)).toEqual(["Blog", "Shop"]);
    expect(within(rows[0]!).getByText("new-feed")).toBeInTheDocument();
    expect(await within(rows[0]!).findByText("staging")).toBeInTheDocument();
    expect(within(rows[1]!).getByText("prod")).toBeInTheDocument();
    expect(rows[1]).toHaveAttribute("href", "/forge/p/shop/experiments/chg-1");
    expect(screen.queryByRole("note")).toBeNull();
    expect(screen.getByTestId("aggregate-more")).toHaveTextContent("One project's page starts a new change and narrows the list to one environment.");
  });

  it("reads every page, and asks the org's changes for every project", async () => {
    const list = vi.fn((req: ListChangesRequest) => (req.pageToken ? { changes: [CHANGES.changes[1]], nextPageToken: "" } : { changes: [CHANGES.changes[0]], nextPageToken: "p2" }));
    renderPage({ list, mode: "all" });
    const table = await screen.findByTestId("experiments-aggregate-list");
    expect(within(table).getAllByRole("listitem")).toHaveLength(2);
    expect(list.mock.calls.map(([req]) => [req.projects, req.pageToken])).toEqual([
      [[], ""],
      [[], "p2"],
    ]);
  });

  it("drills into the change's project alone", async () => {
    const user = userEvent.setup();
    renderPage({ list: () => CHANGES });
    await user.click(await screen.findByTestId("experiments-aggregate-row-chg-2"));
    expect(nav.setLastPick).toHaveBeenCalledWith("p2");
    expect(nav.navigateWithShellScope).toHaveBeenCalledWith(undefined, { to: "/forge/p/blog/experiments/chg-2" });
  });

  it.each(["many", "all"] as const)("gates an older server's unlabeled answer in %s mode rather than claiming it is complete", async (mode) => {
    renderPage({ list: () => ({ changes: CHANGES.changes.map((change) => ({ ...change, project: "" })), nextPageToken: "" }), mode });
    expect(await screen.findByTestId("experiments-aggregate-incomplete")).toHaveTextContent("Select one project to see its changes.");
    expect(screen.queryByTestId("experiments-aggregate-empty")).not.toBeInTheDocument();
    expect(screen.queryByTestId("experiments-aggregate-list")).not.toBeInTheDocument();
  });

  it.each([false, true])("gates an unfiltered bounded page without a continuation token (selected rows present: %s)", async (includeSelected) => {
    renderPage({
      list: () => ({
        changes: [...(includeSelected ? CHANGES.changes : []), { ...CHANGES.changes[0], id: "unrelated", project: "other" }],
        nextPageToken: "",
      }),
    });
    expect(await screen.findByTestId("experiments-aggregate-incomplete")).toHaveTextContent("The changes list may be incomplete");
    expect(screen.queryByTestId("experiments-aggregate-empty")).not.toBeInTheDocument();
    expect(screen.queryByTestId("experiments-aggregate-list")).not.toBeInTheDocument();
  });

  it("still shows a genuinely empty listing", async () => {
    renderPage({ list: () => ({ changes: [], nextPageToken: "" }) });
    expect(await screen.findByTestId("experiments-aggregate-empty")).toBeInTheDocument();
  });

  it("says Experiments are not available on a control plane without Forge Changes", async () => {
    renderPage({
      list: () => {
        throw new ConnectError("unknown service", Code.Unimplemented);
      },
    });
    expect(await screen.findByTestId("experiments-aggregate-unavailable")).toHaveTextContent("Experiments aren't available here yet");
  });

  it("says when the reader may not read these changes", async () => {
    renderPage({
      list: () => {
        throw new ConnectError("denied", Code.PermissionDenied);
      },
    });
    expect(await screen.findByTestId("experiments-aggregate-failed-denied")).toHaveTextContent("You can't read these projects' changes");
  });
});
