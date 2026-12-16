// Copyright (c) 2026 Reliant Labs

/**
 * A GROUP OF APPS IS ONE APP (owner, 2026-12-16; dev-docs/design/group-console.md):
 * the Overview, Deployments and Configure pages over the fixture group
 * Storefront (split world: shop `api`, billing `inventory`, search `worker`)
 * against shop alone. Each page renders the one-app page (its own test id),
 * no group-only UI, and every member's items; a page about one object
 * (a workload, a service, a release, an environment) is its owning app's.
 */

import { screen, waitFor, within } from "@testing-library/react";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { groupOnlyIds, openConsole, stubResizeObserver } from "./groupHarness";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@/services/controlPlane/config", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/config")>()), CONTROL_PLANE_API_URL: "https://cp.test.invalid" }));
vi.mock("@/services/controlPlane/orgs", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/orgs")>()), currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG }));

const WAIT = { timeout: 20_000 };

/** The costs of the drivers table's rows, top to bottom. */
function driverCosts(table: HTMLElement): number[] {
  return [...table.querySelectorAll("tbody tr")].map((row) => Number(row.querySelectorAll("td")[4]?.textContent?.replace(/[^0-9.]/g, "")));
}

describe("Overview over a group is the one-app Overview", () => {
  beforeAll(stubResizeObserver);

  it("Overview: an alert's rollback is its own app's", async () => {
    const group = openConsole("", "group");
    await screen.findByTestId("overview", {}, WAIT);
    const rollback = await waitFor(() => {
      const button = document.querySelector<HTMLElement>('[data-testid^="attention-rollback-alert/"]');
      expect(button).not.toBeNull();
      return button!;
    }, WAIT);
    // The incident is shop's: its prod rolls back to shop's previous release.
    expect(rollback).toHaveTextContent("Roll back prod to shop/v1.8.2");
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);

  it("a workload page over the group is its owning app's", async () => {
    const group = openConsole("/forge/p/billing/workloads/prod/inventory", "group");
    await screen.findByTestId("console-workload", {}, WAIT);
    await waitFor(() => expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("inventory"), WAIT);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);

  it("a service page over the group is its owning app's", async () => {
    const group = openConsole("/forge/p/search/services/worker", "group");
    await screen.findByTestId("console-service", {}, WAIT);
    await waitFor(() => expect(screen.getByRole("heading", { level: 1 })).toHaveTextContent("worker"), WAIT);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);
});

describe("Deployments over a group are the one-app pages", () => {
  beforeAll(stubResizeObserver);

  it("Environments: one card per name, its release and how many more apps run one there", async () => {
    const group = openConsole("environments", "group");
    await screen.findByTestId("forge-env-list", {}, WAIT);
    await waitFor(() => expect(screen.getByTestId("env-release-more-prod")).toHaveTextContent("+2"), WAIT);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();

    const one = openConsole("environments", "one");
    await screen.findByTestId("forge-env-list", {}, WAIT);
    expect(screen.queryByTestId("env-release-more-prod")).toBeNull();
    one.unmount();
  }, 60_000);

  it("Previews: every member's previews in the one-app list", async () => {
    const one = openConsole("environments", "one", { search: "show=previews" });
    const oneList = await screen.findByTestId("forge-env-list", {}, WAIT);
    await waitFor(() => expect(within(oneList).getByText("pr-412")).toBeInTheDocument(), WAIT);
    expect(within(oneList).queryByText("prod")).toBeNull();
    one.unmount();

    const group = openConsole("environments", "group", { search: "show=previews" });
    const list = await screen.findByTestId("forge-env-list", {}, WAIT);
    await waitFor(() => {
      for (const name of ["pr-412", "pr-88"]) expect(within(list).getByText(name)).toBeInTheDocument();
    }, WAIT);
    expect(within(list).queryByText("prod")).toBeNull();
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);

  it("a release page over the group is its owning app's", async () => {
    const group = openConsole("/forge/p/billing/releases/v1.8.3", "group");
    await screen.findByTestId("release-detail", {}, WAIT);
    await waitFor(() => expect(screen.getByTestId("release-detail")).toHaveAttribute("data-state", "ready"), WAIT);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);

  it("an environment page over the group is the one-app environment page", async () => {
    const group = openConsole("environments/prod", "group");
    await screen.findByTestId("forge-env-page", {}, WAIT);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);

  it("Activity: every member's events in the one feed", async () => {
    const group = openConsole("activity", "group");
    const feed = await screen.findByTestId("activity-stream-feed", {}, WAIT);
    await waitFor(() => {
      for (const app of ["shop", "billing", "search"]) expect(within(feed).getAllByText(`${app}/v1.8.3`).length).toBeGreaterThan(0);
    }, WAIT);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);
});

describe("Configure over a group is the one-app pages", () => {
  beforeAll(stubResizeObserver);

  it("Secrets with every environment: every member's secrets", async () => {
    const group = openConsole("secrets", "group", { env: "all" });
    await screen.findByTestId("console-secrets", {}, WAIT);
    await waitFor(() => {
      for (const app of ["shop", "billing", "search"]) expect(screen.getAllByText(`${app}/DATABASE_URL`).length).toBeGreaterThan(0);
    }, WAIT);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);

  it("Domains: every member's hostnames, each bound to its own app's service", async () => {
    const group = openConsole("domains", "group");
    await waitFor(() => {
      for (const host of ["shop.example.com", "billing.example.com", "search.example.com"]) expect(screen.getAllByTestId(`domain-row-${host}`).length).toBe(1);
    }, WAIT);
    expect(within(screen.getByTestId("domain-row-billing.example.com")).getByText(/inventory in prod/)).toBeInTheDocument();
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);

  it("Usage: every member's drivers, in the order one app's are", async () => {
    const one = openConsole("usage", "one");
    const oneTable = await screen.findByTestId("usage-drivers", {}, WAIT);
    const oneCosts = driverCosts(oneTable);
    expect(oneCosts.length).toBeGreaterThan(1);
    expect(oneCosts).toEqual([...oneCosts].sort((a, b) => b - a));
    one.unmount();

    const group = openConsole("usage", "group");
    const table = await screen.findByTestId("usage-drivers", {}, WAIT);
    await waitFor(() => {
      for (const name of ["api", "inventory", "worker"]) expect(within(table).getAllByText(name).length).toBeGreaterThan(0);
    }, WAIT);
    const costs = driverCosts(table);
    expect(costs).toEqual([...costs].sort((a, b) => b - a));
    // The group's month is shop's whole one: the same drivers, from three apps.
    expect(costs).toEqual(oneCosts);
    expect(screen.queryByText(/env-ledger/)).toBeNull();
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);
});
