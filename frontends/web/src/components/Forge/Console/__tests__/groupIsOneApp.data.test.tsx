// Copyright (c) 2026 Reliant Labs

/**
 * A GROUP OF APPS IS ONE APP, per instance (owner, 2026-12-16;
 * dev-docs/design/group-console.md): Data, Storage and Auth over the fixture
 * group Storefront use EXACTLY the switcher the one-app page uses when one
 * app has several databases, buckets or sign-in services, with more entries
 * and `app/name` only where two apps use a name. One panel, switched: never
 * one per instance.
 *
 * Fixtures: fixtures/shop/group/data.ts (shop: Postgres shop + sessions and
 * store cache; billing: ledger + cache; search: catalog), storage.ts (shop:
 * uploads + assets; billing and search: uploads), auth.ts (each app its own
 * issuer and people).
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

const WAIT = { timeout: 20_000 };

/** The names a radiogroup switcher offers, in order. */
function switcherNames(group: HTMLElement): string[] {
  return within(group)
    .getAllByRole("radio")
    .map((radio) => radio.querySelector(".font-mono")?.textContent ?? "");
}

describe("per-instance pages over a group: the one-app switcher, with every member's instances", () => {
  beforeAll(stubResizeObserver);

  it("Data: one switcher of every database and key-value store, the chosen one's card and tables", async () => {
    // staging: open (prod asks for a reason before any table is read).
    const one = openConsole("data", "one", { env: "staging" });
    await screen.findByTestId("console-data", {}, WAIT);
    await waitFor(() => expect(switcherNames(screen.getByTestId("data-databases"))).toEqual(["shop", "sessions", "cache"]), WAIT);
    // One card: the chosen database's, then its tables.
    await screen.findByTestId("data-database-staging-shop", {}, WAIT);
    expect(screen.getAllByTestId(/^data-database-staging-/)).toHaveLength(1);
    await screen.findByTestId("data-browser", {}, WAIT);
    one.unmount();

    const group = openConsole("data", "group", { env: "staging" });
    await screen.findByTestId("console-data", {}, WAIT);
    // The same switcher, every member's: `cache` is shop's and billing's, so each is named by its app.
    await waitFor(
      () => expect([...switcherNames(screen.getByTestId("data-databases"))].sort()).toEqual(["billing/cache", "catalog", "ledger", "sessions", "shop", "shop/cache"].sort()),
      WAIT,
    );
    await screen.findByTestId("data-database-staging-shop", {}, WAIT);
    expect(screen.getAllByTestId(/^data-database-staging-/)).toHaveLength(1);
    await screen.findByTestId("data-browser", {}, WAIT);
    // Switching to another app's store shows its card alone, no tables.
    fireEvent.click(screen.getByTestId("data-db-billing/cache"));
    await screen.findByTestId("data-kvs-staging-billing/cache", {}, WAIT);
    expect(screen.queryAllByTestId(/^data-database-staging-/)).toHaveLength(0);
    expect(screen.queryByTestId("data-browser")).toBeNull();
    // And to another app's database: its card and tables.
    fireEvent.click(screen.getByTestId("data-db-ledger"));
    await screen.findByTestId("data-database-staging-ledger", {}, WAIT);
    await waitFor(() => expect(screen.getByTestId("data-browser")).toHaveAttribute("data-db", "ledger"), WAIT);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 90_000);

  it("Storage: one bucket switcher, every member environment's buckets", async () => {
    const one = openConsole("storage", "one", { env: "staging" });
    await screen.findByTestId("console-storage", {}, WAIT);
    await waitFor(() => expect(switcherNames(screen.getByTestId("storage-buckets"))).toEqual(["uploads", "assets"]), WAIT);
    await screen.findByTestId("storage-browser", {}, WAIT);
    one.unmount();

    const group = openConsole("storage", "group", { env: "staging" });
    await screen.findByTestId("console-storage", {}, WAIT);
    // `uploads` is every app's, so each is named by its app; `assets` is shop's alone.
    await waitFor(
      () => expect(switcherNames(screen.getByTestId("storage-buckets"))).toEqual(["shop/uploads", "assets", "billing/uploads", "search/uploads"]),
      WAIT,
    );
    expect(screen.getAllByTestId("storage-browser")).toHaveLength(1);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 90_000);

  it("Auth › Users: one table of every member's people", async () => {
    const group = openConsole("auth", "group");
    await screen.findByTestId("console-auth", {}, WAIT);
    const users = await screen.findByTestId("identity-users", {}, WAIT);
    // Odette is shop's (Wolff) and, in the fixture, one of billing's and one of search's: three people.
    await waitFor(() => expect(new Set(within(users).getAllByText(/^Odette /).map((el) => el.textContent)).size).toBeGreaterThanOrEqual(2), WAIT);
    expect(within(users).getAllByText("Odette Wolff")).toHaveLength(1);
    expect(screen.getAllByTestId("identity-users")).toHaveLength(1);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 90_000);

  it("Auth › Sign-in: one sign-in service panel, switched between every member's instances", async () => {
    const one = openConsole("auth/sign-in", "one");
    await screen.findByTestId("identity-status", {}, WAIT);
    // One instance: its panel, no switcher.
    expect(screen.queryByTestId("identity-instances")).toBeNull();
    expect(screen.getByTestId("identity-issuer")).toHaveTextContent("accounts.shop.example.com");
    one.unmount();

    const group = openConsole("auth/sign-in", "group");
    const instances = await screen.findByTestId("identity-instances", {}, WAIT);
    expect(switcherNames(instances)).toEqual(["accounts.shop.example.com", "accounts.billing.example.com", "accounts.search.example.com"]);
    // One panel, the chosen instance's.
    expect(screen.getAllByTestId("identity-status")).toHaveLength(1);
    expect(screen.getByTestId("identity-issuer")).toHaveTextContent("accounts.shop.example.com");
    fireEvent.click(screen.getByTestId("identity-instance-accounts.billing.example.com"));
    await waitFor(() => expect(screen.getByTestId("identity-issuer")).toHaveTextContent("accounts.billing.example.com"));
    expect(screen.getAllByTestId("identity-status")).toHaveLength(1);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 90_000);
});
