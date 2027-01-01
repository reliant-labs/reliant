import type { NavigationIcon } from "@reliantlabs/app-core/navigation";
import { BarChart3, Bell, Bug, CircleHelp, Ellipsis, Gauge, History, Inbox, MessageSquare, PieChart, Settings, Tag } from "lucide-react";
import type { ComponentType } from "react";

import { BrandMark } from "../../icons/BrandMark";

/** Web's icon for each shared destination's semantic key. */
export const navIcons: Record<NavigationIcon, ComponentType<{ className?: string; "aria-hidden"?: "true" }>> = {
  agents: BrandMark,
  gauge: Gauge,
  "bar-chart": BarChart3,
  more: Ellipsis,
  chats: MessageSquare,
  inbox: Inbox,
  history: History,
  bell: Bell,
  bug: Bug,
  tag: Tag,
  "pie-chart": PieChart,
  settings: Settings,
  help: CircleHelp,
};
