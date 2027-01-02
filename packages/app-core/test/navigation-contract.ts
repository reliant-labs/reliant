// The navigation contract both clients' tests run. Each test mocks
// @reliantlabs/app-core/navigation with markNavigation(), reads what its real
// nav then shows and links to, and passes that to navigationViolations(). A
// label or path a client spells itself does not carry the mark, and a
// destination it drops is never observed.

import type { NavigationDestination, TopLevelDestination } from "../src/navigation";
import type * as Navigation from "../src/navigation";

export type NavigationClient = "web" | "native";
export type ContractId = NavigationDestination | TopLevelDestination;
export type Observed = Partial<Record<ContractId, { label?: string; path?: string }>>;

type Field = "label" | "path";
const both: readonly Field[] = ["label", "path"];
const label: readonly Field[] = ["label"];
const path: readonly Field[] = ["path"];
const none: readonly Field[] = [];

// What each client takes from the definition today. A new destination does not
// typecheck until both say. Native's tab names, Product analytics heading and
// Help are on its four-tab shell (reliant-labs/control-plane#7187).
const presents = {
  agents: { web: label, native: label },
  observe: { web: label, native: label },
  insights: { web: label, native: label },
  // Web's footer holds Settings and Help directly.
  more: { web: none, native: label },
  chats: { web: both, native: both },
  inbox: { web: both, native: both },
  runs: { web: both, native: both },
  alerts: { web: both, native: both },
  issues: { web: both, native: both },
  releases: { web: both, native: both },
  vulnerabilities: { web: both, native: both },
  "test-runs": { web: both, native: both },
  analytics: { web: both, native: both },
  settings: { web: both, native: both },
  help: { web: label, native: label },
} satisfies Record<ContractId, Record<NavigationClient, readonly Field[]>>;

const markLabel = (id: string) => `«${id}»`;

/** The app-core module with every label and path replaced by a marked one. */
export function markNavigation(actual: typeof Navigation) {
  const navigation = Object.fromEntries(
    Object.values(actual.navigation as Record<string, Navigation.NavigationItem>).map((item) => [
      item.id,
      {
        ...item,
        label: markLabel(item.id),
        ...("records" in item ? { records: markLabel(`${item.id}-records`) } : {}),
        path: item.path && (item.path === "/" ? `/marked-${item.id}` : item.path.replace(/[^/]+$/, (last) => `marked-${last}`)),
      },
    ]),
  ) as unknown as typeof actual.navigation;
  const topLevelNavigation = Object.fromEntries(
    Object.values(actual.topLevelNavigation).map((item) => [item.id, { ...item, label: markLabel(item.id) }]),
  ) as unknown as typeof actual.topLevelNavigation;
  return {
    ...actual,
    navigation,
    topLevelNavigation,
    navigationSegment: (id: Parameters<typeof actual.navigationSegment>[0]) => {
      const marked: string = navigation[id].path;
      return marked.slice(marked.lastIndexOf("/") + 1);
    },
  };
}

/**
 * Every way `observed` departs from the (marked) definition; none is a pass.
 * `label` must contain the destination's label, or its records' name where it
 * has one; `path` must be its path with `:app` filled by `app`.
 */
export function navigationViolations(client: NavigationClient, marked: typeof Navigation, observed: Observed, app: string): string[] {
  const items: Record<string, { label: string; records?: string; path?: string | null }> = {
    ...marked.topLevelNavigation,
    ...marked.navigation,
  };
  // A destination added without saying what each client presents would otherwise be skipped.
  const unlisted = Object.keys(items)
    .filter((id) => !(id in presents))
    .map((id) => `${id}: not in the navigation contract`);
  const departed = (Object.keys(presents) as ContractId[]).flatMap((id) =>
    presents[id][client].flatMap((field) => {
      const item = items[id]!;
      const seen = observed[id]?.[field];
      if (seen === undefined) return [`${client} ${id}: no ${field}; the destination was dropped`];
      const wanted = field === "path" ? [item.path!.replace(":app", app)] : [item.label, item.records].filter((name) => name !== undefined);
      const ok = field === "path" ? wanted.includes(seen) : wanted.some((name) => seen.includes(name));
      return ok ? [] : [`${client} ${id}: ${field} is ${JSON.stringify(seen)}, not built from ${JSON.stringify(wanted)}`];
    }),
  );
  return [...unlisted, ...departed];
}
