// Copyright (c) 2026 Reliant Labs

/**
 * ML OVER A GROUP IS ML OVER ONE APP (owner, 2026-12-16; dev-docs/design/group-console.md).
 *
 * ML is the org's, opened under the shell's project, and its pages show the
 * apps the shell shows (Forge/Ml/kit/scope.ts): shop alone shows shop's runs,
 * experiments, eval suites, models and inference services; the group
 * Storefront shows its members' union on the same pages, a name two apps both
 * use as `app/name`. The fleet, queues, recommendations and setup are the
 * org's GPUs: the same in both. Each app's ML story is fixtures/shop/group/ml.ts
 * (shop everything; billing the LR sweep and release-gate-lite; search the reranker).
 */

import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { groupOnlyIds, openConsole, stubResizeObserver } from "./groupHarness";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
// A control plane to read (the pack answers it), as the preview's config names one.
vi.mock("@/services/controlPlane/config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/config")>()),
  CONTROL_PLANE_API_URL: "https://cp.test.invalid",
}));
// The telemetry reads' org: the pack's (jsdom has no app router for the tab's org to settle on).
vi.mock("@/services/controlPlane/orgs", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/orgs")>()),
  currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG,
}));

const WAIT = { timeout: 20_000 };

async function page(view: string, scope: "group" | "one", testId = `ml-page-${view}`) {
  const rendered = openConsole(`/forge/ml/${view}`, scope);
  const root = await screen.findByTestId(testId, {}, WAIT);
  return { ...rendered, root };
}

/** The text of every cell `testId`'s table shows, waited for until `ready` holds. */
async function texts(testId: string, ready: (text: string) => boolean): Promise<string> {
  let text = "";
  await waitFor(() => {
    text = screen.getByTestId(testId).textContent ?? "";
    expect(ready(text), text.slice(0, 1500)).toBe(true);
  }, WAIT);
  return text;
}

/** The Evals suite switcher's entries, once the suites have loaded (a suite is picked). */
async function suiteOptions(): Promise<string[]> {
  await waitFor(() => expect(screen.getByTestId("ml-evals-suite").textContent).toContain("release-gate"), WAIT);
  fireEvent.click(screen.getByTestId("ml-evals-suite"));
  return screen.getAllByRole("menuitemradio").map((o) => o.textContent ?? "");
}

