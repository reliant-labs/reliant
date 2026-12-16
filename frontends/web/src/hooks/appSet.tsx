// Copyright (c) 2026 Reliant Labs

/**
 * THE CONSOLE OVER A SET OF APPS (owner, 2026-12-16; dev-docs/design/group-console.md).
 *
 * A project group, a tag, a chosen several or every project is shown as ONE
 * app whose services, environments, releases, secrets… are the union of its
 * members'. The console's pages are the one-app pages, unchanged: what makes
 * them show the union is this module, at the data layer.
 *
 *   AppSetProvider   ConsoleLayout mounts it around a list page when the shell
 *                    shows several apps. Inside it the console's app (`focus`,
 *                    the URL's) STANDS FOR THE SET in every read that names it.
 *   useAppsOf(app)   what a read naming `app` covers: the members when `app`
 *                    is the focus, else `[app]`. A hook with a plural backend
 *                    read passes the list; one without fans out per member
 *                    (useSetQueries) and merges into the shape its one-app
 *                    answer has.
 *   merged envs      the set's environments are the UNION OF NAMES: one `prod`
 *                    holding every member's `prod`. Its id is synthetic
 *                    (`mergedEnvId`), never sent on the wire: a read given it
 *                    expands it to the members' ids (expandEnvIds); a read's
 *                    answer still carries each member's own id, which
 *                    `canonicalEnvId` maps back to the merged one when a page
 *                    compares it with the roster's.
 *   ownership        every member env id knows its app (appOfEnvId), so a row
 *                    knows its owner: for an action (promote, roll back, set a
 *                    secret: MemberConsole runs that app's own flow) and for a
 *                    link to an object of one app (an object page is one app's).
 *   collisions       a name two members both use is shown qualified,
 *                    `blog/api` (qualify, from `naming`: which members use
 *                    each name); every other name is as is. ownerOf reads it
 *                    back: the member and the name it knows.
 *
 * Outside a set every helper is the identity, so a one-app page and its
 * tests see nothing of this.
 */

import { createContext, useContext, useMemo, type ReactNode } from "react";

import type { LiveEnv, LivePhase } from "@/services/forge/live";

import type { MemberFailure, SetQueryResult } from "./appSetQueries";
import type { LiveViewResult } from "./forge-queries";

/** A set reads at most this many apps (the most recently deployed first): a performance bound, not a rule. */
export const APP_SET_MAX = 12;

/** One app of the set. */
export interface AppSetMember {
  /** The forge app every read names it by. */
  app: string;
  /** The project's name, for a picker. */
  name: string;
  /** The shell's row key (a Reliant project id, or `app:<name>` for an app with no project here). */
  key: string;
  /** The Reliant project that declares it, which is what reaches a daemon (promote plans); null when none here does. */
  projectId: string | null;
}

/** What a set holds once its members' environments are read. */
export interface AppSetValue {
  /** The console's app (the URL's): a read naming it covers the set. */
  focus: string;
  /** The member apps, in the shell's order. */
  members: readonly AppSetMember[];
  /** Apps in scope beyond APP_SET_MAX, left out of the reads. */
  beyondCap: number;
  /** A member env's id → its app. */
  appOfEnv: ReadonlyMap<string, string>;
  /** A merged env's id → the member envs it holds. */
  membersOfEnv: ReadonlyMap<string, readonly LiveEnv[]>;
  /**
   * The set's live view (merged envs): what useLiveView(focus) answers inside
   * the set, and which members it could not read or is still reading
   * (SetCoverage; AppSetNotices says so on the page).
   */
  liveView: SetQueryResult<LiveViewResult>;
  /** Which members use each name: what decides a name is shown qualified (module comment). */
  naming: AppSetNaming;
}

/** Each name a set's pages show → the members that use it. */
export interface AppSetNaming {
  /** Workload, service and job names (ListWorkloads over the set). */
  workloads: ReadonlyMap<string, ReadonlySet<string>>;
  /** Release versions (each member's releases). */
  versions: ReadonlyMap<string, ReadonlySet<string>>;
}

export type NameKind = keyof AppSetNaming;

export const NO_NAMING: AppSetNaming = { workloads: new Map(), versions: new Map() };

const AppSetContext = createContext<AppSetValue | null>(null);

/**
 * `children` with `value` as the set, or with no set (`null`: a one-app
 * region inside a set, MemberConsole's).
 */
export function AppSetProvider({ value, children }: { value: AppSetValue | null; children: ReactNode }) {
  return <AppSetContext.Provider value={value}>{children}</AppSetContext.Provider>;
}

/** The set in effect, or null (one app). */
export function useAppSet(): AppSetValue | null {
  return useContext(AppSetContext);
}

