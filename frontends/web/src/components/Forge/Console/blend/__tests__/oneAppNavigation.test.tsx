// Copyright (c) 2026 Reliant Labs

/**
 * Leaving the group for one app (../oneApp.tsx), under a real router with the
 * root's own retention of the shell's scope (routes.tsx: retainSearchParams
 * over routeSchemas PROJECTS_CARRIED). From a blended page on `?group=` or
 * `?projects=all`, an app tag, a row's drill-down, a create menu's entry and
 * an imperative open each land on the app's own page, the scope gone and the
 * page's own search (env, the object) kept; a group-level link keeps the
 * scope. AggregateHost renders every blended page inside OneAppLinks.
 */

import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, retainSearchParams, RouterProvider } from "@tanstack/react-router";
import { afterEach, describe, expect, it, vi } from "vitest";

import Link from "@/components/forge-ui/link";
import { PROJECTS_CARRIED } from "@/routeSchemas";

import { ChooseAppMenu } from "../../../Secrets/ChooseAppMenu";
import { AggregateHost } from "../../aggregate/AggregateHost";
import { AppTag } from "../AppTag";
import type { BlendedPageProps } from "../blendScope";
import { GroupLink, useOpenOneApp } from "../oneApp";

const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
];

// A blended page as the console mounts one (AggregateHost, through the registry): its links of each kind.
function TestBlendedPage(_props: BlendedPageProps) {
  const openOneApp = useOpenOneApp();
  return (
    <div data-testid="blended-page">
      <AppTag app={APPS[1]!} href="/forge/p/blog/secrets?env=prod" />
      {/* A row's drill-down, as a shared table draws it: a plain Link. */}
      <Link href="/forge/p/blog/secrets?env=prod&secret=BLOG_TOKEN">BLOG_TOKEN</Link>
      <ChooseAppMenu label="Add secret" apps={APPS} hrefOf={(app) => `/forge/p/${app.app}/secrets?env=prod&add=1`} testId="add-secret" />
      <button type="button" onClick={() => openOneApp("/forge/p/blog/domains")}>
        Rebind
      </button>
      <GroupLink href="/forge/p/shop/tests/runs">See runs</GroupLink>
    </div>
  );
}

vi.mock("../../aggregate/registry", () => ({ aggregatePageOf: () => TestBlendedPage }));

function mount(url: string) {
  const root = createRootRoute({
    component: () => <Outlet />,
    search: { middlewares: [retainSearchParams([...PROJECTS_CARRIED]) as never] },
  });
  const page = createRoute({
    getParentRoute: () => root,
    path: "/forge/p/$project/$",
    validateSearch: (raw: Record<string, unknown>) => raw,
    component: () => <AggregateHost page={{ kind: "secrets" }} apps={APPS} mode="many" />,
  });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: [url] }) });
  render(<RouterProvider router={router} />);
  return router;
}

type TestRouter = ReturnType<typeof mount>;

const where = (router: TestRouter) => ({ pathname: router.state.location.pathname, search: router.state.location.search as Record<string, unknown> });

/** The shell's scope is gone: no several, no lens, no focus. */
function expectOneApp(router: TestRouter, pathname: string, search: Record<string, unknown>) {
  const now = where(router);
  expect(now.pathname).toBe(pathname);
  expect(now.search).toEqual(search);
  for (const key of PROJECTS_CARRIED) expect(now.search).not.toHaveProperty(key);
}

afterEach(cleanup);

describe.each([
  ["a group", "/forge/p/shop/secrets?group=g1&env=prod", { group: "g1" }],
  ["every project", "/forge/p/shop/secrets?projects=all&focus=p1&env=prod", { projects: "all", focus: "p1" }],
])("from a blended page of %s", (_label, start, scope) => {
  it("an app tag opens that app's page alone, its env kept", async () => {
    const router = mount(start);
    await screen.findByTestId("blended-page");
    await userEvent.click(screen.getByTestId("app-tag-blog"));
    await waitFor(() => expectOneApp(router, "/forge/p/blog/secrets", { env: "prod" }));
  });

  it("a row's drill-down opens the object in its app alone (the secret, not the blended list)", async () => {
    const router = mount(start);
    await screen.findByTestId("blended-page");
    await userEvent.click(screen.getByRole("link", { name: "BLOG_TOKEN" }));
    await waitFor(() => expectOneApp(router, "/forge/p/blog/secrets", { env: "prod", secret: "BLOG_TOKEN" }));
  });

  it("a create menu's entry opens that app's own flow alone", async () => {
    const router = mount(start);
    await screen.findByTestId("blended-page");
    await userEvent.click(screen.getByTestId("add-secret"));
    await userEvent.click(await screen.findByTestId("add-secret-blog"));
    await waitFor(() => expectOneApp(router, "/forge/p/blog/secrets", { env: "prod", add: "1" }));
  });

  it("an imperative open leaves the scope too", async () => {
    const router = mount(start);
    await screen.findByTestId("blended-page");
    await userEvent.click(screen.getByRole("button", { name: "Rebind" }));
    await waitFor(() => expectOneApp(router, "/forge/p/blog/domains", {}));
  });

  it("a group-level link stays in the group, and Back returns to it", async () => {
    const router = mount(start);
    await screen.findByTestId("blended-page");
    await userEvent.click(screen.getByRole("link", { name: "See runs" }));
    await waitFor(() => expect(where(router).pathname).toBe("/forge/p/shop/tests/runs"));
    expect(where(router).search).toMatchObject(scope);

    await userEvent.click(await screen.findByTestId("app-tag-blog"));
    await waitFor(() => expect(where(router).pathname).toBe("/forge/p/blog/secrets"));
    act(() => router.history.back());
    await waitFor(() => expect(where(router).search).toMatchObject(scope));
  });
});
