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
 *                 deployed first (the catalog's lastDeployedAt; ties by
 *                 name): a performance bound, said at the top of the page
 *                 with a way to open each app left out (AppSetNotices).
 *   coverage      AppSetNotices also names the projects that bring no app of
 *                 this org (severalProjects.tsx) and the members the set's
 *                 live view could not read or is still reading.
 *
 * MemberConsole runs one member's own flow (promote, roll back, add a secret)
 * inside the set: that app's console context, and no set.
 */

import { useCallback, useEffect, useId, useMemo, useState, type ReactNode } from "react";
import { useLocation, useNavigate, useParams, useSearch } from "@tanstack/react-router";

import { APP_SET_MAX, AppSetProvider, mergedEnvId, ownerOf, useAppSet, type AppSetMember, type AppSetValue } from "@/hooks/appSet";
import { useAppSetValue } from "@/hooks/appSetValue";
import Link from "@/components/forge-ui/link";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { useSelectorCatalog } from "@/components/Projects/ProjectSelector";
import { lensKey, lensOfSearch, sameLens, sameScope, scopeOfSearch } from "@/lib/urlState/shellScope";
import { useShellScopeStore } from "@/lib/urlState/shellScopeStore";
import { useShellFrame } from "@/components/Layout/shell/shellFrame";
import { useForgeRoster } from "@/hooks/forge-queries";
import { AppScopeProvider } from "@/fixtures/scope";

import { ForgeConsoleContext, useForgeConsole, type ForgeConsole } from "./consoleContext";
import { useConsoleReliantProject } from "./consoleHost";
import { INK_BUTTON } from "../Releases/releaseParts";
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

/**
 * The members a set of `apps` reads: each app once, at most APP_SET_MAX, the
 * most recently deployed first (`lastDeployedAt` by app, else the app's own
 * from the catalog; never deployed is oldest), ties by app name, so the same
 * scope always keeps the same apps. Kept in the shell's order.
 */
export function setMembersOf(apps: readonly SeveralApp[], lastDeployedAt: ReadonlyMap<string, string | undefined> = new Map()): { members: AppSetMember[]; beyondCap: number } {
  const seen = new Set<string>();
  const unique = apps.filter((candidate) => (seen.has(candidate.app) ? false : (seen.add(candidate.app), true)));
  const member = (candidate: SeveralApp): AppSetMember => ({
    app: candidate.app,
    name: candidate.name,
    key: candidate.key,
    projectId: candidate.key.startsWith("app:") ? null : candidate.key,
  });
  if (unique.length <= APP_SET_MAX) return { members: unique.map(member), beyondCap: 0 };
  const time = (candidate: SeveralApp) => Date.parse(lastDeployedAt.get(candidate.app) ?? candidate.lastDeployedAt ?? "") || 0;
  const byName = (a: SeveralApp, b: SeveralApp) => (a.app < b.app ? -1 : a.app > b.app ? 1 : 0);
  const keep = new Set([...unique].sort((a, b) => time(b) - time(a) || byName(a, b)).slice(0, APP_SET_MAX).map((candidate) => candidate.app));
  return { members: unique.filter((candidate) => keep.has(candidate.app)).map(member), beyondCap: unique.length - keep.size };
}

/**
 * The set the console shows for the app `focus` on `pathname` (module
 * comment), or null: one app, a page about one object, or a set of one.
 * `only` is an old link's `?only=<app>`.
 */
export function useConsoleAppSet(focus: string, pathname: string, only: unknown): AppSetValue | null {
  // The cap orders by the catalog's lastDeployedAt (SeveralApp), which the shell has read already: no read of its own.
  const several = useSeveralApps();
  const page = consolePageOf(pathname)?.page ?? null;
  const narrowed = typeof only === "string" && several?.apps.some((candidate) => candidate.app === only) ? only : null;
  const objectPage = !page || isObjectPage(page);
  const computed = useMemo(() => {
    if (!several || objectPage) return { members: null, beyondCap: 0 };
    const kept = narrowed ? several.apps.filter((candidate) => candidate.app === narrowed) : several.apps;
    const set = setMembersOf(kept);
    // One app is that app's own console (ConsoleAppSetScope moves there); none is the URL's app alone.
    return set.members.length > 1 ? set : { members: null, beyondCap: 0 };
  }, [several, objectPage, narrowed]);
  // One object while the members are the same: every read below is keyed on it.
  const membersKey = computed.members ? computed.members.map((member) => `${member.key}:${member.app}`).join(",") : "";
  const members = useMemo(() => computed.members, [membersKey]); // eslint-disable-line react-hooks/exhaustive-deps
  return useAppSetValue(focus, members, computed.beyondCap);
}

