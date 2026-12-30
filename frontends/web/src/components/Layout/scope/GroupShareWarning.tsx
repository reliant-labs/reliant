// Copyright (c) 2026 Reliant Labs

/**
 * On the page of a group everyone in the org sees: the person's own projects
 * in it that nobody else can see, with the button that shares them. Without it
 * the group looks fine to its editor and empty to everyone else, and the only
 * way to share was inside Edit group.
 *
 * Shown to someone who may edit the group (the share is the group's update
 * request); a project of theirs in a group they cannot edit is shared from
 * Settings.
 */

import { useState } from "react";
import { AlertTriangle } from "lucide-react";

import Button from "@/components/forge-ui/button";
import { useActiveOrg } from "@/hooks/useOrgs";

import { privateGroupProjects, useOwnOrgProjects } from "../../Sharing/ownProjects";
import { projectCount } from "./GroupSharePrompt";
import { GroupShareDialog } from "./GroupShareDialog";
import { useScopeGroups, useScopeNow } from "./scopeActions";

/** The names in a sentence, the first three of them. */
function nameList(names: readonly string[]): string {
  if (names.length <= 3) return names.join(", ");
  return `${names.slice(0, 3).join(", ")} and ${names.length - 3} more`;
}

export function GroupShareWarning() {
  const now = useScopeNow();
  const groupId = now.lens?.kind === "group" && now.scope?.mode === "many" ? now.lens.groupId : null;
  return groupId ? <Warning key={groupId} groupId={groupId} /> : null;
}

function Warning({ groupId }: { groupId: string }) {
  const { groups } = useScopeGroups();
  const { active } = useActiveOrg();
  const { projects } = useOwnOrgProjects(active?.id);
  const [open, setOpen] = useState(false);
  const group = groups.find((candidate) => candidate.id === groupId);
  if (!group || group.visibility !== "org" || !group.canEdit) return null;
  const hidden = privateGroupProjects(group, projects);
  const orgName = active?.name ?? "your organization";
  if (hidden.length === 0 && !open) return null;

  return (
    <>
      {hidden.length > 0 && (
        <div
          role="status"
          className="flex flex-col gap-3 rounded-lg border border-border bg-card px-4 py-3 sm:flex-row sm:items-center sm:justify-between"
          data-testid="group-share-warning"
        >
          <div className="flex min-w-0 items-start gap-2.5">
            <AlertTriangle className="mt-0.5 h-4 w-4 shrink-0 text-warning" aria-hidden="true" />
            <div className="min-w-0">
              <p className="text-ui font-medium text-foreground">
                Members of {orgName} can’t see {projectCount(hidden.length)} in this group
              </p>
              <p className="text-meta text-muted-foreground">
                Everyone in {orgName} sees {group.name}, but {hidden.length === 1 ? "this is" : "these are"} private to you:{" "}
                {nameList(hidden.map((project) => project.name))}.
              </p>
            </div>
          </div>
          <Button variant="outline" size="md" className="shrink-0 self-start sm:self-auto" onClick={() => setOpen(true)} data-testid="group-share-warning-button">
            Share {projectCount(hidden.length)}…
          </Button>
        </div>
      )}
      {open && <GroupShareDialog group={group} orgName={orgName} candidates={hidden} onClose={() => setOpen(false)} />}
    </>
  );
}
