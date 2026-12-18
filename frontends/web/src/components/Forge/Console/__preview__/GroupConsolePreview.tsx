// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY: the GROUP console (dev-docs/design/group-console.md): the real
 * console (route tree, ConsoleLayout, the blended pages the aggregate
 * registry hosts) with the shell showing a project GROUP, over the multi-app
 * fixture world (src/fixtures/shop/groupWorld.ts): `shop`, `billing` and
 * `search` deployed in dev / staging / prod, and `ledger`, which is not.
 * shop's prod fails its health gate and fires an alert, billing has a deploy
 * in flight, search's worker is crash-looping.
 *
 * The frame runs the app's own scope hooks (useShellProject,
 * usePublishShellScope) on the URL's `?group=`, so useSeveralApps and every
 * page see what the product shows; only the Connect transport is fake.
 *
 *   /forge-group-console-preview                          Overview, prod, the Storefront group
 *   /forge-group-console-preview?case=releases            a page: overview releases activity tests tests-coverage
 *                                                         tests-runs tests-flaky services environments secrets domains
 *                                                         data auth storage usage runbooks vulnerabilities sboms
 *                                                         experiments analytics events dashboards
 *   …&env=staging|dev|all   …&range=1h|6h|24h|7d   …&only=billing   …&scope=all|a,b   …&dark=1&scheme=pure-black
 *   …&devtools=0                                          without the harness's pickers (for screenshots)
 *
 * `scope` is `group` (default), `all` (`?projects=all`), or a comma list of
 * apps (`?projects=<ids>`), whose first app's console it opens: `scope=ledger,billing`
 * is a group whose only deployed app is billing, seen from ledger's console. `path`
 * opens any console path instead of a case.
 * Captured by e2e/group-console-shots.spec.ts.
 */

import { useEffect, useMemo, type ReactNode } from "react";
import { useSearch } from "@tanstack/react-router";

import { ReliantCloudBrand } from "@/components/ForgeShell/ReliantCloudBrand";
import { ScopeBreadcrumb } from "@/components/Layout/scope/ScopeBreadcrumb";
import { AppShellFrame, type ShellNavProps } from "@/components/Layout/shell/AppShell";
import { SidebarOrgRow, SidebarProjectLabel } from "@/components/Layout/sidebar/primitives";
import { ShellNavColumn } from "@/components/Layout/sidebar/ShellNavColumn";
import { usePublishShellScope, useShellProject } from "@/components/Layout/sidebar/shellProject";
import { useNarrowViewport } from "@/hooks/useNarrowViewport";
import { fixedSession, SessionProvider } from "@/lib/session";
import { latency, logged } from "@/fixtures/overlay";
import { SHOP_SERVE } from "@/fixtures/shop";
import { GROUP_WORLD_GROUP_ID, groupWorldPack, groupWorldProjectId, GROUP_WORLD_PROJECTS } from "@/fixtures/shop/groupWorld";
import { shopProject } from "@/fixtures/shop/workspace";
import type { FixtureServeOptions } from "@/fixtures/preview";

import { registerConsoleScopeBar } from "../consoleScopeBar";
import { consolePath, withSearch, type ConsolePage } from "../paths";
import { ConsoleFixturePreview, isDark, PreviewControls } from "../../__preview__/ConsoleFixturePreview";
import { PREVIEW_NAV } from "../../__preview__/PreviewShellFrame";

const BASE = "/forge-group-console-preview";

/** The pages the harness opens by `?case=`, in the nav's order. */
export const GROUP_PAGES = {
  overview: { kind: "overview" },
  releases: { kind: "releases" },
  activity: { kind: "activity" },
  tests: { kind: "tests" },
  "tests-coverage": { kind: "tests-coverage" },
  "tests-runs": { kind: "tests-runs" },
  "tests-flaky": { kind: "tests-flaky" },
  services: { kind: "services" },
  environments: { kind: "environments" },
  secrets: { kind: "secrets" },
  domains: { kind: "domains" },
  data: { kind: "data" },
  auth: { kind: "auth" },
  storage: { kind: "storage" },
  usage: { kind: "usage" },
  runbooks: { kind: "runbooks" },
  vulnerabilities: { kind: "vulnerabilities" },
  sboms: { kind: "sboms" },
  experiments: { kind: "experiments" },
  analytics: { kind: "analytics" },
  events: { kind: "events" },
  dashboards: { kind: "obs-view", view: "dashboards" },
} as const satisfies Record<string, ConsolePage>;

