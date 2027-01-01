import { topLevelNavigation, type TopLevelDestination } from "@reliantlabs/app-core/navigation";
import type { AndroidSymbol } from "expo-symbols";
import { navigationIcons } from "../lib/navigation-icons";
import { parseDestination } from "../lib/destinations";

// Names and icon meanings are shared with web; where each tab lives is native's.
const routes = {
  agents: { route: "(agents)", path: "/", md: "forum" },
  observe: { route: "observe", path: "/observe", md: "speed" },
  insights: { route: "insights", path: "/insights", md: "bar_chart" },
  more: { route: "more", path: "/more", md: "more_horiz" },
} as const satisfies Record<
  TopLevelDestination,
  { route: string; path: string; md: AndroidSymbol }
>;

export const tabs = (["agents", "observe", "insights", "more"] as const).map((id) => {
  const destination = topLevelNavigation[id];
  return {
    id,
    ...routes[id],
    title: destination.label,
    tabLabel: "shortLabel" in destination ? destination.shortLabel : destination.label,
    sf: navigationIcons[destination.icon],
  };
});

/** Whether a router pathname belongs to the Agents tab's own history. */
export function isAgentsPath(pathname: string): boolean {
  const kind = parseDestination(pathname)?.kind;
  return (
    kind === "chats" || kind === "chat" || kind === "inbox" || kind === "runs" || kind === "run"
  );
}

export function selectedTab(pathname: string): TopLevelDestination {
  return tabs.find((tab) => tab.id !== "agents" && pathname.startsWith(tab.path))?.id ?? "agents";
}