/**
 * How long a list page waits, once the catalog is read, for a shell to MOUNT a
 * publisher of its scope before it reads as it can without one. The real
 * shell's nav (AppShellFrame, always mounted, collapsed or not) registers in
 * its mount commit and publishes in its first effect, a frame after the page
 * at most; it is lazy, so on a cold load its chunk races the page's, and the
 * catalog read this wait starts after (a network round trip) is what it races
 * against. 300ms on top: several frames, and below what reads as a hang.
 */
export const SCOPE_PUBLISHER_WAIT_MS = 300;

/**
 * The most a list page ever waits, whatever is mounted: a publisher that never
 * publishes (a group whose read failed keeps the nav's lens unresolved) or a
 * catalog that never settles must not hold the page.
 */
export const SCOPE_WAIT_CAP_MS = 5_000;

/**
 * Whether the URL names several projects (`?projects=a,b|all`, `?group=`,
 * `?tag=`) that the shell has not resolved yet: the catalog is not read, or
 * the nav has not published the URL's scope (usePublishShellScope). Until
 * then a list page waits: rendered as the URL's app alone for that moment,
 * every read it made would be a request for a page nobody sees. A lens zoomed
 * into one project publishes that lens too, so it resolves (to one app).
 *
 * It never waits forever. With no shell at all (outside AppShellFrame, and no
 * publisher mounted by the page's first effect: an embed, a bare preview) it
 * does not wait; with no publisher mounted SCOPE_PUBLISHER_WAIT_MS after the
 * catalog is read (a preview frame whose nav publishes nothing), nor past
 * SCOPE_WAIT_CAP_MS whatever is mounted, nor once the catalog read settles
 * without one. The page then reads as it did before this wait: the set
 * useSeveralApps can tell, else the URL's app alone; a scope published later
 * still turns it into the set.
 */
export function useSetResolving(search: Record<string, unknown>, listPage: boolean): boolean {
  const published = useShellScopeStore((state) => state.published);
  const { inShell } = useShellFrame();
  const { catalog, loading } = useSelectorCatalog(undefined);
  const lens = lensOfSearch(search);
  const scope = scopeOfSearch(search);
  const wanted = listPage && (!!lens || scope?.mode === "many" || scope?.mode === "all");
  // What the URL names, as a key: giving up is for this scope, not the next one.
  const key = wanted ? (lens ? `lens:${lensKey(lens)}` : `scope:${JSON.stringify(scope)}`) : "";
  const matched = !!catalog && !!published && (lens ? sameLens(published.lens, lens) : sameScope(published.scope, scope));
  const catalogSettled = !!catalog || !loading;
  const [gaveUp, setGaveUp] = useState("");
  const waiting = wanted && !matched && gaveUp !== key;

  // No shell: nothing will publish. Read from the store, not the render: a publisher mounted with this page registered in the commit's layout effects.
  useEffect(() => {
    if (waiting && !inShell && useShellScopeStore.getState().publishers === 0) setGaveUp(key);
  }, [waiting, inShell, key]);
  // A shell frame whose nav publishes nothing: no publisher mounted a moment after the catalog is read.
  useEffect(() => {
    if (!waiting || !catalogSettled) return;
    const timer = setTimeout(() => {
      if (useShellScopeStore.getState().publishers === 0) setGaveUp(key);
    }, SCOPE_PUBLISHER_WAIT_MS);
    return () => clearTimeout(timer);
  }, [waiting, catalogSettled, key]);
  // Whatever is mounted, never past the cap.
  useEffect(() => {
    if (!waiting) return;
    const timer = setTimeout(() => setGaveUp(key), SCOPE_WAIT_CAP_MS);
    return () => clearTimeout(timer);
  }, [waiting, key]);

  // A catalog read that settled without a catalog will not resolve anything either.
  return waiting && !(catalogSettled && !catalog);
}

/** What a list page shows while its set resolves (useSetResolving): ForgeResolve's resolving state. */
function SetResolving() {
  return (
    <div className="forge-ui flex h-screen w-full items-start justify-center bg-surface-muted px-8 pt-24" data-testid="console-set-resolving" aria-busy="true">
      <div className="w-full max-w-md space-y-3">
        <SkeletonLoader variant="text" count={2} />
      </div>
    </div>
  );
}

/**
 * `children` over the set of apps the shell shows (module comment), or as
 * they are when it shows one app or the page is about one object. While the
 * URL's several projects resolve, a list page shows SetResolving and reads
 * nothing (useSetResolving).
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

  const resolving = useSetResolving(search as Record<string, unknown>, !!page && !isObjectPage(page));
  const value = useConsoleAppSet(focus, pathname, search.only);
  if (resolving) return <SetResolving />;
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

// ── What the set leaves out ─────────────────────────────────────────────────

/** `names` in words: the first `max`, then how many more. */
function namesInWords(names: readonly string[], max = 3): string {
  const shown = names.slice(0, max).join(", ");
  return names.length > max ? `${shown} and ${names.length - max} more` : shown;
}

