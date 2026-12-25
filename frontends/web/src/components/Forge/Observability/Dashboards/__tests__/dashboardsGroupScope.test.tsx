// Copyright (c) 2026 Reliant Labs

/**
 * Dashboards keeps the shell's project group (2026-12-17, console revamp
 * U15): the console layout validates `?group=` as the shell's lens
 * (routeSchemas PROJECTS_CARRIED) and the Dashboards route validated the same
 * key as its dashboard group filter, which caught a project group's id to
 * undefined: the router rewrote the URL without it, so opening Dashboards
 * from a group narrowed it to one app and the sidebar fell back to "All
 * projects". Under a real router with the production schemas and the root's
 * retention of the shell's scope, the group stays, and the list's dashboard
 * group filter is `?dashGroup=`.
 */

import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, retainSearchParams, RouterProvider } from "@tanstack/react-router";
import { afterEach, describe, expect, it, vi } from "vitest";

import { forgeConsoleDashboardsSearchSchema, PROJECTS_CARRIED, projectsCarrySearchSchema } from "@/routeSchemas";

import { useListSearch } from "../DashboardsPages";

vi.mock("uplot", async () => (await import("../../__tests__/obsMocks")).obsMocks.uplot());

const GROUP = "0f9d6a52-3c1e-4c1b-9a7e-6d2f1b8e4a10";

// What the Dashboards list reads and writes, as the route's page wires it.
function Probe() {
  const { search, onSearch } = useListSearch();
  return (
    <div>
      <output data-testid="list-search">{JSON.stringify(search)}</output>
      <button type="button" onClick={() => onSearch({ group: "services" })}>
        Services
      </button>
      <button type="button" onClick={() => onSearch({ q: "pay" })}>
        Search
      </button>
    </div>
  );
}

// The console's route shape (forgeConsoleRoutes.tsx): the root retains the scope, the layout validates it, the page its own keys.
function mount(url: string) {
  const root = createRootRoute({ component: () => <Outlet />, search: { middlewares: [retainSearchParams([...PROJECTS_CARRIED]) as never] } });
  const layout = createRoute({ getParentRoute: () => root, id: "_forge", validateSearch: projectsCarrySearchSchema, component: () => <Outlet /> });
  const dashboards = createRoute({
    getParentRoute: () => layout,
    path: "/forge/p/$project/observability/dashboards",
    validateSearch: forgeConsoleDashboardsSearchSchema,
    component: Probe,
  });
  const router = createRouter({ routeTree: root.addChildren([layout.addChildren([dashboards])]), history: createMemoryHistory({ initialEntries: [url] }) });
  render(<RouterProvider router={router} />);
  return router;
}

const urlSearch = (router: ReturnType<typeof mount>) => router.state.location.search as Record<string, unknown>;
const listSearch = () => JSON.parse(screen.getByTestId("list-search").textContent ?? "{}") as Record<string, unknown>;

afterEach(cleanup);

describe("Dashboards in a project group", () => {
  it("keeps the group in the URL: the shell still shows it", async () => {
    const router = mount(`/forge/p/shop/observability/dashboards?group=${GROUP}&env=prod`);
    await screen.findByTestId("list-search");
    expect(urlSearch(router)).toMatchObject({ group: GROUP, env: "prod" });
    expect(listSearch().group).toBeUndefined();
  });

  it("filters by dashboard group with dashGroup, the project group kept", async () => {
    const router = mount(`/forge/p/shop/observability/dashboards?group=${GROUP}&env=prod`);
    await userEvent.click(await screen.findByRole("button", { name: "Services" }));
    await waitFor(() => expect(urlSearch(router)).toMatchObject({ group: GROUP, dashGroup: "services", env: "prod" }));
    expect(listSearch().group).toBe("services");
  });

  it("reads an old ?group=<dashboard group> link as the filter, and moves it to dashGroup on the next change", async () => {
    const router = mount("/forge/p/shop/observability/dashboards?group=services&env=prod");
    await screen.findByTestId("list-search");
    expect(listSearch().group).toBe("services");
    await userEvent.click(screen.getByRole("button", { name: "Search" }));
    await waitFor(() => expect(urlSearch(router)).toMatchObject({ dashGroup: "services", q: "pay", env: "prod" }));
    expect(urlSearch(router)).not.toHaveProperty("group");
    expect(listSearch().group).toBe("services");
  });
});
