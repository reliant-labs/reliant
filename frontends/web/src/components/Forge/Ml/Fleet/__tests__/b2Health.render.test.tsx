// Copyright (c) 2026 Reliant Labs

import "@/components/Forge/Ml/__tests__/jsdomShims";

/**
 * Fleet, Pool, Node, GPU and Setup over the B2 shapes (./recorded-b2, README
 * there): DCGM health from a synthetic exporter beside fake-gpu-operator, and
 * node-problem-detector conditions. Each page shows why a GPU scored what it
 * did, its clock-event reasons, Xid, power against its limit, memory
 * temperature and alarms; the node shows NPD-sourced conditions; the pool its
 * throttle reasons; the fleet its unhealthy list, linked by kind. Anything not
 * collected (NaN on the wire) reads "not collected", never 0 or NaN.
 */

import { fromJson, type JsonValue } from "@bufbuild/protobuf";
import { createRouterTransport, type Transport } from "@connectrpc/connect";
import { cleanup, render, screen, within } from "@testing-library/react";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  GetMlDeviceResponseSchema,
  GetMlFleetResponseSchema,
  GetMlNodeResponseSchema,
  GetMlPoolResponseSchema,
  GetMlStackResponseSchema,
  MlEarlyAccessService,
} from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { OrganizationService } from "@/gen/controlplane/services/organization/v1/organization_pb";
import { createAppQueryClient } from "@/lib/query-client";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";
import type { MlView } from "@/components/Forge/Console/paths";

import fleetJson from "./recorded-b2/get_ml_fleet.json";
import poolJson from "./recorded-b2/get_ml_pool.json";
import nodeJson from "./recorded-b2/get_ml_node.json";
import deviceJson from "./recorded-b2/get_ml_device.json";
import stackJson from "./recorded-b2/get_ml_stack.json";

vi.mock("@/lib/analytics", () => ({ trackEvent: () => {} }));
vi.mock("@/services/controlPlane/orgs", () => ({ currentOrgId: async () => "org-ml" }));
vi.mock("@/components/Forge/Observability/charts/UPlotChart", () => ({ UPlotChart: () => <figure data-testid="chart" /> }));

import { MlGatedView } from "@/components/Forge/Ml/MlRoute";

const node = (nodeJson as { node: { id: string; name: string; clusterId: string } }).node;
const XID_GPU = (deviceJson as { device: { uuid: string } }).device.uuid;
const pool = (poolJson as { pool: { clusterId: string; name: string } }).pool;

const json = (v: unknown) => v as JsonValue;

function transport(): Transport {
  return createRouterTransport(({ service }) => {
    service(OrganizationService, { getMyOrgEntitlements: () => ({ features: [{ feature: "ml", enabled: true }] }) });
    service(MlEarlyAccessService, {
      getMlFleet: () => fromJson(GetMlFleetResponseSchema, json(fleetJson)),
      getMlPool: () => fromJson(GetMlPoolResponseSchema, json(poolJson)),
      getMlNode: () => fromJson(GetMlNodeResponseSchema, json(nodeJson)),
      getMlDevice: () => fromJson(GetMlDeviceResponseSchema, json(deviceJson)),
      getMlStack: () => fromJson(GetMlStackResponseSchema, json(stackJson)),
    });
  });
}

function mount(view: MlView, sub: string[] = []) {
  const scope = createTransportScope({ id: `ml-b2-${view}`, transport: transport(), queryClient: createAppQueryClient(), readOnly: true });
  scope.queryClient.setDefaultOptions({ queries: { retry: false } });
  const root = createRootRoute();
  const route = createRoute({ getParentRoute: () => root, path: "$", validateSearch: (s: Record<string, unknown>) => s, component: () => <MlGatedView view={view} sub={sub} /> });
  const router = createRouter({ routeTree: root.addChildren([route]), history: createMemoryHistory({ initialEntries: ["/x"] }) });
  render(
    <TransportScopeProvider scope={scope}>
      <RouterProvider router={router} />
    </TransportScopeProvider>,
  );
}

afterEach(() => cleanup());

const noNumbersInvented = (el: HTMLElement) => expect(el.textContent).not.toMatch(/NaN|\$0\b|\$—/);

