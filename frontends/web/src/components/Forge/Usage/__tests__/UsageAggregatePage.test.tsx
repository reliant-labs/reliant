// Copyright (c) 2026 Reliant Labs

/**
 * The aggregate Usage page (UsageAggregatePage): one ListOrganizationUsage
 * read grouped by project for the period, the selected projects' rows
 * highest cost first, the org-level line kept apart, the period choice, and
 * the states: no usage, no access, a failure.
 */

import type { ReactNode } from "react";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { ListOrganizationUsageResponseSchema } from "@/gen/controlplane/services/billing/v1/billing_pb";
import type { OrganizationUsage, OrganizationUsageRequest } from "@/services/controlPlane/observability/organizationUsageApi";

const state = vi.hoisted(() => ({
  search: {} as Record<string, unknown>,
  navigate: vi.fn(),
  requests: [] as (OrganizationUsageRequest | null)[],
  usage: { data: undefined, error: null, isFetching: false, refetch: vi.fn() } as { data: unknown; error: unknown; isFetching: boolean; refetch: () => unknown },
}));

vi.mock("@tanstack/react-router", () => ({ useSearch: () => state.search, useNavigate: () => state.navigate }));
vi.mock("@/components/forge-ui/link", () => ({
  default: ({ href, children, ...rest }: { href: string; children: ReactNode }) => (
    <a href={href} {...rest}>
      {children}
    </a>
  ),
}));
vi.mock("@/hooks/observability-queries", () => ({ useObservabilityOrg: () => ({ orgId: "org-1" }) }));
vi.mock("@/hooks/organization-usage-queries", () => ({
  useOrganizationUsage: (req: OrganizationUsageRequest | null) => {
    state.requests.push(req);
    return state.usage;
  },
}));
vi.mock("../../../Layout/shellScopeNav", () => ({ navigateWithShellScope: vi.fn() }));
vi.mock("../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: (select: (s: { set: (key: string) => void }) => unknown) => select({ set: vi.fn() }),
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));

const { UsageAggregatePage } = await import("../UsageAggregatePage");

const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
  { key: "p3", name: "Docs", app: "docs", deployed: false },
];

const NANOS = 1_000_000_000n;
const DAY = timestampFromMs(Date.UTC(2026, 10, 2));

function point(category: string, groupKey: string, o: { list?: bigint; actual?: bigint; unpriced?: string[] } = {}) {
  return {
    bucketStart: DAY,
    category,
    groupKey,
    groupLabel: groupKey,
    detail: "",
    listEquivalentUsdNanos: o.list,
    actualChargesUsdNanos: o.actual,
    quantities: [],
    unpricedDimensions: o.unpriced ?? [],
  };
}

/** Shop $3 + $1, blog $5 with an unpriced dimension, a project not selected, hosting of no project, and the org's own categories. */
function usage(): OrganizationUsage {
  return create(ListOrganizationUsageResponseSchema, {
    orgId: "org-1",
    currency: "USD",
    points: [
      point("hosted_apps", "shop", { list: 3n * NANOS }),
      point("databases", "shop", { list: 1n * NANOS }),
      point("hosted_apps", "blog", { list: 5n * NANOS, unpriced: ["infra_cpu"] }),
      point("hosted_apps", "elsewhere", { list: 40n * NANOS }),
      point("hosted_apps", "", { list: 2n * NANOS }),
      point("managed_llm", "", { actual: 10n * NANOS }),
      point("observability", "", { list: NANOS / 2n }),
      point("machines", ""),
    ],
    coverage: ["managed_llm", "machines", "hosted_infrastructure", "observability"].map((category) => ({ category, completeness: "complete", limitations: [] })),
    completeness: "complete",
  });
}

beforeEach(() => {
  state.search = {};
  state.navigate.mockClear();
  state.requests = [];
  state.usage = { data: usage(), error: null, isFetching: false, refetch: vi.fn() };
});
afterEach(cleanup);

const page = { kind: "usage" } as const;