describe("ML over the group is ML over one app with the members' objects", () => {
  beforeAll(stubResizeObserver);

  it("Training: one app's runs alone; the group's from every member, `app/name` only where names collide", async () => {
    const one = await page("runs", "one");
    const mine = await texts("ml-runs", (t) => t.includes("llama-8b-support-v3"));
    expect(mine).toContain("reranker-nightly-20261125");
    expect(mine).not.toMatch(/(shop|billing|search)\/llama/);
    expect(groupOnlyIds(one.container)).toEqual([]);
    one.unmount();

    const group = await page("runs", "group");
    const all = await texts("ml-runs", (t) => t.includes("billing/llama-8b-support-lr-sweep-t1"));
    // shop's own names stay bare; billing's sweep and search's reranker collide with shop's: qualified, both sides.
    for (const name of ["llama-8b-support-v3", "shop/llama-8b-support-lr-sweep-t1", "billing/llama-8b-support-lr-sweep-t4", "search/reranker-nightly-20261125", "shop/reranker-nightly-20261125"]) expect(all).toContain(name);
    expect(all).not.toContain("shop/llama-8b-support-v3");
    // A qualified run opens by its id (the name is not the server's).
    const link = within(screen.getByTestId("ml-runs")).getByRole("link", { name: "billing/llama-8b-support-lr-sweep-t1" });
    expect(link.getAttribute("href")).toMatch(/\/runs\/billing_run_/);
    expect(groupOnlyIds(group.container)).toEqual([]);
  }, 60_000);

  it("A run: the same run page, by name for a name one app has, by id for a member's colliding one", async () => {
    const one = openConsole("/forge/ml/runs/llama-8b-support-v3", "one");
    await texts("ml-run-kpis", (t) => t.length > 0);
    const mine = screen.getByTestId("ml-page-run").querySelector("h1")?.textContent;
    one.unmount();

    const group = openConsole("/forge/ml/runs/llama-8b-support-v3", "group");
    await texts("ml-run-kpis", (t) => t.length > 0);
    // One run, as shop alone shows it: no other app answers for a name it does not have.
    expect(screen.getByTestId("ml-page-run").querySelector("h1")?.textContent).toBe(mine);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();

    openConsole("/forge/ml/runs/billing_run_01JD4SWEEPLR01", "group");
    await texts("ml-page-run", (t) => t.includes("llama-8b-support-lr-sweep-t1"));
  }, 60_000);

  it("Evals: the same suite switcher, with every member's suites", async () => {
    const one = await page("evals", "one");
    const mine = await suiteOptions();
    expect(mine.some((o) => o.includes("release-gate-lite"))).toBe(true);
    expect(mine.some((o) => o.includes("billing/"))).toBe(false);
    one.unmount();

    const group = await page("evals", "group");
    const all = await suiteOptions();
    for (const suite of ["release-gate v7", "shop/release-gate-lite", "billing/release-gate-lite"]) expect(all.some((o) => o.includes(suite))).toBe(true);
    expect(groupOnlyIds(group.container)).toEqual([]);
  }, 60_000);

  it("Models: the same registry, every member's models", async () => {
    const one = await page("models", "one");
    const mine = await texts("ml-models-table", (t) => t.includes("bge-reranker"));
    expect(mine).not.toContain("/bge-reranker\n");
    expect(mine).not.toContain("search/");
    one.unmount();

    const group = await page("models", "group");
    const all = await texts("ml-models-table", (t) => t.includes("search/bge-reranker"));
    expect(all).toContain("shop/bge-reranker");
    expect(all).toContain("support-assistant");
    expect(all).not.toContain("shop/support-assistant");
    expect(groupOnlyIds(group.container)).toEqual([]);
  }, 60_000);

  it("Inference: the same services table, every member's services", async () => {
    const one = await page("inference", "one");
    const mine = await texts("ml-inference-services-table", (t) => t.includes("reranker"));
    expect(mine).not.toContain("search/");
    one.unmount();

    const group = await page("inference", "group");
    const all = await texts("ml-inference-services-table", (t) => t.includes("search/reranker"));
    expect(all).toContain("shop/reranker");
    expect(all).toContain("support-assistant");
    expect(groupOnlyIds(group.container)).toEqual([]);
  }, 60_000);

  it("Overview: active training and inference cover every member", async () => {
    const one = await page("overview", "one");
    await texts("ml-overview-runs-table", (t) => t.includes("llama-8b-support-lr-sweep-t3"));
    expect(screen.getByTestId("ml-overview-runs-table").textContent).not.toContain("billing/");
    one.unmount();

    const group = await page("overview", "group");
    await texts("ml-overview-runs-table", (t) => t.includes("billing/llama-8b-support-lr-sweep-t3") && t.includes("shop/llama-8b-support-lr-sweep-t3"));
    await texts("ml-overview-inference", (t) => t.includes("search/reranker"));
    expect(groupOnlyIds(group.container)).toEqual([]);
  }, 60_000);

  // The org's GPUs: what one app's shell shows is what the group's shows.
  for (const [view, testId] of [
    ["fleet", "ml-fleet-kpis"],
    ["queues", "ml-queues-queues"],
    ["recommendations", "ml-recs-kpis"],
    ["setup", "ml-setup-kpis"],
  ] as const) {
    it(`${view}: the org's, the same over the group as over one app`, async () => {
      const one = await page(view, "one");
      const mine = await texts(testId, (t) => t.length > 0 && !/—/.test(t.slice(0, 40)));
      one.unmount();
      const group = await page(view, "group");
      await texts(testId, (t) => t === mine);
      expect(groupOnlyIds(group.container)).toEqual([]);
    }, 60_000);
  }
});
