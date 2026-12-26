// @vitest-environment node
// Copyright (c) 2025 Reliant Labs
// Public client contract only. Authorization/database isolation is executed by
// TestConsumerProductUsageHostedTenantIsolation in the private hosted executor;
// this transport seam is deliberately not claimed as a server-security proof.
import { readFileSync } from "node:fs";
import { createHash } from "node:crypto";
import { beforeEach, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";
import { QueryPanelResponseSchema } from "@/gen/controlplane/services/observability/v1/observability_pb";
import { panelFromJson } from "../dashboardsApi";
import { queryPanel } from "../api";

const client = vi.hoisted(() => ({ queryPanel: vi.fn() }));
// Stop at the hosted client boundary; the transport's read stage is covered in
// its own tests (obsInterceptors.test.ts) and is not an authorization seam.
vi.mock("../../client", () => ({ getControlPlaneClient: () => client }));
type GeneratedPanel = { id: string; kind: string; sql?: string; unit?: string };
const SPEC = "deploy/observability/spec/project_gen.json";
const raw = readFileSync(`../../${SPEC}`);
const spec = JSON.parse(raw.toString()) as { dashboards: { id: string; panels: GeneratedPanel[] }[] };
// forge #2075's built-in analytics dashboards replaced the generated "usage"
// dashboard: "product" is its successor, beside "users" and "acquisition";
// forge #2289 leads them with the hub's Overview.
const ANALYTICS = { "product-overview": 11, product: 15, users: 16, acquisition: 16 } as const;
const dashboard = (id: string) => {
  const found = spec.dashboards.find(d => d.id === id);
  if (!found) throw new Error(`the generated spec has no "${id}" dashboard`);
  return found;
};
const usage = dashboard("product");
const window = { startMs: Date.UTC(2026, 2, 16, 0), endMs: Date.UTC(2026, 2, 16, 12) };
beforeEach(() => client.queryPanel.mockReset());

it("loads the actual generated analytics dashboards and sends every unchanged panel through the hosted adapter", async () => {
  // forge generate records the hash of what it wrote, so a new forge moves both and a hand edit only the file.
  expect(createHash("sha256").update(raw).digest("hex")).toBe(readFileSync(`../../.forge/hashes/${SPEC}.sha256`, "utf8").trim());
  expect(spec.dashboards.some(d => d.id === "usage")).toBe(false);
  client.queryPanel.mockResolvedValue(create(QueryPanelResponseSchema, { kind: "sql", columns: ["events"], rows: [{ group: { event: "synthetic" }, values: [2] }] }));
  const panels = Object.entries(ANALYTICS).flatMap(([id, count]) => {
    const { panels } = dashboard(id);
    expect(panels, id).toHaveLength(count);
    return panels;
  });
  // A Needs-attention panel runs no statement of its own; every other panel is a sql panel.
  // What is sent is compared with the generated file, not with panelFromJson's reading of it.
  for (const generated of panels.filter((p) => p.kind !== "attention")) {
    const result = await queryPanel({ orgId: "org-a", projectId: "shop", envIds: ["env-a-prod"], filters: [], window, services: ["api"], panel: panelFromJson(generated), stepSeconds: 86400 });
    expect(generated.sql, generated.id).toBeTruthy();
    expect(client.queryPanel.mock.lastCall![0]).toMatchObject({
      scope: { orgId: "org-a", projectId: "shop", envIds: ["env-a-prod"], services: ["api"] },
      panel: { id: generated.id, kind: "sql", sql: generated.sql, unit: generated.unit ?? "" },
    });
    expect(result.rows).toEqual([{ group: { event: "synthetic" }, values: [2] }]);
  }
});

it("keeps a restricted-empty project explicit and maps an authorized empty response without inventing rows", async () => {
  client.queryPanel.mockResolvedValue(create(QueryPanelResponseSchema, { kind: "sql" }));
  const result = await queryPanel({ orgId: "org-a", projectId: "no-live-environments", envIds: [], filters: [], window, services: [], panel: panelFromJson(usage.panels[0]), stepSeconds: 86400 });
  expect(result.rows).toEqual([]);
  expect(client.queryPanel).toHaveBeenCalledTimes(1);
  expect(client.queryPanel.mock.lastCall![0].scope).toMatchObject({ orgId: "org-a", projectId: "no-live-environments", envIds: [] });
});