/** The apps a read naming `app` covers (module comment); memoised. */
export function useAppsOf(app: string | null | undefined): string[] {
  const set = useAppSet();
  return useMemo(() => appsOf(set, app), [set, app]);
}

export function appsOf(set: AppSetValue | null, app: string | null | undefined): string[] {
  if (!app) return [];
  if (set && app === set.focus) return set.members.map((member) => member.app);
  return [app];
}

/** Whether `app` stands for a set of several apps here. */
export function isSetFocus(set: AppSetValue | null, app: string | null | undefined): set is AppSetValue {
  return !!set && !!app && app === set.focus;
}

/**
 * Whether a member's live view is a failure (useSetQuery's `failureOf`): the
 * read resolves its errors into an answer, so a member that was refused or did
 * not answer is told apart here. Not configured or no control plane is the
 * console's, not a member's, and every page already says so.
 */
export function liveViewFailure(result: LiveViewResult): MemberFailure | null {
  if (result.availability === "no-access") return "denied";
  if (result.availability === "unreachable") return "failed";
  return null;
}

// ── Environments ────────────────────────────────────────────────────────────

const MERGED_PREFIX = "appset:";

/** The synthetic id of the set's environment `name`. */
export function mergedEnvId(name: string): string {
  return `${MERGED_PREFIX}${name}`;
}

export function isMergedEnvId(id: string): boolean {
  return id.startsWith(MERGED_PREFIX);
}

/** The environment name a set's env id stands for. */
export function mergedEnvName(id: string): string {
  return id.slice(MERGED_PREFIX.length);
}

/** The member env ids `ids` stand for: a merged id expands to its members', any other is itself. */
export function expandEnvIds(set: AppSetValue | null, ids: readonly string[]): string[] {
  if (!set) return [...ids];
  const out: string[] = [];
  for (const id of ids) {
    const members = set.membersOfEnv.get(id);
    if (members) out.push(...members.map((env) => env.id));
    else if (!isMergedEnvId(id)) out.push(id);
  }
  return out;
}

/** The roster's id for a member env id (the merged env it belongs to); itself outside a set. */
export function canonicalEnvId(set: AppSetValue | null, id: string): string {
  if (!set) return id;
  for (const [merged, members] of set.membersOfEnv) if (members.some((env) => env.id === id)) return merged;
  return id;
}

/** The app a member env id belongs to; undefined for an id the set does not hold. */
export function appOfEnvId(set: AppSetValue | null, id: string): string | undefined {
  return set?.appOfEnv.get(id);
}

/** The member env of `app` named `name`, else null. */
export function memberEnv(set: AppSetValue | null, app: string, name: string): LiveEnv | null {
  return set?.membersOfEnv.get(mergedEnvId(name))?.find((env) => env.project === app) ?? null;
}

/** The env-id helpers a page needs, memoised; the identity outside a set. */
export function useEnvIds() {
  const set = useAppSet();
  return useMemo(
    () => ({
      set,
      expand: (ids: readonly string[]) => expandEnvIds(set, ids),
      canonical: (id: string) => canonicalEnvId(set, id),
      appOf: (id: string) => appOfEnvId(set, id),
    }),
    [set],
  );
}

const PHASE_RANK: Partial<Record<LivePhase, number>> = { degraded: 0, held: 1, progressing: 2, pending: 3, stabilizing: 4 };

function newest(envs: readonly LiveEnv[]): LiveEnv {
  const time = (env: LiveEnv) => Date.parse(env.promotedAt ?? "") || 0;
  return envs.reduce((lead, env) => (time(env) > time(lead) ? env : lead));
}

/**
 * The set's environments from each member's (`byApp`, in the set's order):
 * one per name, holding every member env of that name.
 *
 * The merged env reads as the member that moved last (its release, who put it
 * there and when), with the worst rollout phase of any member, every member's
 * holds, and declared when any member is.
 */
