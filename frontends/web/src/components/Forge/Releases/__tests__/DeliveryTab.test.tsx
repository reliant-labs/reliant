// Copyright (c) 2026 Reliant Labs

/**
 * Releases › Delivery: the tab reached from the Releases page, its KPI tiles
 * and collapsed breakdown table over GetDeliveryTrend and its value stream
 * over ListDeliveryChanges, each through the real generated hooks and wire
 * mapping.
 *
 * The first block runs the whole Releases page over the shop fixture pack's
 * DeliveryInsightsService (fixtures/shop/model/deliveryTrend.ts), so what the
 * tab says is what the same ledger's DORA strip says. The second mounts the
 * tab alone on a transport a test controls, for what an older or failing
 * control plane answers.
 */

import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";

import { mockTransport } from "@/lib/test-utils";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";
import { ObservabilityApiProvider } from "@/services/controlPlane/observability/ObservabilityApiContext";
import { createTestQueryClient } from "@/test/renderWithQuery";
import { DeliveryChangeKind, DeliveryChangeStageKind, DeliveryGroupBy } from "@/gen/controlplane/services/delivery_insights/v1/delivery_insights_pb";
import { dur, ts } from "@/fixtures/shop/handlers/wire";

import { createFixtureApi } from "../../Observability/__fixtures__/fixtureApi";
import { DeliveryTab } from "../DeliveryTab";
import type { DeliverySearch } from "../deliveryModel";
import { RELEASE_ENVS, RELEASE_PROJECT, createReleasesFixtureApi } from "../__fixtures__/releaseFixtures";
import { renderList } from "./releasesTestUtils";

// The trend draws with UPlotChart; uPlot needs a canvas jsdom lacks.
vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => vi.fn(),
}));

