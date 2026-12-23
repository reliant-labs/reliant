// Copyright (c) 2026 Reliant Labs

/**
 * The page of an org group whose projects are all private to other people
 * (lib/projectGroups.ts groupNotSharedWithViewer). Without it the group's
 * Overview reads "0 apps" and looks broken. It names neither the projects
 * nor how many there are: the viewer may not read them.
 */

import type { ReactNode } from "react";
import { Lock } from "lucide-react";

import { useActiveOrg } from "@/hooks/useOrgs";

import { GroupMark } from "./ScopeMarks";

export function GroupNotShared({ name, navigation }: { name: string; navigation?: ReactNode }) {
  const { active } = useActiveOrg();
  return (
    <div className="flex flex-col gap-4" data-testid="group-not-shared">
      <div className="flex items-center gap-2.5">
        <GroupMark className="size-7" />
        <h1 className="text-title text-foreground">{name}</h1>
      </div>
      <section className="flex flex-col items-center gap-3 rounded-xl border border-dashed border-border px-6 py-14 text-center">
        <span className="flex h-12 w-12 items-center justify-center rounded-full border border-border bg-background text-muted-foreground">
          <Lock className="h-5 w-5" aria-hidden="true" />
        </span>
        <h2 className="text-section text-foreground">Its projects aren’t shared with you yet</h2>
        <p className="max-w-md text-ui text-muted-foreground">
          Everyone in {active?.name ?? "your organization"} sees this group, but its projects are private to the people who own them. Ask them to share
          them with {active?.name ?? "your organization"}; each one appears here once it is.
        </p>
        {navigation ? <div className="flex flex-wrap items-center justify-center gap-3 text-ui">{navigation}</div> : null}
      </section>
    </div>
  );
}