export function mergeLiveEnvs(
  focus: string,
  byApp: readonly { app: string; envs: readonly LiveEnv[] }[],
  naming: AppSetNaming = NO_NAMING,
): { envs: LiveEnv[]; appOfEnv: Map<string, string>; membersOfEnv: Map<string, LiveEnv[]> } {
  const appOfEnv = new Map<string, string>();
  const membersOfEnv = new Map<string, LiveEnv[]>();
  for (const { app, envs } of byApp) {
    for (const env of envs) {
      appOfEnv.set(env.id, app);
      const key = mergedEnvId(env.name);
      const list = membersOfEnv.get(key) ?? [];
      list.push({ ...env, project: env.project || app });
      membersOfEnv.set(key, list);
    }
  }
  const envs: LiveEnv[] = [];
  for (const [id, members] of membersOfEnv) {
    const lead = newest(members);
    const phase = members.reduce<LivePhase>(
      (worst, env) => ((PHASE_RANK[env.phase] ?? 9) < (PHASE_RANK[worst] ?? 9) ? env.phase : worst),
      lead.phase,
    );
    const kinds = new Set(members.map((env) => env.kind));
    envs.push({
      ...lead,
      id,
      project: focus,
      release: lead.release ? qualifyBy(naming.versions, lead.project, lead.release) : "",
      // A name previews and long-lived envs share is long-lived (a preview is named for its branch).
      kind: kinds.size === 1 ? lead.kind : members.find((env) => env.kind !== "preview")?.kind ?? lead.kind,
      declared: members.some((env) => env.declared),
      phase,
      holds: members.flatMap((env) => env.holds),
    });
  }
  return { envs, appOfEnv, membersOfEnv };
}

// ── Telemetry scopes ────────────────────────────────────────────────────────

/** The fields of a telemetry read's scope (ObsScope, DeliveryScope, IssueScope) a set resolves. */
interface ProjectScoped {
  projectId?: string;
  projectIds?: string[];
  envIds: string[];
}

/**
 * `scope` as the set reads it: the focus as every member (`projectIds`, one
 * plural read), a merged env as its members' ids. Any other scope is as is.
 */
export function resolveScope<S extends ProjectScoped>(set: AppSetValue | null, scope: S | null): S | null {
  if (!scope || !set) return scope;
  const focus = scope.projectId === set.focus;
  const merged = scope.envIds.some(isMergedEnvId);
  if (!focus && !merged) return scope;
  const next: S = { ...scope };
  if (focus) {
    delete next.projectId;
    next.projectIds = set.members.map((member) => member.app);
  }
  if (merged) next.envIds = expandEnvIds(set, scope.envIds);
  return next;
}

/** resolveScope in the set in effect, memoised on the scope. */
export function useSetScope<S extends ProjectScoped>(scope: S | null): S | null {
  const set = useAppSet();
  return useMemo(() => resolveScope(set, scope), [set, scope]);
}

// ── Names ───────────────────────────────────────────────────────────────────

const SEP = "/";

/** `name` as the set shows it: `app/name` when another member uses the same name, else as is. */
export function qualifyBy(owners: ReadonlyMap<string, ReadonlySet<string>>, app: string | undefined, name: string, local?: ReadonlySet<string>): string {
  if (!app || !name) return name;
  return (owners.get(name)?.size ?? 0) > 1 || local?.has(name) ? `${app}${SEP}${name}` : name;
}

/** `name` of `app` as the set in effect shows it; as is outside a set. */
export function qualify(set: AppSetValue | null, kind: NameKind, app: string | undefined, name: string, local?: ReadonlySet<string>): string {
  return set ? qualifyBy(set.naming[kind], app, name, local) : name;
}

/**
 * The member a name the set shows belongs to, and the name its own app
 * knows: `blog/api` is blog's `api`; an unqualified name is its one owner's.
 * `app` undefined: the set does not know (or several members use it).
 */
export function ownerOf(set: AppSetValue | null, kind: NameKind, shown: string): { app: string | undefined; name: string } {
  if (!set) return { app: undefined, name: shown };
  const at = shown.indexOf(SEP);
  if (at > 0) {
    const app = shown.slice(0, at);
    if (set.members.some((member) => member.app === app)) return { app, name: shown.slice(at + 1) };
  }
  const owners = set.naming[kind].get(shown);
  return { app: owners?.size === 1 ? [...owners][0] : undefined, name: shown };
}

/** The bare name a shown name stands for (`blog/api` → `api`). */
export function bareName(set: AppSetValue | null, kind: NameKind, shown: string): string {
  return ownerOf(set, kind, shown).name;
}

/** The names more than one app uses, among `items`. */
export function collidingNames<T>(items: readonly T[], appOf: (item: T) => string | undefined, nameOf: (item: T) => string): Set<string> {
  const owners = ownersOf(items, appOf, nameOf);
  return new Set([...owners].filter(([, apps]) => apps.size > 1).map(([name]) => name));
}

/** Each name among `items` → the apps that use it. */
export function ownersOf<T>(items: readonly T[], appOf: (item: T) => string | undefined, nameOf: (item: T) => string): Map<string, Set<string>> {
  const owners = new Map<string, Set<string>>();
  for (const item of items) {
    const app = appOf(item);
    const name = nameOf(item);
    if (!app || !name) continue;
    const apps = owners.get(name) ?? new Set<string>();
    apps.add(app);
    owners.set(name, apps);
  }
  return owners;
}
