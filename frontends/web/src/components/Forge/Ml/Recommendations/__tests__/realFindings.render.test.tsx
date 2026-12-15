// Copyright (c) 2026 Reliant Labs

import "@/components/Forge/Ml/__tests__/jsdomShims";

/**
 * The Recommendations inbox over control-plane's ListMlFindings answer
 * (./recorded, README there; recorded by control-plane's e2e/ml_fleet): findings computed on read from the fleet, no
 * price sheet (usd NaN on the wire), COMMAND fixes with no KCL diff, a
 * coverage finding folded into the coverage row, and evidence that links to
 * the GPU and node pages by subject id. An empty list is "no findings",
 * distinct from Unimplemented ("no data yet").
 */

import { fromJson, type JsonValue } from "@bufbuild/protobuf";
import { Code, ConnectError, createRouterTransport, type Transport } from "@connectrpc/connect";
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { afterEach, describe, expect, it, vi } from "vitest";

import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { ListMlFindingsResponseSchema, MlEarlyAccessService, MlFindingEventKind, MlFindingState } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { OrganizationService } from "@/gen/controlplane/services/organization/v1/organization_pb";
import { createAppQueryClient } from "@/lib/query-client";
import { createTransportScope, TransportScopeProvider } from "@/lib/transportScope";

import findingsJson from "./recorded/list_ml_findings.json";

vi.mock("@/lib/analytics", () => ({ trackEvent: () => {} }));
vi.mock("@/services/controlPlane/orgs", () => ({ currentOrgId: async () => "org-ml" }));
vi.mock("@/components/Forge/Observability/charts/UPlotChart", () => ({ UPlotChart: () => <figure data-testid="chart" /> }));

import { MlGatedView } from "@/components/Forge/Ml/MlRoute";
import { NOT_STORED } from "../FindingTriage";

type Answer = "recorded" | "empty" | "unimplemented" | "stored";
type Finding = { id: string; ruleId: string; category: string; fix: { command?: string }; subjects: { kind: string; id: string }[] };
const findings = (findingsJson as { findings: Finding[] }).findings;
const bad = findings.find((f) => f.ruleId === "bad-accelerator")!;
const coverage = findings.find((f) => f.category === "ML_FINDING_CATEGORY_COVERAGE")!;

/** The writes the "stored" transport received. */
const resolves: { findingId: string; reason: string }[] = [];

/** The recorded findings as the evaluator would store them: stored, evaluated, the bad-accelerator one assigned. */
function storedAnswer() {
  const res = fromJson(ListMlFindingsResponseSchema, findingsJson as unknown as JsonValue);
  res.stored = true;
  res.evaluatedAt = timestampFromMs(Date.now() - 5 * 60_000);
  const f = res.findings.find((x) => x.id === bad.id)!;
  f.state = MlFindingState.ASSIGNED;
  f.assignee = "user-maya";
  return res;
}

function transport(answer: Answer): Transport {
  return createRouterTransport(({ service }) => {
    service(OrganizationService, { getMyOrgEntitlements: () => ({ features: [{ feature: "ml", enabled: true }] }) });
    service(MlEarlyAccessService, {
      listMlFindings: () => {
        if (answer === "unimplemented") throw new ConnectError("not yet", Code.Unimplemented);
        if (answer === "stored") return storedAnswer();
        return answer === "empty" ? { findings: [], coverageRatio: 1 } : fromJson(ListMlFindingsResponseSchema, findingsJson as unknown as JsonValue);
      },
      listMlFindingHistory: () => ({
        events: [
          { id: "e2", occurredAt: timestampFromMs(Date.now() - 3_600_000), kind: MlFindingEventKind.ASSIGNED, actorId: "user-jon", actorName: "jon@example.com", reason: "owns the node pool", assignee: "user-maya", fromState: MlFindingState.OPEN, toState: MlFindingState.ASSIGNED },
          { id: "e1", occurredAt: timestampFromMs(Date.now() - 86_400_000), kind: MlFindingEventKind.OPENED, actorId: "system", actorName: "system", toState: MlFindingState.OPEN },
        ],
      }),
      resolveMlFinding: (req) => {
        resolves.push({ findingId: req.findingId, reason: req.reason });
        const f = storedAnswer().findings.find((x) => x.id === req.findingId)!;
        f.state = MlFindingState.RESOLVED;
        f.resolveReason = req.reason;
        return { finding: f };
      },
    });
  });
}

