// Copyright (c) 2026 Reliant Labs

/** The app's chat nav, with its account-only footer. */
import { useCallback, useMemo } from "react";
import { demoLayer } from "@/lib/demoLayer";

import { registerConsoleScopeBar } from "../Forge/Console/consoleScopeBar";
import { GroupEditActions } from "./scope/GroupEditActions";
import { ScopeBreadcrumb } from "./scope/ScopeBreadcrumb";
import { SandboxesHousekeepingDot } from "../inbox/InboxNavItem";
import { ChatShellNav, type ChatShellNavProps } from "./ChatShellNav";
import { HelpMenu } from "./sidebar/HelpMenu";
import type { NavSlots } from "./sidebar/NavRenderer";
import { hybridNav } from "./sidebar/navConfig";
import { SidebarUpdateButton } from "./SidebarUpdateButton";

registerConsoleScopeBar(ScopeBreadcrumb, GroupEditActions);

interface SidebarProps extends Omit<ChatShellNavProps, "config" | "hostSlots" | "chatSetup" | "find" | "scope"> {
  /** Open the journey picker on the page on screen. */
  onOpenTours?: () => void;
}

export function Sidebar({ onOpenTours, ...props }: SidebarProps) {
  const { onNavigate } = props;
  const navigate = useCallback((href: string) => onNavigate?.(href), [onNavigate]);
  const hostSlots = useMemo<NavSlots>(
    () => ({
      "update-button": () => <SidebarUpdateButton />,
      help: () => <HelpMenu onNavigate={navigate} onOpenTours={onOpenTours} />,
      "sandboxes-housekeeping": () => <SandboxesHousekeepingDot />,
    }),
    [navigate, onOpenTours],
  );
  return <ChatShellNav {...props} config={demoLayer()?.nav(hybridNav) ?? hybridNav} hostSlots={hostSlots} />;
}
