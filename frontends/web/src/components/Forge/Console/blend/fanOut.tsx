// Copyright (c) 2026 Reliant Labs

/**
 * PER-APP READS ON A BLENDED PAGE (dev-docs/design/group-console.md), for
 * the data no backend read returns for several apps at once.
 *
 *   const attention = useFanOut(scope.shown, useAppAttention, { page, console: true });
 *   …
 *   {attention.probes}
 *   <List items={mergeTagged(scope.shown, attention.results, (r) => r.items, byTone)} />
 *
 * Each app gets a headless PROBE that calls `useOne(app)` and publishes its
 * result into one map, keyed by app; the page merges the map. With
 * `console: true` the probe runs inside that app's own console context
 * (useProjectConsoleValue, the context ConsoleLayout builds for the app
 * alone), so the one-app hooks run unchanged there: the roster, rollback
 * targets, the promote flow. `render` draws what must live in the app's
 * context (a promote dialog) from inside the probe.
 *
 * Rules:
 *   - `useOne` returns MEMOISED values: results are compared field by field
 *     (sameFields), and a field that is a new object on every render would
 *     publish forever.
 *   - Probes mount only for the apps given (a page passes `scope.shown`,
 *     already capped at BLEND_MAX_APPS), so the cap bounds the fan-out.
 *   - An app whose probe has not published is pending: `results.has(app)`
 *     is false, and `pending` counts it.
 *   - Render `probes` once, anywhere on the page: they draw nothing of their own.
 */

import { useEffect, useState, type ReactNode } from "react";

import { AppScopeProvider } from "@/fixtures/scope";

import { ForgeConsoleContext } from "../consoleContextValue";
import type { ConsolePage } from "../paths";
import type { SeveralApp } from "../severalProjects";
import { useProjectConsoleValue } from "../severalProjectSections";

export interface FanOut<T> {
  /** Each app's published result, by app (SeveralApp.app). */
  results: ReadonlyMap<string, T>;
  /** The apps whose probe has not published yet. */
  pending: number;
  /** The probes: render once, anywhere. */
  probes: ReactNode;
}

export interface FanOutOptions<T> {
  /** The page the probes stand for: the console context's page. */
  page: ConsolePage;
  /** Run `useOne` inside the app's console context (useForgeConsole reads that app). */
  console?: boolean;
  /** What the probe draws inside the app's context (a dialog), from its result. */
  render?: (value: T, app: SeveralApp) => ReactNode;
}

/** Whether two results hold the same values, field by field (identity for non-objects). */
export function sameFields(a: unknown, b: unknown): boolean {
  if (Object.is(a, b)) return true;
  if (typeof a !== "object" || typeof b !== "object" || a === null || b === null) return false;
  const keysA = Object.keys(a);
  const keysB = Object.keys(b);
  if (keysA.length !== keysB.length) return false;
  return keysA.every((key) => Object.prototype.hasOwnProperty.call(b, key) && Object.is((a as Record<string, unknown>)[key], (b as Record<string, unknown>)[key]));
}

export function useFanOut<T>(apps: readonly SeveralApp[], useOne: (app: SeveralApp) => T, options: FanOutOptions<T>): FanOut<T> {
  const [results, setResults] = useState<ReadonlyMap<string, T>>(() => new Map());
  const publish = (app: string, value: T | undefined) =>
    setResults((prev) => {
      if (value === undefined) {
        if (!prev.has(app)) return prev;
        const next = new Map(prev);
        next.delete(app);
        return next;
      }
      if (prev.has(app) && sameFields(prev.get(app), value)) return prev;
      return new Map(prev).set(app, value);
    });
  // Only the apps still given count: a probe unmounting clears its entry, but the map may lag a render.
  const current = new Map<string, T>();
  for (const candidate of apps) {
    const value = results.get(candidate.app);
    if (value !== undefined) current.set(candidate.app, value);
  }
  const probes = apps.map((candidate) =>
    options.console ? (
      <ConsoleProbe key={candidate.key} app={candidate} page={options.page} useOne={useOne} publish={publish} render={options.render} />
    ) : (
      <AppScopeProvider key={candidate.key} app={candidate.app}>
        <Probe app={candidate} useOne={useOne} publish={publish} render={options.render} />
      </AppScopeProvider>
    ),
  );
  return { results: current, pending: apps.length - current.size, probes: <>{probes}</> };
}

interface ProbeProps<T> {
  app: SeveralApp;
  useOne: (app: SeveralApp) => T;
  publish: (app: string, value: T | undefined) => void;
  render?: (value: T, app: SeveralApp) => ReactNode;
}

function Probe<T>({ app, useOne, publish, render }: ProbeProps<T>) {
  const value = useOne(app);
  useEffect(() => {
    publish(app.app, value);
  });
  useEffect(() => () => publish(app.app, undefined), [app.app]); // eslint-disable-line react-hooks/exhaustive-deps
  return render ? <>{render(value, app)}</> : null;
}

/** A probe inside its app's console context; nothing is published until the app's Reliant project is known. */
function ConsoleProbe<T>({ page, ...props }: ProbeProps<T> & { page: ConsolePage }) {
  const { value, listed } = useProjectConsoleValue(props.app, page, { strictEnv: true });
  if (!listed) return null;
  return (
    <AppScopeProvider app={props.app.app}>
      <ForgeConsoleContext.Provider value={value}>
        <Probe {...props} />
      </ForgeConsoleContext.Provider>
    </AppScopeProvider>
  );
}

/** An item of a blended list, with the app it is from. */
export interface Tagged<T> {
  app: SeveralApp;
  item: T;
}

/**
 * One list of every app's items, each tagged with its app, in `compare`'s
 * order (stable: ties keep the apps' order, then each app's own).
 */
export function mergeTagged<R, T>(
  apps: readonly SeveralApp[],
  results: ReadonlyMap<string, R>,
  pick: (result: R) => readonly T[] | undefined,
  compare?: (a: T, b: T) => number,
): Tagged<T>[] {
  const merged: Tagged<T>[] = [];
  for (const candidate of apps) {
    const result = results.get(candidate.app);
    if (result === undefined) continue;
    for (const item of pick(result) ?? []) merged.push({ app: candidate, item });
  }
  return compare ? merged.sort((a, b) => compare(a.item, b.item)) : merged;
}
