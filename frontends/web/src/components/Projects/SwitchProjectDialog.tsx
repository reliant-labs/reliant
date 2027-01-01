// Copyright (c) 2025 Reliant Labs

/**
 * "Switch scope" (⌘K's Switch project…, the Switch Project shortcut, the
 * header): the scope switcher over the page (Layout/scope/ScopeSwitcher.tsx,
 * project groups, owner 2026-11-29). All projects, a group, a project or a
 * tag, the same panel as the sidebar's scope chip: a project opens its chats
 * (or, on an app's page, the same section of its app); apps without a project
 * are one row, which opens them on the Projects page.
 */

import { useRouterState } from "@tanstack/react-router";

import { ScopeSwitcherDialog } from "../Layout/scope/ScopeSwitcher";

export function SwitchProjectDialog({ open, onClose }: { open: boolean; onClose: () => void }) {
  const pathname = useRouterState({ select: (state) => state.location.pathname });
  return <ScopeSwitcherDialog open={open} onClose={onClose} pathname={pathname} />;
}
