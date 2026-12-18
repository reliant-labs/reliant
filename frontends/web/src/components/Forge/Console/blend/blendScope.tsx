// Copyright (c) 2026 Reliant Labs

/**
 * THE SCOPE OF A BLENDED PAGE (dev-docs/design/group-console.md): which apps
 * a page across several shows, in which environment and over which window,
 * and which it leaves out and why.
 *
 *   shown       in scope, kept by `?only=`, deployed, with the chosen
 *               environment, within BLEND_MAX_APPS (the most recently
 *               deployed first), in the shell's order.
 *   env         the top bar's `?env=`, as it is: an app without it is not
 *               shown in another environment (`notInEnv`), never a fallback.
 *   range       `?range=`, one window for every app (OVERVIEW_RANGE default).
 *
 * Deployed-ness and each app's environments come from ONE org-wide read
 * (useApps: ListEnvironments + GetStatus), so the scope costs no request per
 * app; the per-app reads (fanOut.tsx) are made only for `shown`.
 */

import { useMemo, type ReactNode } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";

import { useApps } from "@/hooks/apps-queries";
import type { AppEnv, AppSummary } from "@/services/forge/apps";
import { RANGE_PRESETS, type RangePreset } from "@/services/controlPlane/observability/window";

import { OVERVIEW_RANGE } from "../../Workloads/workloadModel";
import type { AggregatePageProps } from "../aggregate/registry";
import { DEFAULT_ENV, ENV_ALL } from "../envScope";
import { ConsolePageHeader } from "../severalSectionContext";
import { ProjectFilter, useOnlyFilter, type SeveralApp } from "../severalProjects";

/** A blended page fans out per-app reads over at most this many apps (the `?only=` app always fits). */
export const BLEND_MAX_APPS = 12;

/** What every blended page is given: the aggregate registry's props (aggregate/registry.ts). */
export type BlendedPageProps = AggregatePageProps;

/** An app a blended page shows, with what the org-wide read knows of it. */
export interface BlendedApp extends SeveralApp {
  /** The app's environments, prod first (useApps), or undefined while they load. */
  summary: AppSummary | undefined;
  /** Its environments in the page's scope: the chosen one, or every long-lived one under `all`. */
  envs: AppEnv[];
}

export interface BlendScope {
  mode: "many" | "all";
  /** Every app in scope, before the filter. */
  all: readonly SeveralApp[];
  /** The apps the page shows (the module comment). */
  shown: readonly BlendedApp[];
  only: string | undefined;
  setOnly: (app: string | undefined) => void;
  env: string;
  range: RangePreset;
  setRange: (range: RangePreset) => void;
  /** Kept by the filter but left out: nothing deployed; no environment of that name; over the cap. */
  undeployed: readonly SeveralApp[];
  notInEnv: readonly SeveralApp[];
  beyondCap: readonly SeveralApp[];
  /** The union of the in-scope apps' environment names, prod first: the top bar's choices. */
  envNames: readonly string[];
  /** The org-wide read has not answered yet. */
  loading: boolean;
  /** Whether the page's data comes from what is deployed (BlendOptions): false, the environment does not narrow it. */
  needsDeploy: boolean;
}

/** The environment `?env=` names, as it is (DEFAULT_ENV when it names none). */
export function blendEnvOf(search: { env?: unknown }): string {
  return typeof search.env === "string" && search.env ? search.env : DEFAULT_ENV;
}

function rangeOf(value: unknown): RangePreset {
  return (RANGE_PRESETS as readonly unknown[]).includes(value) ? (value as RangePreset) : OVERVIEW_RANGE;
}

/** Each app's environments in the scope `env`: the one named, or every long-lived one. */
export function envsInBlend(summary: AppSummary | undefined, env: string): AppEnv[] {
  if (!summary) return [];
  return env === ENV_ALL ? summary.envs.filter((candidate) => !candidate.preview) : summary.envs.filter((candidate) => candidate.name === env);
}

