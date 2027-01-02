// Copyright (c) 2026 Reliant Labs

/**
 * What the org's members will and will not see of a project once it is shared:
 * the viewer's shape of it (internal/projectproto ForViewer, and
 * ListProjectsWithApps for a viewer), its card without the path on the owner's
 * machine or its checkouts, and repositories without their remotes. It never
 * shares a chat that is not shared itself
 * (SharingService.SetProjectVisibility). The Share dialog of a project and of
 * a folder both show it.
 */

import { Check, X } from "lucide-react";

/** What a member of the org can see of a shared project, and what they cannot. */
export const SHARED_PROJECT_SEES = [
  "The project's name, description and git remote",
  "Its repositories by name, and the apps found in its code",
  "Its chats that you share, each one shared on its own",
  // "Team" memory, not all of it: an org can keep the facts agents learned to
  // their author (Settings › Memory); personal facts are never shared.
  "Its team memory, never your personal facts",
] as const;

export const SHARED_PROJECT_DOES_NOT_SEE = [
  "Any chat in it you have not shared",
  "Where it is on your machine, or which machines have it",
  "Anything they could act with: they cannot start a chat or a run in it, or change it",
] as const;

/** Sharing a project leaves its hosted apps as they are (deploy:read decides). */
export const PROJECT_APPS_NOTE = "Project sharing doesn’t limit who sees its apps.";

export function ProjectDisclosure() {
  return (
    <div className="grid gap-4 sm:grid-cols-2">
      <DisclosureList title="Members can see" items={SHARED_PROJECT_SEES} kind="sees" />
      <DisclosureList title="Members cannot see" items={SHARED_PROJECT_DOES_NOT_SEE} kind="hidden" />
    </div>
  );
}

/** One column of a disclosure: what members see, or do not. */
export function DisclosureList({ title, items, kind }: { title: string; items: readonly string[]; kind: "sees" | "hidden" }) {
  const Icon = kind === "sees" ? Check : X;
  return (
    <div className="rounded-md border border-border/60 bg-background p-3">
      <p className="mb-2 text-xs font-medium text-muted-foreground">{title}</p>
      <ul className="space-y-1.5">
        {items.map((item) => (
          <li key={item} className="flex gap-2 text-xs text-foreground">
            <Icon className="mt-0.5 h-3.5 w-3.5 flex-shrink-0 text-muted-foreground" aria-hidden />
            <span>{item}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}
