// Copyright (c) 2026 Reliant Labs

/**
 * The console's frame INSIDE THE ONE SHELL (U6): no nav column — the app's
 * sections are rows of the shell's left nav (Layout/sidebar/navConfig/
 * items.tsx) — just a slim bar with the breadcrumb and the ONE environment
 * selector, over the page, with the page's Learn link (consoleLearn.ts)
 * beside the selector.
 *
 * `forge-ui` is REQUIRED, not cosmetic: inside it forge's `accent` token
 * resolves to reliant's primary action colour; outside it, to reliant's muted
 * hover tint (src/index.css). `forge-console` raises the control edge to 3:1
 * so filters and toggles read as controls beside the charts.
 *
 * It is the console's only frame: the app (the public demo included) and the
 * dev previews (Forge/__preview__/PreviewShellFrame.tsx) all draw the console
 * inside the shell.
 */

import { useMemo, type ReactNode } from "react";

import { useRouterState } from "@tanstack/react-router";

import Link from "@/components/forge-ui/link";
import { ProjectMarkScope } from "@/components/Layout/ProjectMark";
import { PageMain, ShellPageHeader } from "@/components/Layout/shell/shellFrame";
import { useScopeMarkPeers, useShellLensName } from "@/components/Layout/sidebar/shellProject";
import { SectionIntro } from "@/components/Onboarding/SectionIntro";
import { consolePageIntro } from "@/components/Onboarding/SectionIntroRegistry";

import { LearnLink } from "@/lib/learnLinks";
import { cn } from "@/lib/utils";
import { useApps } from "@/hooks/apps-queries";

import { appDisplayName } from "../Sample/sampleApp";
import { consoleCrumbs, scopeRootLabel, type Crumb } from "./consoleCrumbs";
import { learnSectionOf } from "./consoleLearn";
import { useConsoleNavExtras } from "./consoleNavExtras";
import { useConsoleScopeBar } from "./consoleScopeBar";
import { EnvScopeControl } from "./EnvScopeControl";
import type { ScopeOption } from "./envScope";
import { consolePath, pinnedEnvOf, withSearch, type ConsolePage } from "./paths";
import { severalModeOf, ShowAllApps, useSeveralScope, type SeveralApp } from "./severalProjects";
import { envNamesOf } from "./blend/blendScope";
import { useRouteUsesEnvScope } from "./useConsoleNavModel";

export interface ConsoleFrameProps {
  project: string;
  page: ConsolePage;
  env: string;
  dashboardTitle?: string;
  scope: { long: ScopeOption[]; previews: ScopeOption[] };
  platformWide?: boolean;
  onEnvChange: (env: string) => void;
  children: ReactNode;
}

