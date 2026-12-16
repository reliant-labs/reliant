// Copyright (c) 2026 Reliant Labs

/**
 * A GROUP OF APPS IS ONE APP (owner, 2026-12-16; dev-docs/design/group-console.md).
 *
 * The real console (route tree, ConsoleLayout, the one-app pages) over the
 * fixture group Storefront in its split world: shop's three services told one
 * per app (shop `api`, billing `inventory`, search `worker`;
 * fixtures/shop/multiApp.ts SPLIT_KEEP), against shop alone with all three.
 * Each page over the group must:
 *
 *   - render the same page component (its own test id) with no group-only UI
 *     (no app tag, filter, header, notes or per-app section);
 *   - show every member's items: each service from its own app.
 */

import { render, screen, waitFor, within } from "@testing-library/react";
import { useRouterState } from "@tanstack/react-router";
import type { ReactNode } from "react";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { SHOP_SERVE } from "@/fixtures/shop";
import { GROUP_WORLD_GROUP_ID, groupWorldPack, groupWorldProjectId } from "@/fixtures/shop/groupWorld";
import { shopProject } from "@/fixtures/shop/workspace";
import { usePublishShellScope, useShellProject } from "@/components/Layout/sidebar/shellProject";

import { ConsoleFixturePreview } from "../../__preview__/ConsoleFixturePreview";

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

/** One app with three services: shop alone, unsplit. A group of three apps with one service each: the split world. */
const ONE_APP = groupWorldPack();
const SPLIT = groupWorldPack({ split: true });
const PROJECT = { ...shopProject(), id: groupWorldProjectId("shop") };

/** The shell's scope from the URL, published as the app's shell does (Layout/sidebar/shellProject.ts). */
function ScopeFrame({ children }: { children: ReactNode }) {
  const { pathname, search } = useRouterState({ select: (state) => ({ pathname: state.location.pathname, search: state.location.search as Record<string, unknown> }) });
  const shell = useShellProject(pathname, search);
  usePublishShellScope(shell, search);
  return <>{children}</>;
}

/** Test ids only the rejected blended pages drew (reliant#4553). None may appear. */
const GROUP_ONLY = /^(blend-|project-filter|app-tag-|several-section|several-project-sections|services-silent|services-none-shown)/;

function groupOnlyIds(root: HTMLElement): string[] {
  return [...root.querySelectorAll("[data-testid]")].map((el) => el.getAttribute("data-testid")!).filter((id) => GROUP_ONLY.test(id));
}

async function open(page: string, scope: "group" | "one", env = "prod") {
  const shellScope = scope === "group" ? `group=${GROUP_WORLD_GROUP_ID}` : `projects=${groupWorldProjectId("shop")}`;
  const path = `/forge/p/shop${page ? `/${page}` : ""}?${shellScope}&env=${env}`;
  const view = render(<ConsoleFixturePreview path={path} pack={scope === "group" ? SPLIT : ONE_APP} serve={SHOP_SERVE} project={PROJECT} frame={ScopeFrame} />);
  return view;
}

describe("the group console is the one-app console over the union of its apps", () => {
  beforeAll(() => {
    // The pages' charts measure themselves; jsdom has no layout.
    globalThis.ResizeObserver ??= class {
      observe() {}
      unobserve() {}
      disconnect() {}
    } as never;
  });

  it("Services: the same table, every member's services, no app column", async () => {
    const one = await open("services", "one");
    const oneTable = await screen.findByTestId("services-table", {}, { timeout: 20_000 });
    await waitFor(() => expect(within(oneTable).getByTestId("services-row-worker")).toBeInTheDocument(), { timeout: 20_000 });
    const oneHead = [...oneTable.querySelectorAll("th")].map((th) => th.textContent);
    one.unmount();

    const group = await open("services", "group");
    const table = await screen.findByTestId("services-table", {}, { timeout: 20_000 });
    // shop's api, billing's inventory, search's worker: the services shop alone runs, from three apps.
    await waitFor(
      () => {
        for (const name of ["api", "inventory", "worker"]) expect(within(table).getByTestId(`services-row-${name}`)).toBeInTheDocument();
      },
      { timeout: 20_000 },
    );
    expect([...table.querySelectorAll("th")].map((th) => th.textContent)).toEqual(oneHead);
    expect(screen.getByTestId("console-services")).toBeInTheDocument();
    expect(groupOnlyIds(group.container)).toEqual([]);
    // Each row opens its own app's service.
    expect(within(within(table).getByTestId("services-row-inventory")).getAllByRole("link")[0]).toHaveAttribute("href", expect.stringContaining("/forge/p/billing/services/inventory"));
    expect(within(within(table).getByTestId("services-row-worker")).getAllByRole("link")[0]).toHaveAttribute("href", expect.stringContaining("/forge/p/search/services/worker"));
    group.unmount();
  }, 60_000);

  it("Overview: the one-app Overview, holding every member's services", async () => {
    const group = await open("", "group");
    const overview = await screen.findByTestId("overview", {}, { timeout: 20_000 });
    await waitFor(
      () => {
        for (const name of ["api", "inventory", "worker"]) expect(within(overview).getAllByText(name).length).toBeGreaterThan(0);
      },
      { timeout: 20_000 },
    );
    for (const section of ["overview-recent-releases", "overview-services"]) expect(screen.getByTestId(section)).toBeInTheDocument();
    // The same Chats and Code cards, holding every member project's chats and every member's code.
    const chats = await screen.findByTestId("project-landing-chats", {}, { timeout: 20_000 });
    await waitFor(
      () => {
        for (const title of ["Why is OrdersErrorRateHigh firing?", "Roll out v1.8.4 to staging", "Fix the reindex mapping conflict on sku"]) expect(within(chats).getByText(title)).toBeInTheDocument();
      },
      { timeout: 20_000 },
    );
    const code = await screen.findByTestId("app-code-sources", {}, { timeout: 20_000 });
    for (const remote of ["github.com/acme/shop", "github.com/acme/billing", "github.com/acme/search"]) expect(within(code).getByText(remote)).toBeInTheDocument();
    for (const project of ["shop", "billing", "search"]) expect(within(screen.getByTestId("app-code-yours")).getByText(project)).toBeInTheDocument();
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);

  it("Releases: one list, every member's releases, a version two apps share named by its app", async () => {
    const group = await open("releases", "group");
    await screen.findByTestId("console-releases", {}, { timeout: 20_000 });
    await waitFor(
      () => {
        for (const app of ["shop", "billing", "search"]) expect(screen.getAllByText(`${app}/v1.8.3`).length).toBeGreaterThan(0);
      },
      { timeout: 20_000 },
    );
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);

  it("Environments: one card per environment name, as for one app", async () => {
    const group = await open("environments", "group");
    await screen.findByTestId("forge-environments", {}, { timeout: 20_000 });
    for (const env of ["dev", "staging", "prod"]) expect(screen.getAllByText(env).length).toBeGreaterThan(0);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);

  it("Secrets: one table, every member's secrets, a name two apps share named by its app", async () => {
    const group = await open("secrets", "group");
    await screen.findByTestId("console-secrets", {}, { timeout: 20_000 });
    await waitFor(
      () => {
        for (const app of ["shop", "billing", "search"]) expect(screen.getAllByText(`${app}/DATABASE_URL`).length).toBeGreaterThan(0);
      },
      { timeout: 20_000 },
    );
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);
});
