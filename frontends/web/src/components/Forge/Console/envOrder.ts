// Copyright (c) 2025 Reliant Labs

/**
 * THE ENVIRONMENT ORDER: one order for every place the console lists
 * environments — the top bar's scope switch, env strips, grids, matrices and
 * pickers — so a reader scanning for prod finds it in the same place on every
 * page.
 *
 *   1. The promotion pipeline, in `PIPELINE_ORDER`: dev → qa/e2e → staging →
 *      preprod → canary → prod. It reads left to right as a release travels.
 *   2. Every other long-lived environment, by name.
 *   3. Ephemeral and preview environments, by name: there can be dozens, and
 *      each lives for one pull request.
 *
 * Prod-first instead is a one-line change: reverse `PIPELINE_ORDER`.
 */

/** The promotion pipeline's stages, in the order the console lists them; names sharing a stage sort by name. */
export const PIPELINE_ORDER: readonly (readonly string[])[] = [["dev"], ["qa", "e2e"], ["staging"], ["preprod"], ["canary"], ["prod"]];

/** Common spellings of the pipeline's stages, ranked as the stage. */
const ALIASES: Readonly<Record<string, string>> = {
  development: "dev",
  stage: "staging",
  production: "prod",
};

/** What the order reads of one environment. */
export interface EnvOrderKey {
  name: string;
  /** A preview or other short-lived environment: it sorts after every long-lived one. */
  ephemeral?: boolean;
}

export interface EnvOrderOptions {
  /**
   * A host's explicit order: the names it lists lead, in its order; every
   * other name follows in the console's order.
   */
  lead?: readonly string[];
}

function rank({ name, ephemeral }: EnvOrderKey, lead: readonly string[]): [number, number] {
  const led = lead.indexOf(name);
  if (led >= 0) return [0, led];
  if (ephemeral) return [3, 0];
  const key = name.toLowerCase();
  const stage = PIPELINE_ORDER.findIndex((names) => names.includes(ALIASES[key] ?? key));
  return stage >= 0 ? [1, stage] : [2, 0];
}

/** The console's environment order as a comparator (`Array.prototype.sort`). */
export function compareEnvs(a: EnvOrderKey, b: EnvOrderKey, { lead = [] }: EnvOrderOptions = {}): number {
  const [groupA, indexA] = rank(a, lead);
  const [groupB, indexB] = rank(b, lead);
  return groupA - groupB || indexA - indexB || a.name.localeCompare(b.name);
}

/** `items` in the console's environment order, read through `keyOf`. A new array; `items` is untouched. */
export function orderEnvsBy<T>(items: readonly T[], keyOf: (item: T) => EnvOrderKey, options?: EnvOrderOptions): T[] {
  return [...items].sort((a, b) => compareEnvs(keyOf(a), keyOf(b), options));
}

/** Environment names in the console's order. Names alone carry no lifecycle, so none is taken as ephemeral. */
export function orderEnvs(names: readonly string[], options?: EnvOrderOptions): string[] {
  return orderEnvsBy(names, (name) => ({ name }), options);
}