describe("the Delivery tab on the Releases page", () => {
  it("opens from the tab strip, leaving the release list behind", async () => {
    const user = userEvent.setup();
    const harness = renderList(createReleasesFixtureApi());
    await waitFor(() => expect(screen.getByTestId("releases")).toHaveAttribute("data-state", "ready"));
    await user.click(screen.getByRole("tab", { name: "Delivery" }));
    expect(harness.current().tab).toBe("delivery");
    expect(await screen.findByTestId("delivery")).toBeInTheDocument();
    // The release list and its filters are the other tab's.
    expect(screen.queryByTestId("releases-toolbar")).not.toBeInTheDocument();
  });

  it("leads with the scope's four figures, compared with the period before only where it has one", async () => {
    renderList(createReleasesFixtureApi(), { env: "prod", search: { tab: "delivery" } });
    // shop's prod: v1.8.1, v1.8.2 and v1.8.3 promoted in the last 30 days, none rolled back.
    await waitFor(() => expect(screen.getByTestId("delivery-tiles-deployments-figure")).toHaveTextContent("3"));
    // The 30 days before held no deployment: 0 is a figure, so deployments compare.
    await waitFor(() => expect(screen.getByTestId("delivery-tiles-deployments")).toHaveTextContent("+3 vs the 30 days before"));
    expect(screen.getByTestId("delivery-tiles-deployments")).toHaveTextContent("1 every 10 days");
    // No lead time or failure rate before, so no comparison is made for them.
    expect(screen.getByTestId("delivery-tiles-lead-time")).not.toHaveTextContent("before");
    expect(screen.getByTestId("delivery-tiles-change-failure-figure")).toHaveTextContent("0%");
    expect(screen.getByTestId("delivery-tiles-change-failure")).not.toHaveTextContent("before");
    // Nothing failed in prod, so there is no time to restore to draw.
    expect(screen.getByTestId("delivery-tiles-restore-figure")).toHaveTextContent("—");
    expect(screen.getByTestId("delivery-tiles-restore-empty")).toHaveTextContent("Nothing failed and was replaced");
    expect(within(screen.getByTestId("delivery-tiles")).getByText("Lead time")).toHaveAttribute("title", expect.stringContaining("source commit time"));
  });

  it("keeps the per-environment table collapsed at the bottom until it is opened", async () => {
    const user = userEvent.setup();
    renderList(createReleasesFixtureApi(), { env: "prod", search: { tab: "delivery" } });
    const toggle = await screen.findByTestId("delivery-table-toggle");
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(toggle).toHaveTextContent("By environment");
    expect(screen.queryByTestId("delivery-row-prod")).not.toBeInTheDocument();
    await user.click(toggle);
    const row = await screen.findByTestId("delivery-row-prod");
    expect(row).toHaveTextContent("1 every 10 days");
    expect(row).toHaveTextContent("0%0 of 3");
    expect(screen.getByTestId("delivery-failure-definition")).toHaveTextContent("Failed change:");
    await user.click(toggle);
    expect(screen.queryByTestId("delivery-row-prod")).not.toBeInTheDocument();
  });

  it("lists the value stream: each change, where it went, and its timeline on demand", async () => {
    const user = userEvent.setup();
    renderList(createReleasesFixtureApi(), { env: "all", search: { tab: "delivery" } });
    const list = await screen.findByTestId("delivery-changes-list");
    const changes = within(list).getAllByTestId("delivery-change");
    // Newest release first: v1.8.4's pull request leads, and it has reached dev only.
    expect(changes[0]).toHaveTextContent("#418");
    expect(within(changes[0]!).getByTestId("delivery-change-steps")).toHaveTextContent(/^dev/);
    expect(within(changes[0]!).getByRole("link", { name: "#418" })).toHaveAttribute("href", "https://github.com/acme/shop/pull/418");
    // v1.8.3 regressed in prod, but prod declares no DORA policy, so the default (rollbacks only) does not count it:
    // the step says regressed, in neutral, and the change is not failed.
    const regressed = changes.find((li) => li.textContent?.includes("#412"))!;
    expect(regressed).not.toHaveAttribute("data-failed");
    const prodStep = within(regressed).getByTestId("delivery-change-steps").querySelector("[data-outcome='regressed']")!;
    expect(prodStep).toHaveTextContent("prod");
    expect(prodStep).not.toHaveAttribute("data-failed");
    expect(prodStep.getAttribute("title")).toContain("not a failure by its DORA policy");
    // v1.8.2 was rolled back in staging within 24 hours, which the default counts: failed there.
    const rolledBack = changes.find((li) => li.textContent?.includes("#401"))!;
    expect(rolledBack).toHaveAttribute("data-failed", "true");
    expect(within(rolledBack).getByTestId("delivery-change-steps").querySelector("[data-outcome='rolled_back']")).toHaveAttribute("data-failed", "true");
    // A commit that names no pull request reads by its sha.
    expect(changes.some((li) => li.textContent?.includes("3b81d5f"))).toBe(true);

    await user.click(within(regressed).getByTestId("delivery-change-toggle"));
    const timeline = within(regressed).getByTestId("delivery-change-timeline");
    expect(within(timeline).getByText("Committed")).toBeInTheDocument();
    const step = within(timeline).getByText("Regressed in prod").closest("li")!;
    expect(step).toHaveAttribute("data-tone", "neutral");
    expect(step).toHaveTextContent("not a failure by prod's DORA policy");
    expect(screen.getByTestId("delivery-changes-definition")).toHaveTextContent("A change is a pull request");
  });

  it("breaks the table down by workload once picked, and says how a workload's deployment is counted", async () => {
    const user = userEvent.setup();
    renderList(createReleasesFixtureApi(), { env: "all", search: { tab: "delivery" } });
    // Picking a grouping opens the table it drives; the tiles stay the scope's.
    await user.click(within(await screen.findByTestId("delivery-by")).getByRole("button", { name: "Workload" }));
    expect(screen.getByTestId("delivery-table-toggle")).toHaveAttribute("aria-expanded", "true");
    expect(await screen.findByTestId("delivery-row-api")).toBeInTheDocument();
    expect(screen.getByTestId("delivery-scope-note")).toHaveTextContent("breaks them down by workload");
    expect(screen.getByTestId("delivery-workloads-definition")).toHaveTextContent("whole-release promotion counts once for every workload");
  });
});

// ── An older or failing control plane ──────────────────────────────────────

const TREND = "controlplane.v1.DeliveryInsightsService/GetDeliveryTrend";
const CHANGES = "controlplane.v1.DeliveryInsightsService/ListDeliveryChanges";
const T = Date.UTC(2026, 11, 1);
const HOUR = 3_600_000;

