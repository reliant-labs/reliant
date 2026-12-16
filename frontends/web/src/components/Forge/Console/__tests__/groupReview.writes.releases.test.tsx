// Copyright (c) 2026 Reliant Labs

/**
 * Promote and rollback over the group Storefront WRITE to the owning member
 * (review of reliant#4623, missing tests 5): on billing's release page (the
 * URL's group, billing a member that is not the shell's first app), the plan
 * and the apply name billing's project, the environment by name and billing's
 * bare version. Every member has a v1.8.3 and a v1.8.2, so a version alone
 * does not say whose release it is. No request may carry a synthetic
 * `appset:` environment id.
 */

import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { groupWorldProjectId } from "@/fixtures/shop/groupWorld";
import type { ForgePromotePlan } from "@/services/forge/promote";

import { forwardPlan, meta, rollbackPlan } from "../../Promote/__tests__/fixtures";
import { openConsole, stubResizeObserver } from "./groupHarness";
import { answer, expectNoSyntheticIds, resetWire, sentTo } from "./groupWrites";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@/services/controlPlane/config", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/config")>()), CONTROL_PLANE_API_URL: "https://cp.test.invalid" }));
vi.mock("@/services/controlPlane/orgs", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/orgs")>()), currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG }));
vi.mock("@/lib/connect", async (o) => (await import("./groupWrites")).recordingConnect(await o<typeof import("@/lib/connect")>()));

const WAIT = { timeout: 20_000 };

/** The daemon's plan for the request it was sent: forge's document, the env and release it was asked about. */
function planFor(make: (o: Partial<ForgePromotePlan>) => ForgePromotePlan) {
  return (req: Record<string, unknown>) => {
    const plan = make({ env: String(req.env), release: String(req.release) });
    return { meta: meta(), reportJson: JSON.stringify({ ...plan, target: { ...plan.target, release: String(req.release) } }) };
  };
}

async function openRelease(version: string) {
  const group = openConsole(`/forge/p/billing/releases/${version}`, "group");
  await screen.findByTestId("release-detail", {}, WAIT);
  await waitFor(() => expect(screen.getByTestId("release-detail")).toHaveAttribute("data-state", "ready"), WAIT);
  return group;
}

/** Acknowledge the plan and apply it. */
async function confirmPlan() {
  const dialog = await screen.findByTestId("promote-confirm", {}, WAIT);
  fireEvent.click(within(dialog).getByTestId("promote-acknowledge"));
  fireEvent.click(within(dialog).getByTestId("promote-apply"));
}

describe("Promote and rollback over a group are the release's own app's", () => {
  beforeAll(stubResizeObserver);
  beforeEach(resetWire);
  afterEach(expectNoSyntheticIds);

  it("Promote… on billing's release plans and applies against billing", async () => {
    answer("ForgeService/PlanPromote", planFor(forwardPlan));
    answer("ForgeService/ApplyPromote", planFor((o) => ({ ...forwardPlan(o), dry_run: false, applied: true })));
    const group = await openRelease("v1.8.3");
    fireEvent.click(screen.getByRole("button", { name: /^Promote…$/ }));
    const target = await screen.findByTestId("promote-target", {}, WAIT);
    const picked = within(target).getAllByRole("radio").find((radio) => !(radio as HTMLInputElement).disabled);
    if (picked) fireEvent.click(picked);
    const confirm = screen.getByTestId("promote-target-confirm");
    await waitFor(() => expect(confirm).toBeEnabled(), WAIT);
    const env = /Promote to (\S+)…/.exec(confirm.textContent ?? "")![1]!;
    fireEvent.click(confirm);

    await waitFor(() => expect(sentTo("ForgeService/PlanPromote")).toHaveLength(1), WAIT);
    expect(sentTo("ForgeService/PlanPromote")[0]).toMatchObject({ projectId: groupWorldProjectId("billing"), env, release: "v1.8.3" });
    await confirmPlan();
    await waitFor(() => expect(sentTo("ForgeService/ApplyPromote")).toHaveLength(1), WAIT);
    expect(sentTo("ForgeService/ApplyPromote")[0]).toMatchObject({ projectId: groupWorldProjectId("billing"), env, release: "v1.8.3" });
    group.unmount();
  }, 90_000);

  it("Roll back on billing's live release plans and applies billing's previous release", async () => {
    answer("ForgeService/PlanPromote", planFor(rollbackPlan));
    answer("ForgeService/ApplyPromote", planFor((o) => ({ ...rollbackPlan(o), dry_run: false, applied: true })));
    const group = await openRelease("v1.8.3");
    const rollback = await waitFor(() => screen.getByRole("button", { name: /^Roll back prod to / }), WAIT);
    const to = /Roll back prod to (\S+?)…/.exec(rollback.textContent ?? "")![1]!;
    // billing's own previous release, by its bare version.
    expect(to).not.toContain("/");
    fireEvent.click(rollback);

    await waitFor(() => expect(sentTo("ForgeService/PlanPromote")).toHaveLength(1), WAIT);
    expect(sentTo("ForgeService/PlanPromote")[0]).toMatchObject({ projectId: groupWorldProjectId("billing"), env: "prod", release: expect.stringContaining(to) });
    await confirmPlan();
    await waitFor(() => expect(sentTo("ForgeService/ApplyPromote")).toHaveLength(1), WAIT);
    expect(sentTo("ForgeService/ApplyPromote")[0]).toMatchObject({ projectId: groupWorldProjectId("billing"), env: "prod", release: expect.stringContaining(to) });
    group.unmount();
  }, 90_000);

  it("the group's Releases list: billing's row promotes billing's release", async () => {
    answer("ForgeService/PlanPromote", planFor(forwardPlan));
    answer("ForgeService/ApplyPromote", planFor((o) => ({ ...forwardPlan(o), dry_run: false, applied: true })));
    const group = openConsole("releases", "group");
    await waitFor(() => expect(screen.getByTestId("releases")).toHaveAttribute("data-state", "ready"), WAIT);
    const rowOf = (version: string) => waitFor(() => screen.getByTestId(`release-row-${version}`), WAIT);
    const menuItem = async (row: HTMLElement, testId: string) => {
      fireEvent.click(within(row).getByRole("button", { name: /actions|more|menu/i }));
      return screen.findByTestId(testId, {}, WAIT);
    };

    // Every member has a v1.8.3: billing's is the row named billing/v1.8.3.
    fireEvent.click(await menuItem(await rowOf("billing/v1.8.3"), "release-menu-promote"));
    const confirm = await screen.findByTestId("promote-target-confirm", {}, WAIT);
    const target = await screen.findByTestId("promote-target", {}, WAIT);
    const picked = within(target).getAllByRole("radio").find((radio) => !(radio as HTMLInputElement).disabled);
    if (picked) fireEvent.click(picked);
    await waitFor(() => expect(confirm).toBeEnabled(), WAIT);
    const env = /Promote to (\S+)…/.exec(confirm.textContent ?? "")![1]!;
    fireEvent.click(confirm);
    await waitFor(() => expect(sentTo("ForgeService/PlanPromote")).toHaveLength(1), WAIT);
    expect(sentTo("ForgeService/PlanPromote")[0]).toMatchObject({ projectId: groupWorldProjectId("billing"), env, release: "v1.8.3" });
    await confirmPlan();
    await waitFor(() => expect(sentTo("ForgeService/ApplyPromote")).toHaveLength(1), WAIT);
    expect(sentTo("ForgeService/ApplyPromote")[0]).toMatchObject({ projectId: groupWorldProjectId("billing"), env, release: "v1.8.3" });
    group.unmount();
  }, 90_000);

  it("the group's Releases list: billing's older row rolls billing's prod back", async () => {
    answer("ForgeService/PlanPromote", planFor(rollbackPlan));
    answer("ForgeService/ApplyPromote", planFor((o) => ({ ...rollbackPlan(o), dry_run: false, applied: true })));
    const group = openConsole("releases", "group");
    await waitFor(() => expect(screen.getByTestId("releases")).toHaveAttribute("data-state", "ready"), WAIT);
    const row = await waitFor(() => screen.getByTestId("release-row-billing/v1.8.2"), WAIT);
    fireEvent.click(within(row).getByRole("button", { name: /actions|more|menu/i }));
    fireEvent.click(await screen.findByTestId("release-menu-rollback", {}, WAIT));
    await waitFor(() => expect(sentTo("ForgeService/PlanPromote")).toHaveLength(1), WAIT);
    expect(sentTo("ForgeService/PlanPromote")[0]).toMatchObject({ projectId: groupWorldProjectId("billing"), env: "prod", release: "v1.8.2" });
    await confirmPlan();
    await waitFor(() => expect(sentTo("ForgeService/ApplyPromote")).toHaveLength(1), WAIT);
    expect(sentTo("ForgeService/ApplyPromote")[0]).toMatchObject({ projectId: groupWorldProjectId("billing"), env: "prod", release: "v1.8.2" });
    group.unmount();
  }, 90_000);
});