describe("ML Fleet on B2 DCGM and NPD health", () => {
  it("fleet: faulty and throttled counts; the unhealthy list ranks devices and nodes and links each by kind", async () => {
    mount("fleet");
    const kpis = await screen.findByTestId("ml-fleet-kpis");
    expect(kpis).toHaveTextContent(/Faulty\s*2/);
    expect(kpis).toHaveTextContent(/Throttled\s*1/);
    const list = screen.getByTestId("ml-fleet-unhealthy");
    const rows = within(list).getAllByRole("row");
    expect(rows[1]).toHaveTextContent("Xid 79: GPU has fallen off the bus");
    expect(list).toHaveTextContent("GPUProblem: NVRM Xid 79 (node-problem-detector)");
    expect(list).toHaveTextContent("HW thermal slowdown");
    // The worst item is a device: the Faulty KPI opens its GPU page; a node item opens its node page.
    expect(kpis.querySelector(`a[href*="gpus/${XID_GPU}"]`)).toHaveTextContent("2");
    noNumbersInvented(screen.getByTestId("ml-page-fleet"));
  });

  it("node: FAULTY from an NPD-sourced GPUProblem condition; Xid 79 and HW thermal in the devices table", async () => {
    mount("fleet", [node.clusterId, node.name]);
    const conditions = await screen.findByTestId("ml-node-conditions");
    const first = within(conditions).getAllByRole("row")[1];
    expect(first).toHaveTextContent("GPUProblem");
    expect(first).toHaveTextContent("NPD");
    expect(first).toHaveTextContent("NVRM: Xid");
    const table = screen.getByTestId("ml-node-devices-table");
    const rows = within(table).getAllByRole("row");
    expect(rows[1]).toHaveTextContent("79");
    expect(rows[3]).toHaveTextContent("HW thermal slowdown");
    expect(screen.getByTestId("ml-node-kpis")).toHaveTextContent("60");
    noNumbersInvented(screen.getByTestId("ml-node-kpis"));
  });

  it("GPU: why it scored 60, power against its limit, memory temperature, Xid 79 and the fields' alarms", async () => {
    mount("fleet", ["gpus", XID_GPU]);
    const score = await screen.findByTestId("ml-gpu-score");
    expect(score).toHaveTextContent("fatal Xid 79 (7d)");
    expect(score).toHaveTextContent("+60");
    expect(screen.getByTestId("ml-gpu-score-total")).toHaveTextContent("60");
    const kpis = screen.getByTestId("ml-gpu-kpis");
    expect(kpis).toHaveTextContent("313 W");
    expect(kpis).toHaveTextContent("78% of limit");
    expect(kpis).toHaveTextContent("HBM 70");
    expect(kpis).toHaveTextContent(/Last Xid\s*79/);
    expect(screen.getByTestId("ml-field-gpu.power.limit")).toHaveTextContent("400 W");
    expect(screen.getByTestId("ml-field-gpu.xid.last")).toHaveTextContent("79");
    expect(screen.getByTestId("ml-field-gpu.sm_active")).toHaveTextContent("not collected");
    noNumbersInvented(kpis);
  });

  it("pool: throttle reasons as a share of device time, HW reasons in danger", async () => {
    mount("fleet", ["pools", pool.clusterId, pool.name]);
    const throttle = await screen.findByTestId("ml-pool-throttle");
    expect(throttle).toHaveTextContent("HW thermal slowdown");
    expect(throttle).toHaveTextContent("1.1% throttled");
    noNumbersInvented(screen.getByTestId("ml-pool-kpis"));
  });

  it("setup: node-problem-detector and the synthetic exporter's power, thermal, Xid and ECC rows adopted", async () => {
    mount("setup");
    const coverage = await screen.findByTestId(`ml-setup-coverage-${node.clusterId}`);
    expect(coverage).toHaveTextContent("Node health (node-problem-detector)");
    expect(coverage).toHaveTextContent("Row remapping");
    for (const title of ["Power", "Temperature", "Xid errors", "ECC errors"]) {
      const row = within(coverage).getAllByRole("row").find((r) => r.textContent?.startsWith(title));
      expect(row, title).toBeDefined();
      expect(row).toHaveTextContent("Adopted");
    }
    noNumbersInvented(screen.getByTestId("ml-page-setup"));
  });
});
