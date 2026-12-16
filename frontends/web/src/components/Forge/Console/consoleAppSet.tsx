// Copyright (c) 2026 Reliant Labs

/**
 * THE CONSOLE OVER SEVERAL APPS IS THE CONSOLE OF ONE (owner, 2026-12-16;
 * dev-docs/design/group-console.md). While the shell shows a group, a tag, a
 * chosen several or every project, a console list page is the one-app page,
 * unchanged, over the union of the apps in scope: ConsoleAppSetScope makes
 * the URL's app stand for that set in every read (hooks/appSet.tsx), and the
 * reads merge the members' answers into the one-app shapes.
 *
 *   object pages  a page about one object (a workload, a release…) is one
 *                 app's: no set, as in one-app mode. A row of a merged list
 *                 links to its own app's object page. A built-in dashboard
 *                 and an advisory are the set's (DashboardPage opens a
 *                 member's own dashboard in MemberConsole; an advisory lists
 *                 its occurrences in every member).
 *   `?only=<app>` (old links) narrows the set to that app: it is that app's
 *                 own console, so the URL moves to it.
 *   the cap       at most APP_SET_MAX apps are read, the most recently
 *                 deployed first: a performance bound, said nowhere on the page.
 *
 * MemberConsole runs one member's own flow (promote, roll back, add a secret)
 * inside the set: that app's console context, and no set.
 */

import { useCallback, useEffect, useId, useMemo, type ReactNode } from "react";
import { useLocation, useNavigate, useParams, useSearch } from "@tanstack/react-router";

import { useApps } from "@/hooks/apps-queries";
import { APP_SET_MAX, AppSetProvider, mergedEnvId, ownerOf, useAppSet, type AppSetMember, type AppSetValue } from "@/hooks/appSet";
import { useAppSetValue } from "@/hooks/appSetValue";
import { useForgeRoster } from "@/hooks/forge-queries";
import { AppScopeProvider } from "@/fixtures/scope";

import { ForgeConsoleContext, useForgeConsole, type ForgeConsole } from "./consoleContext";
import { useConsoleReliantProject } from "./consoleHost";
import { consolePageOf, consolePath, withSearch, type ConsolePage } from "./paths";
import { useSeveralApps, type SeveralApp } from "./severalProjects";

/** A page about one object of one app: never shown over a set. */
export function isObjectPage(page: ConsolePage): boolean {
  switch (page.kind) {
    case "workload":
    case "service":
    case "release":
    case "environment":
    case "experiment":
    case "tests-run":
    case "tests-flaky-test":
    case "runbook":
      return true;
    default:
      return false;
  }
}

/**
 * Where a console link to `target` goes over the set: a page about one object
 * opens in the member it belongs to, under the name that member knows it by
 * (`blog/api` → blog's `api`); a list page stays the set's (`focus`).
 */
export function resolveTarget(set: AppSetValue | null, focus: string, target: ConsolePage): { app: string; page: ConsolePage } {
  if (!set) return { app: focus, page: target };
  const member = (app: string | undefined) => app ?? (set.members.some((candidate) => candidate.app === focus) ? focus : (set.members[0]?.app ?? focus));
  switch (target.kind) {
    case "workload":
    case "service": {
      const owner = ownerOf(set, "workloads", target.name);
      return { app: member(owner.app), page: { ...target, name: owner.name } };
    }
    case "release": {
      const owner = ownerOf(set, "versions", target.version);
      return { app: member(owner.app), page: { ...target, version: owner.name } };
    }
    case "environment": {
      // The member that has it: the focus when it does, else the first.
      const envs = set.membersOfEnv.get(mergedEnvId(target.env)) ?? [];
      const apps = envs.map((env) => env.project);
      return { app: apps.includes(focus) ? focus : (apps[0] ?? member(undefined)), page: target };
    }
    default:
      return { app: focus, page: target };
  }
}

/** The members a set of `apps` reads: each app once, at most APP_SET_MAX, the most recently deployed first. */
export function setMembersOf(apps: readonly SeveralApp[], lastDeployedAt: ReadonlyMap<string, string | undefined>): { members: AppSetMember[]; beyondCap: number } {
  const seen = new Set<string>();
  const unique = apps.filter((candidate) => (seen.has(candidate.app) ? false : (seen.add(candidate.app), true)));
  const member = (candidate: SeveralApp): AppSetMember => ({
    app: candidate.app,
    name: candidate.name,
    key: candidate.key,
    projectId: candidate.key.startsWith("app:") ? null : candidate.key,
  });
  if (unique.length <= APP_SET_MAX) return { members: unique.map(member), beyondCap: 0 };
  const time = (candidate: SeveralApp) => Date.parse(lastDeployedAt.get(candidate.app) ?? "") || 0;
  const keep = new Set([...unique].sort((a, b) => time(b) - time(a)).slice(0, APP_SET_MAX).map((candidate) => candidate.app));
  return { members: unique.filter((candidate) => keep.has(candidate.app)).map(member), beyondCap: unique.length - keep.size };
}

/**
 * The set the console shows for the app `focus` on `pathname` (module
 * comment), or null: one app, a page about one object, or a set of one.
 * `only` is an old link's `?only=<app>`.
 */
