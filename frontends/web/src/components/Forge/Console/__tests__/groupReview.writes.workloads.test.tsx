// Copyright (c) 2026 Reliant Labs

/**
 * A workload's actions over the group Storefront are its OWNING member's
 * (review of reliant#4623, missing tests 5): on billing's `inventory` (split
 * world), Scale's links name billing's repository and its default branch, and
 * the rollback plans and applies against billing. No request may carry a
 * synthetic `appset:` environment id.
 */

import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { groupWorldProjectId } from "@/fixtures/shop/groupWorld";
import type { ForgePromotePlan } from "@/services/forge/promote";

import { meta, rollbackPlan } from "../../Promote/__tests__/fixtures";
import { openConsole, stubResizeObserver } from "./groupHarness";
import { answer, expectNoSyntheticIds, resetWire, sentTo } from "./groupWrites";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@/services/controlPlane/config", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/config")>()), CONTROL_PLANE_API_URL: "https://cp.test.invalid" }));
vi.mock("@/services/controlPlane/orgs", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/orgs")>()), currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG }));
vi.mock("@/lib/connect", async (o) => (await import("./groupWrites")).recordingConnect(await o<typeof import("@/lib/connect")>()));

const WAIT = { timeout: 20_000 };

/** The daemon's plan for the request it was sent. */
const planFor = (make: (o: Partial<ForgePromotePlan>) => ForgePromotePlan) => (req: Record<string, unknown>) => ({
  meta: meta(),
  reportJson: JSON.stringify({ ...make({ env: String(req.env), release: String(req.release) }), target: { release: String(req.release), images: 1 } }),
});

async function openInventory() {
  const group = openConsole("/forge/p/billing/workloads/prod/inventory", "group");
  await screen.findByTestId("console-workload", {}, WAIT);
  await waitFor(() => expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("inventory"), WAIT);
  return group;
}

describe("A workload's actions over a group are its own app's", () => {
  beforeAll(stubResizeObserver);
  beforeEach(resetWire);
  afterEach(() => {
    vi.restoreAllMocks();
    expectNoSyntheticIds();
  });

  it("Scale: billing's repository and its default branch", async () => {
    // GitHub's repository API (services/forge/RepoMetaContext.tsx): every repository's default branch is `trunk`.
    const fetch = vi.spyOn(globalThis, "fetch").mockImplementation(async (input) => {
      const url = String(input instanceof Request ? input.url : input);
      if (url.startsWith("https://api.github.com/repos/")) return new Response(JSON.stringify({ default_branch: "trunk" }), { status: 200 });
      throw new Error(`unexpected fetch ${url}`);
    });
    const group = await openInventory();
    fireEvent.click(await screen.findByTestId("workload-scale", {}, WAIT));
    const popover = await screen.findByTestId("workload-scale-popover", {}, WAIT);
    await waitFor(() => expect(within(popover).getByTestId("workload-scale-pr-note")).toHaveTextContent("acme/billing"), WAIT);
    const repos = fetch.mock.calls.map(([input]) => String(input instanceof Request ? input.url : input)).filter((url) => url.startsWith("https://api.github.com/repos/"));
    expect(repos).toEqual(["https://api.github.com/repos/acme/billing"]);
    const links = [...popover.querySelectorAll("a")].map((a) => a.getAttribute("href"));
    expect(links.length).toBeGreaterThan(0);
    for (const href of links) expect(href).toMatch(/^https:\/\/github\.com\/acme\/billing\//);
    expect(links).toContain("https://github.com/acme/billing/edit/trunk/deploy/kcl/prod/main.k");
    group.unmount();
  }, 90_000);

  it("Roll back: billing's prod, billing's previous release", async () => {
    answer("ForgeService/PlanPromote", planFor(rollbackPlan));
    answer("ForgeService/ApplyPromote", planFor((o) => ({ ...rollbackPlan(o), dry_run: false, applied: true })));
    const group = await openInventory();
    const rollback = await screen.findByTestId("workload-rollback", {}, WAIT);
    const to = /Roll back prod to (\S+)/.exec(rollback.textContent ?? "")![1]!;
    fireEvent.click(rollback);
    await waitFor(() => expect(sentTo("ForgeService/PlanPromote")).toHaveLength(1), WAIT);
    expect(sentTo("ForgeService/PlanPromote")[0]).toMatchObject({ projectId: groupWorldProjectId("billing"), env: "prod", release: expect.stringContaining(to) });
    const confirm = await screen.findByTestId("promote-confirm", {}, WAIT);
    fireEvent.click(within(confirm).getByTestId("promote-acknowledge"));
    fireEvent.click(within(confirm).getByTestId("promote-apply"));
    await waitFor(() => expect(sentTo("ForgeService/ApplyPromote")).toHaveLength(1), WAIT);
    expect(sentTo("ForgeService/ApplyPromote")[0]).toMatchObject({ projectId: groupWorldProjectId("billing"), env: "prod", release: expect.stringContaining(to) });
    expect(String(sentTo("ForgeService/ApplyPromote")[0]!.release)).not.toContain("/");
    group.unmount();
  }, 90_000);
});