/** The environment names of `summaries`, prod first, then by name. */
export function envNamesOf(summaries: readonly (AppSummary | undefined)[]): string[] {
  const names = new Set<string>();
  for (const summary of summaries) for (const env of summary?.envs ?? []) names.add(env.name);
  return [...names].sort((a, b) => (a === DEFAULT_ENV ? -1 : b === DEFAULT_ENV ? 1 : a.localeCompare(b)));
}

/**
 * Which of `apps` a blended page shows (the module comment), as a pure
 * function of the org-wide summaries, so the rule is tested on its own.
 * `summaries` undefined: still loading, when every app the catalog calls
 * deployed is kept.
 */
export function blendApps(
  apps: readonly SeveralApp[],
  summaries: readonly AppSummary[] | undefined,
  env: string,
  only: string | undefined,
  { needsDeploy = true }: BlendOptions = {},
): Pick<BlendScope, "shown" | "undeployed" | "notInEnv" | "beyondCap"> {
  const kept = only ? apps.filter((candidate) => candidate.app === only) : [...apps];
  const byName = new Map((summaries ?? []).map((summary) => [summary.name, summary]));
  const undeployed: SeveralApp[] = [];
  const notInEnv: SeveralApp[] = [];
  const candidates: BlendedApp[] = [];
  for (const candidate of kept) {
    const summary = byName.get(candidate.app);
    // A page whose data needs no deploy (Tests: CI records runs before any release) shows every app.
    if (!needsDeploy) {
      candidates.push({ ...candidate, summary, envs: envsInBlend(summary, env) });
      continue;
    }
    const deployed = summaries ? !!summary && (summary.envs.length > 0 || summary.previews > 0) : candidate.deployed !== false;
    if (!deployed) {
      undeployed.push(candidate);
      continue;
    }
    const envs = envsInBlend(summary, env);
    // Under a named environment an app that has none of that name is left out, never shown in another.
    if (summaries && env !== ENV_ALL && envs.length === 0) {
      notInEnv.push(candidate);
      continue;
    }
    candidates.push({ ...candidate, summary, envs });
  }
  if (candidates.length <= BLEND_MAX_APPS) return { shown: candidates, undeployed, notInEnv, beyondCap: [] };
  // Over the cap: the most recently deployed, shown in the shell's order.
  const recency = (candidate: BlendedApp) => Date.parse(candidate.summary?.lastDeployedAt ?? "") || 0;
  const keep = new Set([...candidates].sort((a, b) => recency(b) - recency(a)).slice(0, BLEND_MAX_APPS).map((candidate) => candidate.key));
  return {
    shown: candidates.filter((candidate) => keep.has(candidate.key)),
    undeployed,
    notInEnv,
    beyondCap: candidates.filter((candidate) => !keep.has(candidate.key)),
  };
}

export interface BlendOptions {
  /**
   * Whether the page's data comes from what is deployed (the default). False
   * for a page whose data needs no deploy (Tests): every app in scope is
   * shown, whatever its environments, and only the cap leaves any out.
   */
  needsDeploy?: boolean;
}

/** The scope of the blended page `props` stands for (the module comment). */
export function useBlendScope({ apps, mode }: Pick<BlendedPageProps, "apps" | "mode">, options: BlendOptions = {}): BlendScope {
  const needsDeploy = options.needsDeploy ?? true;
  const search = useSearch({ strict: false }) as { env?: unknown; range?: unknown };
  const navigate = useNavigate();
  const { only, setOnly } = useOnlyFilter(apps);
  const { apps: summaries, loading } = useApps();
  const env = blendEnvOf(search);
  const range = rangeOf(search.range);
  const blended = useMemo(
    () => blendApps(apps, loading ? undefined : summaries, env, only, { needsDeploy }),
    [apps, summaries, loading, env, only, needsDeploy],
  );
  const envNames = useMemo(() => {
    const inScope = new Set(apps.map((candidate) => candidate.app));
    return envNamesOf(summaries.filter((summary) => inScope.has(summary.name)));
  }, [apps, summaries]);
  const setRange = (next: RangePreset) =>
    void navigate({
      to: ".",
      search: (prev: Record<string, unknown>) => ({ ...prev, range: next === OVERVIEW_RANGE ? undefined : next }),
      replace: true,
    } as never);
  return { mode, all: apps, only, setOnly, env, range, setRange, envNames, loading, needsDeploy, ...blended };
}

