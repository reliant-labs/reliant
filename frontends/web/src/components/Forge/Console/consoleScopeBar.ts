// Copyright (c) 2026 Reliant Labs

/**
 * A SEAM in the console's bar: the host's scope levels in place of the
 * console's own breadcrumb root. The app registers its breadcrumb zoom bar
 * (Layout/scope/ScopeBreadcrumb.tsx: All projects / a group / a project / a
 * service) from its own nav's module, so the console, which the public demo
 * draws too, never imports the app's scope; a host that registers nothing
 * (the demo) keeps the console's own trail (ConsoleBreadcrumb).
 */

import type { ComponentType } from "react";
import { create } from "zustand";

import type { Crumb } from "./consoleCrumbs";
import type { ConsolePage } from "./paths";

export interface ConsoleScopeBarProps {
  /** The console's app (its segment in the URL). */
  app: string;
  page: ConsolePage;
  env: string;
  /** The page's own trail (consoleCrumbs), after the scope's levels. */
  crumbs: Crumb[];
  /** Whether the page shows every project in scope: the console over the set (Console/consoleAppSet.tsx). */
  across: boolean;
  pathname: string;
}

const useConsoleScopeBarStore = create<{ bar: ComponentType<ConsoleScopeBarProps> | null; actions: ComponentType | null }>(() => ({ bar: null, actions: null }));

/** The host's scope bar and its page actions (Edit group); returns the unregister. */
export function registerConsoleScopeBar(bar: ComponentType<ConsoleScopeBarProps>, actions?: ComponentType): () => void {
  useConsoleScopeBarStore.setState({ bar, actions: actions ?? null });
  return () => useConsoleScopeBarStore.setState((state) => (state.bar === bar ? { bar: null, actions: null } : state));
}

export function useConsoleScopeBar(): { bar: ComponentType<ConsoleScopeBarProps> | null; actions: ComponentType | null } {
  const bar = useConsoleScopeBarStore((state) => state.bar);
  const actions = useConsoleScopeBarStore((state) => state.actions);
  return { bar, actions };
}
