// Copyright (c) 2026 Reliant Labs

import "@/components/Forge/Ml/__tests__/jsdomShims";

/**
 * Models over REAL answers: the protojson in ./recorded (README.md there),
 * recorded by control-plane's serving integration test from a real release
 * ledger. One model, two versions, aliased by the envs whose live release
 * carries it (prod, staging). The release ledger records no model card,
 * files or pull numbers, and runs, eval suites and lineage stay
 * Unimplemented: each of those sections degrades on its own, the page never
 * fails, and no number is invented (never NaN, "$0" or "0 B").
 */

import { fromJson, type JsonValue } from "@bufbuild/protobuf";
import { Code, ConnectError, createRouterTransport, type Transport } from "@connectrpc/connect";
import { cleanup, render, screen, within } from "@testing-library/react";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { afterEach, describe, expect, it, vi } from "vitest";

import {
  GetMlModelResponseSchema,
  GetMlModelVersionResponseSchema,
  ListMlModelsResponseSchema,
  MlEarlyAccessService,
} from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { OrganizationService } from "@/gen/controlplane/services/organization/v1/organization_pb";
import { createAppQueryClient } from "@/lib/query-client";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";
import type { MlView } from "@/components/Forge/Console/paths";

import listJson from "./recorded/list_ml_models.json";
import modelJson from "./recorded/get_ml_model.json";
import versionJson from "./recorded/get_ml_model_version.json";

vi.mock("@/lib/analytics", () => ({ trackEvent: () => {} }));
vi.mock("@/services/controlPlane/orgs", () => ({ currentOrgId: async () => "org-ml" }));
vi.mock("@/components/Forge/Observability/charts/UPlotChart", () => ({ UPlotChart: () => <figure data-testid="chart" /> }));

import { MlGatedView } from "@/components/Forge/Ml/MlRoute";

const MODEL = "shop.support-assistant";

type Answer = "recorded" | "empty" | "not-entitled";

function transportFor(answer: Answer): Transport {
  const refuse = () => {
    throw new ConnectError("ml is not enabled", Code.PermissionDenied, new Headers({ "x-forge-error-reason": "FEATURE_NOT_ENTITLED" }));
  };
  return createRouterTransport(({ service }) => {
    service(OrganizationService, {
      getMyOrgEntitlements: () => ({ features: [{ feature: "ml", enabled: true }] }),
    });
    // listMlEvalSuites, getMlEvalMatrix, listMlRuns and getMlLineage are left
    // unimplemented, as on a control plane that answers only Models.
    service(MlEarlyAccessService, {
      listMlModels: () => (answer === "not-entitled" ? refuse() : answer === "empty" ? {} : fromJson(ListMlModelsResponseSchema, listJson as unknown as JsonValue)),
      getMlModel: () => fromJson(GetMlModelResponseSchema, modelJson as unknown as JsonValue),
      getMlModelVersion: () => fromJson(GetMlModelVersionResponseSchema, versionJson as unknown as JsonValue),
    });
  });
}

function mount(view: MlView, sub: string[] = [], answer: Answer = "recorded") {
  const scope = createTransportScope({ id: `ml-real-${view}-${sub.join("-")}`, transport: transportFor(answer), queryClient: createAppQueryClient(), readOnly: true });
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

const noNumbersInvented = (el: HTMLElement) => {
  expect(el.textContent).not.toMatch(/NaN|\$0\b|\$—|\b0 B\b|Infinity| by \s*[·)]|by $/);
};

describe("ML Models on the real release ledger", () => {
  it("registry: the model, its env aliases, versions, serving and last gate", async () => {
    mount("models");
    const table = await screen.findByTestId("ml-models-table");
    const row = within(table).getByTestId(`ml-models-table-row-${MODEL}`);
    expect(row).toHaveTextContent("support-assistant");
    expect(row).toHaveTextContent("models/support-assistant");
    // "production" and "staging" columns resolve to the prod and staging env aliases.
    expect(row).toHaveTextContent("v1prod");
    expect(row).toHaveTextContent("v3staging");
    expect(row).toHaveTextContent("2 services · 0.2 rps");
    expect(row).toHaveTextContent("fail");
    const kpis = screen.getByTestId("ml-models-kpis");
    expect(kpis).toHaveTextContent("Models1");
    expect(kpis).toHaveTextContent("Versions2");
    expect(kpis).toHaveTextContent("support-assistant v3");
    noNumbersInvented(kpis);
    noNumbersInvented(table);
  });

  it("model: versions, promotion gates and alias history; the scorecard and lineage degrade on their own", async () => {
    mount("models", [MODEL]);
    const versions = await screen.findByTestId("ml-model-versions-table");
    expect(within(versions).getAllByRole("row")).toHaveLength(3);
    expect(versions).toHaveTextContent("bbbbbbbbbbbb");
    expect(versions).toHaveTextContent("✕ 0/1");
    expect(versions).toHaveTextContent("✓ 1/1");
    expect(versions).toHaveTextContent("prod 100%");
    noNumbersInvented(versions);
    const kpis = screen.getByTestId("ml-model-kpis");
    expect(kpis).toHaveTextContent("production");
    expect(kpis).toHaveTextContent("prod · moved");
    expect(kpis).toHaveTextContent("0.2 rps");
    noNumbersInvented(kpis);
    expect(screen.getByTestId("ml-model-scorecard")).toHaveTextContent("No eval suite scores this model yet.");
    const promotion = screen.getByTestId("ml-model-promotion");
    expect(within(promotion).getByTestId("ml-model-promotion-staging")).toHaveTextContent("eval:support-assistant");
    expect(screen.queryByTestId("ml-model-promote-staging")).toBeNull();
    expect(screen.getByTestId("ml-model-alias-history")).toHaveTextContent("release v3");
    expect(screen.getByTestId("ml-model-lineage")).toBeInTheDocument();
  });

  it("version: digest, gate and where it serves; no card, files or pulls invented", async () => {
    mount("models", [MODEL, "v1"]);
    const kpis = await screen.findByTestId("ml-version-kpis");
    expect(kpis).toHaveTextContent("1 / 1 passed");
    expect(kpis).toHaveTextContent("100% of prod");
    expect(kpis).toHaveTextContent("no model card");
    expect(kpis).toHaveTextContent("aaaaaaaaaaaa");
    noNumbersInvented(kpis);
    expect(screen.getByTestId("ml-version-card")).toHaveTextContent("No model card recorded");
    expect(screen.getByTestId("ml-version-serving-table")).toHaveTextContent("shop.prod.support-assistant");
    expect(screen.getByTestId("ml-version-gate-checks")).toHaveTextContent("smoke");
    expect(screen.getByTestId("ml-version-pulls")).toHaveTextContent("No cluster has pulled this version.");
  });

  it("no model on the ledger: how to get one", async () => {
    mount("models", [], "empty");
    expect(await screen.findByText(/No model on the release ledger yet/)).toBeInTheDocument();
    expect(screen.getByTestId("ml-models-registry")).toHaveTextContent("forge.Model");
  });

  it("FEATURE_NOT_ENTITLED: the access page", async () => {
    mount("models", [], "not-entitled");
    expect(await screen.findByTestId("ml-access-page")).toBeInTheDocument();
  });
});