const names = (apps: readonly SeveralApp[]) => apps.map((candidate) => candidate.name).join(", ");

/** The apps a blended page leaves out, and why, in one muted line; nothing when it leaves none out. */
export function BlendNotes({ scope }: { scope: Pick<BlendScope, "undeployed" | "notInEnv" | "beyondCap" | "env"> }) {
  const parts: string[] = [];
  if (scope.notInEnv.length > 0) parts.push(`No ${scope.env}: ${names(scope.notInEnv)}`);
  if (scope.undeployed.length > 0) parts.push(`Not deployed: ${names(scope.undeployed)}`);
  if (scope.beyondCap.length > 0)
    parts.push(`${scope.beyondCap.length} more ${scope.beyondCap.length === 1 ? "app" : "apps"} (${names(scope.beyondCap)}): pick one with the filter`);
  if (parts.length === 0) return null;
  return (
    <p className="text-meta text-ink-muted" data-testid="blend-notes">
      {parts.join(" · ")}
    </p>
  );
}

/**
 * Whether a blended page names each item's app (an AppTag, an App column):
 * only when it shows more than one. With one app shown (`?only=`, or a group
 * with one deployed app) every tag would say the same thing the header does.
 */
export function blendTagged(scope: Pick<BlendScope, "shown">): boolean {
  return scope.shown.length > 1;
}

/**
 * A blended page's facts: "5 apps in prod", "One app in all environments",
 * and "3 of 4 apps in prod" when the scope has apps the page leaves out (the
 * notes say which and why).
 */
export function blendFacts(scope: Pick<BlendScope, "shown" | "env" | "only"> & { all?: readonly unknown[]; needsDeploy?: boolean }): string {
  const count = scope.shown.length;
  const total = scope.all?.length ?? count;
  const apps = scope.only ? "One app" : total > count ? `${count} of ${total} apps` : `${count} ${count === 1 ? "app" : "apps"}`;
  // A page the environment does not narrow (Tests) names no environment.
  if (scope.needsDeploy === false) return apps;
  return `${apps} in ${scope.env === ENV_ALL ? "all environments" : scope.env}`;
}

/**
 * A blended page's header: the console page header (ConsolePageHeader), the
 * one-app pages' recipe. The title row holds the scope's facts, the page's
 * own facts, the status and the page's controls; under it the app filter
 * (`?only=`), then the notes.
 */
export function BlendHeader({
  title,
  scope,
  meta,
  attention,
  controls,
  testId,
}: {
  title: string;
  scope: BlendScope;
  /** After the scope's facts, each joined by `·`: counts, a window. A fragment's children are each one fact. */
  meta?: ReactNode;
  /** How many things need attention: the header's status fact. */
  attention?: number;
  /** On the right: the window, the page's actions. */
  controls?: ReactNode;
  testId?: string;
}) {
  const filtered = scope.all.length > 1;
  // An app with nothing deployed is a muted pill that says so (ProjectFilter): a notes line saying
  // only that again goes.
  const pillsSayUndeployed =
    filtered && scope.notInEnv.length === 0 && scope.beyondCap.length === 0 && scope.undeployed.every((candidate) => candidate.deployed === false);
  return (
    <ConsolePageHeader
      density="compact"
      title={title}
      meta={
        <>
          <span data-testid="blend-facts">{blendFacts(scope)}</span>
          {meta}
        </>
      }
      attention={attention}
      controls={controls}
      below={
        <>
          {filtered && <ProjectFilter apps={scope.all} only={scope.only} onChange={scope.setOnly} />}
          <BlendNotes scope={pillsSayUndeployed ? { ...scope, undeployed: [] } : scope} />
        </>
      }
      testId={testId ?? "blend-header"}
    />
  );
}