describe("Usage across several projects", () => {
  it("reads the org's usage grouped by project once, for this month by default", () => {
    render(<UsageAggregatePage page={page} apps={APPS} mode="many" />);
    const req = state.requests.at(-1)!;
    expect(req).toMatchObject({ orgId: "org-1", groupBy: "project", granularity: "month" });
    // One calendar month, from its first instant (UTC).
    const start = new Date(req.startMs);
    expect([start.getUTCDate(), start.getUTCHours(), start.getUTCMinutes()]).toEqual([1, 0, 0]);
    expect(new Date(req.endMs).getUTCDate()).toBe(1);
    expect((req.endMs - req.startMs) / 86_400_000).toBeGreaterThanOrEqual(28);
    expect((req.endMs - req.startMs) / 86_400_000).toBeLessThanOrEqual(31);
    expect(screen.getByTestId("aggregate-scope")).toHaveTextContent("3 projects, hosting at list price before allowances, this month so far.");
  });

  it("keeps the selected projects, highest cost first, and opens each project's Usage page", async () => {
    render(<UsageAggregatePage page={page} apps={APPS} mode="many" />);
    const rows = within(screen.getByTestId("project-breakdown")).getAllByTestId(/^usage-aggregate-row-/);
    expect(rows.map((row) => row.getAttribute("data-testid"))).toEqual(["usage-aggregate-row-p2", "usage-aggregate-row-p1"]);
    // A lower bound says so; a project with no usage has no figure, never $0: it folds into one row.
    expect(screen.getByTestId("usage-aggregate-total-blog")).toHaveTextContent("≥ $5.00");
    expect(screen.getByTestId("usage-aggregate-total-shop")).toHaveTextContent("$4.00");
    expect(rows[1]).toHaveAttribute("href", "/forge/p/shop/usage");
    expect(screen.getByTestId("aggregate-idle-toggle")).toHaveTextContent("1 project with no hosted usage this month so far");
    await userEvent.click(screen.getByTestId("aggregate-idle-toggle"));
    expect(screen.getByTestId("usage-aggregate-row-p3")).toHaveAttribute("data-access", "no-data");
    // The project not selected is not in the pinned row: shop and blog alone.
    const total = screen.getByTestId("aggregate-total");
    expect(within(total).getByTestId("usage-aggregate-total")).toHaveTextContent("≥ $9.00");
    expect(within(total).getByText("2 projects measured")).toBeInTheDocument();
    expect(within(total).getAllByRole("cell")[2]).toHaveTextContent("$1.00");
  });

  it("shows the org-level categories on their own line, never split across projects", () => {
    render(<UsageAggregatePage page={page} apps={APPS} mode="many" />);
    const line = screen.getByTestId("usage-aggregate-org-level");
    expect(line).toHaveTextContent("Org-level (not per project)");
    expect(screen.getByTestId("usage-aggregate-org-managed_llm")).toHaveTextContent("Managed LLM $10.00 settled");
    expect(screen.getByTestId("usage-aggregate-org-observability")).toHaveTextContent("Observability $0.50 at list price");
    expect(screen.getByTestId("usage-aggregate-org-machines")).toHaveTextContent("Sandboxes measured, not priced");
    // Hosting of no project is shown only when every project is.
    expect(screen.queryByTestId("usage-aggregate-org-unattributed")).toBeNull();
    cleanup();
    render(<UsageAggregatePage page={page} apps={APPS} mode="all" />);
    expect(screen.getByTestId("usage-aggregate-org-unattributed")).toHaveTextContent("Hosting in no project $2.00");
  });

  it("reads the period the URL names, and writes a picked one back", async () => {
    state.search = { period: "30d" };
    render(<UsageAggregatePage page={page} apps={APPS} mode="many" />);
    expect(state.requests.at(-1)).toMatchObject({ granularity: "day", groupBy: "project" });
    expect(screen.getByTestId("aggregate-scope")).toHaveTextContent("the last 30 days");
    await userEvent.click(within(screen.getByTestId("usage-aggregate-period")).getByRole("button", { name: "This month" }));
    const call = state.navigate.mock.calls.at(-1)![0] as { search: (prev: Record<string, unknown>) => Record<string, unknown> };
    expect(call.search({ period: "30d", env: "prod" })).toEqual({ period: undefined, env: "prod" });
  });

  it("says in the subtitle what one project's page has that is not summed here", () => {
    render(<UsageAggregatePage page={page} apps={APPS} mode="many" />);
    expect(screen.queryByTestId("drill-down-hint")).toBeNull();
    expect(screen.getByTestId("aggregate-more")).toHaveTextContent("One project's page shows its daily cost, its forecast for the month and what costs the most.");
  });

  it("says when billing refuses the reader, as it refuses a credential bound to environments", () => {
    state.usage = { data: undefined, error: new ConnectError("denied", Code.PermissionDenied), isFetching: false, refetch: vi.fn() };
    render(<UsageAggregatePage page={page} apps={APPS} mode="many" />);
    expect(screen.getByTestId("usage-aggregate-denied")).toHaveTextContent("You can't read this organization's usage");
    expect(screen.queryByTestId("project-breakdown")).toBeNull();
    expect(screen.queryByTestId("aggregate-total")).toBeNull();
  });

  it("offers a retry when the control plane did not answer", async () => {
    const refetch = vi.fn();
    state.usage = { data: undefined, error: new ConnectError("down", Code.Unavailable), isFetching: false, refetch };
    render(<UsageAggregatePage page={page} apps={APPS} mode="many" />);
    await userEvent.click(screen.getByTestId("usage-aggregate-retry"));
    expect(refetch).toHaveBeenCalled();
  });
});
