// Copyright (c) 2025 Reliant Labs

import { createContext, useContext, useMemo, type ReactNode } from "react";

import { cn } from "../../lib/utils";
import { CHART_PALETTE } from "../Forge/Observability/charts/chartPalette";

/**
 * A project's face: its initial on its own colour, the mark the sidebar puts
 * on a project section's header and every page across several apps puts
 * beside an app's name (the console's AppTag, its app filter), so `shop` and
 * `search` are told apart at a glance. Decorative — the project's name is
 * always rendered beside it.
 *
 * THE COLOUR is the project's for good: a categorical data hue
 * (themes/chart-palette.css) picked by a hash of its catalog key (`id`: its
 * project id, or `app:<name>`), so it survives a rename and is the same on
 * every page. App identity is categorical data, which is what those hues are
 * for (owner, 2026-12-17, console revamp U14). Not --chart-1: brand blue is
 * action, link and focus (web-styling), and a blue mark reads as selected.
 * The letter is --chart-mark-foreground, at least 4.5:1 on every mark hue in
 * light and dark (ProjectMark.test.tsx). A mark that knows no key stays a
 * neutral ink wash rather than guess at a colour another page would not
 * match. It does not turn blue for the project holding the open chat: the
 * open chat's row says that, and a selection is not a link.
 *
 * THE LETTERS: one, unless another project in the same scope
 * (ProjectMarkScope) starts with it too, when it takes two ("Sh", "Se").
 */

/** The palette tokens a mark is dealt from: the categorical palette less brand blue. */
export const MARK_HUES: readonly string[] = CHART_PALETTE.filter((token) => token !== "--chart-1");

/** The letter's token on a mark hue. */
export const MARK_FOREGROUND = "--chart-mark-foreground";

/** The hue token for the project `id` (a catalog key): FNV-1a over its characters, so it never changes. */
export function markHue(id: string): string {
  let hash = 0x811c9dc5;
  for (const char of id) {
    hash ^= char.codePointAt(0)!;
    hash = Math.imul(hash, 0x01000193);
  }
  return MARK_HUES[(hash >>> 0) % MARK_HUES.length]!;
}

const letters = (name: string) => Array.from(name.trim()).filter((char) => /[\p{L}\p{N}]/u.test(char));

/** The mark's letters: the initial, or the first two when another of `peers` shares the initial. */
export function markInitials(name: string, peers: readonly string[] = []): string {
  const own = letters(name);
  const initial = own[0]?.toUpperCase() ?? "?";
  const key = name.trim().toLowerCase();
  const collides = peers.some((peer) => peer.trim().toLowerCase() !== key && letters(peer)[0]?.toUpperCase() === initial);
  return collides && own[1] ? initial + own[1].toLowerCase() : initial;
}

/** A project of a scope: its catalog key and name. */
export interface MarkPeer {
  key: string;
  name: string;
}

const MarkScopeContext = createContext<readonly MarkPeer[] | null>(null);

/**
 * The projects shown together (a group's apps on a console page, the nav's
 * list of a group): marks inside take two letters where initials collide, and
 * a mark given only a name takes the colour of the one project of that name.
 */
export function ProjectMarkScope({ projects, children }: { projects: readonly MarkPeer[] | null | undefined; children: ReactNode }) {
  const parent = useContext(MarkScopeContext);
  return <MarkScopeContext.Provider value={projects ?? parent}>{children}</MarkScopeContext.Provider>;
}

export function ProjectMark({ name, id, className }: { name: string; /** The project's catalog key: its colour. */ id?: string; className?: string }) {
  const peers = useContext(MarkScopeContext);
  const named = id ? undefined : peers?.filter((peer) => peer.name === name);
  const key = id ?? (named?.length === 1 ? named[0]!.key : undefined);
  const initials = useMemo(() => markInitials(name, peers?.map((peer) => peer.name)), [name, peers]);
  const hue = key ? markHue(key) : null;
  return (
    <span
      aria-hidden="true"
      data-testid="project-mark"
      data-hue={hue ?? undefined}
      className={cn(
        "flex size-4 shrink-0 items-center justify-center rounded-md text-2xs font-semibold leading-none",
        initials.length > 1 && "tracking-tighter",
        !hue && "bg-foreground/[0.08] text-foreground",
        className,
      )}
      style={hue ? { backgroundColor: `hsl(var(${hue}))`, color: `hsl(var(${MARK_FOREGROUND}))` } : undefined}
    >
      {initials}
    </span>
  );
}
