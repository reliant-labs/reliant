// Copyright (c) 2026 Reliant Labs

/**
 * The console's BLENDED PAGES (owner, 2026-12-14; dev-docs/design/group-console.md):
 * while the shell shows several projects (a group `?group=`, a tag, `?projects=a,b`,
 * `?projects=all`), a page registered here stands in for the route's own page.
 * It is the one-app page's layout with every app in scope in it at once: items
 * from every app in one list, each tagged with its app (../blend/), under one
 * environment and one window. (It replaced the aggregate pages of 2026-11-27:
 * a summary row per project, which the owner rejected.)
 *
 * A page registers itself with one entry below, keyed by its ConsolePage kind.
 * severalModeOf (../severalProjects.tsx) then answers "blended" for that
 * kind, and ConsoleLayout renders it through AggregateHost in place of the
 * route's Outlet. Every entry is its own chunk, loaded only when shown. A
 * scope that shows one app (a group of one deployed app, `?only=`) never
 * mounts one: that app's own page stands in (severalProjects.tsx oneAppOf).
 *
 * An aggregate page takes everything it reads as props (AggregatePageProps),
 * never the focused project's console context, which the URL's project
 * segment still names but the page is not about. So the same component can be
 * mounted by another host later (the org console) unchanged.
 */

import { lazy, type ComponentType, type LazyExoticComponent } from "react";

import { isChunkLoadError, staleChunkModule } from "@/lib/lazyRoute";

import type { ConsolePage } from "../paths";
import type { SeveralApp } from "../severalProjects";

/** What every aggregate page is given. */
export interface AggregatePageProps {
  /** The console page it stands in for: the page each project's row opens, for that project alone. */
  page: ConsolePage;
  /** The projects in scope, each with its forge app. */
  apps: readonly SeveralApp[];
  /** `many`: a chosen several; `all`: every project. */
  mode: "many" | "all";
}

export type AggregatePageComponent = ComponentType<AggregatePageProps>;

/** `name` of a lazily loaded module, as an aggregate page; a chunk a deploy removed reloads the page (lib/lazyRoute). */
function lazyAggregate<M extends Record<string, unknown>, K extends keyof M & string>(
  load: () => Promise<M>,
  name: K,
): LazyExoticComponent<AggregatePageComponent> {
  return lazy(() =>
    load()
      .then((mod) => ({ default: mod[name] as AggregatePageComponent }))
      .catch((error: unknown) => {
        if (!isChunkLoadError(error)) throw error;
        return { default: staleChunkModule(error, "default").default as AggregatePageComponent };
      }),
  );
}

/**
 * The registered blended pages, by ConsolePage kind. To add one: export a
 * component taking AggregatePageProps (built on ../blend: useBlendScope,
 * BlendHeader, AppTag, useFanOut), and add its kind here. Nothing else changes: the mode, the layout and the nav follow.
 */
const AGGREGATE_PAGES: Partial<Record<ConsolePage["kind"], LazyExoticComponent<AggregatePageComponent>>> = {
  overview: lazyAggregate(() => import("../../Workloads/blend/BlendedOverview"), "BlendedOverviewPage"),
  tests: lazyAggregate(() => import("../../Tests/blend/TestsBlendedPages"), "TestsBlendedOverviewPage"),
  "tests-coverage": lazyAggregate(() => import("../../Tests/blend/TestsBlendedPages"), "TestsBlendedCoveragePage"),
  "tests-runs": lazyAggregate(() => import("../../Tests/blend/TestsBlendedPages"), "TestsBlendedRunsPage"),
  "tests-flaky": lazyAggregate(() => import("../../Tests/blend/TestsBlendedPages"), "TestsBlendedFlakyPage"),
  environments: lazyAggregate(() => import("../../Overview/EnvironmentsBlendedPage"), "EnvironmentsBlendedPage"),
  data: lazyAggregate(() => import("../../Data/DataBlendedPage"), "DataBlendedPage"),
  secrets: lazyAggregate(() => import("../../Secrets/SecretsBlendedPage"), "SecretsBlendedPage"),
  domains: lazyAggregate(() => import("../../Domains/DomainsBlendedPage"), "DomainsBlendedPage"),
  users: lazyAggregate(() => import("../../Users/AuthBlendedPage"), "AuthBlendedPage"),
  auth: lazyAggregate(() => import("../../Users/AuthBlendedPage"), "AuthBlendedPage"),
  vulnerabilities: lazyAggregate(() => import("../../Security/VulnerabilitiesBlendedPage"), "VulnerabilitiesBlendedPage"),
  sboms: lazyAggregate(() => import("../../Security/SbomsBlendedPage"), "SbomsBlendedPage"),
  experiments: lazyAggregate(() => import("../../Experiments/ExperimentsBlendedPage"), "ExperimentsBlendedPage"),
  analytics: lazyAggregate(() => import("../../Analytics/AnalyticsBlendedPages"), "AnalyticsBlendedPage"),
  events: lazyAggregate(() => import("../../Analytics/AnalyticsBlendedPages"), "EventsBlendedPage"),
  "site-insights": lazyAggregate(() => import("../../Analytics/AnalyticsBlendedPages"), "SiteInsightsBlendedPage"),
  "speed-insights": lazyAggregate(() => import("../../Analytics/AnalyticsBlendedPages"), "SiteInsightsBlendedPage"),
  usage: lazyAggregate(() => import("../../Usage/UsageBlendedPage"), "UsageBlendedPage"),
  releases: lazyAggregate(() => import("../../Releases/ReleasesBlendedPage"), "ReleasesBlendedPage"),
  activity: lazyAggregate(() => import("../ActivityBlendedPage"), "ActivityBlendedPage"),
  runbooks: lazyAggregate(() => import("../../Observability/Runbooks/RunbooksBlendedPage"), "RunbooksBlendedPage"),
};

/** The kinds with an aggregate page, for tests and diagnostics. */
export function aggregateKinds(): ConsolePage["kind"][] {
  return Object.keys(AGGREGATE_PAGES) as ConsolePage["kind"][];
}

/** Whether `page` has a blended page (severalModeOf: "blended"). */
export function hasAggregatePage(page: ConsolePage): boolean {
  return Object.prototype.hasOwnProperty.call(AGGREGATE_PAGES, page.kind);
}

/** The aggregate page registered for `page`, or null. */
export function aggregatePageOf(page: ConsolePage): LazyExoticComponent<AggregatePageComponent> | null {
  return hasAggregatePage(page) ? (AGGREGATE_PAGES[page.kind] ?? null) : null;
}
