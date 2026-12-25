// Copyright (c) 2025 Reliant Labs

/**
 * THE ENVIRONMENT SCOPE: environment is a filter in the top
 * bar, on every page, not a place.
 *
 *   - It is `?env=<name>` or `?env=all`, the one scope param every list page
 *     honours. A page whose path names an environment pins that one instead.
 *   - It is remembered PER PROJECT (localStorage), so coming back to a
 *     project opens the scope you left it on.
 *   - The default is `prod`, not All: the question a reader opens the console
 *     with is almost always about production, and a page summed over every
 *     preview and dev stack answers it worse.
 *
 * A remembered or linked environment that no longer exists (a preview torn
 * down, a typo) falls back to prod, then All, rather than scoping every page
 * to nothing.
 */

import type { RosterEnv } from "@/services/forge/roster";

import { isSampleApp } from "../Sample/sampleApp";
import { orderEnvsBy } from "./envOrder";

export const ENV_ALL = "all";
/** What the scope control says on a dashboard whose signals belong to no environment. */
export const PLATFORM_SCOPE_LABEL = "platform-wide (not per environment)";
export const DEFAULT_ENV = "prod";

const storageKey = (project: string) => `forge.console.env.${project}`;

export function rememberedEnv(project: string): string | null {
  try {
    return window.localStorage.getItem(storageKey(project));
  } catch {
    return null;
  }
}

export function rememberEnv(project: string, env: string): void {
  // The forge tour's sample app is no one's: nothing about it is kept for a later visit.
  if (isSampleApp(project)) return;
  try {
    window.localStorage.setItem(storageKey(project), env);
  } catch {
    // Storage full or disabled: the scope still works for this visit.
  }
}

/**
 * The scope in effect. `known` is the project's environment names, or null
 * while they are still arriving — until then the candidate stands, so the
 * first render already reads the right scope instead of All-then-prod.
 */
export function resolveEnvScope(
  param: string | undefined,
  remembered: string | null,
  known: readonly string[] | null
): string {
  const candidate = param || remembered || DEFAULT_ENV;
  if (known === null || candidate === ENV_ALL || known.includes(candidate)) return candidate;
  return known.includes(DEFAULT_ENV) ? DEFAULT_ENV : ENV_ALL;
}

/** The environment names a scope covers: one, or every one of `envs`. */
export function envsInScope<T extends { name: string }>(env: string, envs: readonly T[]): T[] {
  return env === ENV_ALL ? [...envs] : envs.filter((candidate) => candidate.name === env);
}

export interface ScopeOption {
  name: string;
  /** Recorded by Reliant (false: declared only in the checkout). */
  recorded: boolean;
  /** Declared short-lived (forge's `ephemeral` lifecycle): it sorts after the long-lived ones (envOrder.ts). */
  ephemeral?: boolean;
  /**
   * The environments its releases come through first, when a release
   * pipeline is declared (envOrder.ts): the control plane's
   * `pipeline_after` (LiveEnv.pipelineAfter). Unset for an environment that
   * declares none, and for every one from an older control plane, whose
   * order is then by name.
   */
  after?: readonly string[];
}

/**
 * The scope control's choices: the long-lived environments in the segment,
 * in the console's environment order (envOrder.ts: a declared release
 * pipeline first, then by name, a declared-ephemeral one last), and previews
 * collapsed into one menu, because there can be dozens and each lives for one pull request.
 */
export function scopeOptions(envs: readonly RosterEnv[]): { long: ScopeOption[]; previews: ScopeOption[] } {
  const long = orderEnvsBy(
    envs
      .filter((env) => env.live?.kind !== "preview")
      .map((env): ScopeOption => {
        const option: ScopeOption = { name: env.name, recorded: env.source === "backend" };
        if (env.forge?.lifecycle?.trim().toLowerCase() === "ephemeral") option.ephemeral = true;
        if (env.live?.pipelineAfter?.length) option.after = env.live.pipelineAfter;
        return option;
      }),
    (option) => option
  );
  const previews = orderEnvsBy(
    envs.filter((env) => env.live?.kind === "preview").map((env): ScopeOption => ({ name: env.name, recorded: true, ephemeral: true })),
    (option) => option
  );
  return { long, previews };
}