export function useConsoleAppSet(focus: string, pathname: string, only: unknown): AppSetValue | null {
  const several = useSeveralApps();
  const { apps: summaries } = useApps();
  const page = consolePageOf(pathname)?.page ?? null;
  const lastDeployed = useMemo(() => new Map(summaries.map((summary) => [summary.name, summary.lastDeployedAt])), [summaries]);
  const narrowed = typeof only === "string" && several?.apps.some((candidate) => candidate.app === only) ? only : null;
  const objectPage = !page || isObjectPage(page);
  const computed = useMemo(() => {
    if (!several || objectPage) return { members: null, beyondCap: 0 };
    const kept = narrowed ? several.apps.filter((candidate) => candidate.app === narrowed) : several.apps;
    const set = setMembersOf(kept, lastDeployed);
    // One app is that app's own console (ConsoleAppSetScope moves there); none is the URL's app alone.
    return set.members.length > 1 ? set : { members: null, beyondCap: 0 };
  }, [several, objectPage, narrowed, lastDeployed]);
  // One object while the members are the same: every read below is keyed on it.
  const membersKey = computed.members ? computed.members.map((member) => `${member.key}:${member.app}`).join(",") : "";
  const members = useMemo(() => computed.members, [membersKey]); // eslint-disable-line react-hooks/exhaustive-deps
  return useAppSetValue(focus, members, computed.beyondCap);
}

/**
 * `children` over the set of apps the shell shows (module comment), or as
 * they are when it shows one app or the page is about one object.
 */
export function ConsoleAppSetScope({ children }: { children: ReactNode }) {
  const { project: focus = "" } = useParams({ strict: false }) as { project?: string };
  const { pathname } = useLocation();
  const search = useSearch({ strict: false }) as { only?: unknown };
  const navigate = useNavigate();
  const several = useSeveralApps();
  const page = consolePageOf(pathname)?.page ?? null;
  const only = typeof search.only === "string" && several?.apps.some((candidate) => candidate.app === search.only) ? search.only : null;

  // A set of one (`?only=`, a group of one app) is that app's console: move there.
  const alone = several && page && !isObjectPage(page) ? (only ?? (several.apps.length === 1 ? several.apps[0]!.app : null)) : null;
  useEffect(() => {
    if (!alone || alone === focus || !page) return;
    void navigate({ href: withSearch(consolePath(alone, page), search as Record<string, unknown>), replace: true });
  }, [alone, focus, page, search, navigate]);

  const value = useConsoleAppSet(focus, pathname, search.only);
  return <AppSetProvider value={value}>{children}</AppSetProvider>;
}

/**
 * The console context of `app` alone, as ConsoleLayout builds it for the
 * app's own console, without selecting its project. `pinned`: the shell row's
 * project, so a second checkout of the same app never asks which.
 */
export function useMemberConsoleValue(member: AppSetMember, page: ConsolePage): { value: ForgeConsole; listed: boolean } {
  const app = member.app;
  const search = useSearch({ strict: false }) as { env?: unknown };
  const parent = useForgeConsole();
  const { listed, projectId } = useConsoleReliantProject(app, { select: false, pinned: member.projectId });
  const roster = useForgeRoster(listed ? projectId : null, app);
  const env = typeof search.env === "string" && search.env ? search.env : parent.env;
  const href = useCallback(
    (target: ConsolePage, extra: Record<string, unknown> = {}) => withSearch(consolePath(app, target), { env, ...extra }),
    [app, env],
  );
  const value = useMemo<ForgeConsole>(
    () => ({ forgeProject: app, projectId, page, env, setEnv: parent.setEnv, roster, href, apps: [member] }),
    [app, projectId, page, env, parent.setEnv, roster, href, member],
  );
  return { value, listed };
}

/** `children` as one member's own console (module comment): its context, and no set. */
export function MemberConsole({ app, children }: { app: string; children: ReactNode }) {
  const set = useAppSet();
  const member = set?.members.find((candidate) => candidate.app === app);
  if (!member) return <>{children}</>;
  return <MemberConsoleOf member={member}>{children}</MemberConsoleOf>;
}

function MemberConsoleOf({ member, children }: { member: AppSetMember; children: ReactNode }) {
  const { page } = useForgeConsole();
  return (
    <AppSetProvider value={null}>
      <MemberConsoleInner member={member} page={page}>
        {children}
      </MemberConsoleInner>
    </AppSetProvider>
  );
}

function MemberConsoleInner({ member, page, children }: { member: AppSetMember; page: ConsolePage; children: ReactNode }) {
  const { value, listed } = useMemberConsoleValue(member, page);
  if (!listed) return null;
  return (
    <AppScopeProvider app={member.app}>
      <ForgeConsoleContext.Provider value={value}>{children}</ForgeConsoleContext.Provider>
    </AppScopeProvider>
  );
}

/**
 * THE ONE FIELD A WHOLE-PAGE ACTION ADDS OVER A SET (owner, 2026-12-16): the
 * app it acts on, at the top of the dialog the one-app page opens. Nothing
 * outside a set: the action is the console's app's.
 */
export function AppPickerField({ value, onChange, label = "App" }: { value: string; onChange: (app: string) => void; label?: string }) {
  const set = useAppSet();
  const id = useId();
  if (!set) return null;
  return (
    <div className="space-y-1.5" data-testid="app-picker-field">
      <label htmlFor={id} className="text-xs font-medium text-ink">
        {label}
      </label>
      <select
        id={id}
        value={value}
        onChange={(event) => onChange(event.target.value)}
        className="w-full rounded-lg border border-border bg-surface-sunken px-3 py-2 text-sm text-ink focus:outline-none focus:ring-1 focus:ring-ring"
      >
        {set.members.map((member) => (
          <option key={member.app} value={member.app}>
            {member.name === member.app ? member.app : `${member.name} (${member.app})`}
          </option>
        ))}
      </select>
    </div>
  );
}

/** The app a whole-page action starts on over a set: the focus when it is a member, else the first; the console's app outside one. */
export function useDefaultMember(focus: string): string {
  const set = useAppSet();
  if (!set) return focus;
  return set.members.some((member) => member.app === focus) ? focus : (set.members[0]?.app ?? focus);
}