function point(startMs: number, endMs: number, deployments: number) {
  return { start: ts(startMs), end: ts(endMs), deployments, leadTimeMeasured: deployments };
}

function renderTab(handlers: Record<string, (req: never) => unknown>, search: DeliverySearch = { tab: "delivery" }) {
  const requests: { trend: unknown[]; changes: unknown[] } = { trend: [], changes: [] };
  const wrapped = {
    [TREND]: (req: unknown) => {
      requests.trend.push(req);
      return handlers[TREND]!(req as never);
    },
    [CHANGES]: (req: unknown) => {
      requests.changes.push(req);
      return handlers[CHANGES]!(req as never);
    },
  };
  const scope = createTransportScope({ id: "delivery-test", queryClient: createTestQueryClient(), transport: mockTransport(wrapped) });
  function Stateful() {
    const [state, setState] = useState<DeliverySearch>(search);
    return (
      <DeliveryTab
        project={RELEASE_PROJECT}
        env="all"
        envs={RELEASE_ENVS}
        search={state}
        onSearch={(next) => setState((prev) => ({ ...prev, ...next }))}
        releaseHref={(version) => `/r/${version}`}
      />
    );
  }
  render(
    <TransportScopeProvider scope={scope}>
      <ObservabilityApiProvider api={createFixtureApi()}>
        <Stateful />
      </ObservabilityApiProvider>
    </TransportScopeProvider>
  );
  return requests;
}