export function ConsoleFrame({ project, page, env, dashboardTitle, scope, platformWide, onEnvChange, children }: ConsoleFrameProps) {
  const { crumbs: crumbsOverride, envOrder } = useConsoleNavExtras();
  const rank = (name: string) => (envOrder?.includes(name) ? envOrder.indexOf(name) : (envOrder?.length ?? 0));
  const long = envOrder ? [...scope.long].sort((a, b) => rank(a.name) - rank(b.name)) : scope.long;
  const own = consoleCrumbs(project, page, env, dashboardTitle);
  const crumbs = crumbsOverride?.(page, own) ?? own;
  // Every console page names its guide in the bar (U6d), so no page has to.
  const learn = learnSectionOf(page);
  // A page that opted out of the env scope (useConsoleNavModel.ts) gets no selector.
  const envScoped = useRouteUsesEnvScope();
  // Several projects in the shell: a list page is about all of them (severalProjects.tsx), so the
  // trail starts there, not at the focused app; a page about one object still names its app.
  // A scope that shows one app is that app's own page (severalProjects.tsx): its trail, plus the way back to all.
  const severalScope = useSeveralScope();
  const several = severalScope && !severalScope.one ? severalScope : null;
  const pathname = useRouterState({ select: (state) => state.location.pathname });
  const across = !!several && severalModeOf(page) !== "one";
  // A blended page's environments are every app's (blend/blendScope.ts), not the focused app's.
  const blended = !!several && (severalModeOf(page) === "blended" || severalModeOf(page) === "self");
  // The host's scope levels (the app's breadcrumb zoom bar: consoleScopeBar.ts), else the console's own trail.
  const { bar: ScopeBar, actions: ScopeActions } = useConsoleScopeBar();
  // The scope's one name (U14): the group's, as the sidebar and the facts say it.
  const lensName = useShellLensName();
  // The apps in scope, so their marks tell `shop` from `search` as the nav's do (Layout/ProjectMark.tsx).
  const markPeers = useScopeMarkPeers();

  return (
    <div className="forge-ui forge-console flex h-full min-h-0 w-full flex-col" data-testid="forge-console-frame">
      <ShellPageHeader
        testId="forge-console-header"
        actions={
          <>
          {/* Narrowed to one app, a phone has room for the way back or the group's actions, not both. */}
          {ScopeActions && (
            <div className={cn("contents", severalScope?.only && "max-sm:hidden")}>
              <ScopeActions />
            </div>
          )}
          <ShowAllApps scope={severalScope} />
          {/* On a phone the project's name needs the room; the docs are in the nav's Help. */}
          {learn && <LearnLink section={learn} className="max-sm:hidden" />}
          {envScoped && blended ? (
            <BlendedEnvScopeControl apps={several!.apps} value={env} onChange={onEnvChange} pinnedEnv={pinnedEnvOf(page)} />
          ) : envScoped && (
            <EnvScopeControl
              value={env}
              long={long}
              previews={scope.previews}
              onChange={onEnvChange}
              pinnedEnv={pinnedEnvOf(page)}
              platformWide={platformWide}
            />
          )}
          </>
        }
      >
        {ScopeBar ? (
          <ScopeBar app={project} page={page} env={env} crumbs={crumbs} across={across} pathname={pathname} />
        ) : (
          <ConsoleBreadcrumb
            project={project}
            env={env}
            crumbs={crumbs}
            across={across && several ? scopeRootLabel({ mode: several.mode, count: several.apps.length, lensName }) : null}
          />
        )}
      </ShellPageHeader>
      <PageMain className="relative min-h-0 flex-1 overflow-y-auto px-8 pb-12 pt-6 max-md:px-4 max-md:pt-4" data-testid="forge-console-page">
        <SectionIntro section={consolePageIntro(page)} />
        <ProjectMarkScope projects={markPeers}>{children}</ProjectMarkScope>
      </PageMain>
    </div>
  );
}

/**
 * The console's own breadcrumb, without the scope's levels: the app (its
 * Overview), then the page's trail. A host that registers its scope levels
 * (consoleScopeBar.ts: the app's) draws those instead.
 * `across` names the projects a page across several shows in the app's place
 * (its Overview is theirs too: ProjectsOverview).
 */
export function ConsoleBreadcrumb({ project, env, crumbs, across }: { project: string; env: string; crumbs: Crumb[]; across?: string | null }) {
  return (
    <nav aria-label="Breadcrumb" className="flex min-w-0 flex-1 items-center gap-1.5 text-sm text-ink-muted">
      <Link href={withSearch(consolePath(project, { kind: "overview" }), { env })} className="truncate hover:text-ink">
        {across ?? appDisplayName(project)}
      </Link>
      {crumbs.map((crumb, index) => (
        <span key={`${crumb.label}:${index}`} className="flex min-w-0 items-center gap-1.5 max-sm:hidden max-sm:last:inline-flex">
          <span aria-hidden="true" className="text-ink-subtle">
            ›
          </span>
          {crumb.href ? (
            <Link href={crumb.href} className="truncate hover:text-ink">
              {crumb.label}
            </Link>
          ) : (
            <span aria-current="page" className="truncate font-medium text-ink">
              {crumb.label}
            </span>
          )}
        </span>
      ))}
    </nav>
  );
}

/** The top bar's environment switch on a blended page: every in-scope app's environments, prod first. */
function BlendedEnvScopeControl({
  apps,
  value,
  onChange,
  pinnedEnv,
}: {
  apps: readonly SeveralApp[];
  value: string;
  onChange: (env: string) => void;
  pinnedEnv: string | null;
}) {
  const { apps: summaries } = useApps();
  const long = useMemo(() => {
    const inScope = new Set(apps.map((candidate) => candidate.app));
    return envNamesOf(summaries.filter((summary) => inScope.has(summary.name))).map((name) => ({ name, recorded: true }));
  }, [apps, summaries]);
  return <EnvScopeControl value={value} long={long} previews={[]} onChange={onChange} pinnedEnv={pinnedEnv} />;
}
