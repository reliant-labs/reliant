// Copyright (c) 2026 Reliant Labs

/**
 * Leaving the group for one app (dev-docs/design/group-console.md): the one
 * way a blended page opens a page of one app ALONE.
 *
 * The root route keeps the shell's scope (`?projects=`, `?group=`, `?tag=`,
 * `?focus=`: routeSchemas PROJECTS_CARRIED) on every navigation that does not
 * name it, so a plain link to `/forge/p/blog/secrets?secret=X` from a group's
 * page lands on the group's blended Secrets page again, never on blog's
 * secret. A one-app link names those keys as undefined, so the scope leaves
 * the URL and the page there is the app's own (its env and object search
 * kept). A link that means "this page across the group" (a tab, "All
 * releases") keeps the scope.
 *
 * - `OneAppLinks`: every Link inside opens its app alone. A blended page is
 *   rendered inside one (AggregateHost, the Projects page's Overview, the
 *   self-blending pages), so a row's or a shared table's links leave the group.
 * - `GroupLink` / `GroupLinks`: a link (or region) that stays in the group.
 * - `OneAppLink`, `useOpenOneApp`: the same, explicit (an app tag, a menu
 *   entry, an imperative navigation).
 */

import { useCallback, type ReactNode } from "react";
import { useNavigate } from "@tanstack/react-router";

import Link, { LinkDropsSearch, linkTarget, type LinkProps } from "@/components/forge-ui/link";
import { PROJECTS_CARRIED } from "@/routeSchemas";

/** The search keys of the shell's scope: what a one-app navigation drops. */
export const SHELL_SCOPE_KEYS: readonly string[] = PROJECTS_CARRIED;
const KEEP: readonly string[] = [];

/** Every Link inside opens its app alone: the shell's scope leaves the URL. */
export function OneAppLinks({ children }: { children: ReactNode }) {
  return <LinkDropsSearch keys={SHELL_SCOPE_KEYS}>{children}</LinkDropsSearch>;
}

/** Every Link inside stays in the group: the shell's scope rides along. */
export function GroupLinks({ children }: { children: ReactNode }) {
  return <LinkDropsSearch keys={KEEP}>{children}</LinkDropsSearch>;
}

/** A link to a page of one app alone. */
export function OneAppLink(props: Omit<LinkProps, "dropSearch">) {
  return <Link {...props} dropSearch={SHELL_SCOPE_KEYS} />;
}

/** A link to a page across the group (the same scope). */
export function GroupLink(props: Omit<LinkProps, "dropSearch">) {
  return <Link {...props} dropSearch={KEEP} />;
}

/** Where a one-app navigation to `href` goes: its path, its own search, the shell's scope dropped. */
export function oneAppTarget(href: string): { to: string; search: Record<string, string | undefined> } {
  return linkTarget(href, SHELL_SCOPE_KEYS);
}

/** Opens `href` (a page of one app) alone: a push, so Back returns to the group. */
export function useOpenOneApp(): (href: string) => void {
  const navigate = useNavigate();
  return useCallback((href: string) => void navigate(oneAppTarget(href)), [navigate]);
}