function mount(answer: Answer = "recorded", search = "") {
  const scope = createTransportScope({ id: `ml-recs-${answer}`, transport: transport(answer), queryClient: createAppQueryClient(), readOnly: true });
  scope.queryClient.setDefaultOptions({ queries: { retry: false } });
  const root = createRootRoute();
  const route = createRoute({ getParentRoute: () => root, path: "$", validateSearch: (s: Record<string, unknown>) => s, component: () => <MlGatedView view="recommendations" sub={[]} /> });
  const router = createRouter({ routeTree: root.addChildren([route]), history: createMemoryHistory({ initialEntries: [`/x${search}`] }) });
  render(
    <TransportScopeProvider scope={scope}>
      <RouterProvider router={router} />
    </TransportScopeProvider>,
  );
}

afterEach(() => cleanup());

const noMoneyInvented = (el: HTMLElement) => expect(el.textContent).not.toMatch(/NaN|\$0\b|\$—/);

describe("ML Recommendations on real findings", () => {
  it("inbox: unpriced impact reads GPU-hours, never $0; the coverage finding folds into the coverage row", async () => {
    mount();
    const kpis = await screen.findByTestId("ml-recs-kpis");
    expect(kpis).toHaveTextContent("unpriced");
    expect(kpis).toHaveTextContent("840 GPU-h/day");
    expect(kpis).toHaveTextContent("80%");
    expect(kpis).toHaveTextContent("3 gaps");
    expect(screen.getByTestId(`ml-recs-row-${bad.id}`)).toHaveTextContent("2 GPUs out of service · 48 GPU-h/day");
    expect(screen.queryByTestId(`ml-recs-row-${coverage.id}`)).toBeNull();
    fireEvent.click(screen.getByTestId("ml-recs-coverage-row"));
    const gap = screen.getByTestId(`ml-recs-row-${coverage.id}`);
    expect(gap).toHaveTextContent("blind spot");
    expect(gap).toHaveTextContent("Command");
    noMoneyInvented(screen.getByTestId("ml-page-recommendations"));
    // Recorded before MlFinding.env: no env on any row, and no env filter.
    expect(screen.queryByTestId("ml-recs-env")).toBeNull();
    expect(screen.queryByTestId("ml-recs-env-filter")).toBeNull();
  });

  it("a hardware finding: the cordon command with copy, no KCL diff, evidence linked to the GPU page, triage off until the evaluator stores the org", async () => {
    mount("recorded", `?sel=${encodeURIComponent(bad.id)}`);
    const panel = await screen.findByTestId("ml-finding-panel");
    expect(bad.fix.command).toMatch(/^kubectl cordon k3d-ml-fleet-e2e-agent-0$/);
    expect(within(panel).getByTestId("ml-finding-command")).toHaveTextContent(bad.fix.command!);
    expect(within(panel).getAllByRole("button", { name: /Copy/ }).length).toBeGreaterThan(0);
    expect(within(panel).queryByTestId("ml-finding-diff")).toBeNull();
    // One evidence row per bad GPU, each linking to its GPU page by subject id; the node subject links to its node page.
    const table = within(panel).getByTestId("ml-finding-table");
    const gpuHrefs = within(table).getAllByRole("link").map((a) => a.getAttribute("href"));
    const devices = bad.subjects.filter((x) => x.kind === "ML_SUBJECT_KIND_DEVICE").map((x) => x.id);
    expect(devices.length).toBeGreaterThan(1);
    for (const uuid of devices) expect(gpuHrefs.some((h) => h?.endsWith(`gpus/${uuid}`))).toBe(true);
    expect(table).toHaveTextContent("fatal Xid 79 in the last 7d");
    const node = bad.subjects.find((x) => x.kind === "ML_SUBJECT_KIND_NODE")!;
    const subjects = within(panel).getByTestId("ml-finding-subjects");
    expect(within(subjects).getAllByRole("link").some((a) => a.getAttribute("href")?.endsWith(`/${node.id}`))).toBe(true);
    expect(within(panel).getByText("unpriced: no price sheet")).toBeInTheDocument();
    // stored=false: the evaluator has not recorded this org, so triage is off and says why; there is no history.
    for (const action of ["Assign", "Snooze", "Resolve"]) {
      const button = within(panel).getByRole("button", { name: action });
      expect(button).toBeDisabled();
      expect(button).toHaveAttribute("title", NOT_STORED);
    }
    expect(within(panel).queryByTestId("ml-finding-history")).toBeNull();
    expect(screen.getByTestId("ml-recs-evaluated")).toHaveTextContent("Computed on read");
    noMoneyInvented(panel);
  });

  it("stored: evaluated_at in the header, first seen and age per row, assignee filter, history, and Resolve sends the reason", async () => {
    mount("stored", `?sel=${encodeURIComponent(bad.id)}`);
    const panel = await screen.findByTestId("ml-finding-panel");
    expect(screen.getByTestId("ml-recs-evaluated")).toHaveTextContent("Evaluated 5m ago");
    const row = screen.getByTestId(`ml-recs-row-${bad.id}`);
    expect(within(row).getByTestId("ml-recs-age").textContent).toMatch(/^\d+[mhd]$|^just now$/);
    expect(within(row).getByTestId("ml-recs-first-seen").textContent).not.toBe("—");
    expect(row).toHaveTextContent("Assigned · user-maya");
    const history = await within(panel).findByTestId("ml-finding-history");
    expect(history).toHaveTextContent("Assigned → user-maya");
    expect(history).toHaveTextContent("owns the node pool");
    expect(history).toHaveTextContent("Opened");
    const resolve = within(panel).getByTestId("ml-triage-resolve");
    expect(resolve).toBeEnabled();
    fireEvent.click(resolve);
    const submit = within(panel).getByTestId("ml-triage-submit");
    expect(submit).toBeDisabled();
    fireEvent.change(within(panel).getByTestId("ml-triage-reason"), { target: { value: "replaced the card" } });
    fireEvent.click(submit);
    await vi.waitFor(() => expect(resolves).toEqual([{ findingId: bad.id, reason: "replaced the card" }]));
    await vi.waitFor(() => expect(within(panel).queryByTestId("ml-triage-form-resolve")).toBeNull());
  });

  it("stored: the assignee filter narrows to unassigned", async () => {
    mount("stored", "?filter=who%3Dnone");
    await screen.findByTestId("ml-recs-table");
    expect(screen.queryByTestId(`ml-recs-row-${bad.id}`)).toBeNull();
  });

  it("a coverage finding's fix is forge ml discover, adopting what runs", async () => {
    mount("recorded", `?sel=${encodeURIComponent(coverage.id)}`);
    const panel = await screen.findByTestId("ml-finding-panel");
    expect(within(panel).getByTestId("ml-finding-command")).toHaveTextContent(coverage.fix.command!);
    expect(coverage.fix.command).toMatch(/^reliant forge ml discover --context \S+$/);
    expect(within(panel).queryByTestId("ml-finding-diff")).toBeNull();
    expect(panel).toHaveTextContent("adopt what exists");
    expect(panel).toHaveTextContent("blind spot");
  });

  it("an empty list is 'no findings', not 'nothing matches these filters'", async () => {
    mount("empty");
    expect(await screen.findByTestId("ml-recs-none")).toHaveTextContent("No findings");
    expect(screen.queryByText("Nothing matches these filters.")).toBeNull();
  });

  it("Unimplemented is 'no data yet', not 'no findings'", async () => {
    mount("unimplemented");
    expect(await screen.findByTestId("ml-no-data")).toHaveTextContent("No recommendations yet");
    expect(screen.queryByTestId("ml-recs-none")).toBeNull();
  });
});
