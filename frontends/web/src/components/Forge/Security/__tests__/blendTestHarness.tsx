// Copyright (c) 2026 Reliant Labs

/**
 * Renders a blended console page (dev-docs/design/group-console.md) under a
 * real memory router at `path`, so `?only=`, `?env=` and the page's own
 * search are the URL's, as in the console. Shared by the blended Security,
 * Experiments, Analytics and Usage page tests; each test file mocks
 * `@/hooks/apps-queries` (with blendSummaries below), `@/fixtures/scope` and
 * the page's own reads.
 */

import type { ComponentType } from "react";
import { render } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider } from "@tanstack/react-router";

import type { BlendedPageProps } from "../../Console/blend";
import type { ConsolePage } from "../../Console/paths";
import type { SeveralApp } from "../../Console/severalProjects";

/** Two deployed apps and one with nothing deployed. */
export const BLEND_APPS: readonly SeveralApp[] = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
  { key: "p3", name: "Draft", app: "draft", deployed: false },
];

/** What useApps answers for BLEND_APPS: shop and blog live in prod (ids `<app>-prod`); draft has no environment. */
export const blendSummaries = [
  {
    name: "shop",
    envs: [{ id: "shop-prod", name: "prod", preview: false, verdict: "converged", release: "v1.2.0", deployedAt: "2026-12-10T10:00:00Z", links: [], loading: false, unread: false }],
    previews: 0,
    lastDeployedAt: "2026-12-10T10:00:00Z",
  },
  {
    name: "blog",
    envs: [{ id: "blog-prod", name: "prod", preview: false, verdict: "converged", release: "v0.9.0", deployedAt: "2026-12-11T10:00:00Z", links: [], loading: false, unread: false }],
    previews: 0,
    lastDeployedAt: "2026-12-11T10:00:00Z",
  },
];

/** `path` is under /forge/p/shop/…; the page gets `page` and BLEND_APPS. */
export function renderBlended(Page: ComponentType<BlendedPageProps>, page: ConsolePage, path: string) {
  const root = createRootRoute({ component: () => <Outlet /> });
  const route = createRoute({ getParentRoute: () => root, path: "/forge/p/$project/$", component: () => <Page page={page} apps={BLEND_APPS} mode="many" /> });
  const router = createRouter({ routeTree: root.addChildren([route]), history: createMemoryHistory({ initialEntries: [path] }) });
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  );
}