describe("the Delivery tab against its control plane", () => {
  it("says when the control plane does not serve the trend or the changes yet", async () => {
    renderTab({
      [TREND]: () => {
        throw new ConnectError("no", Code.Unimplemented);
      },
      [CHANGES]: () => {
        throw new ConnectError("no", Code.Unimplemented);
      },
    });
    expect(await screen.findByTestId("delivery-trend-unsupported")).toHaveTextContent("does not chart delivery over time yet");
    expect(await screen.findByTestId("delivery-changes-unsupported")).toBeInTheDocument();
  });

  it("asks for the scope's figures and the period before, the grouping only for the table, and pages the changes", async () => {
    const user = userEvent.setup();
    const requests = renderTab({
      [TREND]: (req: { groupBy: number; scope: { timeRange: { relative?: { endsAgo?: unknown } } } }) =>
        req.groupBy === DeliveryGroupBy.UNSPECIFIED
          ? {
              bucket: 1,
              definitions: { leadTime: "commit to promotion" },
              series: [
                req.scope.timeRange.relative?.endsAgo
                  ? // The period before: one deployment, measured in 4h.
                    { total: { ...point(T - 96 * HOUR, T - 48 * HOUR, 1), leadTimeMedian: dur(4 * HOUR) } }
                  : {
                      points: [point(T - 48 * HOUR, T - 24 * HOUR, 2), point(T - 24 * HOUR, T, 0)],
                      total: { ...point(T - 48 * HOUR, T, 2), failedChanges: 1, changeFailureRate: 0.5, leadTimeMedian: dur(HOUR) },
                    },
              ],
            }
          : {
              windowStart: ts(T - 2 * 24 * HOUR),
              windowEnd: ts(T),
              bucket: 1,
              groupBy: req.groupBy,
              failureWindowHours: 24,
              series: [
                {
                  groupKey: "env-prod",
                  label: "prod",
                  points: [point(T - 48 * HOUR, T - 24 * HOUR, 2), point(T - 24 * HOUR, T, 0)],
                  total: { ...point(T - 48 * HOUR, T, 2), failedChanges: 1, changeFailureRate: 0.5 },
                  failureDefinition: "prod: rollback or obs_check_regressed within 4h",
                },
                {
                  groupKey: "env-dev",
                  label: "dev",
                  points: [point(T - 48 * HOUR, T - 24 * HOUR, 0), point(T - 24 * HOUR, T, 0)],
                  total: point(T - 48 * HOUR, T, 0),
                  failureDefinition: "dev: rollback within 24h",
                },
              ],
              definitions: { changeFailureRate: "Mixed definitions: prod: rollback or obs_check_regressed within 4h; dev: rollback within 24h" },
            },
      [CHANGES]: (req: { pageToken: string }) =>
        req.pageToken
          ? { changes: [{ id: "r2/c", kind: DeliveryChangeKind.COMMIT, title: "second page", commits: [{ sha: "abcdef1234567" }], stages: [] }] }
          : {
              nextPageToken: "next",
              failureDefinitions: { "env-prod": "rollback or obs_check_regressed within 4h", "env-dev": "rollback within 24h" },
              changes: [
                {
                  id: "r1/pr-7",
                  kind: DeliveryChangeKind.PULL_REQUEST,
                  prNumber: 7,
                  repository: "gitlab.example/acme/shop",
                  title: "first page",
                  releaseVersion: "v2",
                  stages: [{ kind: DeliveryChangeStageKind.RELEASE_CUT, at: ts(T - 3 * HOUR) }],
                },
              ],
            },
    });
    // The tiles: this period against the one before, a figure the period before lacks left uncompared.
    await waitFor(() => expect(screen.getByTestId("delivery-tiles-deployments")).toHaveTextContent("+1 vs the 30 days before"));
    expect(screen.getByTestId("delivery-tiles-lead-time")).toHaveTextContent("−3h vs the 30 days before");
    expect(screen.getByTestId("delivery-tiles-change-failure-figure")).toHaveTextContent("50%");
    expect(screen.getByTestId("delivery-tiles-change-failure")).not.toHaveTextContent("before");
    expect(requests.trend).toHaveLength(2);
    expect(requests.trend.every((req) => (req as { groupBy: number }).groupBy === DeliveryGroupBy.UNSPECIFIED)).toBe(true);

    // The breakdown is read only once opened.
    await user.click(screen.getByTestId("delivery-table-toggle"));
    const row = await screen.findByTestId("delivery-row-prod");
    // A rate the server sends is shown as sent; the console computes none of it.
    expect(row).toHaveTextContent("50%1 of 2");
    // Environments counted by different DORA policies: said, with the server's own words for each.
    expect(screen.getByTestId("delivery-mixed-definitions")).toBeInTheDocument();
    expect(screen.getByTestId("delivery-failure-definition")).toHaveTextContent("Mixed definitions: prod:");
    expect(within(row).getByText("50%").closest("[title]")).toHaveAttribute("title", "prod: rollback or obs_check_regressed within 4h");
    expect(requests.trend.at(-1)).toMatchObject({ groupBy: DeliveryGroupBy.ENVIRONMENT, bucket: 1 });

    await user.click(within(screen.getByTestId("delivery-by")).getByRole("button", { name: "Workload" }));
    await waitFor(() => expect(requests.trend.at(-1)).toMatchObject({ groupBy: DeliveryGroupBy.WORKLOAD }));
    await user.click(within(screen.getByTestId("delivery-bucket")).getByRole("button", { name: "Week" }));
    await waitFor(() => expect(requests.trend.at(-1)).toMatchObject({ bucket: 2 }));

    // A repository off github.com is named without a link.
    const first = (await screen.findAllByTestId("delivery-change"))[0]!;
    expect(first).toHaveTextContent("#7");
    expect(within(first).queryByRole("link", { name: "#7" })).not.toBeInTheDocument();
    expect(first).toHaveTextContent("not promoted yet");
    expect(screen.getByTestId("delivery-changes-policies")).toHaveTextContent("rollback or obs_check_regressed within 4h");
    await user.click(screen.getByTestId("delivery-changes-more"));
    expect(await screen.findByText("second page")).toBeInTheDocument();
    expect(requests.changes.at(-1)).toMatchObject({ pageToken: "next" });
    expect(screen.queryByTestId("delivery-changes-more")).not.toBeInTheDocument();
  });

  it("offers a retry when the trend read fails", async () => {
    renderTab({
      [TREND]: () => {
        throw new ConnectError("denied", Code.PermissionDenied);
      },
      [CHANGES]: () => ({ changes: [] }),
    });
    expect(await screen.findByTestId("delivery-trend-error")).toHaveTextContent("could not be read");
    expect(await screen.findByTestId("delivery-changes-empty")).toHaveTextContent("No release was cut in the last 30 days.");
  });
});