const plural = (count: number, one: string, many: string) => (count === 1 ? one : many);

/**
 * THE ONE LINE A SET ADDS AT THE TOP OF A LIST PAGE (module comment): what
 * the union on the page does not hold, in the muted words a one-app page uses
 * for what it could not show, each with its way out. Nothing when the set
 * holds everything in scope, and nothing outside a set.
 *
 *   skipped   projects in scope that bring no app of this org;
 *   the cap   "Showing the 12 most recently deployed of N apps", each app
 *             left out opening on its own (`?only=`);
 *   coverage  members the set's live view could not read (no access, or no
 *             answer), with Retry for those alone, and those it is still
 *             reading.
 */
export function AppSetNotices() {
  const several = useSeveralApps();
  const set = useAppSet();
  const { page, href } = useForgeConsole();
  if (!several || isObjectPage(page)) return null;
  const lines: ReactNode[] = [];

  // A caller (or a test's stand-in) from before `skipped` was said: nothing skipped.
  const skipped: readonly string[] = several.skipped ?? [];
  if (skipped.length > 0) {
    const count = skipped.length;
    lines.push(
      <p key="skipped" className="text-meta text-ink-muted" data-testid="app-set-skipped" title={skipped.join(", ")}>
        {count} {plural(count, "project has", "projects have")} no app in this org: {namesInWords(skipped)}.
      </p>,
    );
  }

  if (set && set.beyondCap > 0) {
    const kept = new Set(set.members.map((member) => member.app));
    const seen = new Set<string>();
    const left = several.apps.filter((candidate) => !kept.has(candidate.app) && !seen.has(candidate.app) && (seen.add(candidate.app), true));
    const total = set.members.length + set.beyondCap;
    lines.push(
      <p key="cap" className="text-meta text-ink-muted" data-testid="app-set-capped">
        Showing the {set.members.length} most recently deployed of {total} apps; every figure on this page is theirs. Open one of the others on its own:{" "}
        {left.map((candidate, index) => (
          <span key={candidate.app}>
            {index > 0 && ", "}
            <Link href={href(page, { only: candidate.app })} className={INK_BUTTON} data-testid={`app-set-capped-open-${candidate.app}`}>
              {candidate.app}
            </Link>
          </span>
        ))}
        .
      </p>,
    );
  }

  if (set) {
    const { failedApps, deniedApps, pendingApps, refetchFailed } = set.liveView;
    const total = set.members.length;
    if (failedApps.length > 0) {
      lines.push(<UnreadNote key="failed" failedApps={failedApps} deniedApps={deniedApps} total={total} refetchFailed={refetchFailed} />);
    }
    // While nothing has answered the page shows its own loading state; this says who is still out once it shows the rest.
    if (pendingApps.length > 0 && pendingApps.length < total) {
      lines.push(
        <p key="pending" role="status" className="text-meta text-ink-muted" data-testid="app-set-pending">
          {pendingApps.length} of {total} apps {plural(pendingApps.length, "is", "are")} still loading: {namesInWords(pendingApps)}.
        </p>,
      );
    }
  }

  if (lines.length === 0) return null;
  return (
    <div className="space-y-1" data-testid="app-set-notices">
      {lines}
    </div>
  );
}

/** The members a set's read could not read, and a Retry for them alone (busy while it runs, whatever else is still loading). */
function UnreadNote({ failedApps, deniedApps, total, refetchFailed }: { failedApps: readonly string[]; deniedApps: readonly string[]; total: number; refetchFailed: () => Promise<void> }) {
  const [retrying, setRetrying] = useState(false);
  const denied = new Set(deniedApps);
  const named = failedApps.map((app) => (denied.has(app) ? `${app} (no access)` : app));
  const retry = () => {
    setRetrying(true);
    void refetchFailed().finally(() => setRetrying(false));
  };
  return (
    <p role="status" className="flex flex-wrap items-center gap-x-2 text-meta text-ink-muted" data-testid="app-set-unread">
      <span>
        {failedApps.length} of {total} apps couldn&apos;t be read, so {plural(failedApps.length, "its", "their")} items are not on this page: {namesInWords(named)}.
      </span>
      <button type="button" className={INK_BUTTON} onClick={retry} disabled={retrying} data-testid="app-set-unread-retry">
        {retrying ? "Retrying…" : "Retry"}
      </button>
    </p>
  );
}
