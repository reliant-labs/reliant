/**
 * The /settings/$section routes, mounted from the SAME definitions routes.tsx
 * uses (createSettingsSectionRoutes) with a stub page:
 *
 *   - an unknown slug redirects to /settings with a notice instead of
 *     crashing the app to the error screen (it used to: parseParams threw a
 *     ZodError, which is a route error, not a not-found);
 *   - `machines` — the nav label of the `environments` section — is an alias;
 *   - one machine's detail view is a real URL, and the older `?daemon=<id>`
 *     link is moved onto it.
 */

import { describe, expect, it } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  Outlet,
  RouterProvider,
  useLocation,
  useParams,
} from "@tanstack/react-router";

import { createSettingsSectionRoutes } from "./settingsSectionRoutes";
import { settingsSearchSchema } from "./routeSchemas";

function PageStub() {
  const params = useParams({ strict: false }) as { section?: string; machineId?: string };
  const location = useLocation();
  return (
    <div data-testid="page">
      {JSON.stringify({ section: params.section, machineId: params.machineId, search: location.search })}
    </div>
  );
}

function ErrorStub() {
  return <div data-testid="route-error">route error</div>;
}

function renderAt(path: string) {
  const rootRoute = createRootRoute({ component: () => <Outlet />, errorComponent: ErrorStub });
  const authed = createRoute({
    getParentRoute: () => rootRoute,
    id: "_authenticated",
    component: () => <Outlet />,
  });
  const bare = createRoute({
    getParentRoute: () => authed,
    path: "/settings",
    validateSearch: settingsSearchSchema,
    component: PageStub,
  });
  const router = createRouter({
    routeTree: rootRoute.addChildren([
      authed.addChildren([bare, ...createSettingsSectionRoutes(() => authed, { page: PageStub })]),
    ]),
    history: createMemoryHistory({ initialEntries: [path] }),
  });
  render(<RouterProvider router={router} />);
  return router;
}

async function page() {
  return JSON.parse((await screen.findByTestId("page")).textContent ?? "{}");
}

describe("settings section routes", () => {
  it("keeps Projects at the stable /settings/projects deep link", async () => {
    const router = renderAt("/settings/projects");
    expect(await page()).toMatchObject({ section: "projects" });
    expect(router.state.location.pathname).toBe("/settings/projects");
  });
  it("renders a known section", async () => {
    renderAt("/settings/privacy");
    expect(await page()).toMatchObject({ section: "privacy" });
  });

  it.each(["integrations", "mcp"])("sends /settings/%s to the Connectors page, keeping the query", async (section) => {
    const router = renderAt(`/settings/${section}?connection=c-1`);
    await waitFor(() => expect(router.state.location.pathname).toBe("/connectors"));
    expect(router.state.location.searchStr).toBe("?connection=c-1");
  });

  it("redirects an unknown section to Settings with a not-found notice, not an error", async () => {
    const router = renderAt("/settings/foo");
    await waitFor(() => expect(router.state.location.pathname).toBe("/settings"));
    expect((await page()).search).toEqual({ notFound: "foo" });
    expect(screen.queryByTestId("route-error")).not.toBeInTheDocument();
  });

  it.each([
    ["general", "ai"],
    ["environments", "machines"],
    ["workspaces", "branches"],
    ["machine", "machines"],
  ])("redirects the old or near-miss slug /settings/%s to /settings/%s, keeping the query", async (from, to) => {
    const router = renderAt(`/settings/${from}?from=connectors`);
    await waitFor(() => expect(router.state.location.pathname).toBe(`/settings/${to}`));
    expect(await page()).toMatchObject({ section: to, search: { from: "connectors" } });
  });

  // A section since removed (the daily brief became an ordinary workflow,
  // managed in Automations): an old link or Inbox notice lands on Settings,
  // which says the section is gone, never on an error.
  it("lands a link to a removed section on Settings", async () => {
    const router = renderAt("/settings/daily-brief");
    await waitFor(() => expect(router.state.location.pathname).toBe("/settings"));
    expect((await page()).search).toEqual({ notFound: "daily-brief" });
    expect(screen.queryByTestId("route-error")).not.toBeInTheDocument();
  });

  it("opens one machine at /settings/machines/$machineId", async () => {
    renderAt("/settings/machines/d-1");
    expect(await page()).toMatchObject({ machineId: "d-1" });
  });

  it("redirects a machine link under the old id to the new path", async () => {
    const router = renderAt("/settings/environments/d-1?from=connectors");
    await waitFor(() => expect(router.state.location.pathname).toBe("/settings/machines/d-1"));
    expect(await page()).toMatchObject({ machineId: "d-1", search: { from: "connectors" } });
  });

  it("moves the older ?daemon=<id> link onto the path, keeping other params", async () => {
    const router = renderAt("/settings/environments?daemon=d-2&from=connectors");
    await waitFor(() => expect(router.state.location.pathname).toBe("/settings/machines/d-2"));
    expect(await page()).toMatchObject({ machineId: "d-2", search: { from: "connectors" } });
  });
});
