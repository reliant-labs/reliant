import type { NavigationIcon } from "@reliantlabs/app-core/navigation";
import type { SFSymbol } from "expo-symbols";

/** Native's icon for each shared destination's semantic key. */
export const navigationIcons: Record<NavigationIcon, SFSymbol> = {
  // Not the chat bubble: the transcript's "last message" button uses it, beside the tabs.
  agents: "bubble.left.and.bubble.right",
  gauge: "gauge.with.dots.needle.33percent",
  "bar-chart": "chart.bar",
  more: "ellipsis",
  chats: "text.bubble",
  inbox: "tray",
  history: "clock",
  bell: "bell",
  bug: "ladybug",
  tag: "tag",
  "pie-chart": "chart.pie",
  settings: "gearshape",
  help: "questionmark.circle",
};
