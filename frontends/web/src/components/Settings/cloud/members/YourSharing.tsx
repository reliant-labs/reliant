// Copyright (c) 2026 Reliant Labs

/**
 * Settings › Members › Shared, the person's own half: every project of theirs
 * in the org with Share / Stop sharing, every group they may edit with how
 * much of it the org cannot see, and how to stop sharing a chat. Offered to
 * every member, since sharing what you own needs no role.
 *
 * Their shared chats are not listed: no read returns them. ListChats has no
 * visibility filter and leaves out archived chats and runs, so a list built
 * from it would miss shares.
 */

import { useState, type ReactNode } from "react";

import Button from "@/components/forge-ui/button";
import type { ScopeGroup } from "@/lib/projectGroups";
import { cn } from "@/lib/utils";
import { canAdministerMembers } from "@/services/controlPlane/members";
import type { MyOrg } from "@/services/controlPlane/orgs";
import type { Project } from "@/store/projectStore";

import { openGroupEditor } from "../../../Layout/scope/groupEditorStore";
import { projectCount } from "../../../Layout/scope/GroupSharePrompt";
import { GroupShareDialog } from "../../../Layout/scope/GroupShareDialog";
import { useScopeGroups } from "../../../Layout/scope/scopeActions";
import { privateGroupProjects, useOwnOrgProjects } from "../../../Sharing/ownProjects";
import { projectShareStateLabel, useShareProjectDialog } from "../../../Sharing/ProjectShareState";

export function YourSharing({ org }: { org: MyOrg }) {
  const own = useOwnOrgProjects(org.id);
  const { groups, loaded, available } = useScopeGroups();
  const share = useShareProjectDialog();
  const editable = groups.filter((group) => group.canEdit);
  const isAdmin = canAdministerMembers(org.role);
  const orgName = org.name;

  return (
    <>
      <Section id="your-projects" title="Your projects" note={`Members of ${orgName} see a shared project read-only. Sharing one shares none of its chats.`}>
        {own.isLoading ? (
          <Line role="status">Loading…</Line>
        ) : own.error && own.projects.length === 0 ? (
          <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-3" role="alert">
            <span className="text-ui text-muted-foreground">Could not load your projects.</span>
            <Button variant="outline" size="sm" onClick={own.refetch}>
              Try again
            </Button>
          </div>
        ) : own.projects.length === 0 ? (
          <Line testId="your-projects-empty">You have no projects in {orgName} yet.</Line>
        ) : (
          <ul className="divide-y divide-border-subtle">
            {own.projects.map((project) => (
              <ProjectRow key={project.id} project={project} orgName={orgName} onShare={share.openShare} />
            ))}
          </ul>
        )}
      </Section>

      {available && (
        <Section id="your-groups" title="Your groups" note="A shared group only shows other people the projects in it that are shared.">
          {!loaded ? (
            <Line role="status">Loading…</Line>
          ) : editable.length === 0 ? (
            <Line testId="your-groups-empty">You have no groups you can edit in {orgName}.</Line>
          ) : (
            <ul className="divide-y divide-border-subtle">
              {editable.map((group) => (
                <GroupRow key={group.id} group={group} own={own.projects} orgName={orgName} isAdmin={isAdmin} />
              ))}
            </ul>
          )}
        </Section>
      )}

      <Section id="your-chats" title="Your shared chats">
        <Line testId="your-chats-how">
          Shared chats can’t be listed here yet. To stop sharing one, open the chat, then choose Stop sharing… from the menu at its top.
        </Line>
      </Section>
      {share.dialog}
    </>
  );
}

function ProjectRow({ project, orgName, onShare }: { project: Project; orgName: string; onShare: (project: Project) => void }) {
  const shared = project.visibility === "org";
  return (
    <li className="flex flex-wrap items-center gap-3 px-4 py-3" data-testid={`your-project-row-${project.id}`}>
      <div className="min-w-0 flex-1">
        <p className="truncate text-ui font-medium text-foreground">{project.name}</p>
        <p className={cn("text-meta", shared ? "text-foreground" : "text-muted-foreground")}>{projectShareStateLabel(project, orgName)}</p>
      </div>
      <Button
        variant="outline"
        size="sm"
        onClick={() => onShare(project)}
        aria-label={shared ? `Stop sharing ${project.name} with ${orgName}` : `Share ${project.name} with ${orgName}`}
        data-testid={`your-project-share-${project.id}`}
      >
        {shared ? "Stop sharing" : "Share"}
      </Button>
    </li>
  );
}

function GroupRow({ group, own, orgName, isAdmin }: { group: ScopeGroup; own: readonly Project[]; orgName: string; isAdmin: boolean }) {
  const [sharing, setSharing] = useState(false);
  const hidden = privateGroupProjects(group, own);
  const orgSees = group.visibility === "org";
  // Making a group visible to the org is an owner's or admin's (so is editing one that already is).
  const offerShare = hidden.length > 0 && (orgSees || isAdmin);
  return (
    <li className="flex flex-wrap items-center gap-3 px-4 py-3" data-testid={`your-group-row-${group.id}`}>
      <div className="min-w-0 flex-1 basis-60">
        <p className="truncate text-ui font-medium text-foreground">{group.name}</p>
        <p className="text-meta text-muted-foreground">
          {orgSees ? `Everyone in ${orgName} sees this group` : "Only you see this group"}
          {" · "}
          {hidden.length === 0
            ? "none of your projects in it are private"
            : `${projectCount(hidden.length)} of yours in it ${hidden.length === 1 ? "is" : "are"} private`}
        </p>
        {group.hasUnreadableMembers && (
          <p className="text-meta text-muted-foreground">It also lists projects other people keep private. Only their owners can share them.</p>
        )}
      </div>
      <div className="flex flex-wrap items-center gap-2">
        <Button variant="ghost" size="sm" onClick={() => openGroupEditor({ mode: "edit", group })} aria-label={`Edit group ${group.name}`} data-testid={`your-group-edit-${group.id}`}>
          Edit group
        </Button>
        {offerShare && (
          <Button variant="outline" size="sm" onClick={() => setSharing(true)} data-testid={`your-group-share-${group.id}`}>
            {orgSees ? `Share ${projectCount(hidden.length)}…` : `Share group and ${projectCount(hidden.length)}…`}
          </Button>
        )}
      </div>
      {sharing && <GroupShareDialog group={group} orgName={orgName} candidates={hidden} onClose={() => setSharing(false)} />}
    </li>
  );
}

function Section({ id, title, note, children }: { id: string; title: string; note?: string; children: ReactNode }) {
  return (
    <section className="rounded-xl border border-border bg-card" aria-labelledby={`${id}-heading`} data-testid={id}>
      <div className="border-b border-border px-4 py-3">
        <h3 id={`${id}-heading`} className="text-ui font-semibold text-foreground">
          {title}
        </h3>
        {note && <p className="text-meta text-muted-foreground">{note}</p>}
      </div>
      {children}
    </section>
  );
}

function Line({ children, testId, role }: { children: ReactNode; testId?: string; role?: "status" }) {
  return (
    <p className="px-4 py-3 text-ui text-muted-foreground" data-testid={testId} role={role}>
      {children}
    </p>
  );
}