export type GroupPageId = keyof typeof GROUP_PAGES;

const PAGE_CASES = (Object.keys(GROUP_PAGES) as GroupPageId[]).map((id) => ({ id, label: id }));

const PREVIEW_SESSION = fixedSession({ id: "preview", email: "preview@example.com", name: "preview" });

/** The group's nav: the real scope hooks over the URL, so the shell shows (and publishes) the group. */
function GroupNav({ pathname, search, onNavigate }: ShellNavProps) {
  const shell = useShellProject(pathname, search);
  usePublishShellScope(shell, search);
  const narrow = useNarrowViewport();
  return (
    <ShellNavColumn
      config={PREVIEW_NAV}
      slots={{}}
      shell={shell}
      pathname={pathname}
      search={search}
      onNavigate={onNavigate}
      flat={narrow}
      find={false}
      header={
        <>
          <SidebarOrgRow>
            <ReliantCloudBrand />
          </SidebarOrgRow>
          <SidebarProjectLabel name={shell.lensName ?? "All projects"} />
        </>
      }
    />
  );
}

function GroupShellFrame({ children }: { children: ReactNode }) {
  return (
    <SessionProvider auth={PREVIEW_SESSION}>
      <AppShellFrame nav={GroupNav}>{children}</AppShellFrame>
    </SessionProvider>
  );
}

const PACK = groupWorldPack();
const SERVE: FixtureServeOptions = { ...SHOP_SERVE, interceptors: [logged("group-console-preview"), latency(40)] };

type PreviewSearch = {
  case?: string;
  path?: string;
  env?: string;
  range?: string;
  only?: string;
  scope?: string;
  dark?: boolean | string | number;
  scheme?: string;
};

/** The shell's scope as the URL names it. */
function scopeSearch(scope: string | undefined): Record<string, string> {
  if (!scope || scope === "group") return { group: GROUP_WORLD_GROUP_ID };
  if (scope === "all") return { projects: "all" };
  const ids = scope.split(",").map((name) => groupWorldProjectId(name.trim()));
  return { projects: ids.join(",") };
}

export default function GroupConsolePreview() {
  const search = useSearch({ strict: false }) as PreviewSearch;
  // The product's breadcrumb (the app's nav registers it: Layout/Sidebar.tsx): the group, then the page's app.
  useEffect(() => registerConsoleScopeBar(ScopeBreadcrumb), []);
  const caseId = (search.case && search.case in GROUP_PAGES ? search.case : "overview") as GroupPageId;
  // The console's app: a listed scope's first (`scope=ledger,billing` opens ledger's console), else shop.
  const listed = search.scope && search.scope !== "group" && search.scope !== "all" ? search.scope.split(",")[0]?.trim() : undefined;
  const app = GROUP_WORLD_PROJECTS.find((candidate) => candidate.name === listed)?.name ?? GROUP_WORLD_PROJECTS[0].name;
  const path = useMemo(
    () => search.path ?? withSearch(consolePath(app, GROUP_PAGES[caseId]), { ...scopeSearch(search.scope), env: search.env ?? "prod", range: search.range, only: search.only }),
    [search.path, search.scope, search.env, search.range, search.only, caseId, app],
  );
  const project = useMemo(() => ({ ...shopProject(), id: groupWorldProjectId(app) }), [app]);
  return (
    <ConsoleFixturePreview
      key={path}
      path={path}
      pack={PACK}
      serve={SERVE}
      project={project}
      frame={GroupShellFrame}
      controls={<PreviewControls base={BASE} cases={PAGE_CASES} caseId={caseId} defaultCase="overview" scheme={search.scheme ?? "professional-blue"} dark={isDark(search.dark)} />}
    />
  );
}

