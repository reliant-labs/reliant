// Copyright (c) 2026 Reliant Labs

/**
 * A GROUP OF APPS IS ONE APP (dev-docs/design/group-console.md): the Tests,
 * Security and Experiments pages over the fixture group Storefront (split
 * world: shop `api`, billing `inventory`, search `worker`) against shop alone.
 * Each page renders the one-app component (its own test id), no group-only
 * UI, and every member's items; a name two apps share reads `app/name`.
 */

import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { groupOnlyIds, openConsole, stubResizeObserver } from "./groupHarness";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@/services/controlPlane/config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/config")>()),
  CONTROL_PLANE_API_URL: "https://cp.test.invalid",
}));
vi.mock("@/services/controlPlane/orgs", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/orgs")>()),
  currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG,
}));

const APPS = ["shop", "billing", "search"] as const;
const WAIT = { timeout: 20_000 };

/** The path of a link's href (the console path openConsole takes), without the shell's query. */
const pathOf = (href: string) => new URL(href, "http://x").pathname;

describe("Tests over a group is the one-app Tests section", () => {
  beforeAll(stubResizeObserver);

  it("Overview: one summary of every member's runs and flaky tests", async () => {
    const one = openConsole("tests", "one");
    await screen.findByTestId("tests-headline", {}, WAIT);
    const oneFlaky = Number(screen.getByTestId("tests-headline-flaky").querySelector(".tabular-nums")!.textContent);
    one.unmount();

    const group = openConsole("tests", "group");
    await screen.findByTestId("console-tests", {}, WAIT);
    // Every member's flaky tests are counted: three apps, each with shop's story.
    await waitFor(() => expect(Number(screen.getByTestId("tests-headline-flaky").querySelector(".tabular-nums")!.textContent)).toBe(oneFlaky * 3), WAIT);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);

  it("Runs: one list, every member's runs, each opening its own app's run", async () => {
    const group = openConsole("tests/runs", "group");
    await screen.findByTestId("console-tests-runs", {}, WAIT);
    await waitFor(() => {
      const projects = new Set([...document.querySelectorAll("[data-testid^=tests-run-row-]")].map((row) => row.getAttribute("data-project")));
      for (const app of APPS) expect(projects).toContain(app);
    }, WAIT);
    expect(groupOnlyIds(group.container)).toEqual([]);
    const billingRow = document.querySelector("[data-testid^=tests-run-row-][data-project=billing]")!;
    const href = within(billingRow as HTMLElement).getAllByRole("link")[0]!.getAttribute("href")!;
    expect(href).toContain("/forge/p/billing/tests/runs/");
    group.unmount();

    // One run: billing's own page, as in billing's console.
    const run = openConsole(pathOf(href), "group");
    await screen.findByTestId("console-tests-run", {}, WAIT);
    expect(groupOnlyIds(run.container)).toEqual([]);
    run.unmount();
  }, 60_000);

  it("Flaky tests: one list of every member's tests, a name two apps share as app/name", async () => {
    const group = openConsole("tests/flaky", "group");
    await screen.findByTestId("console-tests-flaky", {}, WAIT);
    await waitFor(() => {
      for (const app of APPS) expect(screen.getByText(`${app}/TestCreateOrder_RetryOnTimeout`)).toBeInTheDocument();
    }, WAIT);
    expect(groupOnlyIds(group.container)).toEqual([]);
    const link = screen.getByText("search/TestCreateOrder_RetryOnTimeout").closest("a")!;
    expect(link.getAttribute("href")).toContain("/forge/p/search/tests/flaky/");
    const href = link.getAttribute("href")!;
    group.unmount();

    // One flaky test: search's own page.
    const test = openConsole(pathOf(href), "group");
    await screen.findByTestId("console-tests-flaky-test", {}, WAIT);
    expect(groupOnlyIds(test.container)).toEqual([]);
    test.unmount();
  }, 60_000);

  it("Coverage: the one-app page (one repository's report)", async () => {
    const group = openConsole("tests/coverage", "group");
    await screen.findByTestId("console-tests-coverage", {}, WAIT);
    await screen.findByTestId("tests-coverage-selectors", {}, WAIT);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);
});

describe("Security over a group is the one-app Security section", () => {
  beforeAll(stubResizeObserver);

  it("Vulnerabilities: one row per advisory and package, every member's artifacts on it, one row per environment", async () => {
    const one = openConsole("security", "one");
    const oneList = await screen.findByTestId("vuln-list", {}, WAIT);
    const oneRows = within(oneList).getAllByRole("row").length;
    one.unmount();

    const group = openConsole("security", "group");
    await screen.findByTestId("console-vulnerabilities", {}, WAIT);
    // The advisory three apps hold is one row, with each app's artifact on it (the list re-renders as the set settles: read it afresh).
    await waitFor(() => {
      for (const artifact of ["api", "inventory", "worker"]) expect(within(screen.getByTestId("vuln-row-GHSA-4v7x-pqm2-hc8w")).getByText(artifact)).toBeInTheDocument();
    }, WAIT);
    const list = screen.getByTestId("vuln-list");
    const row = within(list).getByTestId("vuln-row-GHSA-4v7x-pqm2-hc8w");
    expect(within(list).getAllByRole("row").length).toBe(oneRows);
    // prod is one row, running every member's release.
    expect(screen.getAllByTestId("vuln-env-prod")).toHaveLength(1);
    expect(groupOnlyIds(group.container)).toEqual([]);
    // A row several apps share opens the advisory over the group.
    expect(within(row).getAllByRole("link")[0]).toHaveAttribute("href", expect.stringContaining("/forge/p/shop/security/vulnerabilities/GHSA-4v7x-pqm2-hc8w"));
    group.unmount();
  }, 60_000);

  it("One advisory: every member's occurrences, its release named app/version", async () => {
    const group = openConsole("security/vulnerabilities/GHSA-4v7x-pqm2-hc8w", "group");
    await screen.findByTestId("console-vulnerability", {}, WAIT);
    const found = await screen.findByTestId("vuln-occurrences", {}, WAIT);
    await waitFor(() => {
      for (const artifact of ["api", "inventory", "worker"]) expect(within(found).getAllByText(artifact).length).toBeGreaterThan(0);
      for (const app of APPS) expect(within(found).getAllByText(`${app}/v1.8.3`).length).toBeGreaterThan(0);
    }, WAIT);
    // Found in three apps' prod: a patch is one app's, and says so rather than patching the URL's app.
    expect(screen.getByTestId("vuln-patch-reason")).toHaveTextContent("several");
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);

  it("SBOMs: every member's release running in scope, each with its own artifacts", async () => {
    const group = openConsole("security/sboms", "group");
    await screen.findByTestId("console-sboms", {}, WAIT);
    await waitFor(() => {
      for (const app of APPS) expect(screen.getByTestId(`sboms-release-${app}/v1.8.3`)).toBeInTheDocument();
    }, WAIT);
    for (const artifact of ["api", "inventory", "worker"]) await screen.findByTestId(`sbom-${artifact}`, {}, WAIT);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);
});

describe("Experiments over a group is the one-app Experiments page", () => {
  beforeAll(stubResizeObserver);

  it("Changes: one table, every member's changes, a key two apps declare as app/key", async () => {
    const group = openConsole("experiments", "group");
    await screen.findByTestId("console-experiments", {}, WAIT);
    await waitFor(() => {
      expect(screen.getByTestId("change-row-express-checkout")).toBeInTheDocument();
      expect(screen.getByTestId("change-row-billing/checkout.payment_retry")).toBeInTheDocument();
      expect(screen.getByTestId("change-row-search/home.hero")).toBeInTheDocument();
    }, WAIT);
    expect(screen.queryByRole("columnheader", { name: "App" })).toBeNull();
    expect(groupOnlyIds(group.container)).toEqual([]);
    const href = within(screen.getByTestId("change-row-billing/checkout.payment_retry")).getAllByRole("link")[0]!.getAttribute("href")!;
    expect(href).toContain("/forge/p/billing/experiments/");
    group.unmount();

    // One change: billing's own page.
    const change = openConsole(pathOf(href), "group");
    await screen.findByTestId("console-experiment", {}, WAIT);
    expect(groupOnlyIds(change.container)).toEqual([]);
    change.unmount();
  }, 60_000);

  it("New change: the one-app dialog with one App field, suggesting the picked app's keys", async () => {
    const group = openConsole("experiments", "group");
    await screen.findByTestId("change-row-express-checkout", {}, WAIT);
    fireEvent.click(screen.getByRole("button", { name: /New change/ }));
    const picker = await screen.findByTestId("app-picker-field", {}, WAIT);
    const keys = () => [...document.querySelectorAll("datalist option")].map((option) => option.getAttribute("value"));
    expect(keys()).toContain("express-checkout");
    fireEvent.change(within(picker).getByRole("combobox"), { target: { value: "billing" } });
    await waitFor(() => expect(keys()).toEqual(["checkout.payment_retry"]));
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);
});
