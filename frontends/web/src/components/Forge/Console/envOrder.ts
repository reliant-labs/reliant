// Copyright (c) 2025 Reliant Labs

/**
 * THE ENVIRONMENT ORDER: one order for every place the console lists
 * environments — the top bar's scope switch, env strips, grids, matrices and
 * pickers — so a reader scanning for one finds it in the same place on every
 * page.
 *
 * Users name environments whatever they like, so no name means anything here:
 *
 *   1. Environments in a DECLARED release pipeline, in its order: each key's
 *      `after` names the environments its releases come through first
 *      (forge's `delivery_policy.health_gate.after` is one such declaration).
 *      The graph is walked topologically; environments ready at the same step
 *      go by name, and the members of a cycle follow by name.
 *   2. Every other long-lived environment, by name.
 *   3. Ephemeral and preview environments, by name: there can be dozens, and
 *      each lives for one pull request.
 *
 * With nothing declared this is alphabetical, previews last.
 */

/** What the order reads of one environment. */
export interface EnvOrderKey {
  name: string;
  /** A preview or other short-lived environment: it sorts after every long-lived one. */
  ephemeral?: boolean;
  /** The environments this one's releases come through first, as declared. Names not being ordered are ignored. */
  after?: readonly string[];
}

export interface EnvOrderOptions {
  /**
   * A host's explicit order: the names it lists lead, in its order; every
   * other name follows in the console's order.
   */
  lead?: readonly string[];
}

const byName = (a: string, b: string) => a.localeCompare(b);

/** Long-lived names in pipeline order: the declared graph's members first, then the rest by name. */
function pipelineOrder(keys: readonly EnvOrderKey[]): string[] {
  const names = new Set(keys.map((key) => key.name));
  const next = new Map<string, Set<string>>();
  const inbound = new Map<string, number>();
  const member = new Set<string>();
  for (const key of keys) {
    for (const from of key.after ?? []) {
      if (from === key.name || !names.has(from)) continue;
      const out = next.get(from) ?? new Set<string>();
      if (out.has(key.name)) continue;
      next.set(from, out.add(key.name));
      inbound.set(key.name, (inbound.get(key.name) ?? 0) + 1);
      member.add(from).add(key.name);
    }
  }

  const ordered: string[] = [];
  const ready = [...member].filter((name) => !inbound.get(name));
  while (ready.length > 0) {
    ready.sort(byName);
    const name = ready.shift()!;
    ordered.push(name);
    for (const to of next.get(name) ?? []) {
      const left = (inbound.get(to) ?? 0) - 1;
      inbound.set(to, left);
      if (left === 0) ready.push(to);
    }
  }
  const cyclic = [...member].filter((name) => !ordered.includes(name)).sort(byName);
  const undeclared = [...names].filter((name) => !member.has(name)).sort(byName);
  return [...ordered, ...cyclic, ...undeclared];
}

/** `items` in the console's environment order, read through `keyOf`. A new array; `items` is untouched. */
export function orderEnvsBy<T>(items: readonly T[], keyOf: (item: T) => EnvOrderKey, { lead = [] }: EnvOrderOptions = {}): T[] {
  const keyed = items.map((item) => ({ item, key: keyOf(item) }));
  const rest = keyed.filter(({ key }) => !lead.includes(key.name)).map(({ key }) => key);
  const names = [
    ...lead,
    ...pipelineOrder(rest.filter((key) => !key.ephemeral)),
    ...rest.filter((key) => key.ephemeral).map((key) => key.name).sort(byName),
  ];
  const rank = new Map<string, number>();
  for (const name of names) if (!rank.has(name)) rank.set(name, rank.size);
  return keyed
    .sort((a, b) => (rank.get(a.key.name) ?? 0) - (rank.get(b.key.name) ?? 0))
    .map(({ item }) => item);
}

/** Environment names in the console's order; `after` maps a name to its declared pipeline predecessors, when known. */
export function orderEnvs(
  names: readonly string[],
  { after = {}, ...options }: EnvOrderOptions & { after?: Readonly<Record<string, readonly string[]>> } = {}
): string[] {
  return orderEnvsBy(names, (name) => ({ name, after: after[name] }), options);
}
